// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/contrib/opentelemetry"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

func testWorkflowTenantAttributes(ctx workflow.Context) []attribute.KeyValue {
	if tenant, ok := ctx.Value(testTenantKey{}).(string); ok {
		return []attribute.KeyValue{attribute.String("tenant", tenant)}
	}
	return nil
}

func TestMetricTagsInterceptor(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	var logs bytes.Buffer
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(log.NewStructuredLogger(slogt.New(t, slogt.Factory(func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(io.MultiWriter(w, &logs), nil)
	}))))
	suite.SetMetricsHandler(opentelemetry.NewMetricsHandler(opentelemetry.MetricsHandlerOptions{
		Meter: sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"),
	}))
	tracing, err := opentelemetry.NewTracingInterceptor(opentelemetry.TracerOptions{
		Tracer: sdktrace.NewTracerProvider().Tracer("test"),
	})
	if err != nil {
		t.Fatalf("NewTracingInterceptor() error = %v", err)
	}

	env := suite.NewTestWorkflowEnvironment()
	env.SetWorkerOptions(worker.Options{
		Interceptors: []interceptor.WorkerInterceptor{
			NewMetricTagsInterceptor(testWorkflowTenantAttributes, testTenantAttributes),
			tracing,
		},
	})

	env.RegisterActivityWithOptions(func(ctx context.Context) error {
		ctx = context.WithValue(ctx, testTenantKey{}, "activity-tenant")
		activity.GetMetricsHandler(ctx).Counter("activity_calls").Inc(1)
		activity.GetLogger(ctx).Info("activity tagged")
		activity.GetLogger(ctx).Info("activity explicit", "tenant", "explicit")
		return nil
	}, activity.RegisterOptions{Name: "record"})
	env.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
		workflow.GetMetricsHandler(ctx).Counter("workflow_calls").Inc(1)
		workflow.GetLogger(ctx).Info("workflow untagged")

		tenantCtx := workflow.WithValue(ctx, testTenantKey{}, "tenant-a")
		workflow.GetMetricsHandler(tenantCtx).Counter("workflow_calls").Inc(1)
		workflow.GetMetricsHandler(tenantCtx).WithTags(map[string]string{"tenant": "explicit"}).Counter("workflow_calls").Inc(1)
		workflow.GetLogger(tenantCtx).Info("workflow tagged")
		workflow.GetLogger(tenantCtx).Info("workflow explicit", "tenant", "explicit")

		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		return workflow.ExecuteActivity(ctx, "record").Get(ctx, nil)
	}, workflow.RegisterOptions{Name: "record_metrics"})

	env.ExecuteWorkflow("record_metrics")
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error = %v", err)
	}

	got := collectTenantCounts(t, reader)
	if want := map[string]int{"": 1, "tenant-a": 1, "explicit": 1}; !maps.Equal(got["workflow_calls"], want) {
		t.Errorf("workflow_calls tenant counts = %v, want %v", got["workflow_calls"], want)
	}
	if want := map[string]int{"activity-tenant": 1}; !maps.Equal(got["activity_calls"], want) {
		t.Errorf("activity_calls tenant counts = %v, want %v", got["activity_calls"], want)
	}

	wantLogs := map[string]string{
		"workflow untagged": "",
		"workflow tagged":   "tenant-a",
		"workflow explicit": "explicit",
		"activity tagged":   "activity-tenant",
		"activity explicit": "explicit",
	}
	decoder := json.NewDecoder(&logs)
	for decoder.More() {
		var record map[string]any
		if err := decoder.Decode(&record); err != nil {
			t.Fatalf("decode log: %v", err)
		}
		message, _ := record["msg"].(string)
		wantTenant, ok := wantLogs[message]
		if !ok {
			continue
		}
		tenant, hasTenant := record["tenant"].(string)
		if tenant != wantTenant || hasTenant != (wantTenant != "") {
			t.Errorf("%s tenant = %q (present %t), want %q", message, tenant, hasTenant, wantTenant)
		}
		fields := []string{"TraceID", "SpanID"}
		if message == "activity tagged" || message == "activity explicit" {
			fields = append(fields, "WorkflowID", "ActivityID")
		}
		for _, field := range fields {
			if record[field] == nil || record[field] == "" {
				t.Errorf("%s lost %s", message, field)
			}
		}
		delete(wantLogs, message)
	}
	if len(wantLogs) != 0 {
		t.Errorf("missing logs: %v", wantLogs)
	}
}
