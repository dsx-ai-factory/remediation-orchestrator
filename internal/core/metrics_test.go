// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package core

import (
	"context"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/telemetry"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func TestRecordCircuitBreakerTrippedGaugeEmitsTenantAlongsideDatacenterName(t *testing.T) {
	tenantcontext.ConfigureMetricTenant("configured-default", "", "")
	t.Cleanup(func() { tenantcontext.ConfigureMetricTenant("", "", "") })
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	gauge, err := telemetry.NewTimestampedIntGauge(
		meterProvider.Meter("test"),
		telemetry.TimestampedIntGaugeConfig{GaugeName: MetricCircuitBreakerTripped},
	)
	if err != nil {
		t.Fatalf("failed to create circuit breaker gauge: %v", err)
	}

	m := &metrics{circuitBreakerTrippedGauge: gauge}
	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), tenant.DefaultTenantUUID.String())
	ctx = tenantcontext.WithTenantIDInContext(ctx, tenant.DefaultTenantID)
	m.recordCircuitBreakerTrippedGauge(ctx, "datacenter-id", "cluster-id", "script.star", "workflow", 1)

	var resourceMetrics metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &resourceMetrics); err != nil {
		t.Fatalf("failed to collect metrics: %v", err)
	}

	for _, metricName := range []string{
		MetricCircuitBreakerTripped,
		telemetry.TimestampMetricName(MetricCircuitBreakerTripped),
	} {
		attrs := metricAttributes(t, resourceMetrics, metricName)
		if got := attrs["tenant"]; got != "configured-default" {
			t.Errorf("%s tenant = %q, want %q", metricName, got, "configured-default")
		}
		if got := attrs["datacenter_name"]; got != tenant.DefaultTenantID {
			t.Errorf("%s datacenter_name = %q, want %q", metricName, got, tenant.DefaultTenantID)
		}
	}
}

func metricAttributes(t *testing.T, resourceMetrics metricdata.ResourceMetrics, metricName string) map[string]string {
	t.Helper()
	for _, scopeMetrics := range resourceMetrics.ScopeMetrics {
		for _, collectedMetric := range scopeMetrics.Metrics {
			if collectedMetric.Name != metricName {
				continue
			}
			attrs := make(map[string]string)
			switch data := collectedMetric.Data.(type) {
			case metricdata.Gauge[int64]:
				if len(data.DataPoints) != 1 {
					t.Fatalf("%s data points = %d, want 1", metricName, len(data.DataPoints))
				}
				for _, attr := range data.DataPoints[0].Attributes.ToSlice() {
					attrs[string(attr.Key)] = attr.Value.AsString()
				}
			case metricdata.Gauge[float64]:
				if len(data.DataPoints) != 1 {
					t.Fatalf("%s data points = %d, want 1", metricName, len(data.DataPoints))
				}
				for _, attr := range data.DataPoints[0].Attributes.ToSlice() {
					attrs[string(attr.Key)] = attr.Value.AsString()
				}
			default:
				t.Fatalf("%s has unexpected data type %T", metricName, collectedMetric.Data)
			}
			return attrs
		}
	}
	t.Fatalf("metric %s not found", metricName)
	return nil
}
