// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/dex"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/oidclogin"
	authprovider "github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/provider"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/session"
)

// Config holds settings for the auth system.
type Config struct {
	RedirectURL             string // OAuth2 callback URL; must match Dex staticClients redirectURIs
	DexBackendURL           string
	DexIssuerURL            string
	DexClientID             string
	DexClientSecret         string
	DexGRPCAddr             string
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
	TrustedJWTIssuers       string // JSON array of {issuer, audience, jwksUrl}; required by NVProxy and OIDC
	RequireUIAuth           bool   // when true (and DexBackendURL is set), unauthenticated requests redirect to login
}

// Authenticates reports whether Setup builds a provider chain that can
// identify anyone, without building it, so startup can check it first.
func (cfg *Config) Authenticates() bool {
	return cfg.providerConfig(nil).Authenticates()
}

func (cfg *Config) providerConfig(sessions session.Store) authprovider.Config {
	return authprovider.Config{
		DexIssuerURL:            cfg.DexIssuerURL,
		DexBackendURL:           cfg.DexBackendURL,
		DexClientID:             cfg.DexClientID,
		SessionStore:            sessions,
		DisableNVProxy:          cfg.DisableNVProxy,
		EnableOIDC:              cfg.EnableOIDC,
		EnableTeleport:          cfg.EnableTeleport,
		EnableKubernetes:        cfg.EnableKubernetes,
		KubernetesIssuer:        cfg.KubernetesIssuer,
		KubernetesAudience:      cfg.KubernetesAudience,
		KubernetesReviewTimeout: cfg.KubernetesReviewTimeout,
		TeleportIssuer:          cfg.TeleportIssuer,
		TeleportAudience:        cfg.TeleportAudience,
		TeleportJWKSURL:         cfg.TeleportJWKSURL,
		TrustedJWTIssuers:       cfg.TrustedJWTIssuers,
	}
}

// System holds the auth chain and session cleanup lifecycle.
type System struct {
	chain        authprovider.Chain
	requireLogin bool
	cancel       context.CancelFunc
	done         chan struct{}
}

// Middleware returns HTTP middleware that runs the auth chain.
func (s *System) Middleware() func(http.Handler) http.Handler {
	return Middleware(s.chain)
}

// RequireLoginMiddleware returns middleware that redirects unauthenticated
// browser requests to the login page. Returns an identity middleware when
// login enforcement is disabled.
func (s *System) RequireLoginMiddleware() func(http.Handler) http.Handler {
	if !s.requireLogin {
		return func(next http.Handler) http.Handler { return next }
	}
	return RequireLogin("/login", []string{"/login", "/auth/", "/static/", "/metrics", authz.TemporalWebAuthorizationPath})
}

// RunCleanup runs the session cleanup loop. It blocks until the context
// passed to Setup is cancelled or StopCleanup is called.
func (s *System) RunCleanup() error {
	<-s.done
	return nil
}

// StopCleanup stops the session cleanup loop.
func (s *System) StopCleanup(error) {
	s.cancel()
}

// Setup wires up the complete auth system: provider chain, browser login
// routes, and session cleanup.
func Setup(ctx context.Context, cfg Config, sessions session.Store, mux *http.ServeMux, logger *slog.Logger) (*System, error) {
	sys := &System{
		requireLogin: cfg.RequireUIAuth && cfg.DexBackendURL != "",
	}

	chainCfg := cfg.providerConfig(sessions)
	chain, err := authprovider.NewChain(ctx, chainCfg, logger)
	if err != nil {
		return nil, err
	}
	sys.chain = chain

	if cfg.DexBackendURL != "" {
		backendURL, parseErr := url.Parse(cfg.DexBackendURL)
		if parseErr != nil {
			return nil, fmt.Errorf("parsing dex backend URL: %w", parseErr)
		}
		mux.Handle("/auth/dex/", oidclogin.NewDexProxy(backendURL, "/login"))

		var connClient *dex.ConnectorClient
		if cfg.DexGRPCAddr != "" {
			connClient, err = dex.NewConnectorClient(ctx, cfg.DexGRPCAddr)
			if err != nil {
				return nil, fmt.Errorf("creating dex connector client: %w", err)
			}
		}

		handler, handlerErr := oidclogin.New(ctx, oidclogin.Config{
			IssuerURL:    cfg.DexIssuerURL,
			BackendURL:   cfg.DexBackendURL,
			ClientID:     cfg.DexClientID,
			ClientSecret: cfg.DexClientSecret,
			RedirectURL:  cfg.RedirectURL,
			LoginPath:    "/login",
			Sessions:     sessions,
			ConnClient:   connClient,
			Logger:       logger,
		})
		if handlerErr != nil {
			return nil, fmt.Errorf("creating oidc login handler: %w", handlerErr)
		}
		handler.RegisterRoutes(mux)
		logger.Info("browser login enabled",
			slog.String("backend", cfg.DexBackendURL))
	}

	cleanupCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	sys.cancel = cancel
	sys.done = done

	if sessions != nil {
		go func() {
			defer close(done)
			ticker := time.NewTicker(15 * time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-cleanupCtx.Done():
					return
				case <-ticker.C:
					n, delErr := sessions.DeleteExpired(cleanupCtx)
					if delErr != nil {
						logger.Warn("session cleanup failed", slog.Any("error", delErr))
					} else if n > 0 {
						logger.Info("cleaned up expired sessions", slog.Int64("count", n))
					}
				}
			}
		}()
	} else {
		go func() {
			defer close(done)
			<-cleanupCtx.Done()
		}()
	}

	return sys, nil
}
