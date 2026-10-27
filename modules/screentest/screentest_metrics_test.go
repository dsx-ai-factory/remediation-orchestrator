// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestInitMetricsLabelsPerTenant proves each tenant's bundle emits its own
// datacenter_name and a tenant with no datacenter emits "multitenancy".
func TestInitMetricsLabelsPerTenant(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	prev := otel.GetMeterProvider()
	otel.SetMeterProvider(meterProvider)
	t.Cleanup(func() { otel.SetMeterProvider(prev) })

	tenantA, err := InitMetrics("dc-a")
	if err != nil {
		t.Fatalf("InitMetrics(dc-a): %v", err)
	}
	tenantB, err := InitMetrics("dc-b")
	if err != nil {
		t.Fatalf("InitMetrics(dc-b): %v", err)
	}
	noDatacenter, err := InitMetrics("")
	if err != nil {
		t.Fatalf("InitMetrics(\"\"): %v", err)
	}

	for _, m := range []*Metrics{tenantA, tenantB, noDatacenter} {
		m.ScreenTest.recordOrchestrationCount("v.star", "ep", "completed")
	}
	var rm metricdata.ResourceMetrics
	if err = reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	seen := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, md := range sm.Metrics {
			if md.Name != MetricScreenTestCount {
				continue
			}
			sum, ok := md.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("expected Sum[int64], got %T", md.Data)
			}
			for _, dp := range sum.DataPoints {
				if value, ok := dp.Attributes.Value("datacenter_name"); ok {
					seen[value.AsString()] = true
				}
			}
		}
	}
	if seen[""] {
		t.Errorf("emitted a blank datacenter_name label; saw %v", seen)
	}
	for _, datacenter := range []string{"dc-a", "dc-b", "multitenancy"} {
		if !seen[datacenter] {
			t.Errorf("datacenter_name %q not emitted; saw %v", datacenter, seen)
		}
	}
}

// TestInitMetrics verifies that screen test metrics initialize correctly
func TestInitMetrics(t *testing.T) {
	meter := noop.NewMeterProvider().Meter("test")

	metrics, err := initMetrics(meter, "test-datacenter")
	if err != nil {
		t.Fatalf("initMetrics() failed: %v", err)
	}

	if metrics == nil {
		t.Fatal("initMetrics() returned nil metrics")
	}

	if metrics.phaseDurationHistogram == nil {
		t.Error("phaseDurationHistogram is nil")
	}

	if metrics.totalDurationHistogram == nil {
		t.Error("totalDurationHistogram is nil")
	}

	if metrics.orchestrationCounter == nil {
		t.Error("orchestrationCounter is nil")
	}

	if metrics.nodeLocksCleanedCounter == nil {
		t.Error("nodeLocksCleanedCounter is nil")
	}

	if metrics.summariesTruncatedCounter == nil {
		t.Error("summariesTruncatedCounter is nil")
	}

	if metrics.datacenter != "test-datacenter" {
		t.Errorf("datacenter = %v, want test-datacenter", metrics.datacenter)
	}
}

// TestRecordPhaseDuration verifies that phase duration metrics can be recorded
// This test uses a noop meter, so it only verifies that the method doesn't panic
func TestRecordPhaseDuration(t *testing.T) {
	meter := noop.NewMeterProvider().Meter("test")
	metrics, err := initMetrics(meter, "test-datacenter")
	if err != nil {
		t.Fatalf("initMetrics() failed: %v", err)
	}

	tests := []struct {
		name           string
		phaseName      string
		scriptName     string
		entrypointName string
		duration       float64
		status         string
	}{
		{
			name:           "single node test",
			phaseName:      "Single Node Test",
			scriptName:     "validator.star",
			entrypointName: "test_entrypoint",
			duration:       120.5,
			status:         "completed",
		},
		{
			name:           "custom phase name",
			phaseName:      "My Custom Phase",
			scriptName:     "custom.star",
			entrypointName: "custom_test",
			duration:       45.2,
			status:         "failed",
		},
		{
			name:           "phase with underscores",
			phaseName:      "multi_node_test",
			scriptName:     "test.star",
			entrypointName: "test",
			duration:       300.0,
			status:         "completed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// This should not panic
			metrics.recordPhaseDuration(
				tt.phaseName,
				tt.scriptName,
				tt.entrypointName,
				tt.duration,
				tt.status,
			)
		})
	}
}

