// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package auth

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
)

// ClaimsFromContext retrieves the Claims stored in the context by the auth
// middleware. Returns nil if no claims are present.
func ClaimsFromContext(ctx context.Context) *Claims {
	return token.ClaimsFromContext(ctx)
}

// UserIDFromContext returns the authenticated user's email from claims
// in the context. Returns empty string if no claims are present.
func UserIDFromContext(ctx context.Context) string {
	return token.UserIDFromContext(ctx)
}

// RequireLogin returns middleware that enforces authentication for non-public
// paths. Browser requests (Accept contains text/html) are redirected to loginPath;
// other requests receive 401.
func RequireLogin(loginPath string, publicPrefixes []string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, prefix := range publicPrefixes {
				if strings.HasPrefix(r.URL.Path, prefix) {
					next.ServeHTTP(w, r)
					return
				}
			}

			if token.ClaimsFromContext(r.Context()) != nil {
				next.ServeHTTP(w, r)
				return
			}

			if strings.Contains(r.Header.Get("Accept"), "text/html") {
				target := loginPath + "?return_url=" + url.QueryEscape(r.URL.RequestURI())
				http.Redirect(w, r, target, http.StatusFound)
				return
			}

			http.Error(w, "Unauthorized", http.StatusUnauthorized)
		})
	}
}

// Middleware returns HTTP middleware that runs the authenticator and injects
// Claims into the request context when authentication succeeds.
func Middleware(a token.Authenticator) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if authn := a.Authenticate(r); authn != nil {
				ctx := token.ContextWithAuthentication(r.Context(), authn)
				if userID := token.UserIDFromContext(ctx); userID != "" {
					ctx = identity.WithIdentity(ctx, identity.ForUser(userID, ""))
				}
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
