// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"
)

// TemporalSpanStarter clamps end times for all Temporal spans to prevent negative
// durations from clock skew. RunWorkflow spans start separate traces linked to
// their callers. The persisted caller context keeps each workflow trace stable
// across worker restarts and evictions; SetupOTelSDK installs the required ID generator.
func TemporalSpanStarter(ctx context.Context, t trace.Tracer, name string, opts ...trace.SpanStartOption) trace.Span {
	if strings.HasPrefix(name, "RunWorkflow:") {
		if parent := trace.SpanContextFromContext(ctx); parent.IsValid() {
			ctx = context.WithValue(ctx, workflowTraceIDKey{}, detachedTraceID(parent))
			opts = append(opts, trace.WithLinks(trace.Link{SpanContext: parent}))
		}
		opts = append(opts, trace.WithNewRoot())
	}
	startCfg := trace.NewSpanStartConfig(opts...)
	start := startCfg.Timestamp()
	if start.IsZero() {
		start = time.Now()
		opts = append(opts, trace.WithTimestamp(start))
	}
	_, span := t.Start(ctx, name, opts...)
	return clampedSpan{Span: span, start: start}
}

func detachedTraceID(caller trace.SpanContext) trace.TraceID {
	callerTraceID := caller.TraceID()
	callerSpanID := caller.SpanID()
	sum := sha256.Sum256(append(callerTraceID[:], callerSpanID[:]...))
	return trace.TraceID(sum[:16])
}

type workflowTraceIDKey struct{}

// workflowIDGenerator assigns the detached trace ID without inventing a parent,
// so trace backends recognize a real root. Span IDs remain random: Temporal may
// export multiple workflow spans during reconstruction and cache eviction.
type workflowIDGenerator struct{}

func (g workflowIDGenerator) NewIDs(ctx context.Context) (trace.TraceID, trace.SpanID) {
	id, _ := ctx.Value(workflowTraceIDKey{}).(trace.TraceID)
	for !id.IsValid() {
		_, _ = rand.Read(id[:])
	}
	return id, g.NewSpanID(ctx, id)
}

func (workflowIDGenerator) NewSpanID(context.Context, trace.TraceID) trace.SpanID {
	var id trace.SpanID
	for !id.IsValid() {
		_, _ = rand.Read(id[:])
	}
	return id
}

// clampedSpan prevents clock skew between Temporal's start timestamp and the
// worker's end timestamp from producing a negative duration, which unsigned
// duration consumers can interpret as an enormous positive value.
type clampedSpan struct {
	trace.Span
	start time.Time
}

func (s clampedSpan) End(options ...trace.SpanEndOption) {
	endCfg := trace.NewSpanEndConfig(options...)
	end := endCfg.Timestamp()
	if end.IsZero() {
		end = time.Now()
	}
	if end.Before(s.start) {
		end = s.start
	}
	s.Span.End(append(options, trace.WithTimestamp(end))...)
}
