// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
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
