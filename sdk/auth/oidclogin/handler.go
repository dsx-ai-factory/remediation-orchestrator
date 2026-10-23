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
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/golang-jwt/jwt/v4"
	"golang.org/x/oauth2"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/dex"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/session"
	authtemplates "github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/templates"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

// connectorLister is the subset of dex.ConnectorClient needed by the handler.
type connectorLister interface {
	ListConnectors(ctx context.Context) ([]dex.Connector, error)
}

// Config holds the dependencies for the login handler.
type Config struct {
	IssuerURL        string
	BackendURL       string
	ClientID         string
	ClientSecret     string
	RedirectURL      string
	LoginPath        string
	DefaultReturnURL string // Where to redirect after login if no return_url is specified. Defaults to "/".
	Sessions         session.Store
	StateStore       session.Store // Persists OAuth2 state across nodes; falls back to Sessions if nil.
	ConnClient       connectorLister
	Logger           *slog.Logger
}

// Handler implements the browser-based OIDC login flow.
type Handler struct {
	oauth2Config     *oauth2.Config
	backendAuthURL   string // full AuthURL for server-side requests (password flow)
	validator        *token.TokenValidator
	sessions         session.Store
	stateStore       session.Store
	connClient       connectorLister
	logger           *slog.Logger
	loginPath        string
	defaultReturnURL string
}

// New creates a Handler by performing OIDC discovery against the backend.
func New(ctx context.Context, cfg Config) (*Handler, error) {
	validator, err := token.NewTokenValidatorWithBackend(ctx, cfg.IssuerURL, cfg.BackendURL, cfg.ClientID)
	if err != nil {
		return nil, fmt.Errorf("oidclogin: creating token validator: %w", err)
	}

	// Use the discovered endpoint but rewrite the AuthURL to a relative path
	// so the browser goes through Remediation Orchestrator's /auth/dex/ reverse proxy instead
	// of hitting Dex directly. Keep the original for server-side requests.
	endpoint := validator.Provider().Endpoint()
	backendAuthURL := endpoint.AuthURL
	if parsed, err := url.Parse(endpoint.AuthURL); err == nil {
		endpoint.AuthURL = parsed.Path
		if parsed.RawQuery != "" {
			endpoint.AuthURL += "?" + parsed.RawQuery
		}
	}

	oauth2Cfg := &oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		Endpoint:     endpoint,
		RedirectURL:  cfg.RedirectURL,
		Scopes:       []string{oidc.ScopeOpenID, "profile", "email", "groups"},
	}

	defaultReturn := cfg.DefaultReturnURL
	if defaultReturn == "" {
		defaultReturn = "/"
	}

	stateStore := cfg.StateStore
	if stateStore == nil {
		stateStore = cfg.Sessions
	}

	return &Handler{
		oauth2Config:     oauth2Cfg,
		backendAuthURL:   backendAuthURL,
		validator:        validator,
		sessions:         cfg.Sessions,
		stateStore:       stateStore,
		connClient:       cfg.ConnClient,
		logger:           cfg.Logger,
		loginPath:        cfg.LoginPath,
		defaultReturnURL: defaultReturn,
	}, nil
}

type connectorButton struct {
	Name     string
	LoginURL string
}

type loginPageData struct {
	Title             string
	ContentLayoutType string
	HideNav           bool
	Connectors        []connectorButton
	HasPasswordDB     bool
	ReturnURL         string
	Error             string
}

func (d loginPageData) PageTitle() string { return d.Title }

// RegisterRoutes registers the login flow routes on the given mux.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+h.loginPath, h.handleLoginPage)
	mux.HandleFunc("GET /auth/login", h.handleLoginRedirect)
	mux.Handle("POST /auth/login/password", http.NewCrossOriginProtection().Handler(http.HandlerFunc(h.handlePasswordLogin)))
	mux.HandleFunc("GET /auth/callback", h.handleCallback)
	mux.HandleFunc("GET /auth/logout", h.handleLogout)
}

func (h *Handler) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	returnURL := sanitizeReturnURL(r.URL.Query().Get("return_url"), h.defaultReturnURL)

	var buttons []connectorButton
	hasPasswordDB := false

	if h.connClient != nil {
		connectors, err := h.connClient.ListConnectors(r.Context())
		if err != nil {
			h.logger.Error("failed to list connectors", slog.Any("error", err))
		}
		for _, c := range connectors {
			if c.Type == "local" {
				hasPasswordDB = true
				continue
			}
			buttons = append(buttons, connectorButton{
				Name:     c.Name,
				LoginURL: fmt.Sprintf("/auth/login?return_url=%s&connector_id=%s", url.QueryEscape(returnURL), url.QueryEscape(c.ID)),
			})
		}
	}

	data := loginPageData{
		Title:             "Remediation Orchestrator - Login",
		ContentLayoutType: "None",
		HideNav:           true,
		Connectors:        buttons,
		HasPasswordDB:     hasPasswordDB,
		ReturnURL:         returnURL,
		Error:             r.URL.Query().Get("error"),
	}

	htmlutil.RenderTemplate(r.Context(), authtemplates.FS, "login.html", w, data)
}

