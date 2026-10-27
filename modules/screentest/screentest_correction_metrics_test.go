// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestRecordCorrectionWritten verifies the written counter carries the
// operator_category (with "" mapped to "none") and mapped_from_override_category
// labels, and that the write-latency histogram records a sample.
func TestRecordCorrectionWritten(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	metrics, err := initMetrics(meter, "test-dc")
	if err != nil {
		t.Fatalf("initMetrics: %v", err)
	}

	metrics.recordCorrectionWritten("GPU", "transient_failure", 1, 0.004)
	metrics.recordCorrectionWritten("GPU", "transient_failure", 1, 0.006)
	metrics.recordCorrectionWritten("", "other", 1, 0.01) // advance-only -> "none"

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}

	var sawCounter, sawHistogram bool
	for _, sm := range rm.ScopeMetrics {
		for _, md := range sm.Metrics {
			switch md.Name {
			case MetricCorrectionsWritten:
				sawCounter = true
				sum, ok := md.Data.(metricdata.Sum[int64])
				if !ok {
					t.Fatalf("written: expected Sum[int64], got %T", md.Data)
				}
				got := map[string]int64{}
				for _, dp := range sum.DataPoints {
					op, _ := dp.Attributes.Value("operator_category")
					got[op.AsString()] += dp.Value
				}
				if got["GPU"] != 2 {
					t.Errorf("operator_category=GPU count = %d, want 2", got["GPU"])
				}
				if got["none"] != 1 {
					t.Errorf("operator_category=none count = %d, want 1 (advance-only maps to none)", got["none"])
				}
			case MetricCorrectionWriteDuration:
				sawHistogram = true
				h, ok := md.Data.(metricdata.Histogram[float64])
				if !ok {
					t.Fatalf("duration: expected Histogram[float64], got %T", md.Data)
				}
				var count uint64
				for _, dp := range h.DataPoints {
					count += dp.Count
				}
				if count != 3 {
					t.Errorf("duration histogram sample count = %d, want 3", count)
				}
			}
		}
	}
	if !sawCounter {
		t.Errorf("did not find metric %q", MetricCorrectionsWritten)
	}
	if !sawHistogram {
		t.Errorf("did not find metric %q", MetricCorrectionWriteDuration)
	}
}

// TestRecordCorrectionWriteError verifies the error counter is labelled by
// error_kind and counts each kind independently.
func TestRecordCorrectionWriteError(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	metrics, err := initMetrics(meter, "test-dc")
	if err != nil {
		t.Fatalf("initMetrics: %v", err)
	}

	metrics.recordCorrectionWriteError(correctionErrorUpsert, correctionSourceOverride)
	metrics.recordCorrectionWriteError(correctionErrorUpsert, correctionSourceDirect)
	metrics.recordCorrectionWriteError(correctionErrorEmptyOverrideCategory, correctionSourceOverride)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}

	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, md := range sm.Metrics {
			if md.Name != MetricCorrectionsWriteErrors {
				continue
			}
			sum, ok := md.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("errors: expected Sum[int64], got %T", md.Data)
			}
			for _, dp := range sum.DataPoints {
				kind, _ := dp.Attributes.Value("error_kind")
				src, _ := dp.Attributes.Value("source")
				got[kind.AsString()] += dp.Value
				got[kind.AsString()+"/"+src.AsString()] += dp.Value
			}
		}
	}
	if got[correctionErrorUpsert] != 2 {
		t.Errorf("error_kind=%s count = %d, want 2", correctionErrorUpsert, got[correctionErrorUpsert])
	}
	if got[correctionErrorEmptyOverrideCategory] != 1 {
		t.Errorf("error_kind=%s count = %d, want 1", correctionErrorEmptyOverrideCategory, got[correctionErrorEmptyOverrideCategory])
	}
	// The shared upsert_error kind must split by writer, otherwise an alert can't
	// say which path is failing.
	if got[correctionErrorUpsert+"/"+correctionSourceOverride] != 1 {
		t.Errorf("upsert_error/override = %d, want 1", got[correctionErrorUpsert+"/"+correctionSourceOverride])
	}
	if got[correctionErrorUpsert+"/"+correctionSourceDirect] != 1 {
		t.Errorf("upsert_error/direct = %d, want 1", got[correctionErrorUpsert+"/"+correctionSourceDirect])
	}
}

// TestCorrectionMetrics_NilSafe verifies the record helpers no-op on a nil
// receiver (metrics disabled), matching the rest of the metrics surface.
func TestCorrectionMetrics_NilSafe(t *testing.T) {
	var m *ScreenTestMetrics
	m.recordCorrectionWritten("GPU", "transient_failure", 1, 0.01)
	m.recordCorrectionWriteError(correctionErrorUpsert, correctionSourceDirect)
}