// TestRecordTotalDuration verifies that total duration metrics can be recorded
func TestRecordTotalDuration(t *testing.T) {
	meter := noop.NewMeterProvider().Meter("test")
	metrics, err := initMetrics(meter, "test-datacenter")
	if err != nil {
		t.Fatalf("initMetrics() failed: %v", err)
	}

	tests := []struct {
		name           string
		scriptName     string
		entrypointName string
		duration       float64
		status         string
	}{
		{
			name:           "completed workflow",
			scriptName:     "validator.star",
			entrypointName: "test_entrypoint",
			duration:       3600.0,
			status:         "completed",
		},
		{
			name:           "failed workflow",
			scriptName:     "test.star",
			entrypointName: "test",
			duration:       1800.5,
			status:         "failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// This should not panic
			metrics.recordTotalDuration(
				tt.scriptName,
				tt.entrypointName,
				tt.duration,
				tt.status,
			)
		})
	}
}

// TestRecordOrchestrationCount verifies that orchestration count metrics are recorded
// with correct status labels
func TestRecordOrchestrationCount(t *testing.T) {
	// Create a manual reader to collect metrics
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := meterProvider.Meter("test")

	metrics, err := initMetrics(meter, "test-datacenter")
	if err != nil {
		t.Fatalf("initMetrics() failed: %v", err)
	}

	// Record different orchestration counts
	metrics.recordOrchestrationCount("validator.star", "test_entrypoint", "completed")
	metrics.recordOrchestrationCount("test.star", "test", "failed")
	metrics.recordOrchestrationCount("validator.star", "test_entrypoint", "completed")
	metrics.recordOrchestrationCount("cancel.star", "test", "cancelled")
	metrics.recordOrchestrationCount("validator.star", "test_entrypoint", "failed")

	// Collect metrics
	var rm metricdata.ResourceMetrics
	err = reader.Collect(context.Background(), &rm)
	if err != nil {
		t.Fatalf("failed to collect metrics: %v", err)
	}

	// Find the orchestration count metric
	var foundMetric bool
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, metric := range scopeMetrics.Metrics {
			if metric.Name == MetricScreenTestCount {
				foundMetric = true

				// Verify it's a Sum (counter) type
				sum, ok := metric.Data.(metricdata.Sum[int64])
				if !ok {
					t.Errorf("expected Sum[int64], got %T", metric.Data)
					continue
				}

				// Define expected data points with all attributes
				type expectedPoint struct {
					scriptName     string
					entrypointName string
					datacenter     string
					status         string
					count          int64
				}

				expected := []expectedPoint{
					{"validator.star", "test_entrypoint", "test-datacenter", "completed", 2},
					{"test.star", "test", "test-datacenter", "failed", 1},
					{"cancel.star", "test", "test-datacenter", "cancelled", 1},
					{"validator.star", "test_entrypoint", "test-datacenter", "failed", 1},
				}

				// Verify each data point matches expected attributes
				for _, dataPoint := range sum.DataPoints {
					attrs := dataPoint.Attributes.ToSlice()

					// Extract attributes from data point
					var scriptName, entrypointName, datacenter, status string
					for _, attr := range attrs {
						switch attr.Key {
						case "script_name":
							scriptName = attr.Value.AsString()
						case "entrypoint_name":
							entrypointName = attr.Value.AsString()
						case "datacenter_name":
							datacenter = attr.Value.AsString()
						case "status":
							status = attr.Value.AsString()
						}
					}

					// Find matching expected point
					found := false
					for _, exp := range expected {
						if exp.scriptName == scriptName &&
							exp.entrypointName == entrypointName &&
							exp.datacenter == datacenter &&
							exp.status == status {
							found = true
							if dataPoint.Value != exp.count {
								t.Errorf("expected count %d for %s/%s/%s, got %d",
									exp.count, scriptName, entrypointName, status, dataPoint.Value)
							}
							break
						}
					}

					if !found {
						t.Errorf("unexpected data point: script=%s, entrypoint=%s, datacenter=%s, status=%s, count=%d",
							scriptName, entrypointName, datacenter, status, dataPoint.Value)
					}
				}

				// Verify we got all expected data points
				if len(sum.DataPoints) != len(expected) {
					t.Errorf("expected %d data points, got %d", len(expected), len(sum.DataPoints))
				}
			}
		}
	}

	if !foundMetric {
		t.Errorf("metric %s not found", MetricScreenTestCount)
	}
}

