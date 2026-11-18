// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
)

func nexusAdminHandler(t *testing.T, a *discoveryAdmin) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	a.RegisterRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewRBACAuthorizer("site-admins")))
	return mux
}

func TestNexusAdministrativeAPIRequiresSiteAdmin(t *testing.T) {
	handler := nexusAdminHandler(t, &discoveryAdmin{logger: slogt.New(t)})
	for _, path := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/nexus/discovery/flush"},
		{http.MethodGet, "/api/v1/nexus/discovery/flushes/" + uuid.NewString()},
	} {
		for _, authenticated := range []bool{false, true} {
			ctx := t.Context()
			want := http.StatusUnauthorized
			if authenticated {
				ctx = token.ContextWithClaims(ctx, &token.Claims{Email: "tenant@example.com", Groups: []string{"tenant-admins"}})
				want = http.StatusForbidden
			}
			request := httptest.NewRequestWithContext(ctx, path.method, path.path, strings.NewReader("{}"))
			request.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, request)
			if rec.Code != want {
				t.Fatalf("%s authenticated=%t code=%d body=%s", path.path, authenticated, rec.Code, rec.Body.String())
			}
		}
	}
}

func TestNexusAdministrativeAPIRejectsInvalidFlushRequests(t *testing.T) {
	handler := nexusAdminHandler(t, &discoveryAdmin{logger: slogt.New(t)})
	for _, body := range []string{"{}", `{"request_id":"bad"}`, `{"request_id":"00000000-0000-0000-0000-000000000000"}`, `{"unknown":true}`, strings.Repeat("x", 4097)} {
		ctx := token.ContextWithClaims(t.Context(), &token.Claims{Email: "admin@example.com", Groups: []string{"site-admins"}})
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/nexus/discovery/flush", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, request)
		if rec.Code < 400 || rec.Code >= 500 {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	}
}
