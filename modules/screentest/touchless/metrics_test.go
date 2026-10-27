// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for the metrics wrapper
package touchless

import (
	"testing"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
)

type fakeMetrics struct {
	increments []metrics.IncrementIntCounterArgs
	err        error
}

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