func (h *Handler) handleLoginRedirect(w http.ResponseWriter, r *http.Request) {
	state := randomString(16)
	nonce := randomString(16)

	returnURL := sanitizeReturnURL(r.URL.Query().Get("return_url"), h.defaultReturnURL)
	stored := nonce + "|" + returnURL

	if err := h.stateStore.Create(r.Context(), state, stored, time.Now().Add(15*time.Minute)); err != nil {
		h.logger.Error("failed to persist oauth2 state", slog.Any("error", err))
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	http.SetCookie(w, h.stateCookie(state))
	authURL := h.oauth2Config.AuthCodeURL(state, oidc.Nonce(nonce))

	if connectorID := r.URL.Query().Get("connector_id"); connectorID != "" {
		authURL += "&connector_id=" + url.QueryEscape(connectorID)
	}

	http.Redirect(w, r, authURL, http.StatusFound)
}

func (h *Handler) handlePasswordLogin(w http.ResponseWriter, r *http.Request) {
	login := r.FormValue("login")
	password := r.FormValue("password")
	returnURL := sanitizeReturnURL(r.FormValue("return_url"), h.defaultReturnURL)

	if login == "" || password == "" {
		http.Redirect(w, r, h.loginPath+"?error="+url.QueryEscape("Username and password are required"), http.StatusFound)
		return
	}

	state := randomString(16)
	nonce := randomString(16)

	if err := h.stateStore.Create(r.Context(), state, nonce+"|"+returnURL, time.Now().Add(15*time.Minute)); err != nil {
		h.logger.Error("failed to persist oauth2 state", slog.Any("error", err))
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	// Build the auth URL using the backend endpoint directly since this
	// is a server-side request (not a browser redirect).
	backendCfg := *h.oauth2Config
	backendCfg.Endpoint.AuthURL = h.backendAuthURL
	authURL := backendCfg.AuthCodeURL(state, oidc.Nonce(nonce)) + "&connector_id=local"

	jar, _ := cookiejar.New(nil)
	var capturedCallbackURL *url.URL

	// Use the validator's transport so requests to the issuer URL get
	// rewritten to hit the Dex backend directly.
	var transport http.RoundTripper
	if c := h.validator.HTTPClient(); c != nil {
		transport = c.Transport
	}
	client := &http.Client{
		Jar:       jar,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if strings.HasPrefix(req.URL.Path, "/auth/callback") {
				capturedCallbackURL = req.URL
				return http.ErrUseLastResponse
			}
			return nil
		},
	}

	resp, err := client.Get(authURL)
	if err != nil {
		h.logger.Error("failed to initiate Dex auth flow", slog.Any("error", err))
		http.Redirect(w, r, h.loginPath+"?error="+url.QueryEscape("Login failed"), http.StatusFound)
		return
	}
	resp.Body.Close()

	loginURL := resp.Request.URL.String()

	formData := url.Values{"login": {login}, "password": {password}}
	resp, err = client.PostForm(loginURL, formData)
	if err != nil {
		h.logger.Error("failed to submit credentials to Dex", slog.Any("error", err))
		http.Redirect(w, r, h.loginPath+"?error="+url.QueryEscape("Login failed"), http.StatusFound)
		return
	}
	resp.Body.Close()

	// Handle Dex's approval page if skipApprovalScreen is not set.
	if capturedCallbackURL == nil && resp.StatusCode == http.StatusOK {
		approvalURL := resp.Request.URL.String()
		resp, err = client.PostForm(approvalURL, url.Values{"approval": {"approve"}, "req": {resp.Request.URL.Query().Get("req")}})
		if err == nil {
			resp.Body.Close()
		}
	}

	if capturedCallbackURL == nil {
		_ = h.stateStore.Delete(r.Context(), state)
		http.Redirect(w, r, h.loginPath+"?error="+url.QueryEscape("Invalid username or password"), http.StatusFound)
		return
	}

	http.SetCookie(w, h.stateCookie(state))
	http.Redirect(w, r, capturedCallbackURL.RequestURI(), http.StatusFound)
}

// A cookie per login attempt lets independent browser tabs finish their own flows.
func (h *Handler) stateCookie(state string) *http.Cookie {
	secure := strings.HasPrefix(h.oauth2Config.RedirectURL, "https://")
	name := "maestro_oauth_state_" + state
	if secure {
		name = "__Host-" + name
	}
	return &http.Cookie{
		Name:     name,
		Value:    state,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   15 * 60,
		Expires:  time.Now().Add(15 * time.Minute),
	}
}

func (h *Handler) handleCallback(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	if len(state) != 32 {
		http.Error(w, "invalid state parameter", http.StatusBadRequest)
		return
	}
	if _, err := hex.DecodeString(state); err != nil {
		http.Error(w, "invalid state parameter", http.StatusBadRequest)
		return
	}

	binding := h.stateCookie(state)
	cookie, err := r.Cookie(binding.Name)
	if err != nil || cookie.Value != state {
		http.Error(w, "invalid login browser binding", http.StatusBadRequest)
		return
	}
	binding.Value = ""
	binding.MaxAge = -1
	binding.Expires = time.Unix(1, 0)
	http.SetCookie(w, binding)

	stored, err := h.stateStore.Lookup(r.Context(), state)
	if err != nil {
		http.Error(w, "invalid state parameter", http.StatusBadRequest)
		return
	}
	// Consume the state so it can't be replayed.
	_ = h.stateStore.Delete(r.Context(), state)

	var nonce string
	returnURL := h.defaultReturnURL
	if parts := strings.SplitN(stored, "|", 2); len(parts) == 2 {
		nonce = parts[0]
		returnURL = sanitizeReturnURL(parts[1], h.defaultReturnURL)
	} else {
		nonce = stored
	}

	code := r.URL.Query().Get("code")

	// Use the validator's HTTP client so token exchange hits the backend.
	exchangeCtx := r.Context()
	if c := h.validator.HTTPClient(); c != nil {
		exchangeCtx = context.WithValue(exchangeCtx, oauth2.HTTPClient, c)
	}

	oauthToken, err := h.oauth2Config.Exchange(exchangeCtx, code)
	if err != nil {
		http.Redirect(w, r, h.loginPath+"?error="+url.QueryEscape("Token exchange failed"), http.StatusFound)
		return
	}

	rawIDToken, ok := oauthToken.Extra("id_token").(string)
	if !ok {
		http.Redirect(w, r, h.loginPath+"?error="+url.QueryEscape("No id_token in response"), http.StatusFound)
		return
	}

	claims, err := h.validator.ValidateToken(r.Context(), rawIDToken)
	if err != nil {
		http.Redirect(w, r, h.loginPath+"?error="+url.QueryEscape("Token validation failed"), http.StatusFound)
		return
	}
	if claims.Nonce != nonce {
		http.Redirect(w, r, h.loginPath+"?error="+url.QueryEscape("Token validation failed"), http.StatusFound)
		return
	}

	// Extract exp from JWT for session/cookie expiry.
	expiry := time.Now().Add(24 * time.Hour)
	parser := &jwt.Parser{}
	parsed, _, parseErr := parser.ParseUnverified(rawIDToken, jwt.MapClaims{})
	if parseErr == nil {
		if claims, ok := parsed.Claims.(jwt.MapClaims); ok {
			if exp, ok := claims["exp"].(float64); ok {
				expiry = time.Unix(int64(exp), 0)
			}
		}
	}

	sessionID := randomString(32)
	if err := h.sessions.Create(r.Context(), sessionID, rawIDToken, expiry); err != nil {
		h.logger.Error("failed to create session", slog.Any("error", err))
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	secure := strings.HasPrefix(h.oauth2Config.RedirectURL, "https")
	http.SetCookie(w, &http.Cookie{
		Name:     session.CookieName,
		Value:    sessionID,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		Expires:  expiry,
	})

	http.Redirect(w, r, returnURL, http.StatusFound)
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(session.CookieName); err == nil {
		if delErr := h.sessions.Delete(r.Context(), cookie.Value); delErr != nil {
			h.logger.Warn("failed to delete session", slog.Any("error", delErr))
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     session.CookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	http.Redirect(w, r, h.loginPath, http.StatusFound)
}

// Browsers treat backslashes as slashes in redirect URLs, unlike net/url.
func sanitizeReturnURL(returnURL, defaultURL string) string {
	if !strings.HasPrefix(returnURL, "/") || strings.HasPrefix(returnURL, "//") || strings.Contains(returnURL, `\`) {
		return defaultURL
	}
	u, err := url.Parse(returnURL)
	if err != nil || u.Host != "" || u.Scheme != "" {
		return defaultURL
	}
	return returnURL
}

func randomString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
