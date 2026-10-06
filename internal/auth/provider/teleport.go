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
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
)

const (
	teleportAssertionHeader = "Teleport-Jwt-Assertion"
	teleportHTTPTimeout     = 5 * time.Second
	maxJWKSRedirects        = 10
)

// TeleportConfig holds the values required to verify Teleport app assertions.
type TeleportConfig struct {
	Issuer     string
	Audience   string
	JWKSURL    string
	HTTPClient *http.Client
}

// Teleport verifies identity from the Teleport-Jwt-Assertion header set by
// the Teleport app proxy.
type Teleport struct {
	logger   *slog.Logger
	verifier *oidc.IDTokenVerifier
}

// NewTeleport creates a Teleport provider.
func NewTeleport(cfg TeleportConfig, logger *slog.Logger) (*Teleport, error) {
	issuer := strings.TrimSpace(cfg.Issuer)
	if issuer == "" {
		return nil, errors.New("teleport issuer is required")
	}
	audience := strings.TrimSpace(cfg.Audience)
	if audience == "" {
		return nil, errors.New("teleport audience is required")
	}
	jwksURL := strings.TrimSpace(cfg.JWKSURL)
	if jwksURL == "" {
		jwksURL = "https://" + strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(issuer, "https://"), "http://"), "/") + "/.well-known/jwks.json"
	}
	parsedURL, err := url.Parse(jwksURL)
	if err != nil || parsedURL.Host == "" {
		return nil, fmt.Errorf("invalid teleport JWKS URL %q", jwksURL)
	}
	if err := validateTeleportJWKSURL(parsedURL); err != nil {
		return nil, err
	}
	httpClient := teleportHTTPClient(cfg.HTTPClient)
	keySetContext := oidc.ClientContext(context.Background(), httpClient)
	keySet := oidc.NewRemoteKeySet(keySetContext, jwksURL)
	return &Teleport{
		logger: logger,
		verifier: oidc.NewVerifier(issuer, keySet, &oidc.Config{
			ClientID:             audience,
			SupportedSigningAlgs: []string{oidc.RS256, oidc.ES256},
		}),
	}, nil
}

// nameTeleport identifies the Teleport provider on the profile page.
const nameTeleport = "Teleport"

func (t *Teleport) Authenticate(r *http.Request) (*token.Authentication, bool) {
	raw := r.Header.Get(teleportAssertionHeader)
	if raw == "" {
		return nil, false
	}

	idToken, err := t.verifier.Verify(r.Context(), raw)
	if err != nil {
		t.logger.Warn("teleport jwt validation failed",
			slog.String("error", err.Error()),
			slog.String("path", r.URL.Path),
			slog.String("remote", r.RemoteAddr))
		return nil, true
	}
	if idToken.Subject == "" {
		t.logger.Warn("teleport jwt validation failed",
			slog.String("error", "subject is required"),
			slog.String("path", r.URL.Path),
			slog.String("remote", r.RemoteAddr))
		return nil, true
	}
	var claims teleportClaims
	if err := idToken.Claims(&claims); err != nil {
		t.logger.Warn("teleport jwt claims decoding failed",
			slog.String("error", err.Error()),
			slog.String("path", r.URL.Path),
			slog.String("remote", r.RemoteAddr))
		return nil, true
	}

	t.logger.Debug("teleport auth",
		slog.String("email", idToken.Subject),
		slog.String("path", r.URL.Path))

	// AuthHeader is empty: a NetworkPolicy blocks any non-Teleport path to
	// Remediation Orchestrator in this topology, and the app proxy mints the assertion per
	// request, so the credential cannot be replayed from a standalone client.
	return &token.Authentication{
		Claims: &token.Claims{
			Subject: idToken.Subject,
			Email:   idToken.Subject,
			Name:    firstTraitString(claims.Traits, "name"),
			Groups:  traitStringSlice(claims.Traits, "groups"),
			Roles:   claims.Roles,
		},
		Mechanism: nameTeleport,
		RawToken:  raw,
	}, true
}

type teleportClaims struct {
	Traits map[string]any `json:"traits"`
	Roles  []string       `json:"roles"`
}

func teleportHTTPClient(base *http.Client) *http.Client {
	client := http.Client{Timeout: teleportHTTPTimeout}
	if base != nil {
		client = *base
		if client.Timeout <= 0 {
			client.Timeout = teleportHTTPTimeout
		}
	}
	baseCheckRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := validateTeleportJWKSURL(req.URL); err != nil {
			return err
		}
		if baseCheckRedirect != nil {
			return baseCheckRedirect(req, via)
		}
		if len(via) >= maxJWKSRedirects {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &client
}

func validateTeleportJWKSURL(parsedURL *url.URL) error {
	if parsedURL.Host == "" {
		return errors.New("teleport JWKS URL must include a host")
	}
	if parsedURL.Scheme == "https" {
		return nil
	}
	if parsedURL.Scheme == "http" && isLoopbackHost(parsedURL.Hostname()) {
		return nil
	}
	return errors.New("teleport JWKS URL must use HTTPS")
}

func isLoopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func firstTraitString(traits map[string]any, key string) string {
	values := traitStringSlice(traits, key)
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func traitStringSlice(traits map[string]any, key string) []string {
	if traits == nil {
		return nil
	}
	raw, ok := traits[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
