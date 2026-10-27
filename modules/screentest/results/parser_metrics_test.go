// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser/factory"
)

func TestInitParserMetrics(t *testing.T) {
	meter := noop.NewMeterProvider().Meter("test")
	m, err := initParserMetrics(meter, "test-dc")
	if err != nil {
		t.Fatalf("initParserMetrics() error = %v", err)
	}
	if m == nil {
		t.Fatal("initParserMetrics() returned nil")
	}
	if m.parseTotal == nil {
		t.Error("parseTotal is nil")
	}
}

func TestParserMetrics_Record(t *testing.T) {
	tests := []struct {
		name          string
		schemaVersion string
		status        string
		failureStage  string
	}{
		{
			name:          "success",
			schemaVersion: "1.0.2",
			status:        StatusSuccess,
			failureStage:  "",
		},
		{
			name:          "version_detection failure",
			schemaVersion: "unknown",
			status:        StatusFailure,
			failureStage:  factory.StageVersionDetection,
		},
		{
			name:          "schema_validation failure",
			schemaVersion: "1.0.2",
			status:        StatusFailure,
			failureStage:  factory.StageSchemaValidation,
		},
		{
			name:          "parsing failure",
			schemaVersion: "2.0.0",
			status:        StatusFailure,
			failureStage:  factory.StageParsing,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := sdkmetric.NewManualReader()
			provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
			meter := provider.Meter("test")

			m, err := initParserMetrics(meter, "test-dc")
			if err != nil {
				t.Fatalf("initParserMetrics() error = %v", err)
			}

			m.Record(context.Background(), tt.schemaVersion, tt.status, tt.failureStage)

			var rm metricdata.ResourceMetrics
			if err := reader.Collect(context.Background(), &rm); err != nil {
				t.Fatalf("Collect() error = %v", err)
			}

			var found bool
			for _, scopeMetrics := range rm.ScopeMetrics {
				for _, metric := range scopeMetrics.Metrics {
					if metric.Name != metricScreenTestParserCount {
						continue
					}
					found = true
					sum, ok := metric.Data.(metricdata.Sum[int64])
					if !ok {
						t.Fatalf("expected Sum[int64], got %T", metric.Data)
					}
					if len(sum.DataPoints) != 1 {
						t.Fatalf("expected 1 data point, got %d", len(sum.DataPoints))
					}
					dp := sum.DataPoints[0]
					if dp.Value != 1 {
						t.Errorf("count = %d, want 1", dp.Value)
					}
					attrs := dp.Attributes.ToSlice()
					got := make(map[string]string, len(attrs))
					for _, a := range attrs {
						got[string(a.Key)] = a.Value.AsString()
					}
					if got["schema_version"] != tt.schemaVersion {
						t.Errorf("schema_version = %q, want %q", got["schema_version"], tt.schemaVersion)
					}
					if got["status"] != tt.status {
						t.Errorf("status = %q, want %q", got["status"], tt.status)
					}
					if got["failure_stage"] != tt.failureStage {
						t.Errorf("failure_stage = %q, want %q", got["failure_stage"], tt.failureStage)
					}
					if got["datacenter_name"] != "test-dc" {
						t.Errorf("datacenter_name = %q, want %q", got["datacenter_name"], "test-dc")
					}
				}
			}
			if !found {
				t.Errorf("metric %s not found in collected data", metricScreenTestParserCount)
			}
		})
	}
}

func TestParserMetrics_NilSafe(t *testing.T) {
	ctx := context.Background()

	t.Run("nil pointer", func(t *testing.T) {
		var m *ParserMetrics
		m.Record(ctx, "1.0.2", StatusSuccess, "")
	})

	t.Run("nil counter", func(t *testing.T) {
		m := &ParserMetrics{parseTotal: nil}
		m.Record(ctx, "1.0.2", StatusSuccess, "")
	})
}
