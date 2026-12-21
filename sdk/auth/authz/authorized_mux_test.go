// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package authz

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestAuthorizedMuxHandleFuncEnforcesScope(t *testing.T) {
	t.Parallel()

	originalMux := http.NewServeMux()
	mux := NewAuthorizedMux(originalMux, &staticAuthorizer{
		err: &ForbiddenError{Scope: "workflow:list"},
	})

	mux.HandleFunc("GET /workflows", "workflow:list", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/workflows", nil)
	rec := httptest.NewRecorder()
	originalMux.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusForbidden)
	}
}

func TestAuthorizedMuxHandleFuncAllowsRequest(t *testing.T) {
	t.Parallel()

	originalMux := http.NewServeMux()
	mux := NewAuthorizedMux(originalMux, &staticAuthorizer{})

	called := false
	mux.HandleFunc("GET /workflows", "workflow:list", func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusAccepted)
	})

	req := httptest.NewRequest(http.MethodGet, "/workflows", nil)
	rec := httptest.NewRecorder()
	originalMux.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusAccepted)
	}
	if !called {
		t.Fatal("expected handler to be called")
	}
}

func TestAuthorizedMuxRejectsNoAccessDefault(t *testing.T) {
	t.Parallel()

	originalMux := http.NewServeMux()
	mux := NewAuthorizedMux(originalMux, NewRBACAuthorizer())

	called := false
	mux.HandleFunc("GET /workflows", rbac.ScopeWorkflowList, func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})

	ctx := contextWithRBACAndClaims(nil, rbac.RoleNoAccess.Name, &token.Claims{Email: "user@example.com"})
	req := httptest.NewRequest(http.MethodGet, "/workflows", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	originalMux.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusForbidden)
	}
	if called {
		t.Fatal("protected handler ran for no-access default role")
	}
}

