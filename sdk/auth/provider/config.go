// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
)

// Config holds the configuration for constructing a provider chain.
type Config struct {
	DexIssuerURL            string
	DexBackendURL           string
	DexClientID             string
	SessionStore            SessionLookup
	DisableNVProxy          bool
	EnableOIDC              bool
	EnableTeleport          bool
	EnableKubernetes        bool
	KubernetesIssuer        string
	KubernetesAudience      string
	KubernetesReviewTimeout time.Duration
	TeleportIssuer          string
	TeleportAudience        string
	TeleportJWKSURL         string
	TrustedJWTIssuers       string
}

func (cfg Config) Validate() error {
	if cfg.EnableKubernetes {
		if !cfg.DisableNVProxy {
			return fmt.Errorf("kubernetes authentication requires NVProxy authentication to be disabled")
		}
		if cfg.EnableOIDC {
			return fmt.Errorf("kubernetes authentication cannot be combined with OIDC bearer authentication")
		}
	}
	return nil
}

// Authenticates reports whether NewChain adds at least one provider. It lists
// the same switches NewChain reads, so a new provider belongs in both.
func (cfg Config) Authenticates() bool {
	return cfg.EnableKubernetes || cfg.DexIssuerURL != "" || cfg.EnableOIDC || cfg.EnableTeleport || !cfg.DisableNVProxy
}

// NewChain builds a provider chain from the configuration. When enabled, Kubernetes
// bearer authentication comes first so rejected ServiceAccount tokens cannot fall
// through to another provider. When DexIssuerURL is set, Dex bearer-token
// validation is enabled. When a SessionStore is also
// provided, session-cookie authentication is prepended before Dex. The
// OIDC bearer provider is appended after Dex when EnableOIDC
// is true. The Teleport provider follows when EnableTeleport is true. NVProxy
// is appended unless DisableNVProxy is true. OIDC and NVProxy accept only
// tokens that verify against TrustedJWTIssuers.
func NewChain(ctx context.Context, cfg Config, logger *slog.Logger) (Chain, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	var issuers trustedIssuers
	if cfg.EnableOIDC || !cfg.DisableNVProxy {
		var err error
		issuers, err = newTrustedIssuers(cfg.TrustedJWTIssuers)
		if err != nil {
			return nil, fmt.Errorf("initialize trusted JWT issuers: %w", err)
		}
	}

	chain := Chain{}
	if cfg.EnableKubernetes {
		kubernetes, err := NewKubernetes(KubernetesConfig{
			Issuer:        cfg.KubernetesIssuer,
			Audience:      cfg.KubernetesAudience,
			ReviewTimeout: cfg.KubernetesReviewTimeout,
		}, logger)
		if err != nil {
			return nil, fmt.Errorf("initialize kubernetes authentication: %w", err)
		}
		chain = append(chain, kubernetes)
		logger.Info("kubernetes auth provider enabled", slog.String("issuer", cfg.KubernetesIssuer))
	}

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
		chain = append(chain, newOIDCBearer(issuers, logger))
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
		chain = append(chain, nvProxy{issuers: issuers, logger: logger})
	}
	return chain, nil
}
