// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/mockoidc"
)

const testTrustedAudience = "maestro"

func newTestIssuer(t *testing.T) *mockoidc.Server {
	t.Helper()
	issuer := mockoidc.New(mockoidc.Config{})
	t.Cleanup(issuer.Close)
	return issuer
}

func trustedIssuersJSON(t *testing.T, issuers ...*mockoidc.Server) string {
	t.Helper()
	entries := make([]map[string]string, 0, len(issuers))
	for _, issuer := range issuers {
		entries = append(entries, map[string]string{
			"issuer":   issuer.IssuerURL(),
			"audience": testTrustedAudience,
			"jwksUrl":  issuer.IssuerURL() + "/keys",
		})
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		t.Fatalf("marshal trusted issuers: %v", err)
	}
	return string(raw)
}

func newTestTrustedIssuers(t *testing.T, issuers ...*mockoidc.Server) trustedIssuers {
	t.Helper()
	trusted, err := newTrustedIssuers(trustedIssuersJSON(t, issuers...))
	if err != nil {
		t.Fatalf("newTrustedIssuers() error = %v", err)
	}
	return trusted
}

// makeTestToken signs claims with the issuer's key. The issuer and the trusted
// audience are set unless claims override them.
func makeTestToken(t *testing.T, issuer *mockoidc.Server, claims jwt.MapClaims) string {
	t.Helper()
	signed := jwt.MapClaims{"iss": issuer.IssuerURL(), "aud": testTrustedAudience}
	for name, value := range claims {
		signed[name] = value
	}
	raw, err := issuer.SignToken(signed)
	if err != nil {
		t.Fatalf("signing token: %v", err)
	}
	return raw
}

// forgeTestToken signs claims with a shared secret no trusted issuer holds.
func forgeTestToken(t *testing.T, claims jwt.MapClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	raw, err := token.SignedString([]byte("test-secret"))
	if err != nil {
		t.Fatalf("signing token: %v", err)
	}
	return raw
}

// A slow issuer must not stall another issuer's callers, and an untrusted
// token must not make the service fetch any key set.
func TestTrustedIssuersFetchOnlyTheTokenIssuerKeys(t *testing.T) {
	dex := newTestIssuer(t)
	entra := newTestIssuer(t)
	issuers := newTestTrustedIssuers(t, dex, entra)

	entraToken := makeTestToken(t, entra, jwt.MapClaims{
		"email": "user@example.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	})
	if _, err := issuers.verify(t.Context(), entraToken); err != nil {
		t.Fatalf("verify(entra token) error = %v", err)
	}
	untrustedToken := makeTestToken(t, newTestIssuer(t), jwt.MapClaims{
		"iss":   "https://issuer.example.org",
		"email": "user@example.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	})
	if _, err := issuers.verify(t.Context(), untrustedToken); err == nil {
		t.Fatal("verify(untrusted token) succeeded")
	}

	if got := dex.JWKSRequestCount(); got != 0 {
		t.Errorf("Dex key set fetched %d times, want 0", got)
	}
	if got := entra.JWKSRequestCount(); got != 1 {
		t.Errorf("Entra key set fetched %d times, want 1", got)
	}
}

func TestValidateJWKSURL(t *testing.T) {
	tests := []struct {
		url     string
		wantErr bool
	}{
		{url: "https://issuer.example.org/keys"},
		{url: "http://localhost:5556/keys"},
		{url: "http://127.0.0.1:5556/keys"},
		{url: "http://[::1]:5556/keys"},
		{url: "http://dex.maestro.svc:5556/auth/dex/keys"},
		{url: "http://dex.maestro.svc.cluster.local:5556/auth/dex/keys"},
		{url: "http://issuer.example.org/keys", wantErr: true},
		{url: "http://dex.maestro.svc.example.org/keys", wantErr: true},
		{url: "https:///keys", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			parsedURL, err := url.Parse(tt.url)
			if err != nil {
				t.Fatalf("url.Parse() error = %v", err)
			}
			if err := validateJWKSURL(parsedURL); (err != nil) != tt.wantErr {
				t.Fatalf("validateJWKSURL() error = %v, wantErr %t", err, tt.wantErr)
			}
		})
	}
}

func TestJWKSRejectsHTTPSRedirectToHTTP(t *testing.T) {
	redirectServer := httptest.NewTLSServer(http.RedirectHandler("http://example.com/.well-known/jwks.json", http.StatusFound))
	t.Cleanup(redirectServer.Close)
	issuer := newTestIssuer(t)
	verifier, err := newJWTVerifier(issuer.IssuerURL(), testTrustedAudience, redirectServer.URL, redirectServer.Client())
	if err != nil {
		t.Fatalf("newJWTVerifier() error = %v", err)
	}
	raw := makeTestToken(t, issuer, jwt.MapClaims{"exp": time.Now().Add(time.Hour).Unix()})

	if _, err := verifier.Verify(t.Context(), raw); err == nil {
		t.Fatal("Verify() succeeded, want rejected redirect")
	}
}
