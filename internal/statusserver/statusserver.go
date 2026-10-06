// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package statusserver serves GET /status, a core-health probe endpoint. It
// verifies key tables can accept writes (table locks acquired then released),
// that the database write path works (one row write-lock), and that the
// Temporal connection is healthy, so failures the UI cannot see -- like a
// locked table -- surface as non-200s to external blackbox probes. It must
// never be wired into K8s liveness/readiness: the UI stays up while /status
// reports errors.
package statusserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

// TemporalHealthChecker is the slice of client.Client used by the temporal
// check; narrowed so tests can stub it.
type TemporalHealthChecker interface {
	CheckHealth(ctx context.Context, request *client.CheckHealthRequest) (*client.CheckHealthResponse, error)
}

// Config bounds every check so /status fails fast instead of joining a
// lock pile-up.
type Config struct {
	LockTimeout      time.Duration // SET LOCAL lock_timeout per DB check
	StatementTimeout time.Duration // SET LOCAL statement_timeout per DB check
	CheckTimeout     time.Duration // context timeout per individual check
	HandlerTimeout   time.Duration // overall bound for one checks run
	RollbackTimeout  time.Duration // bound on the post-check tx rollback
	CacheTTL         time.Duration // result cache; 0 disables caching
}

func DefaultConfig() Config {
	return Config{
		LockTimeout:      2 * time.Second,
		StatementTimeout: 3 * time.Second,
		CheckTimeout:     3 * time.Second,
		HandlerTimeout:   5 * time.Second,
		RollbackTimeout:  1 * time.Second,
		CacheTTL:         10 * time.Second,
	}
}

// Result is the JSON body of GET /status. The top-level status is "ok" or
// "degraded"; per-check values are "ok" or "failed" only -- the endpoint is
// unauthenticated, so details go to logs and metrics.
type Result struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks"`
}

func (r Result) healthy() bool { return r.Status == "ok" }

// Server runs the health checks on demand, with a short single-flight cache
// so anonymous probe traffic cannot stampede the DB.
type Server struct {
	logger       *slog.Logger
	pool         *pgxpool.Pool
	temporal     TemporalHealthChecker
	cfg          Config
	lifecycleCtx context.Context
	stop         context.CancelFunc

	mu        sync.Mutex
	cached    Result
	fetchedAt time.Time
	runMu     sync.Mutex // single-flight for cache misses
}

func New(logger *slog.Logger, pool *pgxpool.Pool, temporal TemporalHealthChecker, cfg Config) *Server {
	lifecycleCtx, stop := context.WithCancel(context.Background())
	return &Server{
		logger:       logger,
		pool:         pool,
		temporal:     temporal,
		cfg:          cfg,
		lifecycleCtx: lifecycleCtx,
		stop:         stop,
	}
}

// Close cancels any in-flight shared health evaluation. Cancellation-derived
// results are returned to their callers but are never admitted to the cache.
func (s *Server) Close() { s.stop() }

// RegisterRoutes registers the public /status endpoint.
func (s *Server) RegisterRoutes(mux router.ServeMux) {
	mux.HandleFunc("GET /status", s.Status)
}