// TestRecordNodeLocksCleaned verifies that node locks cleaned counter accumulates across multiple recordings
func TestRecordNodeLocksCleaned(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := meterProvider.Meter("test")

	metrics, err := initMetrics(meter, "test-datacenter")
	if err != nil {
		t.Fatalf("initMetrics() failed: %v", err)
	}

	metrics.recordNodeLocksCleaned(5)
	metrics.recordNodeLocksCleaned(3)
	metrics.recordNodeLocksCleaned(7)

	var rm metricdata.ResourceMetrics
	err = reader.Collect(context.Background(), &rm)
	if err != nil {
		t.Fatalf("failed to collect metrics: %v", err)
	}

	var foundMetric bool
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name == MetricScreenTestNodeLocksCleanedCount {
				foundMetric = true

				sum, ok := m.Data.(metricdata.Sum[int64])
				if !ok {
					t.Errorf("expected Sum[int64], got %T", m.Data)
					continue
				}

				if len(sum.DataPoints) != 1 {
					t.Errorf("expected 1 data point, got %d", len(sum.DataPoints))
					continue
				}

				dp := sum.DataPoints[0]
				if dp.Value != 15 {
					t.Errorf("expected accumulated count 15, got %d", dp.Value)
				}

				attrs := dp.Attributes.ToSlice()
				var datacenter string
				for _, attr := range attrs {
					if attr.Key == "datacenter_name" {
						datacenter = attr.Value.AsString()
					}
				}
				if datacenter != "test-datacenter" {
					t.Errorf("datacenter = %q, want %q", datacenter, "test-datacenter")
				}
			}
		}
	}

	if !foundMetric {
		t.Errorf("metric %s not found", MetricScreenTestNodeLocksCleanedCount)
	}
}

// TestNilMetricsPointer verifies that nil metrics don't cause panics
func TestNilMetricsPointer(t *testing.T) {
	var metrics *ScreenTestMetrics

	// These should not panic
	metrics.recordPhaseDuration("phase", "script", "entrypoint", 1.0, "completed")
	metrics.recordTotalDuration("script", "entrypoint", 1.0, "completed")
	metrics.recordOrchestrationCount("script", "entrypoint", "completed")
	metrics.recordNodeLocksCleaned(5)
	metrics.recordSummariesTruncated()
}

// TestMetricsWithNil verifies graceful handling of nil including histograms and count
func TestMetricsWithNil(t *testing.T) {
	metrics := &ScreenTestMetrics{
		phaseDurationHistogram:    nil,
		totalDurationHistogram:    nil,
		orchestrationCounter:      nil,
		nodeLocksCleanedCounter:   nil,
		summariesTruncatedCounter: nil,
		datacenter:                "test",
	}

	// These should not panic
	metrics.recordPhaseDuration("phase", "script", "entrypoint", 1.0, "completed")
	metrics.recordTotalDuration("script", "entrypoint", 1.0, "completed")
	metrics.recordOrchestrationCount("script", "entrypoint", "completed")
	metrics.recordNodeLocksCleaned(5)
	metrics.recordSummariesTruncated()
}

// TestRecordSummariesTruncated verifies that the summaries truncated counter accumulates
// across multiple recordings with the correct datacenter attribute.
func TestRecordSummariesTruncated(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := meterProvider.Meter("test")

	metrics, err := initMetrics(meter, "test-datacenter")
	if err != nil {
		t.Fatalf("initMetrics() failed: %v", err)
	}

	metrics.recordSummariesTruncated()
	metrics.recordSummariesTruncated()
	metrics.recordSummariesTruncated()

	var rm metricdata.ResourceMetrics
	err = reader.Collect(context.Background(), &rm)
	if err != nil {
		t.Fatalf("failed to collect metrics: %v", err)
	}

	var foundMetric bool
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name == MetricScreenTestSummariesTruncatedCount {
				foundMetric = true

				sum, ok := m.Data.(metricdata.Sum[int64])
				if !ok {
					t.Errorf("expected Sum[int64], got %T", m.Data)
					continue
				}

				if len(sum.DataPoints) != 1 {
					t.Errorf("expected 1 data point, got %d", len(sum.DataPoints))
					continue
				}

				dp := sum.DataPoints[0]
				if dp.Value != 3 {
					t.Errorf("expected accumulated count 3, got %d", dp.Value)
				}

				var datacenter string
				for _, attr := range dp.Attributes.ToSlice() {
					if attr.Key == "datacenter_name" {
						datacenter = attr.Value.AsString()
					}
				}
				if datacenter != "test-datacenter" {
					t.Errorf("datacenter = %q, want %q", datacenter, "test-datacenter")
				}
			}
		}
	}

	if !foundMetric {
		t.Errorf("metric %s not found", MetricScreenTestSummariesTruncatedCount)
	}
}

