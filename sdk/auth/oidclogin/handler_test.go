// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package oidclogin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/dex"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/mockoidc"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/session"
)

// memStore is an in-memory session.Store for tests.
type memStore struct {
	sessions map[string]memSession
}

type memSession struct {
	rawToken  string
	expiresAt time.Time
}

func newMemStore() *memStore {
	return &memStore{sessions: make(map[string]memSession)}
}

func (m *memStore) Create(_ context.Context, sessionID, rawToken string, expiresAt time.Time) error {
	m.sessions[sessionID] = memSession{rawToken: rawToken, expiresAt: expiresAt}
	return nil
}

func (m *memStore) Lookup(_ context.Context, sessionID string) (string, error) {
	s, ok := m.sessions[sessionID]
	if !ok || time.Now().After(s.expiresAt) {
		return "", session.ErrSessionNotFound
	}
	return s.rawToken, nil
}

func (m *memStore) Delete(_ context.Context, sessionID string) error {
	delete(m.sessions, sessionID)
	return nil
}

func (m *memStore) DeleteExpired(_ context.Context) (int64, error) {
	var n int64
	for k, s := range m.sessions {
		if time.Now().After(s.expiresAt) {
			delete(m.sessions, k)
			n++
		}
	}
	return n, nil
}

// mockConnClient implements connectorLister for tests.
type mockConnClient struct {
	connectors []dex.Connector
}

func (m *mockConnClient) ListConnectors(_ context.Context) ([]dex.Connector, error) {
	return m.connectors, nil
}

func setupTestHandler(t *testing.T) (*Handler, *http.ServeMux, *mockoidc.Server) {
	t.Helper()

	srv := mockoidc.New(mockoidc.Config{
		ClientID:     "test-client",
		ClientSecret: "test-secret",
		StaticPasswords: map[string]mockoidc.StaticUser{
			"admin": {Password: "pass", Email: "admin@example.com", Groups: []string{"admins"}},
		},
		StaticConnectors: []mockoidc.Connector{
			{ID: "saml-okta", Name: "Okta", Type: "saml"},
			{ID: "local", Name: "Email", Type: "local"},
		},
	})
	t.Cleanup(srv.Close)

	store := newMemStore()
	connClient := &mockConnClient{
		connectors: []dex.Connector{
			{ID: "saml-okta", Name: "Okta", Type: "saml"},
			{ID: "local", Name: "Email", Type: "local"},
		},
	}

	mux := http.NewServeMux()
	testServer := httptest.NewServer(mux)
	t.Cleanup(testServer.Close)

	h, err := New(context.Background(), Config{
		IssuerURL:    srv.IssuerURL(),
		BackendURL:   srv.IssuerURL(),
		ClientID:     "test-client",
		ClientSecret: "test-secret",
		RedirectURL:  testServer.URL + "/auth/callback",
		LoginPath:    "/login",
		Sessions:     store,
		ConnClient:   connClient,
		Logger:       slogt.New(t),
	})
	if err != nil {
		t.Fatalf("New handler: %v", err)
	}
	h.RegisterRoutes(mux)

	return h, mux, srv
}

func TestHandler_LoginPageRendersConnectors(t *testing.T) {
	_, mux, _ := setupTestHandler(t)

	r := httptest.NewRequest(http.MethodGet, "/login", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}

	body := w.Body.String()
	if !strings.Contains(body, "Okta") {
		t.Error("login page should contain Okta connector button")
	}
}

func TestHandler_LoginRedirectIncludesState(t *testing.T) {
	_, mux, _ := setupTestHandler(t)

	r := httptest.NewRequest(http.MethodGet, "/auth/login?connector_id=saml-okta", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)

	if w.Code != http.StatusFound {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusFound)
	}

	loc := w.Header().Get("Location")
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("parsing redirect URL: %v", err)
	}
	if u.Query().Get("state") == "" {
		t.Error("redirect should include state parameter")
	}
	if u.Query().Get("connector_id") != "saml-okta" {
		t.Errorf("connector_id = %q, want %q", u.Query().Get("connector_id"), "saml-okta")
	}
}

