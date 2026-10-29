// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"context"
	"maps"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

type testTenantKey struct{}

func testTenantAttributes(ctx context.Context) []attribute.KeyValue {
	if tenant, ok := ctx.Value(testTenantKey{}).(string); ok {
		return []attribute.KeyValue{attribute.String("tenant", tenant)}
	}
	return nil
}

func TestWithContextAttributes(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	meter := WithContextAttributes(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)), testTenantAttributes).Meter("test")

	counter, err := meter.Int64Counter("requests")
	if err != nil {
		t.Fatalf("Int64Counter() error = %v", err)
	}
	histogram, err := meter.Float64Histogram("latency")
	if err != nil {
		t.Fatalf("Float64Histogram() error = %v", err)
	}

	tenantCtx := context.WithValue(context.Background(), testTenantKey{}, "tenant-a")
	explicit := metric.WithAttributes(attribute.String("tenant", "explicit"))
	counter.Add(tenantCtx, 1)
	counter.Add(tenantCtx, 1, explicit)
	counter.Add(context.Background(), 1)
	histogram.Record(tenantCtx, 1)
	histogram.Record(tenantCtx, 1, explicit)
	histogram.Record(context.Background(), 1)

	// An empty tenant means the measurement carried no tenant attribute.
	want := map[string]int{"tenant-a": 1, "explicit": 1, "": 1}
	got := collectTenantCounts(t, reader)
	for _, name := range []string{"requests", "latency"} {
		if !maps.Equal(got[name], want) {
			t.Errorf("%s tenant counts = %v, want %v", name, got[name], want)
		}
	}
}

// collectTenantCounts returns, per metric name, how many measurements were
// recorded under each tenant attribute value.
func collectTenantCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]map[string]int {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	counts := map[string]map[string]int{}
	add := func(name string, attrs attribute.Set, n int) {
		if counts[name] == nil {
			counts[name] = map[string]int{}
		}
		tenant, _ := attrs.Value("tenant")
		counts[name][tenant.AsString()] += n
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					add(m.Name, dp.Attributes, int(dp.Value))
				}
			case metricdata.Histogram[float64]:
				for _, dp := range data.DataPoints {
					add(m.Name, dp.Attributes, int(dp.Count))
				}
			}
		}
	}
	return counts
}
