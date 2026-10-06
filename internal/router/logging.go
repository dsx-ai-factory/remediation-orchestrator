// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package router

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

type loggerKey struct{}

// NewLoggerContext returns a new context with the given logger injected.
func NewLoggerContext(parent context.Context, logger *slog.Logger) context.Context {
	return context.WithValue(parent, loggerKey{}, logger)
}

// LoggerFromContext retrieves the logger from the context, returning nil if not present.
func LoggerFromContext(ctx context.Context) *slog.Logger {
	val := ctx.Value(loggerKey{})
	if val == nil {
		return nil
	}
	return val.(*slog.Logger)
}

// WithRequestLogger wraps an http.Handler with a request-scoped logger.
// The logger is enriched with tenant context tags when available.
func WithRequestLogger(baseLogger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logger := baseLogger

		// Add tenant tags if present
		tc := tenant.FromContext(r.Context())
		if tc != nil && tc.TenantID != "" {
			logger = logger.With(
				"tenant_id", tc.TenantID,
				"tenant_datacenter", tc.Datacenter,
				"tenant_csp", tc.CSP,
			)
		}

		// Store logger in context for handlers to use
		ctx := NewLoggerContext(r.Context(), logger)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
