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
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v4"
)

// StaticUser holds credentials and identity for a password-based user.
type StaticUser struct {
	Password string
	Email    string
	Groups   []string
}

// Connector describes an SSO connector (non-password).
type Connector struct {
	ID   string
	Name string
	Type string
}

// Config configures the mock OIDC server.
type Config struct {
	ClientID         string
	ClientSecret     string
	StaticPasswords  map[string]StaticUser
	StaticConnectors []Connector
}

// pendingCode stores state for an authorization code awaiting exchange.
type pendingCode struct {
	userEmail   string
	groups      []string
	redirectURI string
	nonce       string
	createdAt   time.Time
}

// Server is an in-process mock OIDC provider for testing.
type Server struct {
	srv    *httptest.Server
	key    *rsa.PrivateKey
	kid    string
	config Config

	mu           sync.Mutex
	codes        map[string]*pendingCode
	jwksRequests int
	// loginRequests maps request IDs to pending auth parameters for the local connector flow.
	loginRequests map[string]*loginRequest
}

type loginRequest struct {
	redirectURI string
	state       string
	nonce       string
}

// New creates and starts a mock OIDC server.
func New(cfg Config) *Server {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(fmt.Sprintf("mockoidc: generating RSA key: %v", err))
	}

	s := &Server{
		key:           key,
		kid:           "mock-key-1",
		config:        cfg,
		codes:         make(map[string]*pendingCode),
		loginRequests: make(map[string]*loginRequest),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", s.handleDiscovery)
	mux.HandleFunc("GET /keys", s.handleJWKS)
	mux.HandleFunc("GET /auth", s.handleAuth)
	mux.HandleFunc("POST /login", s.handleLogin)
	mux.HandleFunc("POST /token", s.handleToken)

	s.srv = httptest.NewServer(mux)
	return s
}

// Close shuts down the mock server.
func (s *Server) Close() {
	s.srv.Close()
}

// IssuerURL returns the base URL of the mock server, used as the OIDC issuer.
func (s *Server) IssuerURL() string {
	return s.srv.URL
}

// Config returns the server's configuration.
func (s *Server) GetConfig() Config {
	return s.config
}

// SignToken signs claims with the mock provider's current key.
func (s *Server) SignToken(claims jwt.MapClaims) (string, error) {
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = s.kid
	return token.SignedString(s.key)
}

// JWKSRequestCount returns the number of requests made to the key endpoint.
func (s *Server) JWKSRequestCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.jwksRequests
}

func (s *Server) handleDiscovery(w http.ResponseWriter, _ *http.Request) {
	doc := map[string]string{
		"issuer":                 s.srv.URL,
		"jwks_uri":               s.srv.URL + "/keys",
		"authorization_endpoint": s.srv.URL + "/auth",
		"token_endpoint":         s.srv.URL + "/token",
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(doc)
}

func (s *Server) handleJWKS(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	s.jwksRequests++
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(rsaPublicJWKS(&s.key.PublicKey, s.kid))
}

// handleAuth is the authorization endpoint. For non-local connectors, it
// auto-approves and redirects with a code. For local connectors, it redirects
// to the login form.
func (s *Server) handleAuth(w http.ResponseWriter, r *http.Request) {
	redirectURI := r.URL.Query().Get("redirect_uri")
	state := r.URL.Query().Get("state")
	nonce := r.URL.Query().Get("nonce")
	connectorID := r.URL.Query().Get("connector_id")

	if connectorID == "local" {
		reqID := randomHex(16)
		s.mu.Lock()
		s.loginRequests[reqID] = &loginRequest{
			redirectURI: redirectURI,
			state:       state,
			nonce:       nonce,
		}
		s.mu.Unlock()

		loginURL := fmt.Sprintf("%s/login?req=%s", s.srv.URL, reqID)
		http.Redirect(w, r, loginURL, http.StatusFound)
		return
	}

	// Non-local connector: auto-approve with a synthetic user derived from the connector.
	code := randomHex(16)
	s.mu.Lock()
	s.codes[code] = &pendingCode{
		userEmail:   connectorID + "-user@example.com",
		groups:      []string{},
		redirectURI: redirectURI,
		nonce:       nonce,
		createdAt:   time.Now(),
	}
	s.mu.Unlock()

	u, _ := url.Parse(redirectURI)
	q := u.Query()
	q.Set("code", code)
	q.Set("state", state)
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// handleLogin accepts username/password for the local connector.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	reqID := r.FormValue("req")
	if reqID == "" {
		reqID = r.URL.Query().Get("req")
	}
	login := r.FormValue("login")
	password := r.FormValue("password")

	s.mu.Lock()
	lr, ok := s.loginRequests[reqID]
	if !ok {
		s.mu.Unlock()
		http.Error(w, "invalid login request", http.StatusBadRequest)
		return
	}

	user, exists := s.config.StaticPasswords[login]
	if !exists || user.Password != password {
		delete(s.loginRequests, reqID)
		s.mu.Unlock()
		// Redirect back to callback with error
		u, _ := url.Parse(lr.redirectURI)
		q := u.Query()
		q.Set("error", "invalid_credentials")
		q.Set("state", lr.state)
		u.RawQuery = q.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)
		return
	}

	code := randomHex(16)
	s.codes[code] = &pendingCode{
		userEmail:   user.Email,
		groups:      user.Groups,
		redirectURI: lr.redirectURI,
		nonce:       lr.nonce,
		createdAt:   time.Now(),
	}
	delete(s.loginRequests, reqID)
	s.mu.Unlock()

	u, _ := url.Parse(lr.redirectURI)
	q := u.Query()
	q.Set("code", code)
	q.Set("state", lr.state)
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// handleToken exchanges an authorization code for tokens.
func (s *Server) handleToken(w http.ResponseWriter, r *http.Request) {
	code := r.FormValue("code")

	s.mu.Lock()
	pc, ok := s.codes[code]
	if ok {
		delete(s.codes, code)
	}
	s.mu.Unlock()

	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
		return
	}

	now := time.Now()
	claims := jwt.MapClaims{
		"iss":    s.srv.URL,
		"sub":    pc.userEmail,
		"aud":    s.config.ClientID,
		"email":  pc.userEmail,
		"groups": pc.groups,
		"iat":    now.Unix(),
		"exp":    now.Add(time.Hour).Unix(),
	}
	if pc.nonce != "" {
		claims["nonce"] = pc.nonce
	}

	signed, err := s.SignToken(claims)
	if err != nil {
		http.Error(w, "failed to sign token", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"access_token": signed,
		"token_type":   "Bearer",
		"id_token":     signed,
		"expires_in":   3600,
	})
}

func rsaPublicJWKS(pub *rsa.PublicKey, kid string) map[string]any {
	return map[string]any{
		"keys": []map[string]string{
			{
				"kty": "RSA",
				"alg": "RS256",
				"use": "sig",
				"kid": kid,
				"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
			},
		},
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%x", b)
}
