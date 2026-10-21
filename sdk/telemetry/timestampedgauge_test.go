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
	"math"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestNewTimestampedIntGaugeRequiresName(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := mp.Meter("test")

	_, err := NewTimestampedIntGauge(meter, TimestampedIntGaugeConfig{})
	if err == nil {
		t.Fatal("expected error for empty gauge name, got nil")
	}
}

func TestTimestampedIntGaugeRecordRecordsGaugeAndTimestamp(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := mp.Meter("test")

	fixedNow := time.Unix(0, 1711111111111222333)
	g, err := NewTimestampedIntGauge(meter, TimestampedIntGaugeConfig{
		GaugeName:        "maestro_test_queue_size",
		GaugeDescription: "test gauge",
		Now: func() time.Time {
			return fixedNow
		},
	})
	if err != nil {
		t.Fatalf("failed to create timestamped gauge: %v", err)
	}

	attrs := []attribute.KeyValue{
		attribute.String("type", "pending"),
		attribute.String("datacenter_name", "test-dc"),
	}
	g.Record(context.Background(), 42, metric.WithAttributes(attrs...))

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("failed to collect metrics: %v", err)
	}

	assertSingleIntGaugePoint(t, rm, "maestro_test_queue_size", "test gauge", "", 42, map[string]string{
		"type":            "pending",
		"datacenter_name": "test-dc",
	})

	assertSingleFloatGaugePoint(t, rm, "maestro_test_queue_size_last_updated_timestamp", "Unix timestamp in seconds for the last update of maestro_test_queue_size", "s", float64(fixedNow.UnixNano())/1e9, map[string]string{
		"type":            "pending",
		"datacenter_name": "test-dc",
	})
	assertFloatGaugeHasFractionalSeconds(t, rm, "maestro_test_queue_size_last_updated_timestamp")
}

func TestNewTimestampedIntGaugeRespectsTimestampOverrides(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := mp.Meter("test")
	fixedNow := time.Unix(0, 1711111112222333444)

	customTimestampName := "maestro_custom_timestamp_metric"
	g, err := NewTimestampedIntGauge(meter, TimestampedIntGaugeConfig{
		GaugeName:            "maestro_test_custom",
		GaugeDescription:     "test gauge",
		TimestampName:        customTimestampName,
		TimestampDescription: "custom description",
		Now: func() time.Time {
			return fixedNow
		},
	})
	if err != nil {
		t.Fatalf("failed to create timestamped gauge with overrides: %v", err)
	}

	if g.TimestampName() != customTimestampName {
		t.Fatalf("timestamp name mismatch: got %q want %q", g.TimestampName(), customTimestampName)
	}

	g.Record(context.Background(), 1)
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("failed to collect metrics: %v", err)
	}

	assertSingleFloatGaugePoint(t, rm, customTimestampName, "custom description", "s", float64(fixedNow.UnixNano())/1e9, nil)
}

func findMetricByName(rm metricdata.ResourceMetrics, name string) *metricdata.Metrics {
	for _, sm := range rm.ScopeMetrics {
		for i := range sm.Metrics {
			if sm.Metrics[i].Name == name {
				return &sm.Metrics[i]
			}
		}
	}
	return nil
}

func assertAttributeSetContains(t *testing.T, set attribute.Set, expected map[string]string) {
	t.Helper()

	actual := make(map[string]string)
	for _, kv := range set.ToSlice() {
		actual[string(kv.Key)] = kv.Value.AsString()
	}

	for k, v := range expected {
		got, ok := actual[k]
		if !ok {
			t.Fatalf("missing attribute %q", k)
		}
		if got != v {
			t.Fatalf("attribute %q mismatch: got %q want %q", k, got, v)
		}
	}
}

func assertSingleIntGaugePoint(
	t *testing.T,
	rm metricdata.ResourceMetrics,
	metricName string,
	expectedDescription string,
	expectedUnit string,
	expectedValue int64,
	expectedAttrs map[string]string,
) {
	t.Helper()

	m := findMetricByName(rm, metricName)
	if m == nil {
		t.Fatalf("did not find metric %q", metricName)
	}

	if expectedDescription != "" && m.Description != expectedDescription {
		t.Fatalf("metric %q description mismatch: got %q want %q", metricName, m.Description, expectedDescription)
	}
	if expectedUnit != "" && m.Unit != expectedUnit {
		t.Fatalf("metric %q unit mismatch: got %q want %q", metricName, m.Unit, expectedUnit)
	}

	data, ok := m.Data.(metricdata.Gauge[int64])
	if !ok {
		t.Fatalf("metric %q expected Gauge[int64], got %T", metricName, m.Data)
	}
	if len(data.DataPoints) != 1 {
		t.Fatalf("metric %q expected one datapoint, got %d", metricName, len(data.DataPoints))
	}

	dp := data.DataPoints[0]
	if dp.Value != expectedValue {
		t.Fatalf("metric %q value mismatch: got %d want %d", metricName, dp.Value, expectedValue)
	}
	if expectedAttrs != nil {
		assertAttributeSetContains(t, dp.Attributes, expectedAttrs)
	}
}

func assertSingleFloatGaugePoint(
	t *testing.T,
	rm metricdata.ResourceMetrics,
	metricName string,
	expectedDescription string,
	expectedUnit string,
	expectedValue float64,
	expectedAttrs map[string]string,
) {
	t.Helper()

	m := findMetricByName(rm, metricName)
	if m == nil {
		t.Fatalf("did not find metric %q", metricName)
	}

	if expectedDescription != "" && m.Description != expectedDescription {
		t.Fatalf("metric %q description mismatch: got %q want %q", metricName, m.Description, expectedDescription)
	}
	if expectedUnit != "" && m.Unit != expectedUnit {
		t.Fatalf("metric %q unit mismatch: got %q want %q", metricName, m.Unit, expectedUnit)
	}

	data, ok := m.Data.(metricdata.Gauge[float64])
	if !ok {
		t.Fatalf("metric %q expected Gauge[float64], got %T", metricName, m.Data)
	}
	if len(data.DataPoints) != 1 {
		t.Fatalf("metric %q expected one datapoint, got %d", metricName, len(data.DataPoints))
	}

	dp := data.DataPoints[0]
	if math.Abs(dp.Value-expectedValue) > 1e-9 {
		t.Fatalf("metric %q value mismatch: got %v want %v", metricName, dp.Value, expectedValue)
	}
	if expectedAttrs != nil {
		assertAttributeSetContains(t, dp.Attributes, expectedAttrs)
	}
}

func assertFloatGaugeHasFractionalSeconds(t *testing.T, rm metricdata.ResourceMetrics, metricName string) {
	t.Helper()

	m := findMetricByName(rm, metricName)
	if m == nil {
		t.Fatalf("did not find metric %q", metricName)
	}

	data, ok := m.Data.(metricdata.Gauge[float64])
	if !ok {
		t.Fatalf("metric %q expected Gauge[float64], got %T", metricName, m.Data)
	}
	if len(data.DataPoints) != 1 {
		t.Fatalf("metric %q expected one datapoint, got %d", metricName, len(data.DataPoints))
	}

	_, frac := math.Modf(data.DataPoints[0].Value)
	if math.Abs(frac) <= 1e-12 {
		t.Fatalf("metric %q expected fractional seconds, got integer value %v", metricName, data.DataPoints[0].Value)
	}
}
