// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package testenv

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/replserver"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundleapi"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundleplan"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/staticurl"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/pgxstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflowserver"
	"github.com/dsx-ai-factory/remediation-orchestrator/moduleloader"
)

// testClaimsMiddleware injects a hardcoded test user into every request.
// When defaultRole is non-empty (set via WithTestUserRole), it also resolves
// and stores a role in the context — using the X-Test-Role header value when
// present, falling back to defaultRole. RBACAuthorizer reads the stored role
// directly, bypassing tenant group-mapping resolution.
func testClaimsMiddleware(defaultRole string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			groups := []string{}
			if r.Header.Get("X-Test-Site-Admin") == "true" {
				groups = append(groups, "ui-test-site-admins")
			}
			claims := &token.Claims{Email: "ui-test@example.com", Groups: groups}
			ctx := token.ContextWithClaims(r.Context(), claims)

			if defaultRole != "" {
				roleName := r.Header.Get("X-Test-Role")
				if roleName == "" {
					roleName = defaultRole
				}
				if role, ok := rbac.RoleByName(roleName); ok {
					ctx = rbac.ContextWithRole(ctx, role)
				}
			}

			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// startHTTPServer starts the HTTP server for API testing
func (env *Environment) startHTTPServer() error {
	var listener net.Listener
	var err error

	// Use pre-created listener if provided, otherwise create a new one
	if env.Config.HTTPListener != nil {
		listener = env.Config.HTTPListener
		env.logger.Debug("Using pre-created HTTP listener", "addr", listener.Addr().String())
	} else {
		// Create a listener with the configured port (0 = random port)
		addr := fmt.Sprintf("0.0.0.0:%d", env.Config.HTTPPort)
		listener, err = net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("failed to create listener on %s: %w", addr, err)
		}
	}

	var server *http.Server
	env.cleanups = append(env.cleanups, func() error {
		if server == nil {
			err := listener.Close()
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := server.Shutdown(ctx)
		if err != nil {
			err = errors.Join(err, server.Close())
		}
		<-env.serverClosed
		return err
	})

	// Register base routes needed for API testing
	env.ScriptServer.RegisterRoutes(env.AuthMux)
	if env.Config.EnableScriptBundleRoutes {
		db, ok := env.Store.(*pgxstore.PGXStore)
		if !ok {
			return errors.New("script bundle edit API requires the PostgreSQL store")
		}
		runtimeBuilder := func(_ context.Context, _ uuid.UUID, configTOML string) (*scriptrt.Runtime, error) {
			return moduleloader.ConstructRuntimeFromTOML(
				env.logger,
				configTOML,
				env.TenantWorkflowExecutor,
				env.Config.DynamicDefinitionOptions...,
			)
		}
		bundleServer := scriptbundleapi.NewServer(
			env.logger,
			env.TenantManager,
			scriptbundleplan.New(db, runtimeBuilder),
			scriptbundlerelease.New(db, runtimeBuilder),
			db,
			env.AuthMux.Authorizer(),
		)
		bundleServer.RegisterRoutes(env.MaestroMux)
	}
	var dynamicSetterLookup moduleloader.DynamicMaintenanceModeSetterLookup
	maintenanceModeSetter := workflowserver.MaintenanceModeSetter(func(ctx context.Context, enabled bool, updatedBy string) error {
		if dynamicSetterLookup != nil {
			if tc := tenant.FromContext(ctx); tc != nil {
				tenantKey := tc.TenantID
				if tenantKey == "" {
					if u := tc.PrimaryTenantUUID(); u != nil {
						tenantKey = u.String()
					}
				}
				if tenantKey != "" {
					setter, setterErr := dynamicSetterLookup(ctx, tenantKey)
					if setterErr != nil {
						return fmt.Errorf("failed to resolve maintenance mode setter for tenant %q: %w", tenantKey, setterErr)
					}
					if setter != nil {
						return setter(ctx, enabled, updatedBy)
					}
				}
			}
		}
		_, _, setErr := env.Store.SetFeatureFlagWithUser(ctx, "maintenance_mode", enabled, updatedBy)
		return setErr
	})
	workflowserver.NewServer(env.Store, env.Maestro, env.logger, maintenanceModeSetter).RegisterRoutes(env.AuthMux)

	// Register REPL server routes for integration tests
	replSrv := replserver.NewREPLServer(env.TemporalWorker, env.Runtime, false, env.Store, replserver.RuntimeBuilder(env.runtimeBuilder), env.TenantWorkflowExecutor)
	replSrv.RegisterRoutes(env.AuthMux)

	// Call the optional setup hook for additional configuration (e.g., UI-specific routes)
	if env.Config.SetupEnvBeforeServerListenHook != nil {
		env.Config.SetupEnvBeforeServerListenHook(env)
	}

	staticProvider := staticurl.NoopProvider()
	if env.Config.StaticProvider != nil {
		staticProvider = env.Config.StaticProvider
	}
	authorizer := env.AuthMux.Authorizer()
	var tenantMuxResolver router.TenantMuxResolver
	if env.Config.UseDynamicModuleLoading {
		var dynamicMuxBuilder moduleloader.DynamicHTTPMuxBuilder
		dynamicMuxBuilder, dynamicSetterLookup = moduleloader.NewCachedDynamicHTTPMuxBuilder(env.logger, env.TenantManager, moduleloader.ModuleInfra{
			Store:                  env.Store,
			Pool:                   env.Pool,
			Logger:                 env.logger,
			Authorizer:             authorizer,
			TenantWorkflowExecutor: env.TenantWorkflowExecutor,
		}, env.Config.DynamicDefinitionOptions...)
		tenantMuxResolver = moduleloader.NewTenantMuxResolver(dynamicMuxBuilder)
	}
	tenantRoutedMux := router.WithTenantRouting(env.MaestroMux, tenantMuxResolver)
	handler := authz.WithAuthorizer(authorizer, tenantRoutedMux)
	handler = router.WithRequestContext(env.TenantManager, nil, handler, env.processDatacenter, env.processCSP, staticProvider)
	handler = temporalutil.WithTemporalRuntimeMiddleware(env.TemporalService.GetClient(), env.TemporalWorker.TaskQueue(), env.TemporalService.GetNamespace(), handler)
	handler = withTestActorIdentity(handler)
	if env.Config.Authorizer != nil {
		handler = testClaimsMiddleware(env.Config.TestUserRole)(handler)
	}

	// Shutdown waits for a connection that has not sent a request until it is
	// 5s old (golang.org/issue/22682), as long as cleanup waits, so those
	// connections close when shutdown starts.
	var newConnsMu sync.Mutex
	newConns := map[net.Conn]bool{}
	httpServer := &http.Server{
		Handler: handler,
		ConnState: func(conn net.Conn, state http.ConnState) {
			newConnsMu.Lock()
			defer newConnsMu.Unlock()
			if state == http.StateNew {
				newConns[conn] = true
			} else {
				delete(newConns, conn)
			}
		},
	}
	httpServer.RegisterOnShutdown(func() {
		newConnsMu.Lock()
		defer newConnsMu.Unlock()
		for conn := range newConns {
			_ = conn.Close()
		}
	})
	env.HTTPServer = httpServer
	env.ServerURL = fmt.Sprintf("http://%s", listener.Addr().String())

	// Before this point, an aborted setup must close the listener without waiting for Serve.
	server = httpServer
	// Start the server in a goroutine
	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			env.logger.Error("HTTP server error", "error", err)
		}
		close(env.serverClosed)
	}()

	return nil
}

// TestActorHeader carries an actor ID from RunWorkflow into the test HTTP
// server, where withTestActorIdentity injects it into the request context.
const TestActorHeader = "X-Test-Actor"

// withTestActorIdentity reads TestActorHeader and injects an identity into
// the request context for downstream handlers and Temporal propagation.
func withTestActorIdentity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if actor := r.Header.Get(TestActorHeader); actor != "" {
			ctx := identity.WithIdentity(r.Context(), identity.ForUser(actor, ""))
			r = r.WithContext(ctx)
		}
		next.ServeHTTP(w, r)
	})
}
