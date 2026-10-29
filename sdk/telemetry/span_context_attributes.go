// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/trace"
)

type contextAttributesSpanProcessor struct {
	attrs ExtractAttrs
}

func (p contextAttributesSpanProcessor) OnStart(ctx context.Context, span trace.ReadWriteSpan) {
	attrs := p.attrs(ctx)
	if len(attrs) == 0 {
		return
	}
	explicit := attribute.NewSet(span.Attributes()...)
	for _, attr := range attrs {
		// Attributes supplied at span creation take precedence over context attributes.
		if !explicit.HasValue(attr.Key) {
			span.SetAttributes(attr)
		}
	}
}

func (contextAttributesSpanProcessor) OnEnd(trace.ReadOnlySpan) {}

func (contextAttributesSpanProcessor) Shutdown(context.Context) error { return nil }

func (contextAttributesSpanProcessor) ForceFlush(context.Context) error { return nil }
