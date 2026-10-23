// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package routertest provides test helpers for setting up HTTP request context.
package routertest

import (
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/staticurl"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/theme"
)

// WithContext wraps an http.Handler with minimal request context for testing.
func WithContext(datacenter, envColor string, provider staticurl.Provider, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		ctx = staticurl.NewContext(ctx, provider)
		ctx = theme.NewContext(ctx, &theme.ThemeContext{ColorScheme: theme.ColorSchemeLight})
		ctx = tenant.NewContext(ctx, &tenant.TenantContext{
			Datacenter: datacenter,
			EnvColor:   envColor,
		})

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
