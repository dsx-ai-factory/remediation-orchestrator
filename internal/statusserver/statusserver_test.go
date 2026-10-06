// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package statusserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

type fakeTemporal struct{ err error }

func (f *fakeTemporal) CheckHealth(ctx context.Context, _ *client.CheckHealthRequest) (*client.CheckHealthResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &client.CheckHealthResponse{}, nil
}

type temporalHealthFunc func(context.Context) error

func (f temporalHealthFunc) CheckHealth(ctx context.Context, _ *client.CheckHealthRequest) (*client.CheckHealthResponse, error) {
	if err := f(ctx); err != nil {
		return nil, err
	}
	return &client.CheckHealthResponse{}, nil
}

// seedDefaultTenant mirrors the startup bootstrap in cmd/maestro/main.go,
// which guarantees the default tenant row on every running instance.
func seedDefaultTenant(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ts := tenantstore.NewPgxTenantStore(pool)
	if err := ts.UpsertDefaultTenant(context.Background(), tenant.DefaultTenantUUID, tenant.DefaultTenantID, ""); err != nil {
		t.Fatalf("seed default tenant: %v", err)
	}
}

func testConfig() Config {
	cfg := DefaultConfig()
	cfg.CacheTTL = 0 // no caching in tests unless testing the cache
	cfg.LockTimeout = 500 * time.Millisecond
	return cfg
}

func newTestServer(t *testing.T, pool *pgxpool.Pool, temporal TemporalHealthChecker, cfg Config) *Server {
	t.Helper()
	s := New(slogt.New(t), pool, temporal, cfg)
	t.Cleanup(s.Close)
	return s
}

type statusResponse struct {
	code int
	res  Result
	err  error
}

func requestStatus(s *Server, ctx context.Context) statusResponse {
	req := httptest.NewRequest(http.MethodGet, "/status", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	s.Status(rec, req)
	var res Result
	err := json.Unmarshal(rec.Body.Bytes(), &res)
	return statusResponse{code: rec.Code, res: res, err: err}
}

func getStatus(t *testing.T, s *Server) (int, Result) {
	t.Helper()
	resp := requestStatus(s, context.Background())
	if resp.err != nil {
		t.Fatalf("decode status response: %v", resp.err)
	}
	return resp.code, resp.res
}

func TestStatusAllHealthy(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	seedDefaultTenant(t, pool)
	s := newTestServer(t, pool, &fakeTemporal{}, testConfig())

	code, res := getStatus(t, s)
	if code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %+v", code, res)
	}
	if res.Status != "ok" {
		t.Fatalf("expected status ok, got %+v", res)
	}
	for _, check := range []string{"db_write", "db_knowledgegraph", "db_workflow_events", "temporal"} {
		if res.Checks[check] != "ok" {
			t.Fatalf("expected check %s ok, got %+v", check, res)
		}
	}
}

func TestStatusTemporalDown(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	seedDefaultTenant(t, pool)
	s := newTestServer(t, pool, &fakeTemporal{err: errors.New("frontend unavailable")}, testConfig())

	code, res := getStatus(t, s)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %+v", code, res)
	}
	if res.Status != "degraded" || res.Checks["temporal"] != "failed" {
		t.Fatalf("expected temporal failed, got %+v", res)
	}
	if res.Checks["db_write"] != "ok" {
		t.Fatalf("db checks should still pass, got %+v", res)
	}
}

func TestStatusTableLocked(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	seedDefaultTenant(t, pool)
	s := newTestServer(t, pool, &fakeTemporal{}, testConfig())

	// Replay the June 2026 incident: hold ACCESS EXCLUSIVE on knowledgegraph_facts.
	lockTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin lock tx: %v", err)
	}
	if _, err = lockTx.Exec(ctx, "LOCK TABLE public.knowledgegraph_facts IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatalf("lock table: %v", err)
	}

	code, res := getStatus(t, s)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 while table locked, got %d: %+v", code, res)
	}
	if res.Checks["db_knowledgegraph"] != "failed" {
		t.Fatalf("expected db_knowledgegraph failed, got %+v", res)
	}
	if res.Checks["db_write"] != "ok" || res.Checks["temporal"] != "ok" {
		t.Fatalf("other checks should pass, got %+v", res)
	}

	if err = lockTx.Rollback(ctx); err != nil {
		t.Fatalf("release lock: %v", err)
	}

	code, res = getStatus(t, s)
	if code != http.StatusOK {
		t.Fatalf("expected recovery to 200 after lock release, got %d: %+v", code, res)
	}
}