func TestHandler_CallbackInvalidState(t *testing.T) {
	_, mux, _ := setupTestHandler(t)

	r := httptest.NewRequest(http.MethodGet, "/auth/callback?state=bogus&code=abc", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestHandler_CallbackSuccess(t *testing.T) {
	h, _, srv := setupTestHandler(t)

	// Simulate the full OAuth2 flow using the mock OIDC server.
	// 1. Start auth flow to get state
	r := httptest.NewRequest(http.MethodGet, "/auth/login?connector_id=saml-okta", nil)
	w := httptest.NewRecorder()
	h.handleLoginRedirect(w, r)

	loc := w.Header().Get("Location")
	u, _ := url.Parse(loc)
	state := u.Query().Get("state")

	// The AuthURL is a relative path (goes through the proxy in production).
	// Resolve it against the mock OIDC server for this test.
	if !u.IsAbs() {
		base, _ := url.Parse(srv.IssuerURL())
		loc = base.ResolveReference(u).String()
	}

	// 2. Hit the mock OIDC server's auth endpoint to get a code.
	// Don't follow redirects -- the redirect target is our callback URL
	// which we handle via httptest, not a real server.
	noRedirectClient := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	authResp, err := noRedirectClient.Get(loc)
	if err != nil {
		t.Fatalf("auth request: %v", err)
	}
	authResp.Body.Close()

	callbackLoc := authResp.Header.Get("Location")
	callbackURL, err := url.Parse(callbackLoc)
	if err != nil {
		t.Fatalf("parsing callback location: %v", err)
	}
	code := callbackURL.Query().Get("code")
	if code == "" {
		t.Fatal("no code in callback redirect")
	}

	// 3. Exchange code via our callback handler
	callbackReq := httptest.NewRequest(http.MethodGet,
		"/auth/callback?state="+state+"&code="+code, nil)
	for _, cookie := range w.Result().Cookies() {
		callbackReq.AddCookie(cookie)
	}
	callbackW := httptest.NewRecorder()
	h.handleCallback(callbackW, callbackReq)

	if callbackW.Code != http.StatusFound {
		t.Fatalf("callback status = %d, want %d; body: %s", callbackW.Code, http.StatusFound, callbackW.Body.String())
	}

	cleared := false
	for _, c := range callbackW.Result().Cookies() {
		if c.Name == h.stateCookie(state).Name && c.MaxAge == -1 {
			cleared = true
		}
	}
	if !cleared {
		t.Error("callback did not clear login binding")
	}
	replayW := httptest.NewRecorder()
	h.handleCallback(replayW, callbackReq)
	if replayW.Code != http.StatusBadRequest {
		t.Fatalf("replayed callback = %d", replayW.Code)
	}

	// Verify session cookie was set
	cookies := callbackW.Result().Cookies()
	var sessionCookie *http.Cookie
	for _, c := range cookies {
		if c.Name == session.CookieName {
			sessionCookie = c
			break
		}
	}
	if sessionCookie == nil {
		t.Fatal("no maestro_session cookie set")
	}
	if sessionCookie.Value == "" {
		t.Error("session cookie value is empty")
	}

	// Verify we can look up the session
	_, err = h.sessions.Lookup(context.Background(), sessionCookie.Value)
	if err != nil {
		t.Errorf("session lookup failed: %v", err)
	}
}

func TestHandler_PasswordLoginSuccess(t *testing.T) {
	h, _, _ := setupTestHandler(t)

	// The password flow drives HTTP requests to the mock OIDC server, which
	// needs to be reachable. Set up a mux that includes our callback.
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	// Override the oauth2 config to use the test server's callback URL.
	h.oauth2Config.RedirectURL = ts.URL + "/auth/callback"

	form := url.Values{
		"login":      {"admin"},
		"password":   {"pass"},
		"return_url": {"/"},
	}

	r := httptest.NewRequest(http.MethodPost, "/auth/login/password", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.handlePasswordLogin(w, r)

	if w.Code != http.StatusFound {
		t.Fatalf("status = %d, want %d; body: %s", w.Code, http.StatusFound, w.Body.String())
	}

	loc := w.Header().Get("Location")
	if strings.Contains(loc, "error") {
		t.Fatalf("password login redirected with error: %s", loc)
	}
	callbackReq := httptest.NewRequest(http.MethodGet, loc, nil)
	for _, cookie := range w.Result().Cookies() {
		callbackReq.AddCookie(cookie)
	}
	callbackW := httptest.NewRecorder()
	h.handleCallback(callbackW, callbackReq)
	if callbackW.Code != http.StatusFound || callbackW.Header().Get("Location") != "/" {
		t.Fatalf("password callback = %d %q: %s", callbackW.Code, callbackW.Header().Get("Location"), callbackW.Body.String())
	}
}

func TestHandler_PasswordLoginBadCreds(t *testing.T) {
	h, _, _ := setupTestHandler(t)

	form := url.Values{
		"login":    {"admin"},
		"password": {"wrong"},
	}

	r := httptest.NewRequest(http.MethodPost, "/auth/login/password", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.handlePasswordLogin(w, r)

	if w.Code != http.StatusFound {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusFound)
	}
	loc := w.Header().Get("Location")
	if !strings.Contains(loc, "error") {
		t.Errorf("bad creds should redirect with error, got: %s", loc)
	}
}

func TestSanitizeReturnURL(t *testing.T) {
	tests := []struct {
		name       string
		returnURL  string
		defaultURL string
		want       string
	}{
		{name: "empty returns default", returnURL: "", defaultURL: "/dash", want: "/dash"},
		{name: "relative path passes through", returnURL: "/foo/bar", defaultURL: "/", want: "/foo/bar"},
		{name: "absolute URL rejected", returnURL: "https://evil.com/steal", defaultURL: "/", want: "/"},
		{name: "protocol-relative rejected", returnURL: "//evil.com/steal", defaultURL: "/", want: "/"},
		{name: "scheme-only rejected", returnURL: "javascript:alert(1)", defaultURL: "/", want: "/"},
		{name: "path with query passes", returnURL: "/foo?bar=1", defaultURL: "/", want: "/foo?bar=1"},
		{name: "backslash authority rejected", returnURL: `/\attacker.example/path`, defaultURL: "/", want: "/"},
		{name: "backslash path rejected", returnURL: `/foo\bar`, defaultURL: "/", want: "/"},
		{name: "bare path rejected", returnURL: "foo/bar", defaultURL: "/", want: "/"},
		{name: "leading whitespace rejected", returnURL: " /foo", defaultURL: "/", want: "/"},
		{name: "control character rejected", returnURL: "/\t/attacker.example", defaultURL: "/", want: "/"},
		{name: "root passes", returnURL: "/", defaultURL: "/dash", want: "/"},
		{name: "query and fragment pass", returnURL: "/foo?q=bar#section", defaultURL: "/", want: "/foo?q=bar#section"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sanitizeReturnURL(tt.returnURL, tt.defaultURL)
			if got != tt.want {
				t.Errorf("sanitizeReturnURL(%q, %q) = %q, want %q", tt.returnURL, tt.defaultURL, got, tt.want)
			}
		})
	}
}

func TestHandler_LoginPageRejectsAbsoluteReturnURL(t *testing.T) {
	_, mux, _ := setupTestHandler(t)

	r := httptest.NewRequest(http.MethodGet, "/login?return_url=https://evil.com", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}

	body := w.Body.String()
	if strings.Contains(body, "evil.com") {
		t.Error("login page should not contain absolute return URL")
	}
}

func TestHandler_CallbackNonceMismatch(t *testing.T) {
	h, _, srv := setupTestHandler(t)

	// Start auth flow to get state.
	r := httptest.NewRequest(http.MethodGet, "/auth/login?connector_id=saml-okta", nil)
	w := httptest.NewRecorder()
	h.handleLoginRedirect(w, r)

	loc := w.Header().Get("Location")
	u, _ := url.Parse(loc)
	state := u.Query().Get("state")

	// Tamper with the stored nonce so it won't match the token.
	_ = h.stateStore.Delete(context.Background(), state)
	_ = h.stateStore.Create(context.Background(), state, "wrong-nonce|/", time.Now().Add(15*time.Minute))

	if !u.IsAbs() {
		base, _ := url.Parse(srv.IssuerURL())
		loc = base.ResolveReference(u).String()
	}

	noRedirectClient := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	authResp, err := noRedirectClient.Get(loc)
	if err != nil {
		t.Fatalf("auth request: %v", err)
	}
	authResp.Body.Close()

	callbackLoc := authResp.Header.Get("Location")
	callbackURL, err := url.Parse(callbackLoc)
	if err != nil {
		t.Fatalf("parsing callback location: %v", err)
	}
	code := callbackURL.Query().Get("code")
	if code == "" {
		t.Fatal("no code in callback redirect")
	}

	callbackReq := httptest.NewRequest(http.MethodGet,
		"/auth/callback?state="+state+"&code="+code, nil)
	for _, cookie := range w.Result().Cookies() {
		callbackReq.AddCookie(cookie)
	}
	callbackW := httptest.NewRecorder()
	h.handleCallback(callbackW, callbackReq)

	if callbackW.Code != http.StatusFound {
		t.Fatalf("callback status = %d, want %d", callbackW.Code, http.StatusFound)
	}
	redirectLoc := callbackW.Header().Get("Location")
	if !strings.Contains(redirectLoc, "error") {
		t.Errorf("nonce mismatch should redirect with error, got: %s", redirectLoc)
	}
}

func TestHandler_Logout(t *testing.T) {
	h, mux, _ := setupTestHandler(t)

	// Create a session first
	h.sessions.Create(context.Background(), "sess-logout", "some-token", time.Now().Add(time.Hour))

	r := httptest.NewRequest(http.MethodGet, "/auth/logout", nil)
	r.AddCookie(&http.Cookie{Name: session.CookieName, Value: "sess-logout"})
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)

	if w.Code != http.StatusFound {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusFound)
	}

	// Verify session was deleted
	_, err := h.sessions.Lookup(context.Background(), "sess-logout")
	if err != session.ErrSessionNotFound {
		t.Errorf("session should be deleted, got err: %v", err)
	}

	// Verify cookie was cleared
	cookies := w.Result().Cookies()
	for _, c := range cookies {
		if c.Name == session.CookieName && c.MaxAge != -1 {
			t.Errorf("session cookie MaxAge = %d, want -1", c.MaxAge)
		}
	}
}

