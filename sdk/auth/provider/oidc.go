// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"log/slog"
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
)

// oidcBearer reads identity from bearer tokens after verifying them against the
// trusted issuers.
type oidcBearer struct {
	issuers trustedIssuers
	logger  *slog.Logger
}

// newOIDCBearer creates a provider for bearer tokens issued by a trusted issuer.
func newOIDCBearer(issuers trustedIssuers, logger *slog.Logger) *oidcBearer {
	return &oidcBearer{issuers: issuers, logger: logger}
}

// nameOIDCBearer distinguishes upstream bearer authentication from an OIDC
// browser session on the profile page.
const nameOIDCBearer = "OIDC Bearer"

func (o *oidcBearer) Authenticate(r *http.Request) (*token.Authentication, bool) {
	if r.Header.Get("Authorization") == "" {
		return nil, false
	}

	rawToken := extractBearerToken(r)
	if rawToken == "" {
		o.logger.Warn("OIDC bearer authentication failed", slog.String("path", r.URL.Path))
		return nil, true
	}
	claims, err := o.issuers.verify(r.Context(), rawToken)
	if err != nil {
		o.logger.Warn("OIDC bearer authentication failed",
			slog.String("error", err.Error()),
			slog.String("path", r.URL.Path))
		return nil, true
	}
	return &token.Authentication{
		Claims:     claims,
		Mechanism:  nameOIDCBearer,
		RawToken:   rawToken,
		AuthHeader: "Authorization: Bearer " + rawToken,
	}, true
}
