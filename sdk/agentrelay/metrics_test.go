// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agentrelay

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestBoundedLogValue(t *testing.T) {
	if got := boundedLogValue("request-1"); got != "request-1" {
		t.Errorf("boundedLogValue(short) = %q, want request-1", got)
	}

	got := boundedLogValue(strings.Repeat("x", maxLoggedValueBytes+1))
	if len(got) > maxLoggedValueBytes {
		t.Errorf("boundedLogValue(long) length = %d, want at most %d", len(got), maxLoggedValueBytes)
	}
	if !strings.HasSuffix(got, truncatedLogSuffix) {
		t.Errorf("boundedLogValue(long) = %q, want truncated suffix", got)
	}
}

func newTestMetrics(t *testing.T) *Metrics {
	t.Helper()
	metrics, err := NewMetrics(noop.NewMeterProvider())
	if err != nil {
		t.Fatalf("NewMetrics() error = %v", err)
	}
	return metrics
}

func newCollectingTestMetrics(t *testing.T) (*Metrics, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("meter provider shutdown error = %v", err)
		}
	})
	metrics, err := NewMetrics(provider)
	if err != nil {
		t.Fatalf("NewMetrics() error = %v", err)
	}
	return metrics, reader
}

func assertRequestMetrics(t *testing.T, reader *sdkmetric.ManualReader, protocol, operation, status string) {
	t.Helper()
	var resourceMetrics metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &resourceMetrics); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}

	wantAttrs := map[string]string{"protocol": protocol, "operation": operation, "status": status}
	seenRequestCounter := false
	seenUpstreamCounter := false
	seenHistogram := false
	for _, scopeMetrics := range resourceMetrics.ScopeMetrics {
		for _, collected := range scopeMetrics.Metrics {
			switch data := collected.Data.(type) {
			case metricdata.Sum[int64]:
				if collected.Name == "remediation_orchestrator_agent_requests_total" && len(data.DataPoints) == 1 && data.DataPoints[0].Value == 1 {
					assertMetricAttributes(t, data.DataPoints[0].Attributes, wantAttrs)
					seenRequestCounter = true
				}
				if collected.Name == "remediation_orchestrator_agent_upstream_requests_total" && len(data.DataPoints) == 1 && data.DataPoints[0].Value == 1 {
					assertMetricAttributes(t, data.DataPoints[0].Attributes, wantAttrs)
					seenUpstreamCounter = true
				}
			case metricdata.Histogram[float64]:
				if collected.Name == "remediation_orchestrator_agent_request_duration_seconds" && len(data.DataPoints) == 1 && data.DataPoints[0].Count == 1 {
					assertMetricAttributes(t, data.DataPoints[0].Attributes, wantAttrs)
					seenHistogram = true
				}
			}
		}
	}
	if !seenRequestCounter || !seenUpstreamCounter || !seenHistogram {
		t.Errorf("collected relay metrics: requests=%t upstream=%t duration=%t", seenRequestCounter, seenUpstreamCounter, seenHistogram)
	}
}

func TestMetricsRecordsMTLSHandshakeFailures(t *testing.T) {
	metrics, reader := newCollectingTestMetrics(t)
	metrics.RecordMTLSHandshakeFailure(protocolGRPC)

	var resourceMetrics metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &resourceMetrics); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	for _, scopeMetrics := range resourceMetrics.ScopeMetrics {
		for _, collected := range scopeMetrics.Metrics {
			data, ok := collected.Data.(metricdata.Sum[int64])
			if !ok || collected.Name != "remediation_orchestrator_agent_mtls_handshake_failures_total" {
				continue
			}
			if len(data.DataPoints) != 1 || data.DataPoints[0].Value != 1 {
				t.Fatalf("mTLS failure data points = %#v, want one failure", data.DataPoints)
			}
			assertMetricAttributes(t, data.DataPoints[0].Attributes, map[string]string{"protocol": protocolGRPC})
			return
		}
	}
	t.Fatal("mTLS handshake failure metric was not collected")
}

func assertMetricAttributes(t *testing.T, attrs attribute.Set, want map[string]string) {
	t.Helper()
	for key, wantValue := range want {
		value, ok := attrs.Value(attribute.Key(key))
		if !ok {
			t.Errorf("metric attribute %s is missing", key)
			continue
		}
		if got := value.AsString(); got != wantValue {
			t.Errorf("metric attribute %s = %q, want %q", key, got, wantValue)
		}
	}
}