func TestHandler_CallbackRequiresInitiatingBrowser(t *testing.T) {
	h, _, _ := setupTestHandler(t)
	for _, mode := range []string{"missing", "mismatched", "other login", "expired state"} {
		t.Run(mode, func(t *testing.T) {
			start := httptest.NewRecorder()
			h.handleLoginRedirect(start, httptest.NewRequest(http.MethodGet, "/auth/login", nil))
			location, err := url.Parse(start.Header().Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			state := location.Query().Get("state")
			cookies := start.Result().Cookies()
			if len(cookies) != 1 {
				t.Fatalf("login cookies = %d", len(cookies))
			}
			req := httptest.NewRequest(http.MethodGet, "/auth/callback?state="+state+"&code=unused", nil)
			switch mode {
			case "mismatched":
				cookies[0].Value = "another-browser"
				req.AddCookie(cookies[0])
			case "other login":
				other := httptest.NewRecorder()
				h.handleLoginRedirect(other, httptest.NewRequest(http.MethodGet, "/auth/login", nil))
				for _, cookie := range other.Result().Cookies() {
					req.AddCookie(cookie)
				}
			case "expired state":
				if err = h.stateStore.Create(t.Context(), state, "expired", time.Now().Add(-time.Minute)); err != nil {
					t.Fatal(err)
				}
				req.AddCookie(cookies[0])
			}
			result := httptest.NewRecorder()
			h.handleCallback(result, req)
			if result.Code != http.StatusBadRequest {
				t.Fatalf("callback = %d: %s", result.Code, result.Body.String())
			}
			for _, c := range result.Result().Cookies() {
				if c.Name == session.CookieName {
					t.Fatal("rejected callback created a session cookie")
				}
			}
			if mode != "expired state" {
				if _, err = h.stateStore.Lookup(t.Context(), state); err != nil {
					t.Fatalf("wrong browser consumed legitimate login: %v", err)
				}
			}
		})
	}
}

func TestHandler_StateCookieSecurity(t *testing.T) {
	h, _, _ := setupTestHandler(t)
	for _, scheme := range []string{"http", "https"} {
		t.Run(scheme, func(t *testing.T) {
			h.oauth2Config.RedirectURL = scheme + "://login.example/auth/callback"
			w := httptest.NewRecorder()
			h.handleLoginRedirect(w, httptest.NewRequest(http.MethodGet, "/auth/login", nil))
			location, err := url.Parse(w.Header().Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			cookies := w.Result().Cookies()
			if len(cookies) != 1 {
				t.Fatalf("login cookies = %d", len(cookies))
			}
			c := cookies[0]
			if c.Value != location.Query().Get("state") || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" || c.MaxAge != 900 {
				t.Fatalf("unexpected cookie: %+v", c)
			}
			if c.Secure != (scheme == "https") || strings.HasPrefix(c.Name, "__Host-") != c.Secure {
				t.Fatalf("invalid secure cookie: %+v", c)
			}
		})
	}
}

func TestHandler_PasswordLoginRejectsCrossSitePost(t *testing.T) {
	_, mux, _ := setupTestHandler(t)
	for _, header := range []string{"Origin", "Sec-Fetch-Site"} {
		t.Run(header, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "https://login.example/auth/login/password", strings.NewReader("login=admin&password=pass"))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if header == "Origin" {
				req.Header.Set(header, "https://attacker.example")
			} else {
				req.Header.Set(header, "cross-site")
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != http.StatusForbidden {
				t.Fatalf("cross-site password POST = %d", w.Code)
			}
			if len(w.Result().Cookies()) != 0 {
				t.Fatal("cross-site password POST set cookies")
			}
		})
	}
}
