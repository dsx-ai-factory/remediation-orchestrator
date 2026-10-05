// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package provider

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
)

func makeTestToken(t *testing.T, claims jwt.MapClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	raw, err := token.SignedString([]byte("test-secret"))
	if err != nil {
		t.Fatalf("signing token: %v", err)
	}
	return raw
}

func TestNVProxyAuthenticateHeader(t *testing.T) {
	tok := makeTestToken(t, jwt.MapClaims{
		"email": "user@nvidia.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Nvproxy-Auth-Token", tok)

	authn, _ := NVProxy{}.Authenticate(r)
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
	token := makeTestToken(t, jwt.MapClaims{
		"email": "cookie@nvidia.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: "nvproxyIdToken", Value: token})

	authn, _ := NVProxy{}.Authenticate(r)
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
	headerToken := makeTestToken(t, jwt.MapClaims{
		"email": "header@nvidia.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	})
	cookieToken := makeTestToken(t, jwt.MapClaims{
		"email": "cookie@nvidia.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Nvproxy-Auth-Token", headerToken)
	r.AddCookie(&http.Cookie{Name: "nvproxyIdToken", Value: cookieToken})

	authn, _ := NVProxy{}.Authenticate(r)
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
	token := makeTestToken(t, jwt.MapClaims{
		"azp": "my-service",
		"exp": time.Now().Add(time.Hour).Unix(),
	})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Nvproxy-Auth-Token", token)

	authn, _ := NVProxy{}.Authenticate(r)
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
	rawToken := makeTestToken(t, jwt.MapClaims{
		"appid": "legacy-service",
		"exp":   time.Now().Add(time.Hour).Unix(),
	})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Nvproxy-Auth-Token", rawToken)

	authn, _ := NVProxy{}.Authenticate(r)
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
	tok := makeTestToken(t, jwt.MapClaims{
		"email":  "user@nvidia.com",
		"groups": []any{"access-datacenter-automation-developers", "other-group"},
		"exp":    time.Now().Add(time.Hour).Unix(),
	})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Nvproxy-Auth-Token", tok)

	authn, _ := NVProxy{}.Authenticate(r)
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
	tok := makeTestToken(t, jwt.MapClaims{
		"email": "user@nvidia.com",
		"exp":   time.Now().Add(time.Hour).Unix(),
	})

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Nvproxy-Auth-Token", tok)

	authn, _ := NVProxy{}.Authenticate(r)
	if authn == nil {
		t.Fatal("expected authentication, got nil")
	}
	if len(authn.Claims.Groups) != 0 {
		t.Errorf("Groups = %v, want empty", authn.Claims.Groups)
	}
}

func TestNVProxyAuthenticateNoAuth(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	claims, _ := NVProxy{}.Authenticate(r)
	if claims != nil {
		t.Errorf("expected nil, got %+v", claims)
	}
}

func TestNVProxyAuthenticateGarbageToken(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Nvproxy-Auth-Token", "not-a-jwt")
	claims, _ := NVProxy{}.Authenticate(r)
	if claims != nil {
		t.Errorf("expected nil for garbage token, got %+v", claims)
	}
}
