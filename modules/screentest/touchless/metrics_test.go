// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for the metrics wrapper
package touchless

import (
	"context"
	"testing"

	"github.com/neilotoole/slogt"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

type fakeMetrics struct {
	increments []metrics.IncrementIntCounterArgs
	err        error
}

func (f *fakeMetrics) DefineIntCounter(string, string) error { return f.err }

func (f *fakeMetrics) IncrementIntCounterFromWorkflow(_ workflow.Context, args metrics.IncrementIntCounterArgs) (*metrics.IncrementIntCounterResult, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.increments = append(f.increments, args)
	return &metrics.IncrementIntCounterResult{Count: 1}, nil
}

func TestMetricsIncrement(t *testing.T) {
	fake := &fakeMetrics{}
	err := newCounterMetrics(fake).Increment(nil, "launches_total", map[string]string{"phase": "SNST"})
	if err != nil {
		t.Fatalf("Increment: %v", err)
	}
	if len(fake.increments) != 1 {
		t.Fatalf("increments = %d, want 1", len(fake.increments))
	}
	got := fake.increments[0]
	if got.CounterName != "launches_total" || got.IncrementValue != 1 || got.AttributeValues["phase"] != "SNST" {
		t.Errorf("increment = %+v, want the counter, one, and the labels", got)
	}
}

func TestMetricsIncrementPropagatesErrors(t *testing.T) {
	if err := newCounterMetrics(&fakeMetrics{err: errBoom}).Increment(nil, "x", nil); err == nil {
		t.Error("a metrics error was swallowed")
	}
}

// asserts on collected samples because the metrics module reports success for
// an undefined counter
func TestCountersAreEmitted(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	module := metrics.NewModule(worker.NewMockWorker(), sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)), "test-datacenter", slogt.New(t))
	if _, err := NewPipeline(ModuleConfig{Platform: PlatformNico}, nil, PlatformDeps{Metrics: module}); err != nil {
		t.Fatalf("NewPipeline: %v", err)
	}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		for _, counter := range counters {
			if err := newCounterMetrics(module).Increment(ctx, counter.name, nil); err != nil {
				return err
			}
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("increment workflow: %v", err)
	}

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	emitted := map[string]bool{}
	for _, scope := range collected.ScopeMetrics {
		for _, metric := range scope.Metrics {
			emitted[metric.Name] = true
		}
	}
	for _, counter := range counters {
		if !emitted[counter.name] {
			t.Errorf("%s was incremented but not emitted", counter.name)
		}
	}
}
