// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestRecordResult(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := provider.Meter("test")

	counter, _ := meter.Int64Counter(MetricStoreOperationsTotal)
	m := &StoreMetrics{operationCounter: counter}

	m.recordResult("store_result", "total")
	m.recordResult("store_result", "total")
	m.recordResult("store_result", "error")

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() failed: %v", err)
	}

	points := findCounterPoints(t, rm, MetricStoreOperationsTotal)

	expectPoint(t, points, "store_result", "total", 2)
	expectPoint(t, points, "store_result", "error", 1)

	if len(points) != 2 {
		t.Errorf("expected 2 data points, got %d", len(points))
	}
}

func TestRecordDuration(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := provider.Meter("test")

	histogram, _ := meter.Float64Histogram(MetricStoreOperationDuration)
	m := &StoreMetrics{durationHistogram: histogram}

	m.recordDuration("store_result", "success", 0.5)
	m.recordDuration("store_result", "success", 1.5)
	m.recordDuration("store_result", "error", 0.1)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() failed: %v", err)
	}

	found := false
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != MetricStoreOperationDuration {
				continue
			}
			found = true
			hist, ok := metric.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("expected Histogram[float64], got %T", metric.Data)
			}
			if len(hist.DataPoints) != 2 {
				t.Fatalf("expected 2 data points, got %d", len(hist.DataPoints))
			}
			for _, dp := range hist.DataPoints {
				var status string
				for _, attr := range dp.Attributes.ToSlice() {
					if attr.Key == "status" {
						status = attr.Value.AsString()
					}
				}
				switch status {
				case "success":
					if dp.Count != 2 {
						t.Errorf("success: count = %d, want 2", dp.Count)
					}
					if dp.Sum != 2.0 {
						t.Errorf("success: sum = %f, want 2.0", dp.Sum)
					}
				case "error":
					if dp.Count != 1 {
						t.Errorf("error: count = %d, want 1", dp.Count)
					}
					if dp.Sum != 0.1 {
						t.Errorf("error: sum = %f, want 0.1", dp.Sum)
					}
				default:
					t.Errorf("unexpected status %q", status)
				}
			}
		}
	}
	if !found {
		t.Errorf("metric %s not found", MetricStoreOperationDuration)
	}
}

func TestNilStoreMetrics(t *testing.T) {
	var m *StoreMetrics
	m.recordResult("op", "total")
	m.recordDuration("op", "success", 1.0)
}

func TestNilFields(t *testing.T) {
	m := &StoreMetrics{}
	m.recordResult("op", "total")
	m.recordDuration("op", "success", 1.0)
}

// findCounterPoints locates the Sum data points for a named metric.
func findCounterPoints(t *testing.T, rm metricdata.ResourceMetrics, name string) []metricdata.DataPoint[int64] {
	t.Helper()
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != name {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("expected Sum[int64] for %s, got %T", name, metric.Data)
			}
			return sum.DataPoints
		}
	}
	t.Fatalf("metric %s not found", name)
	return nil
}

// expectPoint asserts a data point with the given operation+status attributes has the expected value.
func expectPoint(t *testing.T, points []metricdata.DataPoint[int64], operation, status string, want int64) {
	t.Helper()
	for _, dp := range points {
		var op, st string
		for _, attr := range dp.Attributes.ToSlice() {
			switch attr.Key {
			case "operation":
				op = attr.Value.AsString()
			case "status":
				st = attr.Value.AsString()
			}
		}
		if op == operation && st == status {
			if dp.Value != want {
				t.Errorf("point{operation=%s, status=%s}: value = %d, want %d", operation, status, dp.Value, want)
			}
			return
		}
	}
	t.Errorf("no data point found with operation=%s, status=%s", operation, status)
}
