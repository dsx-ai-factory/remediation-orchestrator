// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package userpreference_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/userpreference"
)

func TestServerPreferenceLifecycle(t *testing.T) {
	preferenceStore, err := userpreference.NewStore(dbtest.NewMaestroTestDB(t))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	server, err := userpreference.NewServer(preferenceStore)
	if err != nil {
		t.Fatal(err)
	}
	server.RegisterRoutes(authz.NewAuthorizedMux(mux, authz.NewAllowAllAuthorizer()))

	var revision int
	request := func(method, user, body string) *http.Request {
		r := httptest.NewRequest(method, "/api/v1/preferences/table/node-history", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		revision++
		r.Header.Set("X-Preference-Revision", strconv.Itoa(revision))
		return r.WithContext(token.ContextWithClaims(r.Context(), &token.Claims{Email: user}))
	}
	serve := func(r *http.Request) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, r)
		return recorder
	}

	if got := serve(request(http.MethodGet, "alice@example.com", "")).Code; got != http.StatusNotFound {
		t.Fatalf("GET before save = %d, want 404", got)
	}
	for _, badBody := range []string{
		`{"formatVersion":1,"columns":{"hostname":{"visible":false,"widthPx":4001}}}`,
		`{"formatVersion":1,"columns":{},"unexpected":true}`,
		`{"formatVersion":1,"columns":{}} {"formatVersion":1,"columns":{}}`,
	} {
		if got := serve(request(http.MethodPut, "alice@example.com", badBody)).Code; got != http.StatusBadRequest {
			t.Fatalf("PUT invalid body = %d, want 400", got)
		}
	}

	if got := serve(request(http.MethodPut, "alice@example.com", `{"formatVersion":1,"columns":{}}`)).Code; got != http.StatusNoContent {
		t.Fatalf("PUT empty document = %d, want 204", got)
	}
	storedRevision := strconv.Itoa(revision)
	got := serve(request(http.MethodGet, "alice@example.com", ""))
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"columns":{}`) {
		t.Fatalf("GET saved empty document = (%d, %q)", got.Code, got.Body.String())
	}
	if got.Header().Get("X-Preference-Revision") != storedRevision {
		t.Errorf("GET revision = %q, want %q", got.Header().Get("X-Preference-Revision"), storedRevision)
	}
	if got := serve(request(http.MethodGet, "bob@example.com", "")).Code; got != http.StatusNotFound {
		t.Fatalf("other user's GET = %d, want 404", got)
	}
	if got := serve(request(http.MethodPut, "alice@example.com", `{"formatVersion":1,"columns":{"hostname":{"visible":false,"widthPx":320}}}`)).Code; got != http.StatusNoContent {
		t.Fatalf("PUT column override = %d, want 204", got)
	}
	// A delayed older request must not replace the most recent choice.
	stale := request(http.MethodPut, "alice@example.com", `{"formatVersion":1,"columns":{}}`)
	stale.Header.Set("X-Preference-Revision", "1")
	if got := serve(stale).Code; got != http.StatusConflict {
		t.Fatalf("stale PUT = %d, want 409", got)
	}
	if got := serve(request(http.MethodGet, "alice@example.com", "")); !strings.Contains(got.Body.String(), `"widthPx": 320`) && !strings.Contains(got.Body.String(), `"widthPx":320`) {
		t.Fatalf("stale PUT changed preferences: %s", got.Body.String())
	}
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		r := request(method, "alice@example.com", `{"formatVersion":1,"columns":{}}`)
		r.URL.Path = "/api/v1/preferences/unknown/node-history"
		if got := serve(r).Code; got != http.StatusNotFound {
			t.Errorf("%s unknown kind = %d, want 404", method, got)
		}
	}
	for _, revision := range []string{"", "0", "-1", "9007199254740992", "abc"} {
		r := request(http.MethodPut, "alice@example.com", `{"formatVersion":1,"columns":{}}`)
		r.Header.Set("X-Preference-Revision", revision)
		if got := serve(r).Code; got != http.StatusBadRequest {
			t.Errorf("revision %q PUT = %d, want 400", revision, got)
		}
	}
	if got := serve(request(http.MethodDelete, "alice@example.com", "")).Code; got != http.StatusNoContent {
		t.Fatalf("DELETE = %d, want 204", got)
	}
	if got := serve(request(http.MethodGet, "alice@example.com", "")).Code; got != http.StatusNotFound {
		t.Fatalf("GET after DELETE = %d, want 404", got)
	}
	if got := serve(request(http.MethodPut, "", `{"formatVersion":1,"columns":{}}`)).Code; got != http.StatusNoContent {
		t.Fatalf("anonymous development PUT = %d, want 204", got)
	}
	if got := serve(request(http.MethodGet, "", "")).Code; got != http.StatusOK {
		t.Fatalf("anonymous development GET = %d, want 200", got)
	}
	if got := serve(request(http.MethodDelete, "", "")).Code; got != http.StatusNoContent {
		t.Fatalf("anonymous development DELETE = %d, want 204", got)
	}
}

func TestServerRouteAuthorization(t *testing.T) {
	for _, test := range []struct {
		name   string
		claims *token.Claims
		role   rbac.Role
		status int
	}{
		{name: "anonymous", role: rbac.RoleViewer, status: http.StatusUnauthorized},
		{name: "no access", claims: &token.Claims{Email: "user@example.com"}, role: rbac.RoleNoAccess, status: http.StatusForbidden},
		{name: "viewer", claims: &token.Claims{Email: "user@example.com"}, role: rbac.RoleViewer, status: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			mux := http.NewServeMux()
			// Unknown kinds exercise authorization and identity without accessing storage.
			server, err := userpreference.NewServer(&userpreference.Store{})
			if err != nil {
				t.Fatal(err)
			}
			server.RegisterRoutes(authz.NewAuthorizedMux(mux, authz.NewRBACAuthorizer()))
			for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
				r := httptest.NewRequest(method, "/api/v1/preferences/unknown/key", nil)
				ctx := rbac.ContextWithRole(r.Context(), test.role)
				if test.claims != nil {
					ctx = token.ContextWithClaims(ctx, test.claims)
				}
				recorder := httptest.NewRecorder()
				mux.ServeHTTP(recorder, r.WithContext(ctx))
				if recorder.Code != test.status {
					t.Errorf("%s status = %d, want %d", method, recorder.Code, test.status)
				}
			}
		})
	}
}

func TestNewServerRequiresStore(t *testing.T) {
	if _, err := userpreference.NewServer(nil); err == nil {
		t.Error("userpreference.NewServer(nil) did not return an error")
	}
}
