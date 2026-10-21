// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package telemetry

import (
	"context"

	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/stats"
)

// NewChildSpanOnlyHandler wraps a gRPC client stats.Handler so OTEL trace
// spans are only recorded when the context already has a parent span. RPCs from
// background goroutines are skipped.
//
// `renameSpan` optionally sets the display name of emitted spans, given the
// fully qualified method name. By default, span names are prefixed with the
// full gRPC package name, which can make Grafana traces look messy. The proper
// gRPC service name is still available in the `rpc.service` attribute. Pass
// `nil` to skip renaming.
func NewChildSpanOnlyHandler(inner stats.Handler, renameSpan func(method string) string) stats.Handler {
	return &childSpanOnlyHandler{Handler: inner, renameSpan: renameSpan}
}

type childSpanOnlyHandler struct {
	stats.Handler
	renameSpan func(string) string
}

// TagRPC overrides the embedded handler's TagRPC to skip span creation when
// there is no parent trace in the context. When TagRPC doesn't put a span into
// the context the rest of the Handler interface functions are no-ops.
func (h *childSpanOnlyHandler) TagRPC(ctx context.Context, info *stats.RPCTagInfo) context.Context {
	if !trace.SpanContextFromContext(ctx).IsValid() {
		// There is no parent trace, so don't call inner.TagRPC, which would
		// otherwise create a root span and start the trace.
		return ctx
	}
	ctx = h.Handler.TagRPC(ctx, info)
	if h.renameSpan != nil {
		if span := trace.SpanFromContext(ctx); span.IsRecording() {
			span.SetName(h.renameSpan(info.FullMethodName))
		}
	}
	return ctx
}