// TestStatusIndexBuildLockBlocksProbe covers the review gap: a plain
// CREATE INDEX holds SHARE, which blocks every write but does NOT conflict
// with the ROW SHARE lock SELECT FOR UPDATE takes -- so the old sentinel
// checks stayed green through an index build. The table-lock checks must
// go red.
func TestStatusIndexBuildLockBlocksProbe(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	seedDefaultTenant(t, pool)
	s := newTestServer(t, pool, &fakeTemporal{}, testConfig())

	lockTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin lock tx: %v", err)
	}
	defer func() { _ = lockTx.Rollback(ctx) }()
	// SHARE is what a non-CONCURRENTLY CREATE INDEX acquires.
	if _, err = lockTx.Exec(ctx, "LOCK TABLE public.knowledgegraph_facts IN SHARE MODE"); err != nil {
		t.Fatalf("lock table in share mode: %v", err)
	}

	code, res := getStatus(t, s)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 during SHARE-mode lock (index build), got %d: %+v", code, res)
	}
	if res.Checks["db_knowledgegraph"] != "failed" {
		t.Fatalf("expected db_knowledgegraph failed, got %+v", res)
	}
	if res.Checks["db_write"] != "ok" || res.Checks["temporal"] != "ok" {
		t.Fatalf("unrelated checks should pass, got %+v", res)
	}

	if err = lockTx.Rollback(ctx); err != nil {
		t.Fatalf("release lock: %v", err)
	}
	if code, _ = getStatus(t, s); code != http.StatusOK {
		t.Fatalf("expected recovery to 200, got %d", code)
	}
}

// TestStatusTenantRowLockBlocksProbe drives db_write red on its own: a
// concurrent FOR UPDATE on the default tenant row blocks the probe's row
// lock, while the table-lock and temporal checks stay green.
func TestStatusTenantRowLockBlocksProbe(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	seedDefaultTenant(t, pool)
	s := newTestServer(t, pool, &fakeTemporal{}, testConfig())

	lockTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin lock tx: %v", err)
	}
	defer func() { _ = lockTx.Rollback(ctx) }()
	if _, err = lockTx.Exec(ctx, "SELECT uuid FROM public.tenants WHERE uuid = $1 FOR UPDATE", tenant.DefaultTenantUUID); err != nil {
		t.Fatalf("lock tenant row: %v", err)
	}

	code, res := getStatus(t, s)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 while tenant row locked, got %d: %+v", code, res)
	}
	if res.Checks["db_write"] != "failed" {
		t.Fatalf("expected db_write failed, got %+v", res)
	}
	if res.Checks["db_knowledgegraph"] != "ok" || res.Checks["db_workflow_events"] != "ok" || res.Checks["temporal"] != "ok" {
		t.Fatalf("other checks should pass, got %+v", res)
	}

	if err = lockTx.Rollback(ctx); err != nil {
		t.Fatalf("release lock: %v", err)
	}

	code, res = getStatus(t, s)
	if code != http.StatusOK {
		t.Fatalf("expected recovery to 200 after lock release, got %d: %+v", code, res)
	}
}

// TestStatusMissingDefaultTenantFails covers the zero-rows contract: startup
// upserts the default tenant, so an empty tenants table means bootstrap is
// broken and db_write must go red on its own.
func TestStatusMissingDefaultTenantFails(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	s := newTestServer(t, pool, &fakeTemporal{}, testConfig())

	code, res := getStatus(t, s)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 with missing default tenant, got %d: %+v", code, res)
	}
	if res.Checks["db_write"] != "failed" {
		t.Fatalf("expected db_write failed, got %+v", res)
	}
	if res.Checks["db_knowledgegraph"] != "ok" || res.Checks["db_workflow_events"] != "ok" || res.Checks["temporal"] != "ok" {
		t.Fatalf("other checks should pass, got %+v", res)
	}
}

func TestStatusCachesResult(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	seedDefaultTenant(t, pool)
	ft := &fakeTemporal{}
	cfg := testConfig()
	cfg.CacheTTL = time.Hour
	s := newTestServer(t, pool, ft, cfg)

	if code, _ := getStatus(t, s); code != http.StatusOK {
		t.Fatalf("first request should be 200, got %d", code)
	}
	ft.err = errors.New("now broken")
	if code, _ := getStatus(t, s); code != http.StatusOK {
		t.Fatalf("second request within TTL should serve cached 200, got %d", code)
	}
}