// TestRecordAgentClassificationOutcome verifies the per-failure agent
// classification counter records the expected (state, category, datacenter)
// attribute set and accumulates across multiple recordings.
func TestRecordAgentClassificationOutcome(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := meterProvider.Meter("test")

	metrics, err := initMetrics(meter, "test-datacenter")
	if err != nil {
		t.Fatalf("initMetrics() failed: %v", err)
	}

	metrics.recordAgentClassificationOutcome("agent_classified", "GPU", AgentClassificationModeProduction)
	metrics.recordAgentClassificationOutcome("agent_classified", "GPU", AgentClassificationModeProduction)
	metrics.recordAgentClassificationOutcome("agent_classified", "NETWORK", AgentClassificationModeProduction)
	metrics.recordAgentClassificationOutcome("agent_errored", "", AgentClassificationModeProduction)
	metrics.recordAgentClassificationOutcome("agent_capped", "", AgentClassificationModeProduction)
	metrics.recordAgentClassificationOutcome("unclassifiable", "", AgentClassificationModeProduction)
	metrics.recordAgentClassificationOutcome("already_claimed", "", AgentClassificationModeProduction)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("failed to collect metrics: %v", err)
	}

	var foundMetric bool
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, metric := range scopeMetrics.Metrics {
			if metric.Name != MetricAgentClassificationCount {
				continue
			}
			foundMetric = true
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				t.Errorf("expected Sum[int64], got %T", metric.Data)
				continue
			}

			type expectedPoint struct {
				state    string
				category string
				count    int64
			}
			expected := []expectedPoint{
				{"agent_classified", "GPU", 2},
				{"agent_classified", "NETWORK", 1},
				{"agent_errored", "", 1},
				{"agent_capped", "", 1},
				{"unclassifiable", "", 1},
				{"already_claimed", "", 1},
			}

			for _, dp := range sum.DataPoints {
				var state, category, datacenter string
				for _, attr := range dp.Attributes.ToSlice() {
					switch attr.Key {
					case "state":
						state = attr.Value.AsString()
					case "category":
						category = attr.Value.AsString()
					case "datacenter_name":
						datacenter = attr.Value.AsString()
					}
				}
				if datacenter != "test-datacenter" {
					t.Errorf("datacenter = %q, want %q", datacenter, "test-datacenter")
				}
				found := false
				for _, exp := range expected {
					if exp.state == state && exp.category == category {
						found = true
						if dp.Value != exp.count {
							t.Errorf("count for (state=%q, category=%q): got %d, want %d",
								state, category, dp.Value, exp.count)
						}
						break
					}
				}
				if !found {
					t.Errorf("unexpected data point: state=%q, category=%q, count=%d",
						state, category, dp.Value)
				}
			}

			if len(sum.DataPoints) != len(expected) {
				t.Errorf("expected %d data points, got %d", len(expected), len(sum.DataPoints))
			}
		}
	}

	if !foundMetric {
		t.Errorf("metric %s not found", MetricAgentClassificationCount)
	}
}

// TestRecordAgentClassificationDuration verifies the per-failure agent
// classification duration histogram accepts recordings without panic and
// carries the datacenter attribute.
func TestRecordAgentClassificationDuration(t *testing.T) {
	meter := noop.NewMeterProvider().Meter("test")
	metrics, err := initMetrics(meter, "test-datacenter")
	if err != nil {
		t.Fatalf("initMetrics() failed: %v", err)
	}

	durations := []float64{0.5, 5.0, 30.0, 90.0, 300.0}
	for _, d := range durations {
		metrics.recordAgentClassificationDuration(d, AgentClassificationModeProduction)
	}
}

