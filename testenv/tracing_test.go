// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package testenv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/contrib/opentelemetry"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/telemetry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func TestTracingAcrossApplicationClients(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	postgres, err := dbtest.PostgresConfig(true)
	if err != nil {
		t.Fatal(err)
	}
	services, err := NewServices(ctx, slogt.New(t), ServicesConfig{TestName: t.Name(), PostgreSQL: postgres})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := services.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, mode := range []string{"owned-server", "borrowed-server", "first-application", "replacement-application"} {
		t.Run(mode, func(t *testing.T) {
			exporter := tracetest.NewInMemoryExporter()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
			t.Cleanup(func() {
				if err := provider.Shutdown(context.Background()); err != nil {
					t.Error(err)
				}
			})
			tracing, err := opentelemetry.NewTracingInterceptor(opentelemetry.TracerOptions{Tracer: provider.Tracer("testenv"), SpanStarter: telemetry.TemporalSpanStarter})
			if err != nil {
				t.Fatal(err)
			}
			cfg := Config{
				TestName: t.Name(), MockDB: true, TracingInterceptor: tracing,
				SetupEnvBeforeWorkerStartHook: func(env *Environment) error {
					env.TemporalWorker.RegisterActivity("observe", func(ctx context.Context) (string, error) { return tenantcontext.TenantIDFromActivityContext(ctx), nil })
					env.TemporalWorker.RegisterWorkflow("observe", func(ctx workflow.Context) (string, error) {
						ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Second})
						var tenant string
						activityErr := workflow.ExecuteActivity(ctx, "observe").Get(ctx, &tenant)
						return tenant, activityErr
					})
					return nil
				},
			}
			if mode == "borrowed-server" {
				cfg.TemporalServer = services.server
			}
			if mode == "first-application" || mode == "replacement-application" {
				cfg.Services, cfg.MockDB = services, false
			}
			env, err := New(ctx, slogt.New(t), cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if closeErr := env.Close(); closeErr != nil {
					t.Error(closeErr)
				}
			})
			run, err := env.TemporalService.GetClient().ExecuteWorkflow(tenantcontext.WithTenantIDInContext(ctx, "trace-tenant"), client.StartWorkflowOptions{TaskQueue: env.TemporalWorker.TaskQueue()}, "observe")
			if err != nil {
				t.Fatal(err)
			}
			var tenant string
			if err := run.Get(ctx, &tenant); err != nil || tenant != "trace-tenant" {
				t.Fatalf("tenant=%q error=%v", tenant, err)
			}
			if err := env.Close(); err != nil {
				t.Fatal(err)
			}
			if err := provider.ForceFlush(ctx); err != nil {
				t.Fatal(err)
			}
			found := map[string]bool{}
			for _, span := range exporter.GetSpans() {
				attrs := map[string]string{}
				for _, a := range span.Attributes {
					attrs[string(a.Key)] = a.Value.AsString()
				}
				if attrs["temporalWorkflowID"] != run.GetID() {
					continue
				}
				if span.Name == "RunWorkflow:observe" || span.Name == "RunActivity:observe" {
					if attrs["temporalRunID"] != run.GetRunID() || !span.SpanContext.TraceID().IsValid() {
						t.Fatalf("unattributed span: %v", span)
					}
					found[span.Name] = true
				}
			}
			if !found["RunWorkflow:observe"] || !found["RunActivity:observe"] {
				t.Fatalf("missing native workflow/activity spans: %v", found)
			}
		})
	}
}

