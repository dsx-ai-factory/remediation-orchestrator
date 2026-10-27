// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	MetricStoreOperationDuration = "maestro_screentest_store_duration_seconds"
	MetricStoreOperationsTotal   = "maestro_screentest_store_operations_total"
)

// StoreMetrics holds the OpenTelemetry metric instruments for results-store
// operations. The type is exported so the platform loader can build an
// instance via InitStoreMetrics and thread it into NewStore; the recording
// methods stay package-private and are not part of the external API. A nil
// *StoreMetrics is safe — every recording method is a no-op against a nil
// receiver.
type StoreMetrics struct {
	durationHistogram metric.Float64Histogram
	operationCounter  metric.Int64Counter
	datacenter        string
}

// InitStoreMetrics registers the results-store OTEL instruments on the global
// MeterProvider and returns a handle, which is threaded into NewStore. The
// receiver methods (recordDuration, recordResult) are nil-safe, so passing nil
// disables recording.
func InitStoreMetrics(datacenter string) (*StoreMetrics, error) {
	meter := otel.GetMeterProvider().Meter(
		"maestro-screentest-store-metrics",
		metric.WithInstrumentationVersion("1.0.0"),
	)

	durationHistogram, err := meter.Float64Histogram(
		MetricStoreOperationDuration,
		metric.WithDescription("Duration of screentest store operations in seconds"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.01, 0.1, 1, 10),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create duration histogram: %w", err)
	}

	operationCounter, err := meter.Int64Counter(
		MetricStoreOperationsTotal,
		metric.WithDescription("Total number of screentest store operations"),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create operation counter: %w", err)
	}

	return &StoreMetrics{
		durationHistogram: durationHistogram,
		operationCounter:  operationCounter,
		datacenter:        datacenter,
	}, nil
}

func (m *StoreMetrics) recordDuration(operation string, status string, durationSeconds float64) {
	if m == nil || m.durationHistogram == nil {
		return
	}
	m.durationHistogram.Record(
		context.Background(),
		durationSeconds,
		metric.WithAttributes(
			attribute.String("operation", operation),
			attribute.String("status", status),
			attribute.String("datacenter_name", m.datacenter),
		),
	)
}

func (m *StoreMetrics) recordResult(operation string, status string) {
	if m == nil || m.operationCounter == nil {
		return
	}
	m.operationCounter.Add(
		context.Background(),
		1,
		metric.WithAttributes(
			attribute.String("operation", operation),
			attribute.String("status", status),
			attribute.String("datacenter_name", m.datacenter),
		),
	)
}
