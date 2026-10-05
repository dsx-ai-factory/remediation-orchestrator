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
	"log/slog"
	"net/http"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
)

// Dex validates Bearer tokens against a Dex OIDC provider.
type Dex struct {
	issuer            string
	validator         *token.TokenValidator
	logger            *slog.Logger
	routeNonDexToOIDC bool
}

// NewDex creates a Dex provider from an initialized TokenValidator.
func NewDex(issuer string, validator *token.TokenValidator, logger *slog.Logger, routeNonDexToOIDC bool) *Dex {
	return &Dex{
		issuer:            issuer,
		validator:         validator,
		logger:            logger,
		routeNonDexToOIDC: routeNonDexToOIDC,
	}
}

// nameDex identifies the Dex bearer-token provider on the profile page.
const nameDex = "Dex"

func (d *Dex) Authenticate(r *http.Request) (*token.Authentication, bool) {
	bearerToken := extractBearerToken(r)
	if bearerToken == "" {
		return nil, false
	}
	// The unverified issuer only selects the provider. Dex still verifies every
	// token that claims its issuer.
	if d.routeNonDexToOIDC && issuerFromUnverifiedJWT(bearerToken) != d.issuer {
		d.logger.Debug("bearer token is not issued by Dex; trying OIDC provider next",
			slog.String("path", r.URL.Path))
		return nil, false
	}

	claims, err := d.validator.ValidateToken(r.Context(), bearerToken)
	if err != nil {
		d.logger.Warn("dex token validation failed",
			slog.String("error", err.Error()),
			slog.String("path", r.URL.Path))
		if d.routeNonDexToOIDC {
			return nil, true
		}
		return nil, false
	}
	return &token.Authentication{
		Claims:     claims,
		Mechanism:  nameDex,
		RawToken:   bearerToken,
		AuthHeader: "Authorization: Bearer " + bearerToken,
	}, true
}

func extractBearerToken(r *http.Request) string {
	scheme, credentials, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return credentials
}
