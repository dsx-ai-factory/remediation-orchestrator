// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/staticfiles"
)

var (
	dexIssuer    = envOr("DEX_ISSUER_URL", "http://localhost:6787/auth/dex")
	dexBackend   = envOr("DEX_BACKEND_URL", "http://localhost:5556")
	clientID     = envOr("DEX_CLIENT_ID", "maestro")
	clientSecret = envOr("DEX_CLIENT_SECRET", "maestro-local-secret")
	listenAddr   = envOr("LISTEN_ADDR", ":6787")
	dexGRPCAddr  = envOr("DEX_GRPC_ADDR", "127.0.0.1:5557")
)

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx := context.Background()

	mux := http.NewServeMux()

	// Static assets
	mux.HandleFunc("GET /static/{file...}", staticfiles.Serve)

	// Start the server first so the Dex proxy is available for OIDC discovery.
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		logger.Error("failed to listen", slog.String("addr", listenAddr), slog.Any("error", err))
		os.Exit(1)
	}

	authSys, err := auth.Setup(ctx, auth.Config{
		RedirectURL:     "http://localhost" + listenAddr + "/auth/callback",
		DexIssuerURL:    dexIssuer,
		DexBackendURL:   dexBackend,
		DexClientID:     clientID,
		DexClientSecret: clientSecret,
		DexGRPCAddr:     dexGRPCAddr,
		DisableNVProxy:  true,
	}, newMemStore(), mux, logger)
	if err != nil {
		logger.Error("auth setup failed", slog.Any("error", err))
		os.Exit(1)
	}

	roleMapping := rbac.NewRoleMapping().
		Add("admins", rbac.RoleAdmin).
		Add("maintainers", rbac.RoleMaintainer).
		Add("operators", rbac.RoleOperator).
		Add("viewers", rbac.RoleViewer)

	// Root page: show claims if authenticated, redirect to login if not.
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		claims := auth.ClaimsFromContext(r.Context())
		if claims == nil {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		role := roleMapping.ResolveRole(claims)
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<!DOCTYPE html>
<html><head><title>Auth Example</title></head><body>
<h1>Authenticated</h1>
<h2>Claims</h2>
<pre>%s</pre>
<h2>Resolved Role: %s</h2>
<p><a href="/admin">Try /admin endpoint</a> | <a href="/auth/logout">Logout</a></p>
</body></html>`, mustJSON(claims), role.Name)
	})

	// Demo route: RBAC-protected endpoint
	mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		claims := auth.ClaimsFromContext(r.Context())
		if claims == nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !rbac.HasScope(claims, rbac.ScopeWorkflowAdmin, roleMapping) {
			role := roleMapping.ResolveRole(claims)
			http.Error(w, fmt.Sprintf("forbidden: role %q lacks scope %s", role.Name, rbac.ScopeWorkflowAdmin), http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"message": "admin access granted",
			"user":    claims.Email,
			"role":    roleMapping.ResolveRole(claims).Name,
		})
	})

	handler := authSys.Middleware()(mux)

	logger.Info("auth example server starting",
		slog.String("addr", listenAddr),
		slog.String("dex_issuer", dexIssuer),
		slog.String("dex_backend", dexBackend))
	logger.Info("open http://localhost" + listenAddr + "/login in your browser")

	go authSys.RunCleanup()
	http.Serve(listener, handler)
}

func mustJSON(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}