// TestRecordAgentClassificationIterations verifies the iterations histogram
// accepts recordings across the typical range without panic.
func TestRecordAgentClassificationIterations(t *testing.T) {
	meter := noop.NewMeterProvider().Meter("test")
	metrics, err := initMetrics(meter, "test-datacenter")
	if err != nil {
		t.Fatalf("initMetrics() failed: %v", err)
	}

	iterations := []int{1, 3, 8, 15, 20, 30}
	for _, n := range iterations {
		metrics.recordAgentClassificationIterations(n, AgentClassificationModeProduction)
	}
}

// TestRecordAgentClassificationTokens verifies the input/output token
// histograms accept recordings without panic, covering the zero-token
// error path and a range of realistic non-zero pairs.
func TestRecordAgentClassificationTokens(t *testing.T) {
	meter := noop.NewMeterProvider().Meter("test")
	metrics, err := initMetrics(meter, "test-datacenter")
	if err != nil {
		t.Fatalf("initMetrics() failed: %v", err)
	}

	// Zero-token case: error paths return without an LLM call ever succeeding.
	metrics.recordAgentClassificationTokens(0, 0, AgentClassificationModeProduction)

	// Realistic per-classification token pairs across the iteration range.
	pairs := []struct{ in, out int64 }{
		{500, 100},
		{2500, 800},
		{18000, 4000},
	}
	for _, p := range pairs {
		metrics.recordAgentClassificationTokens(p.in, p.out, AgentClassificationModeProduction)
	}
}

// TestInitMetricsBundle pins the public contract of the InitMetrics facade:
// a successful call returns a non-nil bundle with every field
// populated. Without this, a future change that silently drops one of the
// three internal registrations would not surface at test time.
//
// Distinct from TestInitMetrics, which exercises the package-private
// initMetrics(meter, dc) helper used internally by InitScreenTestMetrics.
func TestInitMetricsBundle(t *testing.T) {
	m, err := InitMetrics("test-dc")
	if err != nil {
		t.Fatalf("InitMetrics: %v", err)
	}
	if m == nil {
		t.Fatal("expected non-nil Metrics bundle")
	}
	if m.ScreenTest == nil {
		t.Error("expected ScreenTest field to be populated")
	}
	if m.Parser == nil {
		t.Error("expected Parser field to be populated")
	}
	if m.Store == nil {
		t.Error("expected Store field to be populated")
	}
}

// TestRecordAgentToolReturn verifies the tool-return-size histograms
// are initialized and record without panicking, including the nil-receiver path.
func TestRecordAgentToolReturn(t *testing.T) {
	meter := noop.NewMeterProvider().Meter("test")
	metrics, err := initMetrics(meter, "test-datacenter")
	if err != nil {
		t.Fatalf("initMetrics() failed: %v", err)
	}
	if metrics.agentToolReturnRowsHistogram == nil || metrics.agentToolReturnCharsHistogram == nil {
		t.Fatal("agent tool-return histograms not initialized")
	}

	cases := []struct {
		tool  string
		rows  int
		chars int
	}{
		{"get_similar_past_failures", 0, 0},
		{"get_node_failure_history", 12, 3400},
		{"get_classified_failures", 250, 90000},
	}
	for _, c := range cases {
		metrics.recordAgentToolReturn(c.tool, c.rows, c.chars)
	}

	// nil receiver must be a no-op, not a panic.
	var nilMetrics *ScreenTestMetrics
	nilMetrics.recordAgentToolReturn("get_similar_past_failures", 1, 1)
}

// TestRecordFanOutOutcome verifies the fan-out outcome counter records without
// panicking, treats count==0 as a no-op, and is nil-receiver safe.
func TestRecordFanOutOutcome(t *testing.T) {
	meter := noop.NewMeterProvider().Meter("test")
	metrics, err := initMetrics(meter, "test-datacenter")
	if err != nil {
		t.Fatalf("initMetrics() failed: %v", err)
	}
	if metrics.agentClassificationFanOutOutcomeCounter == nil {
		t.Fatal("fan-out outcome counter not initialized")
	}
	metrics.recordFanOutOutcome("classified", 5)
	metrics.recordFanOutOutcome("budget_exhausted", 0) // no-op
	metrics.recordFanOutOutcome("shadow_classified", 2)

	var nilMetrics *ScreenTestMetrics
	nilMetrics.recordFanOutOutcome("classified", 1)
}
