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
	"testing"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/grpc/stats"
)

const testMethod = "/svc/Method"

func newHandler(t *testing.T, rename func(string) string) (stats.Handler, *tracetest.InMemoryExporter, *sdktrace.TracerProvider) {
	t.Helper()
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	inner := otelgrpc.NewClientHandler(otelgrpc.WithTracerProvider(tp))
	return NewChildSpanOnlyHandler(inner, rename), exporter, tp
}

func runRPC(h stats.Handler, ctx context.Context) {
	ctx = h.TagRPC(ctx, &stats.RPCTagInfo{FullMethodName: testMethod})
	h.HandleRPC(ctx, &stats.End{Client: true})
}

func TestChildSpanOnlyHandlerDoesNotEmitWithoutParentSpan(t *testing.T) {
	h, exporter, _ := newHandler(t, nil)

	runRPC(h, context.Background())

	if got := len(exporter.GetSpans()); got != 0 {
		t.Fatalf("expected no spans without parent, got %d", got)
	}
}

func TestChildSpanOnlyHandlerNilRenamer(t *testing.T) {
	h, exporter, tp := newHandler(t, nil)

	ctx, parent := tp.Tracer("test").Start(context.Background(), "parent")
	runRPC(h, ctx)
	parent.End()

	var names []string
	for _, s := range exporter.GetSpans() {
		if s.Name != "parent" {
			names = append(names, s.Name)
		}
	}
	want := "svc/Method"
	if len(names) != 1 || names[0] != want {
		t.Fatalf("rpc span names = %q, want [%q]", names, want)
	}
}

func TestChildSpanOnlyHandlerRenames(t *testing.T) {
	h, exporter, tp := newHandler(t, func(m string) string { return "renamed:" + m })

	ctx, parent := tp.Tracer("test").Start(context.Background(), "parent")
	runRPC(h, ctx)
	parent.End()

	var names []string
	for _, s := range exporter.GetSpans() {
		if s.Name != "parent" {
			names = append(names, s.Name)
		}
	}
	want := "renamed:" + testMethod
	if len(names) != 1 || names[0] != want {
		t.Fatalf("rpc span names = %q, want [%q]", names, want)
	}
}
