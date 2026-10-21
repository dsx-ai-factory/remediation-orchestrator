// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalcodec

import (
	"context"
	"fmt"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	payloadSizeMetric        = "maestro_temporal_payload_size_bytes"
	compressionMetric        = "maestro_temporal_payload_compression_total"
	codecDurationMetric      = "maestro_temporal_codec_duration_seconds"
	codecErrorsMetric        = "maestro_temporal_codec_errors_total"
	compressionEnabledMetric = "maestro_temporal_payload_compression_enabled"

	sourceSDK     = "sdk"
	sourceHistory = "history"
	sourceHTTP    = "http"
)

type codecMetrics struct {
	size        metric.Int64Histogram
	compression metric.Int64Counter
	duration    metric.Float64Histogram
	errors      metric.Int64Counter
	enabled     metric.Int64Gauge
}

// History converters exist before startup initializes telemetry; defer binding
// instruments until the first operation or the explicit startup gauge update.
var loadMetrics = sync.OnceValues(func() (*codecMetrics, error) {
	return newCodecMetrics(otel.Meter("maestro-temporal-codec"))
})

func newCodecMetrics(meter metric.Meter) (*codecMetrics, error) {
	m := &codecMetrics{}
	var err error
	m.size, err = meter.Int64Histogram(payloadSizeMetric,
		metric.WithDescription("Serialized payload bytes before and after successful encoding, including metadata"),
		metric.WithUnit("By"),
		metric.WithExplicitBucketBoundaries(1024, 4096, 16384, 65536, 262144, 1048576, 2097152, 4194304, 10485760))
	if err != nil {
		return nil, fmt.Errorf("create payload size metric: %w", err)
	}
	m.compression, err = meter.Int64Counter(compressionMetric,
		metric.WithDescription("Successfully encoded payloads by compression decision"))
	if err != nil {
		return nil, fmt.Errorf("create compression decision metric: %w", err)
	}
	m.duration, err = meter.Float64Histogram(codecDurationMetric,
		metric.WithDescription("Seconds per codec call, including failed calls"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.00001, 0.0001, 0.001, 0.01, 0.1, 1, 10))
	if err != nil {
		return nil, fmt.Errorf("create codec duration metric: %w", err)
	}
	m.errors, err = meter.Int64Counter(codecErrorsMetric,
		metric.WithDescription("Failed codec calls by operation"))
	if err != nil {
		return nil, fmt.Errorf("create codec error metric: %w", err)
	}
	m.enabled, err = meter.Int64Gauge(compressionEnabledMetric,
		metric.WithDescription("Whether Maestro startup configuration enables compressed Temporal writes (0 or 1)"))
	if err != nil {
		return nil, fmt.Errorf("create compression enabled metric: %w", err)
	}
	return m, nil
}

func (m *codecMetrics) recordPayload(source, outcome string, before, after int) {
	ctx := context.Background()
	m.size.Record(ctx, int64(before), metric.WithAttributes(attribute.String("source", source), attribute.String("stage", "before")))
	m.size.Record(ctx, int64(after), metric.WithAttributes(attribute.String("source", source), attribute.String("stage", "after")))
	m.compression.Add(ctx, 1, metric.WithAttributes(attribute.String("source", source), attribute.String("outcome", outcome)))
}

func (m *codecMetrics) recordOperation(source, operation string, start time.Time, err error) {
	ctx := context.Background()
	attrs := metric.WithAttributes(attribute.String("source", source), attribute.String("operation", operation))
	m.duration.Record(ctx, time.Since(start).Seconds(), attrs)
	if err != nil {
		m.errors.Add(ctx, 1, attrs)
	}
}

func (m *codecMetrics) recordEnabled(ctx context.Context, enabled bool) {
	var value int64
	if enabled {
		value = 1
	}
	m.enabled.Record(ctx, value)
}

// RecordCompressionEnabled publishes the process startup setting. Call it once
// from Maestro startup so read-only converters cannot overwrite the writer state.
func RecordCompressionEnabled(ctx context.Context, enabled bool) error {
	m, err := loadMetrics()
	if err != nil {
		return err
	}
	m.recordEnabled(ctx, enabled)
	return nil
}