// Status reports whether Remediation Orchestrator's core building blocks currently work.
func (s *Server) Status(w http.ResponseWriter, _ *http.Request) {
	res := s.currentResult()
	w.Header().Set("Content-Type", "application/json")
	if !res.healthy() {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	if err := json.NewEncoder(w).Encode(res); err != nil {
		s.logger.Warn("encode status response", "error", err)
	}
}

func (s *Server) currentResult() Result {
	if res, ok := s.cachedResult(); ok {
		return res
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if res, ok := s.cachedResult(); ok { // filled while we waited
		return res
	}

	// The shared run must outlive any one public HTTP caller. Its only parents
	// are the server lifecycle and the configured overall evaluation bound.
	cctx, cancel := context.WithTimeout(s.lifecycleCtx, s.cfg.HandlerTimeout)
	defer cancel()
	res, cacheable := s.runChecks(cctx)
	// Check before the deferred cancel: a run ended by shutdown or its overall
	// deadline is incomplete and must not poison the shared cache.
	cacheable = cacheable && cctx.Err() == nil

	if cacheable {
		s.mu.Lock()
		s.cached, s.fetchedAt = res, time.Now()
		s.mu.Unlock()
	}
	return res
}

func (s *Server) cachedResult() (Result, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg.CacheTTL > 0 && !s.fetchedAt.IsZero() && time.Since(s.fetchedAt) < s.cfg.CacheTTL {
		return s.cached, true
	}
	return Result{}, false
}

const (
	// Selecting a row FOR UPDATE forces postgres through its write path.
	// This catches instance-wide write stalls that we've seen when storage
	// stopped accepting WAL writes. The default tenant is used only because
	// startup guarantees that row exists, so zero rows is also a failure.
	queryLockTenantRow = `SELECT 1 FROM public.tenants WHERE uuid = $1 AND deleted_at IS NULL FOR UPDATE`
)

// lockedTables are checked with LOCK TABLE ... IN ROW EXCLUSIVE MODE:
// it conflicts with SHARE (plain CREATE INDEX) and ACCESS EXCLUSIVE (most
// ALTER TABLE forms), so it answers "could a write proceed right now?"
// without needing sentinel rows, and never blocks real writers (ROW
// EXCLUSIVE is self-compatible). Extend coverage by adding a row here.
var lockedTables = []struct {
	check string
	table string
}{
	{"db_knowledgegraph", "public.knowledgegraph_facts"},
	{"db_workflow_events", "public.script_workflow_events"},
}

func (s *Server) runChecks(ctx context.Context) (Result, bool) {
	checks := []struct {
		name string
		fn   func(context.Context) error
	}{
		{"db_write", func(ctx context.Context) error {
			return s.checkRowLock(ctx, queryLockTenantRow, tenant.DefaultTenantUUID)
		}},
		{"temporal", s.checkTemporal},
	}
	for _, lt := range lockedTables {
		checks = append(checks, struct {
			name string
			fn   func(context.Context) error
		}{lt.check, func(ctx context.Context) error {
			return s.checkTableLock(ctx, lt.table)
		}})
	}

	type outcome struct {
		name string
		err  error
	}
	out := make(chan outcome, len(checks))
	for _, c := range checks {
		go func(name string, fn func(context.Context) error) {
			cctx, cancel := context.WithTimeout(ctx, s.cfg.CheckTimeout)
			defer cancel()
			out <- outcome{name, fn(cctx)}
		}(c.name, c.fn)
	}

	res := Result{Status: "ok", Checks: make(map[string]string, len(checks))}
	cacheable := true
	for range checks {
		o := <-out
		if o.err != nil {
			if errors.Is(o.err, context.Canceled) || errors.Is(o.err, context.DeadlineExceeded) {
				cacheable = false
			}
			res.Status = "degraded"
			res.Checks[o.name] = "failed"
			s.logger.Warn("status check failed", "check", o.name, "error", o.err)
			recordCheckFailure(context.WithoutCancel(ctx), o.name)
		} else {
			res.Checks[o.name] = "ok"
		}
	}
	return res, cacheable
}

// checkRowLock acquires a write lock on one key row and releases it via
// rollback. lock_timeout makes a blocked table fail the check fast instead of
// hanging the probe alongside everything else.
func (s *Server) checkRowLock(ctx context.Context, query string, args ...any) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer s.rollback(ctx, tx)

	if _, err = tx.Exec(ctx, fmt.Sprintf("SET LOCAL lock_timeout = '%dms'", s.cfg.LockTimeout.Milliseconds())); err != nil {
		return fmt.Errorf("set lock_timeout: %w", err)
	}
	if _, err = tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout = '%dms'", s.cfg.StatementTimeout.Milliseconds())); err != nil {
		return fmt.Errorf("set statement_timeout: %w", err)
	}
	// Scan error covers lock_timeout, pgx.ErrNoRows (row missing), and
	// connection failures alike: any of them means the check failed.
	var one int
	if err = tx.QueryRow(ctx, query, args...).Scan(&one); err != nil {
		return fmt.Errorf("acquire row lock: %w", err)
	}
	return nil
}

// checkTableLock briefly acquires (then releases via rollback) a ROW
// EXCLUSIVE table lock -- the mode every INSERT/UPDATE/DELETE needs -- so
// any table-level lock that blocks writes fails the check within
// lock_timeout instead of hanging the probe.
func (s *Server) checkTableLock(ctx context.Context, table string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer s.rollback(ctx, tx)

	if _, err = tx.Exec(ctx, fmt.Sprintf("SET LOCAL lock_timeout = '%dms'", s.cfg.LockTimeout.Milliseconds())); err != nil {
		return fmt.Errorf("set lock_timeout: %w", err)
	}
	if _, err = tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout = '%dms'", s.cfg.StatementTimeout.Milliseconds())); err != nil {
		return fmt.Errorf("set statement_timeout: %w", err)
	}
	// table comes from the package-level lockedTables list, never from input.
	if _, err = tx.Exec(ctx, "LOCK TABLE "+table+" IN ROW EXCLUSIVE MODE"); err != nil {
		return fmt.Errorf("acquire table lock: %w", err)
	}
	return nil
}

// rollback releases a check transaction. WithoutCancel so it still runs when
// the check ctx already timed out (e.g. lock_timeout fired); WithTimeout so a
// wedged connection cannot hang it past the handler's overall bound. Failures
// never fail the check -- the lock was already proven acquirable, and a dead
// session rolls back server-side anyway -- but they are logged so recurring
// connection or pooler trouble stays visible.
func (s *Server) rollback(ctx context.Context, tx pgx.Tx) {
	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.cfg.RollbackTimeout)
	defer cancel()
	if err := tx.Rollback(rbCtx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		s.logger.Warn("status check rollback failed", "error", err)
	}
}

func (s *Server) checkTemporal(ctx context.Context) error {
	_, err := s.temporal.CheckHealth(ctx, &client.CheckHealthRequest{})
	return err
}
