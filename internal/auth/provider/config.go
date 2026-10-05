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
	"fmt"
	"log/slog"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
)

// Config holds the configuration for constructing a provider chain.
type Config struct {
	DexIssuerURL     string
	DexBackendURL    string
	DexClientID      string
	SessionStore     SessionLookup
	DisableNVProxy   bool
	EnableOIDC       bool
	EnableTeleport   bool
	TeleportIssuer   string
	TeleportAudience string
	TeleportJWKSURL  string
}

// NewChain builds a provider chain from the configuration. When DexIssuerURL
// is set, Dex bearer-token validation is enabled. When a SessionStore is also
// provided, session-cookie authentication is prepended before Dex. The
// upstream-validated OIDC provider is appended after Dex when EnableOIDC
// is true. The Teleport provider follows when EnableTeleport is true. NVProxy
// is appended unless DisableNVProxy is true.
func NewChain(ctx context.Context, cfg Config, logger *slog.Logger) (Chain, error) {
	chain := Chain{}

	if cfg.DexIssuerURL != "" {
		var validator *token.TokenValidator
		var err error
		if cfg.DexBackendURL != "" {
			validator, err = token.NewTokenValidatorWithBackend(ctx, cfg.DexIssuerURL, cfg.DexBackendURL, cfg.DexClientID)
		} else {
			validator, err = token.NewTokenValidator(ctx, cfg.DexIssuerURL, cfg.DexClientID)
		}
		if err != nil {
			return nil, fmt.Errorf("failed to initialize dex token validator: %w", err)
		}

		if cfg.SessionStore != nil {
			chain = append(chain, NewSession(cfg.SessionStore, validator, logger))
		}
		chain = append(chain, NewDex(cfg.DexIssuerURL, validator, logger, cfg.EnableOIDC))
		logger.Info("dex auth provider enabled", slog.String("issuer", cfg.DexIssuerURL))
	}

	if cfg.EnableOIDC {
		chain = append(chain, NewOIDC(logger))
		logger.Info("OIDC auth provider enabled")
	}

	if cfg.EnableTeleport {
		teleport, err := NewTeleport(TeleportConfig{
			Issuer:   cfg.TeleportIssuer,
			Audience: cfg.TeleportAudience,
			JWKSURL:  cfg.TeleportJWKSURL,
		}, logger)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize Teleport token validator: %w", err)
		}
		chain = append(chain, teleport)
		logger.Info("teleport auth provider enabled", slog.String("issuer", cfg.TeleportIssuer))
	}

	if !cfg.DisableNVProxy {
		chain = append(chain, NVProxy{})
	}
	return chain, nil
}