func TestAuthorizedMuxHandlePublicFuncSkipsAuthorization(t *testing.T) {
	t.Parallel()

	originalMux := http.NewServeMux()
	mux := NewAuthorizedMux(originalMux, &staticAuthorizer{
		err: &UnauthorizedError{Reason: "missing claims"},
	})

	mux.HandlePublicFunc("GET /public", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/public", nil)
	rec := httptest.NewRecorder()
	originalMux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestNewAuthorizedMuxNilAuthorizerUsesAllowAll(t *testing.T) {
	t.Parallel()

	originalMux := http.NewServeMux()
	mux := NewAuthorizedMux(originalMux, nil)

	mux.HandleFunc("GET /workflows", "workflow:list", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/workflows", nil)
	rec := httptest.NewRecorder()
	originalMux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestTemporalWebAuthorization(t *testing.T) {
	tests := []struct {
		name       string
		role       *rbac.Role
		authorizer Authorizer
		claims     *token.Claims
		wantStatus int
		wantReason string
	}{
		{name: "site admin", role: &rbac.RoleViewer, authorizer: NewRBACAuthorizer("site-admins"), claims: &token.Claims{Groups: []string{"site-admins"}}, wantStatus: http.StatusNoContent},
		{name: "tenant admin", role: &rbac.RoleAdmin, authorizer: NewRBACAuthorizer("site-admins"), claims: &token.Claims{Groups: []string{"tenant-admins"}}, wantStatus: http.StatusForbidden, wantReason: "forbidden"},
		{name: "missing claims", authorizer: NewRBACAuthorizer("site-admins"), wantStatus: http.StatusUnauthorized, wantReason: "unauthorized"},
		{name: "missing claims with authorization disabled", authorizer: NewAllowAllAuthorizer(), wantStatus: http.StatusUnauthorized, wantReason: "unauthorized"},
		{name: "authorization disabled", role: &rbac.RoleAdmin, authorizer: NewAllowAllAuthorizer(), claims: &token.Claims{Groups: []string{"site-admins"}}, wantStatus: http.StatusForbidden, wantReason: "forbidden"},
		{name: "authorizer unauthorized", authorizer: &staticAuthorizer{err: &UnauthorizedError{Reason: "expired"}}, claims: &token.Claims{}, wantStatus: http.StatusUnauthorized, wantReason: "unauthorized"},
		{name: "authorizer failure", authorizer: &staticAuthorizer{err: errors.New("lookup failed")}, claims: &token.Claims{}, wantStatus: http.StatusForbidden, wantReason: "error"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newRecordingHandler()
			prev := slog.Default()
			slog.SetDefault(slog.New(h))
			t.Cleanup(func() { slog.SetDefault(prev) })

			originalMux := http.NewServeMux()
			mux := NewAuthorizedMux(originalMux, tt.authorizer)
			RegisterTemporalWebAuthorization(mux)

			ctx := t.Context()
			if tt.claims != nil {
				ctx = token.ContextWithClaims(ctx, tt.claims)
			}
			if tt.role != nil {
				ctx = rbac.ContextWithRole(ctx, *tt.role)
			}
			req := httptest.NewRequest(http.MethodGet, TemporalWebAuthorizationPath, nil).WithContext(ctx)
			rec := httptest.NewRecorder()

			originalMux.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if rec.Body.Len() != 0 {
				t.Errorf("body = %q, want empty", rec.Body.String())
			}

			records := h.all()
			if len(records) != 1 {
				t.Fatalf("audit records = %d, want 1", len(records))
			}
			wantOutcome := "allow"
			if tt.wantReason != "" {
				wantOutcome = "deny"
			}
			got := records[0]
			if got.msg != "authz decision" || got.attrs["scope"] != rbac.ScopeSiteAdmin ||
				got.attrs["outcome"] != wantOutcome || got.attrs["reason"] != tt.wantReason {
				t.Errorf("audit = %+v, want site admin decision with outcome %q and reason %q", got, wantOutcome, tt.wantReason)
			}
		})
	}
}

// TestAuthorizedMuxNoAccessTenantLockdown pins the no-access contract: a
// tenant whose default_role is no-access denies every read surface (UI, API,
// MCP) to callers whose groups map to nothing, while mapped groups,
// viewer-default tenants, and site admins keep working.
//
// The "none" leg covers a value an operator might reasonably hand-write to mean
// "no access". It is not a role name, so it reaches the same denial by falling
// closed, which is what keeps a config carrying it from serving reads.
func TestAuthorizedMuxNoAccessTenantLockdown(t *testing.T) {
	t.Parallel()

	newMux := func() *http.ServeMux {
		originalMux := http.NewServeMux()
		mux := NewAuthorizedMux(originalMux, NewRBACAuthorizer("site-admins"))
		ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
		mux.HandleFunc("GET /workflows", rbac.ScopeWorkflowList, ok)
		mux.HandleFunc("GET /api/nodes", rbac.ScopeNodeView, ok)
		// The MCP server registers through HandleScoped, so this leg covers
		// that helper the way production wires it.
		mux.HandleScoped("/api/v1/mcp", rbac.ScopeMCPRead, http.HandlerFunc(ok))
		return originalMux
	}
	readPaths := []string{"/workflows", "/api/nodes", "/api/v1/mcp"}
	viewerMapping := []tenant.GroupMapping{{Group: "tenant-a-viewers", Role: "viewer"}}

	serve := func(t *testing.T, mux *http.ServeMux, ctx context.Context, path string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code
	}

	for _, defaultRole := range []string{"no-access", "none"} {
		t.Run("unmapped caller is denied every read surface, default "+defaultRole, func(t *testing.T) {
			mux := newMux()
			ctx := contextWithRBACAndClaims(viewerMapping, defaultRole,
				&token.Claims{Email: "outsider@example.com", Groups: []string{"some-other-team"}})
			for _, path := range readPaths {
				if code := serve(t, mux, ctx, path); code != http.StatusForbidden {
					t.Errorf("GET %s = %d, want %d", path, code, http.StatusForbidden)
				}
			}
		})
	}

	t.Run("mapped group keeps read access on a locked-down tenant", func(t *testing.T) {
		mux := newMux()
		ctx := contextWithRBACAndClaims(viewerMapping, "no-access",
			&token.Claims{Email: "member@example.com", Groups: []string{"tenant-a-viewers"}})
		for _, path := range readPaths {
			if code := serve(t, mux, ctx, path); code != http.StatusOK {
				t.Errorf("GET %s = %d, want %d", path, code, http.StatusOK)
			}
		}
	})

	t.Run("viewer-default tenant admits the same unmapped caller", func(t *testing.T) {
		mux := newMux()
		ctx := contextWithRBACAndClaims(viewerMapping, "viewer",
			&token.Claims{Email: "outsider@example.com", Groups: []string{"some-other-team"}})
		for _, path := range readPaths {
			if code := serve(t, mux, ctx, path); code != http.StatusOK {
				t.Errorf("GET %s = %d, want %d (no-access must stay per-tenant opt-in)", path, code, http.StatusOK)
			}
		}
	})

	t.Run("site admin bypasses the no-access default", func(t *testing.T) {
		mux := newMux()
		ctx := contextWithRBACAndClaims(viewerMapping, "no-access",
			&token.Claims{Email: "admin@example.com", Groups: []string{"site-admins"}})
		for _, path := range readPaths {
			if code := serve(t, mux, ctx, path); code != http.StatusOK {
				t.Errorf("GET %s = %d, want %d", path, code, http.StatusOK)
			}
		}
	})
}
