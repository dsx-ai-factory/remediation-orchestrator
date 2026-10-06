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
	"log/slog"
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/session"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
)

// SessionLookup is the subset of session.Store needed by the provider.
type SessionLookup interface {
	Lookup(ctx context.Context, sessionID string) (rawToken string, err error)
}

// tokenValidator is the subset of token.TokenValidator needed by the provider.
type tokenValidator interface {
	ValidateToken(ctx context.Context, rawToken string) (*token.Claims, error)
}

// Session authenticates requests by reading a session cookie, looking up the
// stored raw token, and validating it through the OIDC token validator.
type Session struct {
	store     SessionLookup
	validator tokenValidator
	logger    *slog.Logger
}

func NewSession(store SessionLookup, validator tokenValidator, logger *slog.Logger) *Session {
	return &Session{store: store, validator: validator, logger: logger}
}

// NameOIDC identifies the browser OIDC session provider. It is exported because
// the profile page keys its "Log Out" affordance off this mechanism.
const NameOIDC = "OIDC"

func (s *Session) Authenticate(r *http.Request) (*token.Authentication, bool) {
	cookie, err := r.Cookie(session.CookieName)
	if err != nil || cookie.Value == "" {
		return nil, false
	}

	rawToken, err := s.store.Lookup(r.Context(), cookie.Value)
	if err != nil {
		return nil, false
	}

	claims, err := s.validator.ValidateToken(r.Context(), rawToken)
	if err != nil {
		s.logger.Warn("session token validation failed",
			slog.String("error", err.Error()),
			slog.String("path", r.URL.Path))
		return nil, false
	}
	return &token.Authentication{
		Claims:     claims,
		Mechanism:  NameOIDC,
		RawToken:   rawToken,
		AuthHeader: "Authorization: Bearer " + rawToken,
	}, true
}
