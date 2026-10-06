// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
)

func TestClaimsFromContext(t *testing.T) {
	t.Run("no claims in context", func(t *testing.T) {
		ctx := context.Background()
		if got := ClaimsFromContext(ctx); got != nil {
			t.Errorf("expected nil claims, got %+v", got)
		}
	})

	t.Run("claims present", func(t *testing.T) {
		claims := &Claims{Email: "test@example.com", Subject: "sub-1"}
		ctx := token.ContextWithClaims(context.Background(), claims)
		got := ClaimsFromContext(ctx)
		if got == nil {
			t.Fatal("expected non-nil claims")
		}
		if got.Email != "test@example.com" {
			t.Errorf("expected email test@example.com, got %s", got.Email)
		}
	})
}

func TestUserIDFromContext(t *testing.T) {
	t.Run("no claims", func(t *testing.T) {
		if got := UserIDFromContext(context.Background()); got != "" {
			t.Errorf("expected empty, got %q", got)
		}
	})

	t.Run("claims with email", func(t *testing.T) {
		claims := &Claims{Email: "user@example.com"}
		ctx := token.ContextWithClaims(context.Background(), claims)
		if got := UserIDFromContext(ctx); got != "user@example.com" {
			t.Errorf("expected user@example.com, got %q", got)
		}
	})

	t.Run("claims without email", func(t *testing.T) {
		claims := &Claims{Subject: "sub-1"}
		ctx := token.ContextWithClaims(context.Background(), claims)
		if got := UserIDFromContext(ctx); got != "" {
			t.Errorf("expected empty, got %q", got)
		}
	})
}

func TestMiddlewareInjectsClaimsFromChain(t *testing.T) {
	stub := stubAuthenticator{auth: &token.Authentication{Claims: &Claims{Email: "chain@example.com"}}}

	var gotEmail string
	var gotIdentity identity.Identity
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotEmail = UserIDFromContext(r.Context())
		gotIdentity = identity.FromContext(r.Context())
	})

	handler := Middleware(stub)(inner)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Request-Id", "req-1")
	handler.ServeHTTP(httptest.NewRecorder(), req)

	if gotEmail != "chain@example.com" {
		t.Errorf("expected chain@example.com, got %q", gotEmail)
	}
	if want := identity.ForUser("chain@example.com", ""); gotIdentity != want {
		t.Errorf("identity = %+v, want %+v", gotIdentity, want)
	}
}

func TestMiddlewareKeepsClaimsWithoutInvalidIdentity(t *testing.T) {
	stub := stubAuthenticator{auth: &token.Authentication{Claims: &Claims{Subject: "subject-only"}}}

	var gotClaims *Claims
	var gotIdentity identity.Identity
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotClaims = ClaimsFromContext(r.Context())
		gotIdentity = identity.FromContext(r.Context())
	})

	handler := Middleware(stub)(inner)
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	if gotClaims == nil {
		t.Fatal("expected claims in context")
	}
	if gotClaims.Subject != "subject-only" {
		t.Errorf("Subject = %q, want subject-only", gotClaims.Subject)
	}
	if gotIdentity != (identity.Identity{}) {
		t.Errorf("identity = %+v, want zero identity", gotIdentity)
	}
}

func TestMiddlewareNoProviderMatch(t *testing.T) {
	stub := stubAuthenticator{auth: nil}

	var gotClaims *Claims
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotClaims = ClaimsFromContext(r.Context())
	})

	handler := Middleware(stub)(inner)
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	if gotClaims != nil {
		t.Errorf("expected nil claims, got %+v", gotClaims)
	}
}

func TestMiddlewareStoresCredentialFromChain(t *testing.T) {
	stub := stubAuthenticator{auth: &token.Authentication{
		Claims:     &Claims{Email: "dev@example.com"},
		Mechanism:  "Teleport",
		RawToken:   "raw-jwt",
		AuthHeader: "",
	}}

	var got *token.Authentication
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = token.AuthenticationFromContext(r.Context())
	})

	handler := Middleware(stub)(inner)
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	if got == nil {
		t.Fatal("expected authentication in context")
	}
	if got.Mechanism != "Teleport" || got.RawToken != "raw-jwt" {
		t.Errorf("credential = %+v, want Teleport/raw-jwt", got)
	}
}

type stubAuthenticator struct {
	auth *token.Authentication
}

func (s stubAuthenticator) Authenticate(_ *http.Request) *token.Authentication {
	return s.auth
}

func TestRequireLogin(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mw := RequireLogin("/login", []string{"/login", "/auth/", "/static/", "/metrics", authz.TemporalWebAuthorizationPath})

	t.Run("authenticated request passes through", func(t *testing.T) {
		claims := &Claims{Email: "user@example.com"}
		ctx := token.ContextWithClaims(context.Background(), claims)

		req := httptest.NewRequest(http.MethodGet, "/dashboard", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		mw(ok).ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("expected 200, got %d", rec.Code)
		}
	})

	t.Run("unauthenticated browser request redirects", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/dashboard?tab=overview", nil)
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
		rec := httptest.NewRecorder()
		mw(ok).ServeHTTP(rec, req)

		if rec.Code != http.StatusFound {
			t.Errorf("expected 302, got %d", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.HasPrefix(loc, "/login?return_url=") {
			t.Errorf("expected redirect to /login?return_url=..., got %q", loc)
		}
		parsed, _ := url.Parse(loc)
		returnURL := parsed.Query().Get("return_url")
		if returnURL != "/dashboard?tab=overview" {
			t.Errorf("expected return_url=/dashboard?tab=overview, got %q", returnURL)
		}
	})

	t.Run("unauthenticated API request gets 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes", nil)
		req.Header.Set("Accept", "application/json")
		rec := httptest.NewRecorder()
		mw(ok).ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Errorf("expected 401, got %d", rec.Code)
		}
	})

	t.Run("public path passes through unauthenticated", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/static/foo.css", nil)
		rec := httptest.NewRecorder()
		mw(ok).ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Errorf("expected 200, got %d", rec.Code)
		}
	})
}

func TestRequireLoginMiddlewareReachesTemporalWebAuthorization(t *testing.T) {
	originalMux := http.NewServeMux()
	authorizedMux := authz.NewAuthorizedMux(originalMux, authz.NewRBACAuthorizer("site-admins"))
	authz.RegisterTemporalWebAuthorization(authorizedMux)
	system := &System{requireLogin: true}

	req := httptest.NewRequest(http.MethodGet, authz.TemporalWebAuthorizationPath, nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	system.RequireLoginMiddleware()(originalMux).ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
}
