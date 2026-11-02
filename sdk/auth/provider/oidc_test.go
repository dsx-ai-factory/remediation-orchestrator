// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
)

func TestOIDCAuthenticate(t *testing.T) {
	issuer := newTestIssuer(t)
	rawToken := makeTestToken(t, issuer, jwt.MapClaims{
		"azp":    "script-manager",
		"email":  "service@example.com",
		"groups": []any{"script-operators"},
		"roles":  []any{"blocked-automation"},
		"exp":    time.Now().Add(time.Hour).Unix(),
	})
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("Authorization", "Bearer "+rawToken)

	authn, handled := newOIDCBearer(newTestTrustedIssuers(t, issuer), slogt.New(t)).Authenticate(request)

	if !handled || authn == nil {
		t.Fatal("expected OIDC authentication")
	}
	if authn.Claims.Email != "service@example.com" {
		t.Errorf("Email = %q, want service@example.com", authn.Claims.Email)
	}
	if authn.Claims.ClientID() != "script-manager" {
		t.Errorf("ClientID() = %q, want script-manager", authn.Claims.ClientID())
	}
	if len(authn.Claims.Groups) != 1 || authn.Claims.Groups[0] != "script-operators" {
		t.Errorf("Groups = %v, want [script-operators]", authn.Claims.Groups)
	}
	if len(authn.Claims.Roles) != 1 || authn.Claims.Roles[0] != "blocked-automation" {
		t.Errorf("Roles = %v, want [blocked-automation]", authn.Claims.Roles)
	}
	mapping := rbac.NewRoleMapping().
		AddClaimRole("blocked-automation", rbac.RoleNoAccess).
		AddClient("script-manager", rbac.RoleScriptUploader)
	if got := mapping.ResolveRole(authn.Claims).Name; got != "no-access" {
		t.Errorf("resolved role = %q, want no-access", got)
	}
	if authn.Mechanism != nameOIDCBearer {
		t.Errorf("Mechanism = %q, want %q", authn.Mechanism, nameOIDCBearer)
	}
	if authn.RawToken != rawToken {
		t.Errorf("RawToken = %q, want request token", authn.RawToken)
	}
	if want := "Authorization: Bearer " + rawToken; authn.AuthHeader != want {
		t.Errorf("AuthHeader = %q, want %q", authn.AuthHeader, want)
	}
}

func TestOIDCCredentialHandling(t *testing.T) {
	issuer := newTestIssuer(t)
	validClaims := jwt.MapClaims{
		"iss":   issuer.IssuerURL(),
		"aud":   testTrustedAudience,
		"email": "admin@example.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	}
	tests := []struct {
		name        string
		header      string
		wantHandled bool
	}{
		{name: "no credential"},
		{name: "wrong scheme", header: "Basic credential", wantHandled: true},
		{name: "empty bearer", header: "Bearer ", wantHandled: true},
		{name: "malformed bearer", header: "Bearer not-a-jwt", wantHandled: true},
		{
			name:        "bearer without identity",
			header:      "Bearer " + makeTestToken(t, issuer, jwt.MapClaims{"exp": time.Now().Add(time.Hour).Unix()}),
			wantHandled: true,
		},
		{name: "forged bearer", header: "Bearer " + forgeTestToken(t, validClaims), wantHandled: true},
		{name: "untrusted key", header: "Bearer " + makeTestToken(t, newTestIssuer(t), validClaims), wantHandled: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/", nil)
			if tt.header != "" {
				request.Header.Set("Authorization", tt.header)
			}

			authn, handled := newOIDCBearer(newTestTrustedIssuers(t, issuer), slogt.New(t)).Authenticate(request)

			if authn != nil {
				t.Fatalf("Authenticate() = %+v, want nil", authn)
			}
			if handled != tt.wantHandled {
				t.Fatalf("handled = %t, want %t", handled, tt.wantHandled)
			}
		})
	}
}

func TestOIDCMalformedCredentialStopsProviderFallback(t *testing.T) {
	chain := Chain{
		newOIDCBearer(newTestTrustedIssuers(t, newTestIssuer(t)), slogt.New(t)),
		stubProvider{auth: authWithEmail("fallback@example.com"), recognized: true},
	}
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("Authorization", "Bearer not-a-jwt")

	if got := chain.Authenticate(request); got != nil {
		t.Fatalf("Authenticate() = %+v, want rejected credential", got)
	}
}
