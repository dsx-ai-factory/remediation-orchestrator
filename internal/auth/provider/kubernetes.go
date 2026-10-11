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
	"strings"
	"time"

	"k8s.io/apiserver/pkg/authentication/authenticator"
	"k8s.io/apiserver/pkg/authentication/serviceaccount"
	"k8s.io/apiserver/plugin/pkg/authenticator/token/webhook"
	authenticationclient "k8s.io/client-go/kubernetes/typed/authentication/v1"
	"k8s.io/client-go/rest"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
)

// KubernetesConfig configures ServiceAccount token validation against a Kubernetes API.
type KubernetesConfig struct {
	// Issuer selects Kubernetes bearer tokens without intercepting other providers.
	Issuer string
	// Audience must match the audience requested by the caller's projected token.
	Audience string
	// ReviewTimeout bounds validation, including upstream retries.
	ReviewTimeout time.Duration
	// Client overrides the default in-cluster client, including in tests.
	Client authenticationclient.AuthenticationV1Interface
}

// Kubernetes authenticates ServiceAccounts; tenant RBAC determines permissions.
type Kubernetes struct {
	config   KubernetesConfig
	verifier authenticator.Token
	logger   *slog.Logger
}

// Validate requires explicit issuer and audience settings to avoid implicit
// trust defaults, and a positive timeout to bound TokenReview requests.
func (cfg KubernetesConfig) Validate() error {
	if strings.TrimSpace(cfg.Issuer) == "" {
		return errors.New("kubernetes token issuer is required")
	}
	if strings.TrimSpace(cfg.Audience) == "" {
		return errors.New("kubernetes token audience is required")
	}
	if cfg.ReviewTimeout <= 0 {
		return errors.New("kubernetes token review timeout must be positive")
	}
	return nil
}

// NewKubernetes uses the upstream authenticator to delegate token verification
// and audience checks to Kubernetes rather than implementing JWT validation locally.
// Without an explicit client, Maestro's ServiceAccount must be able to create TokenReviews.
func NewKubernetes(cfg KubernetesConfig, logger *slog.Logger) (*Kubernetes, error) {
	cfg.Issuer = strings.TrimSpace(cfg.Issuer)
	cfg.Audience = strings.TrimSpace(cfg.Audience)
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	client := cfg.Client
	if client == nil {
		clusterConfig, err := rest.InClusterConfig()
		if err != nil {
			return nil, fmt.Errorf("load in-cluster kubernetes credentials: %w", err)
		}
		client, err = authenticationclient.NewForConfig(clusterConfig)
		if err != nil {
			return nil, fmt.Errorf("create kubernetes authentication client: %w", err)
		}
	}

	verifier, err := webhook.NewFromInterface(
		client,
		// Reject responses that do not explicitly confirm the requested audience.
		nil,
		*webhook.DefaultRetryBackoff(),
		cfg.ReviewTimeout,
		// The upstream authenticator requires callbacks even when metrics are unused.
		webhook.AuthenticatorMetrics{
			RecordRequestTotal:   func(context.Context, string) {},
			RecordRequestLatency: func(context.Context, string, float64) {},
		},
	)
	if err != nil {
		return nil, fmt.Errorf("create kubernetes token verifier: %w", err)
	}
	return &Kubernetes{config: cfg, verifier: verifier, logger: logger}, nil
}

// Authenticate delegates credential verification to Kubernetes and translates the identity for Maestro.
func (k *Kubernetes) Authenticate(r *http.Request) (*token.Authentication, bool) {
	rawToken := extractBearerToken(r)
	if rawToken == "" {
		return nil, false
	}
	// The unverified issuer only selects the provider; TokenReview verifies the credential.
	if issuerFromUnverifiedJWT(rawToken) != k.config.Issuer {
		return nil, false
	}

	ctx := authenticator.WithAudiences(r.Context(), authenticator.Audiences{k.config.Audience})
	result, authenticated, err := k.verifier.AuthenticateToken(ctx, rawToken)
	if err != nil {
		k.logger.Warn("kubernetes token validation failed", slog.Any("error", err))
		return nil, true
	}
	if !authenticated {
		return nil, true
	}
	username := result.User.GetName()
	if _, _, usernameErr := serviceaccount.SplitUsername(username); usernameErr != nil {
		return nil, true
	}

	principal := "kubernetes:" + username
	return &token.Authentication{
		Claims: &token.Claims{
			Subject: principal,
			// Maestro uses Email as its audit identity, including for non-human callers.
			Email: principal,
			// Reuse configurable client mappings without granting a provider-specific role.
			AuthorizedParty: principal,
		},
		Mechanism: "Kubernetes ServiceAccount",
	}, true
}
