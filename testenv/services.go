// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package testenv

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/testenv/postgres"
)

// ServicesConfig describes persistent dependencies shared by successive applications.
type ServicesConfig struct {
	TestName       string
	PostgreSQL     postgres.Config
	TemporalServer *temporaltest.Server
	FastScheduling bool
}

// Services owns a database and Temporal namespace independently of application lifetime.
// Close each borrowing Environment before closing Services. It never restarts a worker
// or replays application setup on behalf of its caller.
type Services struct {
	TemporalService     temporaltest.TemporalInstance
	connectionURL       string
	server              *temporaltest.Server
	mu                  sync.Mutex
	closeMu             sync.Mutex
	pendingApplications []func() error
	applications        int
	closing             bool
	cleanups            []func() error
}

// NewServices creates isolated persistent dependencies. A supplied TemporalServer is
// borrowed; the namespace client and database remain owned by Services.
// On initialization error, a non-nil result is a cleanup-only handle: retry Close
// until it succeeds. No applications may borrow that handle.
func NewServices(ctx context.Context, logger *slog.Logger, cfg ServicesConfig) (result *Services, resultErr error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg.TestName == "" {
		return nil, errors.New("persistent services require a test name")
	}
	s := &Services{server: cfg.TemporalServer}
	ready := false
	defer func() {
		if !ready {
			result, resultErr = s.closeAfterInitializationFailure(resultErr)
		}
	}()
	if s.server == nil {
		var options []temporaltest.ServerOption
		if cfg.FastScheduling {
			options = append(options, temporaltest.WithFastScheduling())
		}
		var err error
		s.server, err = temporaltest.StartServer(ctx, logger, options...)
		if err != nil {
			return nil, err
		}
		s.cleanups = append(s.cleanups, s.server.Close)
	} else if cfg.FastScheduling {
		return nil, errors.New("a borrowed Temporal server owns its scheduling options")
	}
	var err error
	s.TemporalService, err = s.server.NewNamespace(ctx, logger, cfg.TestName)
	if err != nil {
		return nil, err
	}
	s.cleanups = append(s.cleanups, func() error { s.TemporalService.Shutdown(); return nil })
	pg, err := postgres.Start(ctx, cfg.PostgreSQL)
	if err != nil {
		return nil, err
	}
	s.cleanups = append(s.cleanups, pg.Close)
	s.connectionURL = pg.ConnectionURL
	if cfg.PostgreSQL.TemplatePath == "" {
		if err := schema.Migrate(ctx, logger, s.connectionURL); err != nil {
			return nil, err
		}
	}
	ready = true
	return s, nil
}

// Preserve a retry handle when constructor cleanup cannot finish.
func (s *Services) closeAfterInitializationFailure(startErr error) (*Services, error) {
	if closeErr := s.Close(); closeErr != nil {
		return s, errors.Join(startErr, closeErr)
	}
	return nil, startErr
}

func (s *Services) acquire() (func() error, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.server == nil || s.TemporalService == nil || s.connectionURL == "" {
		return nil, errors.New("persistent services are unavailable")
	}
	s.applications++
	var once sync.Once
	return func() error { once.Do(func() { s.mu.Lock(); defer s.mu.Unlock(); s.applications-- }); return nil }, nil
}

// retainApplicationCleanup keeps a failed constructor's cleanup reachable even
// though New cannot return a usable Environment.
func (s *Services) retainApplicationCleanup(cleanup func() error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pendingApplications = append(s.pendingApplications, cleanup)
}

// Close refuses to tear down dependencies still borrowed by an application.
// A failed cleanup can be retried; new applications are refused once cleanup begins.
func (s *Services) Close() error {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	s.mu.Lock()
	pending := s.pendingApplications
	s.pendingApplications = nil
	s.mu.Unlock()
	var errs []error
	for _, cleanup := range pending {
		// Environment.Close releases its lease through s.mu on success.
		if err := cleanup(); err != nil {
			errs = append(errs, err)
			s.retainApplicationCleanup(cleanup)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(errs) != 0 {
		return errors.Join(errs...)
	}
	if s.applications != 0 {
		return fmt.Errorf("persistent services still have %d applications", s.applications)
	}
	s.closing = true
	for i := len(s.cleanups) - 1; i >= 0; i-- {
		if s.cleanups[i] == nil {
			continue
		}
		if err := s.cleanups[i](); err != nil {
			errs = append(errs, err)
		} else {
			s.cleanups[i] = nil
		}
	}
	return errors.Join(errs...)
}