func TestScriptFunctionTracingExcludesPayloadsAndReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	tracing, err := opentelemetry.NewTracingInterceptor(opentelemetry.TracerOptions{Tracer: provider.Tracer("testenv"), SpanStarter: telemetry.TemporalSpanStarter})
	if err != nil {
		t.Fatal(err)
	}
	script := `def inner(value):
    return len(value)

def outer(value):
    """Count a synthetic input.

    Args:
        value: string, Input whose contents must stay out of spans.
    Returns:
        int: Input length.
    """
    return inner(value)

register_workflow(outer)
`
	env, err := New(ctx, slogt.New(t), Config{TestName: t.Name(), MockDB: true, TracingInterceptor: tracing, TraceScriptFunctions: true, Scripts: map[string]string{"trace.star": script}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := env.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	run, err := env.StartWorkflow("trace.star", "outer", map[string]any{"value": "synthetic-private-payload"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if runErr := run.Get(ctx, nil); runErr != nil {
		t.Fatal(runErr)
	}
	if err := provider.ForceFlush(ctx); err != nil {
		t.Fatal(err)
	}
	count := 0
	names := map[string]bool{}
	for _, span := range exporter.GetSpans() {
		if !strings.HasPrefix(span.Name, "Starlark:") {
			continue
		}
		count++
		names[span.Name] = true
		encoded, err := json.Marshal(span)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(encoded, []byte("synthetic-private-payload")) {
			t.Fatal("script argument leaked into function telemetry")
		}
		if !span.SpanContext.TraceID().IsValid() || span.EndTime.Before(span.StartTime) {
			t.Fatalf("invalid function span: %s", span.Name)
		}
	}
	if !names["Starlark:outer"] || !names["Starlark:inner"] {
		t.Fatalf("missing real nested functions: %v", names)
	}
	if err := env.ReplayExecuteFunctionWorkflow(run); err != nil {
		t.Fatal(err)
	}
	after := 0
	for _, span := range exporter.GetSpans() {
		if strings.HasPrefix(span.Name, "Starlark:") {
			after++
		}
	}
	if after != count {
		t.Fatalf("replay exported %d additional function spans", after-count)
	}
}

func TestScriptFunctionTracingBalancesRejectedCalls(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	tracing, err := opentelemetry.NewTracingInterceptor(opentelemetry.TracerOptions{Tracer: provider.Tracer("testenv"), SpanStarter: telemetry.TemporalSpanStarter})
	if err != nil {
		t.Fatal(err)
	}
	var armed atomic.Bool
	guard := scriptrt.ModuleFunc("Rejection control for trace lifecycle testing.", func(*scriptrt.Session, *slog.Logger) scriptrt.StarDict {
		return scriptrt.StarDict{
			"arm": scriptrt.MakeStarFn("arm", nil, nil, func(thread *starlark.Thread) error {
				wctx, ok := scriptrt.TemporalWorkflowContextFromThread(thread)
				if !ok {
					return errors.New("guard requires workflow context")
				}
				temporalutil.EscalateIncident(wctx, errors.New("injected unsafe outcome"))
				armed.Store(true)
				return nil
			}),
		}
	})
	script := `def blocked():
    return "must not run"

def inner():
    guard.arm()
    return blocked()

def outer():
    """Attempt a guarded nested call.

    Returns:
        str: Unreachable when the guard rejects the nested call.
    """
    return inner()

register_workflow(outer)
`
	env, err := New(ctx, slogt.New(t), Config{
		TestName: t.Name(), MockDB: true, TracingInterceptor: tracing, TraceScriptFunctions: true,
		Scripts:           map[string]string{"rejected.star": script},
		AdditionalModules: []scriptrt.ModuleOptions{scriptrt.WithModule("guard", guard)},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := env.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	run, err := env.TemporalService.GetClient().ExecuteWorkflow(ctx,
		client.StartWorkflowOptions{TaskQueue: env.TemporalWorker.TaskQueue()}, core.ScriptWorkflowName,
		&core.ScriptWorkflowArgs{ScriptName: "rejected.star", FunctionName: "outer", FunctionArgs: &scriptrt.Args{}, BoundHistory: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Get(ctx, nil); err == nil || !strings.Contains(err.Error(), "retain claim") || !armed.Load() {
		t.Fatalf("guard was not exercised: armed=%v error=%v", armed.Load(), err)
	}
	if err := provider.ForceFlush(ctx); err != nil {
		t.Fatal(err)
	}
	spans := map[string]tracetest.SpanStub{}
	for _, span := range exporter.GetSpans() {
		if strings.HasPrefix(span.Name, "Starlark:") {
			if _, exists := spans[span.Name]; exists {
				t.Fatalf("duplicate function span: %s", span.Name)
			}
			spans[span.Name] = span
		}
	}
	for _, name := range []string{"Starlark:outer", "Starlark:inner", "Starlark:guard.arm"} {
		if _, ok := spans[name]; !ok {
			t.Fatalf("missing ended span %s: %v", name, spans)
		}
	}
	if _, exists := spans["Starlark:blocked"]; exists {
		t.Fatal("a rejected call exported a function span")
	}
	if spans["Starlark:inner"].Parent.SpanID() != spans["Starlark:outer"].SpanContext.SpanID() {
		t.Fatal("rejected call corrupted the parent span")
	}
}
