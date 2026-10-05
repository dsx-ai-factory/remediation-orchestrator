// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mockoidc

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/golang-jwt/jwt/v4"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	s := New(Config{
		ClientID:     "test-client",
		ClientSecret: "test-secret",
		StaticPasswords: map[string]StaticUser{
			"admin": {Password: "password", Email: "admin@example.com", Groups: []string{"admins"}},
		},
		StaticConnectors: []Connector{
			{ID: "okta", Name: "Okta", Type: "oidc"},
		},
	})
	t.Cleanup(s.Close)
	return s
}

func TestDiscovery(t *testing.T) {
	s := newTestServer(t)

	resp, err := http.Get(s.IssuerURL() + "/.well-known/openid-configuration")
	if err != nil {
		t.Fatalf("GET discovery: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("discovery status = %d, want 200", resp.StatusCode)
	}

	var doc map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatalf("decoding discovery: %v", err)
	}

	if doc["issuer"] != s.IssuerURL() {
		t.Errorf("issuer = %q, want %q", doc["issuer"], s.IssuerURL())
	}
	if doc["token_endpoint"] != s.IssuerURL()+"/token" {
		t.Errorf("token_endpoint = %q, want %q", doc["token_endpoint"], s.IssuerURL()+"/token")
	}
}

func TestAuthRedirectsWithCodeForSSOConnector(t *testing.T) {
	s := newTestServer(t)

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	authURL := s.IssuerURL() + "/auth?response_type=code&client_id=test-client&redirect_uri=http://localhost/callback&state=teststate&nonce=testnonce&connector_id=okta"

	resp, err := client.Get(authURL)
	if err != nil {
		t.Fatalf("GET /auth: %v", err)
	}
	resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302", resp.StatusCode)
	}

	loc, err := resp.Location()
	if err != nil {
		t.Fatalf("no Location header: %v", err)
	}

	if loc.Query().Get("code") == "" {
		t.Error("redirect missing code parameter")
	}
	if loc.Query().Get("state") != "teststate" {
		t.Errorf("state = %q, want %q", loc.Query().Get("state"), "teststate")
	}
}

func TestAuthRedirectsToLoginForLocalConnector(t *testing.T) {
	s := newTestServer(t)

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	authURL := s.IssuerURL() + "/auth?response_type=code&client_id=test-client&redirect_uri=http://localhost/callback&state=teststate&nonce=testnonce&connector_id=local"

	resp, err := client.Get(authURL)
	if err != nil {
		t.Fatalf("GET /auth: %v", err)
	}
	resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302", resp.StatusCode)
	}

	loc, err := resp.Location()
	if err != nil {
		t.Fatalf("no Location header: %v", err)
	}

	if !strings.HasSuffix(loc.Path, "/login") {
		t.Errorf("redirect path = %q, want /login", loc.Path)
	}
	if loc.Query().Get("req") == "" {
		t.Error("redirect missing req parameter")
	}
}

func TestPasswordLoginSuccess(t *testing.T) {
	s := newTestServer(t)

	noFollowClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	// Start auth flow for local connector
	authURL := s.IssuerURL() + "/auth?response_type=code&client_id=test-client&redirect_uri=http://localhost/callback&state=teststate&nonce=testnonce&connector_id=local"
	resp, err := noFollowClient.Get(authURL)
	if err != nil {
		t.Fatalf("GET /auth: %v", err)
	}
	resp.Body.Close()

	loc, _ := resp.Location()
	reqID := loc.Query().Get("req")

	// POST credentials
	form := url.Values{"req": {reqID}, "login": {"admin"}, "password": {"password"}}
	resp, err = noFollowClient.PostForm(s.IssuerURL()+"/login", form)
	if err != nil {
		t.Fatalf("POST /login: %v", err)
	}
	resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302", resp.StatusCode)
	}

	loc, _ = resp.Location()
	if loc.Query().Get("code") == "" {
		t.Error("redirect missing code after successful login")
	}
	if loc.Query().Get("state") != "teststate" {
		t.Errorf("state = %q, want %q", loc.Query().Get("state"), "teststate")
	}
}

func TestPasswordLoginFailure(t *testing.T) {
	s := newTestServer(t)

	noFollowClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	// Start auth flow
	authURL := s.IssuerURL() + "/auth?response_type=code&client_id=test-client&redirect_uri=http://localhost/callback&state=teststate&nonce=testnonce&connector_id=local"
	resp, err := noFollowClient.Get(authURL)
	if err != nil {
		t.Fatalf("GET /auth: %v", err)
	}
	resp.Body.Close()

	loc, _ := resp.Location()
	reqID := loc.Query().Get("req")

	// POST wrong credentials
	form := url.Values{"req": {reqID}, "login": {"admin"}, "password": {"wrong"}}
	resp, err = noFollowClient.PostForm(s.IssuerURL()+"/login", form)
	if err != nil {
		t.Fatalf("POST /login: %v", err)
	}
	resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302", resp.StatusCode)
	}

	loc, _ = resp.Location()
	if loc.Query().Get("error") == "" {
		t.Error("redirect missing error parameter after failed login")
	}
}

