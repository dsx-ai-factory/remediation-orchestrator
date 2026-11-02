// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
)

const teleportAssertionHeader = "Teleport-Jwt-Assertion"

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
	verifier, err := newJWTVerifier(issuer, audience, jwksURL, cfg.HTTPClient)
	if err != nil {
		return nil, err
	}
	return &Teleport{logger: logger, verifier: verifier}, nil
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
