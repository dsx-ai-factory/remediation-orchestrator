// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package routertest provides test helpers for setting up HTTP request context.
package routertest

import (
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/staticurl"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/theme"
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
