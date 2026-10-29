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

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/mockoidc"
)

func newTestNVProxy(t *testing.T, issuers ...*mockoidc.Server) nvProxy {
	t.Helper()
	return nvProxy{issuers: newTestTrustedIssuers(t, issuers...), logger: slogt.New(t)}
}

func TestNVProxyAuthenticateHeader(t *testing.T) {
	issuer := newTestIssuer(t)
	tok := makeTestToken(t, issuer, jwt.MapClaims{
		"email": "user@nvidia.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Nvproxy-Auth-Token", tok)

	authn, _ := newTestNVProxy(t, issuer).Authenticate(r)
	if authn == nil {
		t.Fatal("expected authentication, got nil")
	}
	if authn.Claims.Email != "user@nvidia.com" {
		t.Errorf("Email = %q, want %q", authn.Claims.Email, "user@nvidia.com")
	}
	if authn.Mechanism != "NVProxy" {
		t.Errorf("Mechanism = %q, want NVProxy", authn.Mechanism)
	}
	if authn.RawToken != tok {
		t.Errorf("RawToken = %q, want the request token", authn.RawToken)
	}
	if want := "X-Nvproxy-Auth-Token: " + tok; authn.AuthHeader != want {
		t.Errorf("AuthHeader = %q, want %q", authn.AuthHeader, want)
	}
}

func TestNVProxyAuthenticateCookie(t *testing.T) {
	issuer := newTestIssuer(t)
	token := makeTestToken(t, issuer, jwt.MapClaims{
		"email": "cookie@nvidia.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: "nvproxyIdToken", Value: token})

	authn, _ := newTestNVProxy(t, issuer).Authenticate(r)
	if authn == nil {
		t.Fatal("expected authentication, got nil")
	}
	if authn.Claims.Email != "cookie@nvidia.com" {
		t.Errorf("Email = %q, want %q", authn.Claims.Email, "cookie@nvidia.com")
	}
	if want := "X-Nvproxy-Auth-Token: " + token; authn.AuthHeader != want {
		t.Errorf("AuthHeader = %q, want %q", authn.AuthHeader, want)
	}
}

func TestNVProxyAuthenticateHeaderPreferredOverCookie(t *testing.T) {
	issuer := newTestIssuer(t)
	headerToken := makeTestToken(t, issuer, jwt.MapClaims{
		"email": "header@nvidia.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	})
	cookieToken := makeTestToken(t, issuer, jwt.MapClaims{
		"email": "cookie@nvidia.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Nvproxy-Auth-Token", headerToken)
	r.AddCookie(&http.Cookie{Name: "nvproxyIdToken", Value: cookieToken})

	authn, _ := newTestNVProxy(t, issuer).Authenticate(r)
	if authn == nil {
		t.Fatal("expected authentication, got nil")
	}
	if authn.Claims.Email != "header@nvidia.com" {
		t.Errorf("Email = %q, want %q", authn.Claims.Email, "header@nvidia.com")
	}
	if authn.RawToken != headerToken {
		t.Errorf("RawToken = %q, want the header token", authn.RawToken)
	}
}

func TestNVProxyAuthenticateAZPFallback(t *testing.T) {
	issuer := newTestIssuer(t)
	token := makeTestToken(t, issuer, jwt.MapClaims{
		"azp": "my-service",
		"exp": time.Now().Add(time.Hour).Unix(),
	})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Nvproxy-Auth-Token", token)

	authn, _ := newTestNVProxy(t, issuer).Authenticate(r)
	if authn == nil {
		t.Fatal("expected authentication, got nil")
	}
	if authn.Claims.Email != "azp:my-service" {
		t.Errorf("Email = %q, want %q", authn.Claims.Email, "azp:my-service")
	}
	if authn.Claims.ClientID() != "my-service" {
		t.Errorf("ClientID() = %q, want my-service", authn.Claims.ClientID())
	}
}

func TestNVProxyAuthenticateApplicationIDFallback(t *testing.T) {
	issuer := newTestIssuer(t)
	rawToken := makeTestToken(t, issuer, jwt.MapClaims{
		"appid": "legacy-service",
		"exp":   time.Now().Add(time.Hour).Unix(),
	})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Nvproxy-Auth-Token", rawToken)

	authn, _ := newTestNVProxy(t, issuer).Authenticate(r)
	if authn == nil {
		t.Fatal("expected authentication, got nil")
	}
	if authn.Claims.Email != "appid:legacy-service" {
		t.Errorf("Email = %q, want appid:legacy-service", authn.Claims.Email)
	}
	if authn.Claims.ClientID() != "legacy-service" {
		t.Errorf("ClientID() = %q, want legacy-service", authn.Claims.ClientID())
	}
}

func TestNVProxyAuthenticateCopiesGroups(t *testing.T) {
	issuer := newTestIssuer(t)
	tok := makeTestToken(t, issuer, jwt.MapClaims{
		"email":  "user@nvidia.com",
		"groups": []any{"access-datacenter-automation-developers", "other-group"},
		"exp":    time.Now().Add(time.Hour).Unix(),
	})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Nvproxy-Auth-Token", tok)

	authn, _ := newTestNVProxy(t, issuer).Authenticate(r)
	if authn == nil {
		t.Fatal("expected authentication, got nil")
	}
	want := []string{"access-datacenter-automation-developers", "other-group"}
	if len(authn.Claims.Groups) != len(want) {
		t.Fatalf("Groups = %v, want %v", authn.Claims.Groups, want)
	}
	for i, g := range want {
		if authn.Claims.Groups[i] != g {
			t.Errorf("Groups[%d] = %q, want %q", i, authn.Claims.Groups[i], g)
		}
	}
}

func TestNVProxyAuthenticateMissingGroups(t *testing.T) {
	issuer := newTestIssuer(t)
	tok := makeTestToken(t, issuer, jwt.MapClaims{
		"email": "user@nvidia.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Nvproxy-Auth-Token", tok)

	authn, _ := newTestNVProxy(t, issuer).Authenticate(r)
	if authn == nil {
		t.Fatal("expected authentication, got nil")
	}
	if len(authn.Claims.Groups) != 0 {
		t.Errorf("Groups = %v, want empty", authn.Claims.Groups)
	}
}

func TestNVProxyAuthenticateNoAuth(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	claims, _ := newTestNVProxy(t, newTestIssuer(t)).Authenticate(r)
	if claims != nil {
		t.Errorf("expected nil, got %+v", claims)
	}
}

func TestNVProxyAuthenticateGarbageToken(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Nvproxy-Auth-Token", "not-a-jwt")
	claims, _ := newTestNVProxy(t, newTestIssuer(t)).Authenticate(r)
	if claims != nil {
		t.Errorf("expected nil for garbage token, got %+v", claims)
	}
}

func TestNVProxyRejectsUnverifiedTokens(t *testing.T) {
	issuer := newTestIssuer(t)
	otherKey := newTestIssuer(t)
	nvproxy := newTestNVProxy(t, issuer)
	valid := func() jwt.MapClaims {
		return jwt.MapClaims{
			"iss":    issuer.IssuerURL(),
			"aud":    testTrustedAudience,
			"email":  "admin@example.com",
			"groups": []any{"site-admins"},
			"exp":    time.Now().Add(time.Hour).Unix(),
		}
	}
	with := func(name string, value any) jwt.MapClaims {
		claims := valid()
		claims[name] = value
		return claims
	}

	tokens := []struct {
		name string
		raw  string
	}{
		{name: "forged signature", raw: forgeTestToken(t, valid())},
		{name: "untrusted key", raw: makeTestToken(t, otherKey, valid())},
		{name: "untrusted issuer", raw: makeTestToken(t, issuer, with("iss", "https://issuer.example.org"))},
		{name: "wrong audience", raw: makeTestToken(t, issuer, with("aud", "other-audience"))},
		{name: "expired", raw: makeTestToken(t, issuer, with("exp", time.Now().Add(-time.Hour).Unix()))},
	}
	for _, tt := range tokens {
		t.Run(tt.name+" header", func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Header.Set("X-Nvproxy-Auth-Token", tt.raw)
			if authn, handled := nvproxy.Authenticate(r); authn != nil || handled {
				t.Fatalf("Authenticate() = %+v, %t, want declined", authn, handled)
			}
		})
		t.Run(tt.name+" cookie", func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.AddCookie(&http.Cookie{Name: "nvproxyIdToken", Value: tt.raw})
			if authn, handled := nvproxy.Authenticate(r); authn != nil || handled {
				t.Fatalf("Authenticate() = %+v, %t, want declined", authn, handled)
			}
		})
	}
}

func TestNVProxyAcceptsEveryTrustedIssuer(t *testing.T) {
	dex := newTestIssuer(t)
	entra := newTestIssuer(t)
	nvproxy := newTestNVProxy(t, dex, entra)

	for _, issuer := range []*mockoidc.Server{dex, entra} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("X-Nvproxy-Auth-Token", makeTestToken(t, issuer, jwt.MapClaims{
			"email": "user@example.com",
			"exp":   time.Now().Add(time.Hour).Unix(),
		}))
		if authn, _ := nvproxy.Authenticate(r); authn == nil {
			t.Fatalf("token from %s was not accepted", issuer.IssuerURL())
		}
	}
}

func TestNVProxyUnverifiedHeaderFallsBackToCookie(t *testing.T) {
	issuer := newTestIssuer(t)
	cookieToken := makeTestToken(t, issuer, jwt.MapClaims{
		"email": "cookie@example.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Nvproxy-Auth-Token", forgeTestToken(t, jwt.MapClaims{
		"iss":   issuer.IssuerURL(),
		"aud":   testTrustedAudience,
		"email": "header@example.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	}))
	r.AddCookie(&http.Cookie{Name: "nvproxyIdToken", Value: cookieToken})

	authn, _ := newTestNVProxy(t, issuer).Authenticate(r)
	if authn == nil || authn.Claims.Email != "cookie@example.com" {
		t.Fatalf("Authenticate() = %+v, want the cookie identity", authn)
	}
}