func TestTokenExchangeReturnsValidJWT(t *testing.T) {
	s := newTestServer(t)

	noFollowClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	// Get a code via SSO connector
	authURL := s.IssuerURL() + "/auth?response_type=code&client_id=test-client&redirect_uri=http://localhost/callback&state=s&nonce=n&connector_id=okta"
	resp, err := noFollowClient.Get(authURL)
	if err != nil {
		t.Fatalf("GET /auth: %v", err)
	}
	resp.Body.Close()

	loc, _ := resp.Location()
	code := loc.Query().Get("code")

	// Exchange code for token
	form := url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"redirect_uri": {"http://localhost/callback"},
	}
	resp, err = http.PostForm(s.IssuerURL()+"/token", form)
	if err != nil {
		t.Fatalf("POST /token: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("token status = %d, body = %s", resp.StatusCode, body)
	}

	var tokenResp map[string]any
	if decodeErr := json.NewDecoder(resp.Body).Decode(&tokenResp); decodeErr != nil {
		t.Fatalf("decoding token response: %v", decodeErr)
	}

	idToken, ok := tokenResp["id_token"].(string)
	if !ok || idToken == "" {
		t.Fatal("no id_token in response")
	}

	// Verify the token is a valid JWT signed by the mock server
	// Use the OIDC library for real verification
	provider, err := oidc.NewProvider(context.Background(), s.IssuerURL())
	if err != nil {
		t.Fatalf("oidc.NewProvider: %v", err)
	}
	verifier := provider.Verifier(&oidc.Config{ClientID: "test-client"})
	verified, err := verifier.Verify(context.Background(), idToken)
	if err != nil {
		t.Fatalf("token verification failed: %v", err)
	}

	var claims struct {
		Email string `json:"email"`
	}
	if err := verified.Claims(&claims); err != nil {
		t.Fatalf("extracting claims: %v", err)
	}
	if claims.Email != "okta-user@example.com" {
		t.Errorf("email = %q, want %q", claims.Email, "okta-user@example.com")
	}
}

func TestTokenExchangeFailsForInvalidCode(t *testing.T) {
	s := newTestServer(t)

	form := url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {"bogus-code"},
		"redirect_uri": {"http://localhost/callback"},
	}
	resp, err := http.PostForm(s.IssuerURL()+"/token", form)
	if err != nil {
		t.Fatalf("POST /token: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", resp.StatusCode)
	}

	var errResp map[string]string
	json.NewDecoder(resp.Body).Decode(&errResp)
	if errResp["error"] != "invalid_grant" {
		t.Errorf("error = %q, want %q", errResp["error"], "invalid_grant")
	}
}

func TestTokenExchangeFailsForReusedCode(t *testing.T) {
	s := newTestServer(t)

	noFollowClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	authURL := s.IssuerURL() + "/auth?response_type=code&client_id=test-client&redirect_uri=http://localhost/callback&state=s&nonce=n&connector_id=okta"
	resp, err := noFollowClient.Get(authURL)
	if err != nil {
		t.Fatalf("GET /auth: %v", err)
	}
	resp.Body.Close()

	loc, _ := resp.Location()
	code := loc.Query().Get("code")

	form := url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"redirect_uri": {"http://localhost/callback"},
	}

	// First exchange succeeds
	resp, err = http.PostForm(s.IssuerURL()+"/token", form)
	if err != nil {
		t.Fatalf("first POST /token: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first exchange status = %d, want 200", resp.StatusCode)
	}

	// Second exchange fails (code consumed)
	resp, err = http.PostForm(s.IssuerURL()+"/token", form)
	if err != nil {
		t.Fatalf("second POST /token: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("second exchange status = %d, want 400", resp.StatusCode)
	}
}

func TestPasswordLoginTokenHasCorrectClaims(t *testing.T) {
	s := newTestServer(t)

	noFollowClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}

	// Full flow: auth -> login -> token
	authURL := s.IssuerURL() + "/auth?response_type=code&client_id=test-client&redirect_uri=http://localhost/callback&state=s&nonce=n&connector_id=local"
	resp, err := noFollowClient.Get(authURL)
	if err != nil {
		t.Fatalf("GET /auth: %v", err)
	}
	resp.Body.Close()

	loc, _ := resp.Location()
	reqID := loc.Query().Get("req")

	form := url.Values{"req": {reqID}, "login": {"admin"}, "password": {"password"}}
	resp, err = noFollowClient.PostForm(s.IssuerURL()+"/login", form)
	if err != nil {
		t.Fatalf("POST /login: %v", err)
	}
	resp.Body.Close()

	loc, _ = resp.Location()
	code := loc.Query().Get("code")

	tokenForm := url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"redirect_uri": {"http://localhost/callback"},
	}
	resp, err = http.PostForm(s.IssuerURL()+"/token", tokenForm)
	if err != nil {
		t.Fatalf("POST /token: %v", err)
	}
	defer resp.Body.Close()

	var tokenResp map[string]any
	json.NewDecoder(resp.Body).Decode(&tokenResp)

	idToken := tokenResp["id_token"].(string)

	// Parse without verification to inspect claims
	parser := &jwt.Parser{}
	parsed, _, err := parser.ParseUnverified(idToken, jwt.MapClaims{})
	if err != nil {
		t.Fatalf("parsing token: %v", err)
	}

	claims := parsed.Claims.(jwt.MapClaims)
	if claims["email"] != "admin@example.com" {
		t.Errorf("email = %v, want admin@example.com", claims["email"])
	}
	if claims["iss"] != s.IssuerURL() {
		t.Errorf("iss = %v, want %s", claims["iss"], s.IssuerURL())
	}

	groups, ok := claims["groups"].([]any)
	if !ok || len(groups) != 1 || groups[0] != "admins" {
		t.Errorf("groups = %v, want [admins]", claims["groups"])
	}
}
