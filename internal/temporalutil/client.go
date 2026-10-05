// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalutil

import (
	"context"
	"net/http"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
)

type (
	temporalClientKey  struct{}
	temporalRuntimeKey struct{}
)

// TemporalRuntimeContext carries Temporal dependencies attached to an HTTP
// request context.
type TemporalRuntimeContext struct {
	Client    client.Client
	TaskQueue string
	Namespace string
}

// WithClient returns a new context with the given Temporal client stored as a value.
func WithClient(ctx context.Context, c client.Client) context.Context {
	return context.WithValue(ctx, temporalClientKey{}, c)
}

// ClientFromContext retrieves the Temporal client from the context.
// It checks for a client injected via TemporalRuntimeContext first, then
// WithClient, then falls back to the activity context client.
// Returns nil if no client is found.
func ClientFromContext(ctx context.Context) client.Client {
	if rtc, ok := TemporalRuntimeContextFromContext(ctx); ok && rtc.Client != nil {
		return rtc.Client
	}
	if c, ok := ctx.Value(temporalClientKey{}).(client.Client); ok && c != nil {
		return c
	}
	if activity.IsActivity(ctx) {
		return activity.GetClient(ctx)
	}
	return nil
}

// WithTemporalRuntimeContext returns a new context with Temporal runtime
// dependencies stored as a single value.
func WithTemporalRuntimeContext(ctx context.Context, rtc TemporalRuntimeContext) context.Context {
	return context.WithValue(ctx, temporalRuntimeKey{}, rtc)
}

// TemporalRuntimeContextFromContext retrieves Temporal runtime dependencies
// attached to the context.
func TemporalRuntimeContextFromContext(ctx context.Context) (TemporalRuntimeContext, bool) {
	rtc, ok := ctx.Value(temporalRuntimeKey{}).(TemporalRuntimeContext)
	return rtc, ok
}

// WorkflowDispatchContextFromContext retrieves the Temporal runtime dependencies
// required to start workflows from an HTTP request.
func WorkflowDispatchContextFromContext(ctx context.Context) (TemporalRuntimeContext, bool) {
	rtc, ok := TemporalRuntimeContextFromContext(ctx)
	return rtc, ok && rtc.Client != nil && rtc.TaskQueue != ""
}

// WithTemporalRuntimeMiddleware wraps an http.Handler to inject Temporal runtime
// dependencies into every request's context.
func WithTemporalRuntimeMiddleware(c client.Client, taskQueue string, namespace string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := WithTemporalRuntimeContext(r.Context(), TemporalRuntimeContext{
			Client:    c,
			TaskQueue: taskQueue,
			Namespace: namespace,
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
