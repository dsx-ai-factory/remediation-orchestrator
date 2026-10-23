// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"log/slog"
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
)

// OIDC reads bearer tokens after a trusted ingress proxy has validated them.
// It must only be enabled when that proxy is Remediation Orchestrator's sole ingress.
type OIDC struct {
	logger *slog.Logger
}

// NewOIDC creates a provider for bearer tokens validated by the ingress proxy.
func NewOIDC(logger *slog.Logger) *OIDC {
	return &OIDC{logger: logger}
}

// nameOIDCBearer distinguishes upstream bearer authentication from an OIDC
// browser session on the profile page.
const nameOIDCBearer = "OIDC Bearer"

func (o *OIDC) Authenticate(r *http.Request) (*token.Authentication, bool) {
	if r.Header.Get("Authorization") == "" {
		return nil, false
	}

	rawToken := extractBearerToken(r)
	if rawToken != "" {
		if claims := claimsFromUnverifiedJWT(rawToken); claims != nil {
			return &token.Authentication{
				Claims:     claims,
				Mechanism:  nameOIDCBearer,
				RawToken:   rawToken,
				AuthHeader: "Authorization: Bearer " + rawToken,
			}, true
		}
	}

	o.logger.Warn("OIDC bearer authentication failed", slog.String("path", r.URL.Path))
	return nil, true
}