func TestStatusCallerCancellationDoesNotCancelSharedRun(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	seedDefaultTenant(t, pool)

	checkContexts := make(chan context.Context, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseChecks := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseChecks)

	var calls atomic.Int32
	temporal := temporalHealthFunc(func(ctx context.Context) error {
		calls.Add(1)
		select {
		case checkContexts <- ctx:
		default:
		}
		<-release
		return nil
	})
	cfg := testConfig()
	cfg.CacheTTL = time.Hour
	cfg.CheckTimeout = time.Second
	cfg.HandlerTimeout = time.Second
	s := newTestServer(t, pool, temporal, cfg)

	callerCtx, cancelCaller := context.WithCancel(context.Background())
	defer cancelCaller()
	responses := make(chan statusResponse, 2)
	go func() { responses <- requestStatus(s, callerCtx) }()

	checkCtx := <-checkContexts
	cancelCaller()
	checkCtxErr := checkCtx.Err()

	go func() { responses <- requestStatus(s, context.Background()) }()
	releaseChecks()

	gotResponses := make([]statusResponse, 0, 2)
	for range 2 {
		gotResponses = append(gotResponses, <-responses)
	}

	if checkCtxErr != nil {
		t.Fatalf("shared check context was canceled with caller: %v", checkCtxErr)
	}
	for _, resp := range gotResponses {
		if resp.err != nil {
			t.Fatalf("decode status response: %v", resp.err)
		}
		if resp.code != http.StatusOK || !resp.res.healthy() {
			t.Fatalf("status = %d, result = %+v; want healthy 200", resp.code, resp.res)
		}
	}

	if code, _ := getStatus(t, s); code != http.StatusOK {
		t.Fatalf("cached request status = %d, want %d", code, http.StatusOK)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("Temporal health calls = %d, want one shared evaluation", got)
	}
}

func TestStatusDoesNotCacheCancellationDerivedResult(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	seedDefaultTenant(t, pool)

	for _, test := range []struct {
		name  string
		cause error
	}{
		{name: "canceled", cause: context.Canceled},
		{name: "deadline exceeded", cause: context.DeadlineExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			temporal := temporalHealthFunc(func(context.Context) error {
				if calls.Add(1) == 1 {
					return fmt.Errorf("health check interrupted: %w", test.cause)
				}
				return nil
			})
			cfg := testConfig()
			cfg.CacheTTL = time.Hour
			s := newTestServer(t, pool, temporal, cfg)

			if code, _ := getStatus(t, s); code != http.StatusServiceUnavailable {
				t.Fatalf("interrupted evaluation status = %d, want %d", code, http.StatusServiceUnavailable)
			}
			if code, _ := getStatus(t, s); code != http.StatusOK {
				t.Fatalf("retry status = %d, want %d", code, http.StatusOK)
			}
			if got := calls.Load(); got != 2 {
				t.Fatalf("Temporal health calls = %d, want retry after interruption", got)
			}
		})
	}
}

func TestStatusDoesNotCacheServerCancellation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	seedDefaultTenant(t, pool)

	started := make(chan struct{})
	var startedOnce sync.Once
	temporal := temporalHealthFunc(func(ctx context.Context) error {
		startedOnce.Do(func() { close(started) })
		<-ctx.Done()
		return ctx.Err()
	})
	cfg := testConfig()
	cfg.CacheTTL = time.Hour
	s := newTestServer(t, pool, temporal, cfg)

	response := make(chan statusResponse, 1)
	go func() { response <- requestStatus(s, context.Background()) }()
	<-started
	s.Close()

	resp := <-response
	if resp.err != nil {
		t.Fatalf("decode status response: %v", resp.err)
	}
	if resp.code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", resp.code, http.StatusServiceUnavailable)
	}
	if _, ok := s.cachedResult(); ok {
		t.Fatal("server-canceled evaluation must not be cached")
	}
}

func TestStatusCachesRealDegradedResult(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	seedDefaultTenant(t, pool)

	var calls atomic.Int32
	temporal := temporalHealthFunc(func(context.Context) error {
		if calls.Add(1) == 1 {
			return errors.New("frontend unavailable")
		}
		return nil
	})
	cfg := testConfig()
	cfg.CacheTTL = time.Hour
	s := newTestServer(t, pool, temporal, cfg)

	for range 2 {
		if code, _ := getStatus(t, s); code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want cached %d", code, http.StatusServiceUnavailable)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("Temporal health calls = %d, want genuine failure cached", got)
	}
}
