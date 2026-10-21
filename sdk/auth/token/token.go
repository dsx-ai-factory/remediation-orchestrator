// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package token

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// Claims represents the validated identity and authorization information
// extracted from an OIDC token.
type Claims struct {
	Subject         string   `json:"sub"`
	Email           string   `json:"email"`
	Groups          []string `json:"groups"`
	Roles           []string `json:"roles"`
	Name            string   `json:"name"`
	Nonce           string   `json:"nonce"`
	AuthorizedParty string   `json:"azp"`
	ApplicationID   string   `json:"appid"`
}

// ClientID returns the calling application's client ID. Entra v2 tokens use
// azp, while v1 tokens use appid.
func (c *Claims) ClientID() string {
	if c == nil {
		return ""
	}
	if c.AuthorizedParty != "" {
		return c.AuthorizedParty
	}
	return c.ApplicationID
}

// Authentication is the outcome of authenticating a request: the validated
// identity claims together with the credential the provider resolved.
type Authentication struct {
	// Claims is the validated identity.
	Claims *Claims
	// Mechanism identifies the provider that authenticated the request
	// (e.g. "Teleport").
	Mechanism string
	// RawToken is the raw token for developer display, or empty when the
	// provider resolves identity without a displayable token.
	RawToken string
	// AuthHeader is the request header that replays RawToken as a credential
	// (e.g. "Authorization: Bearer <token>"), or empty when the credential
	// cannot be replayed outside its ingress (e.g. Teleport).
	AuthHeader string
}

type contextKey string

const authContextKey contextKey = "auth-authentication"

// ContextWithAuthentication returns a new context with the given Authentication
// stored.
func ContextWithAuthentication(ctx context.Context, a *Authentication) context.Context {
	return context.WithValue(ctx, authContextKey, a)
}

// AuthenticationFromContext retrieves the Authentication stored in the context
// by the auth middleware. Returns nil if the request was not authenticated.
func AuthenticationFromContext(ctx context.Context) *Authentication {
	auth, _ := ctx.Value(authContextKey).(*Authentication)
	return auth
}

// ContextWithClaims returns a new context carrying an Authentication with only
// the given Claims populated. It is a convenience for callers that have claims
// but no credential (e.g. test harnesses).
func ContextWithClaims(ctx context.Context, c *Claims) context.Context {
	return ContextWithAuthentication(ctx, &Authentication{Claims: c})
}

// ClaimsFromContext retrieves the Claims stored in the context by the auth
// middleware. Returns nil if no claims are present.
func ClaimsFromContext(ctx context.Context) *Claims {
	if auth := AuthenticationFromContext(ctx); auth != nil {
		return auth.Claims
	}
	return nil
}

// UserIDFromContext returns the authenticated user's email from claims
// in the context. Returns empty string if no claims are present.
func UserIDFromContext(ctx context.Context) string {
	if claims := ClaimsFromContext(ctx); claims != nil && claims.Email != "" {
		return claims.Email
	}
	return ""
}

// Authenticator resolves identity from an HTTP request, returning nil when the
// request carries no credential it recognizes.
type Authenticator interface {
	Authenticate(r *http.Request) *Authentication
}

// TokenValidator validates OIDC tokens against a Dex provider.
type TokenValidator struct {
	provider   *oidc.Provider
	verifier   *oidc.IDTokenVerifier
	httpClient *http.Client
}

// NewTokenValidator creates a TokenValidator by performing OIDC discovery
// against the given issuer URL.
func NewTokenValidator(ctx context.Context, issuerURL, clientID string) (*TokenValidator, error) {
	provider, err := oidc.NewProvider(ctx, issuerURL)
	if err != nil {
		return nil, fmt.Errorf("failed OIDC discovery for %s: %w", issuerURL, err)
	}

	verifier := provider.Verifier(&oidc.Config{
		ClientID: clientID,
	})

	return &TokenValidator{
		provider: provider,
		verifier: verifier,
	}, nil
}

// NewTokenValidatorWithBackend creates a TokenValidator that performs OIDC
// discovery against a backend URL while treating issuerURL as the expected
// issuer in tokens. This is needed when Dex is behind a reverse proxy: the
// issuer URL is the external address but discovery must hit the internal backend.
func NewTokenValidatorWithBackend(ctx context.Context, issuerURL, backendURL, clientID string) (*TokenValidator, error) {
	issuerParsed, err := url.Parse(issuerURL)
	if err != nil {
		return nil, fmt.Errorf("parsing issuer URL: %w", err)
	}
	backendParsed, err := url.Parse(backendURL)
	if err != nil {
		return nil, fmt.Errorf("parsing backend URL: %w", err)
	}

	transport := &rewriteTransport{
		base:          http.DefaultTransport,
		issuerScheme:  issuerParsed.Scheme,
		issuerHost:    issuerParsed.Host,
		backendScheme: backendParsed.Scheme,
		backendHost:   backendParsed.Host,
	}
	httpClient := &http.Client{Transport: transport}

	// Tell the OIDC library to accept the issuer URL even though we're
	// hitting a different backend, and to use our custom HTTP client.
	ctx = oidc.InsecureIssuerURLContext(ctx, issuerURL)
	ctx = context.WithValue(ctx, oauth2.HTTPClient, httpClient)

	provider, err := oidc.NewProvider(ctx, issuerURL)
	if err != nil {
		return nil, fmt.Errorf("failed OIDC discovery for %s (backend %s): %w", issuerURL, backendURL, err)
	}

	verifier := provider.Verifier(&oidc.Config{
		ClientID: clientID,
	})

	return &TokenValidator{
		provider:   provider,
		verifier:   verifier,
		httpClient: httpClient,
	}, nil
}

// Provider returns the underlying OIDC provider, useful for obtaining the
// OAuth2 endpoint.
func (v *TokenValidator) Provider() *oidc.Provider {
	return v.provider
}

// HTTPClient returns the HTTP client configured for backend communication,
// or nil if the validator was created without a backend.
func (v *TokenValidator) HTTPClient() *http.Client {
	return v.httpClient
}

// ValidateToken verifies the raw JWT token and extracts claims.
func (v *TokenValidator) ValidateToken(ctx context.Context, rawToken string) (*Claims, error) {
	idToken, err := v.verifier.Verify(ctx, rawToken)
	if err != nil {
		return nil, fmt.Errorf("token verification failed: %w", err)
	}

	var claims Claims
	if err := idToken.Claims(&claims); err != nil {
		return nil, fmt.Errorf("failed to parse token claims: %w", err)
	}

	return &claims, nil
}

// rewriteTransport rewrites requests from the issuer URL to the backend URL
// so that OIDC discovery and token exchange hit the internal Dex instance.
type rewriteTransport struct {
	base          http.RoundTripper
	issuerScheme  string
	issuerHost    string
	backendScheme string
	backendHost   string
}

func (t *rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme == t.issuerScheme && req.URL.Host == t.issuerHost {
		req = req.Clone(req.Context())
		req.URL.Scheme = t.backendScheme
		req.URL.Host = t.backendHost
	}
	return t.base.RoundTrip(req)
}
