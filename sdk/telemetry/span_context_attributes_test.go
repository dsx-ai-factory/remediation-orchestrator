// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"context"
	"maps"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestSpanContextAttributes(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(exporter),
		sdktrace.WithSpanProcessor(contextAttributesSpanProcessor{attrs: testTenantAttributes}),
	)
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	tracer := provider.Tracer("test")
	tenantCtx := context.WithValue(context.Background(), testTenantKey{}, "tenant-a")
	parentCtx, parent := tracer.Start(tenantCtx, "parent")
	otherTenantCtx := context.WithValue(parentCtx, testTenantKey{}, "tenant-b")

	tests := []struct {
		name     string
		ctx      context.Context
		explicit []attribute.KeyValue
		later    []attribute.KeyValue
		want     map[string]string
	}{
		{
			name: "tenant from context",
			ctx:  tenantCtx,
			want: map[string]string{"tenant": "tenant-a"},
		},
		{
			name: "child uses current tenant",
			ctx:  otherTenantCtx,
			want: map[string]string{"tenant": "tenant-b"},
		},
		{
			name: "no tenant in context",
			ctx:  context.Background(),
			want: map[string]string{},
		},
		{
			name:     "explicit attributes take precedence",
			ctx:      tenantCtx,
			explicit: []attribute.KeyValue{attribute.String("tenant", "explicit"), attribute.String("operation", "query")},
			want:     map[string]string{"tenant": "explicit", "operation": "query"},
		},
		{
			name:  "attributes can be updated after start",
			ctx:   tenantCtx,
			later: []attribute.KeyValue{attribute.String("tenant", "updated")},
			want:  map[string]string{"tenant": "updated"},
		},
		{
			name:     "unrelated attributes survive enrichment",
			ctx:      tenantCtx,
			explicit: []attribute.KeyValue{attribute.String("operation", "query")},
			want:     map[string]string{"tenant": "tenant-a", "operation": "query"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exporter.Reset()
			_, span := tracer.Start(tt.ctx, "query", trace.WithAttributes(tt.explicit...))
			span.SetAttributes(tt.later...)
			span.End()
			spans := exporter.GetSpans()
			if len(spans) != 1 {
				t.Fatalf("exported %d spans, want 1", len(spans))
			}
			got := make(map[string]string)
			for _, attr := range spans[0].Attributes {
				got[string(attr.Key)] = attr.Value.AsString()
			}
			if !maps.Equal(got, tt.want) {
				t.Errorf("span attributes = %v, want %v", got, tt.want)
			}
		})
	}
	parent.End()
}
