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
	"encoding/json"
	"fmt"
	"log/slog"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/interceptor"
)

const (
	activityArgsSize   = "maestro_temporal_activity_args_size_bytes"
	activityResultSize = "maestro_temporal_activity_result_size_bytes"
	activitySizeAlert  = "maestro_temporal_activity_size_alerts_total"
)

const (
	warningSizeThreshold         = 256 * 1024      // 256KB
	criticalWarningSizeThreshold = 1024 * 1024     // 1MB
	errorSizeThreshold           = 2 * 1024 * 1024 // 2MB
)

// ActivityMetricsInterceptor records OpenTelemetry metrics for temporal activity argument and return sizes
type ActivityMetricsInterceptor struct {
	interceptor.WorkerInterceptorBase
	meter            metric.Meter
	argsSizeHist     metric.Float64Histogram
	resultSizeHist   metric.Float64Histogram
	sizeAlertCounter metric.Int64Counter
	datacenter       string
	logger           *slog.Logger
}

// NewActivityMetricsInterceptor creates a new activity metrics interceptor
func NewActivityMetricsInterceptor(datacenter string) (*ActivityMetricsInterceptor, error) {
	meterProvider := otel.GetMeterProvider()
	meter := meterProvider.Meter(
		"maestro-temporal-activity-metrics",
		metric.WithInstrumentationVersion("1.0.0"),
	)

	boundaries := []float64{
		1024, 4096, 16384, 65536, 262144, 1048576, 2097152, 4194304, 10485760,
	}

	argsSizeHist, err := meter.Float64Histogram(
		activityArgsSize,
		metric.WithDescription("Size in bytes of temporal activity arguments"),
		metric.WithExplicitBucketBoundaries(boundaries...),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create args size histogram: %w", err)
	}

	resultSizeHist, err := meter.Float64Histogram(
		activityResultSize,
		metric.WithDescription("Size in bytes of temporal activity return values"),
		metric.WithExplicitBucketBoundaries(boundaries...),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create result size histogram: %w", err)
	}

	sizeAlertCounter, err := meter.Int64Counter(
		activitySizeAlert,
		metric.WithDescription("Number of temporal activity size alerts by severity"),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create size alert counter: %w", err)
	}

	logger := slog.Default().With("component", "activity-metrics-interceptor")

	return &ActivityMetricsInterceptor{
		meter:            meter,
		argsSizeHist:     argsSizeHist,
		resultSizeHist:   resultSizeHist,
		sizeAlertCounter: sizeAlertCounter,
		datacenter:       datacenter,
		logger:           logger,
	}, nil
}

func (a *ActivityMetricsInterceptor) recordArgsSize(args interface{}, activityType string) {
	argsSize, err := calculateDataSize(args)
	if err != nil {
		a.logger.Warn("Failed to calculate args size", "error", err, "activity_type", activityType)
		return
	}

	go func(argsSize int, activityType string) {
		attrs := []attribute.KeyValue{
			attribute.String("activity_type", activityType),
			attribute.String("datacenter_name", a.datacenter),
		}

		// Record histogram metric
		backgroundCtx := context.Background()
		a.argsSizeHist.Record(backgroundCtx, float64(argsSize), metric.WithAttributes(attrs...))

		// Record size alert if needed
		a.recordSizeAlert(backgroundCtx, argsSize, activityType, "args")
	}(argsSize, activityType)
}

func (a *ActivityMetricsInterceptor) recordResultSize(result interface{}, activityType string) {
	resultSize, err := calculateDataSize(result)
	if err != nil {
		a.logger.Warn("Failed to calculate result size", "error", err, "activity_type", activityType)
		return
	}

	go func(resultSize int, activityType string) {
		attrs := []attribute.KeyValue{
			attribute.String("activity_type", activityType),
			attribute.String("datacenter_name", a.datacenter),
		}

		// Record histogram metric
		backgroundCtx := context.Background()
		a.resultSizeHist.Record(backgroundCtx, float64(resultSize), metric.WithAttributes(attrs...))

		// Record size alert if needed
		a.recordSizeAlert(backgroundCtx, resultSize, activityType, "return")
	}(resultSize, activityType)
}

func calculateDataSize(data interface{}) (int, error) {
	serialized, err := json.Marshal(data)
	if err != nil {
		return 0, fmt.Errorf("failed to marshal data for size calculation: %w", err)
	}
	return len(serialized), nil
}

func formatSize(bytes int) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}

func (a *ActivityMetricsInterceptor) recordSizeAlert(ctx context.Context, size int, activityType, dataType string) {
	var severity string
	var shouldAlert bool

	if size >= errorSizeThreshold {
		severity = "error"
		shouldAlert = true
	} else if size >= criticalWarningSizeThreshold {
		severity = "critical_warning"
		shouldAlert = true
	} else if size >= warningSizeThreshold {
		severity = "warning"
		shouldAlert = true
	}

	if shouldAlert {
		attrs := []attribute.KeyValue{
			attribute.String("activity_type", activityType),
			attribute.String("data_type", dataType),
			attribute.String("severity", severity),
			attribute.String("datacenter_name", a.datacenter),
			attribute.Int64("size_bytes", int64(size)),
		}

		a.sizeAlertCounter.Add(ctx, 1, metric.WithAttributes(attrs...))

		logLevel := slog.LevelWarn
		if severity == "error" {
			logLevel = slog.LevelError
		}

		a.logger.Log(ctx, logLevel, "Activity data size threshold exceeded",
			"activity_type", activityType,
			"data_type", dataType,
			"severity", severity,
			"size_bytes", size,
			"size_formatted", formatSize(size),
			"threshold_warning", formatSize(warningSizeThreshold),
			"threshold_error", formatSize(errorSizeThreshold),
			"datacenter", a.datacenter,
		)
	}
}

func (a *ActivityMetricsInterceptor) InterceptActivity(
	ctx context.Context,
	next interceptor.ActivityInboundInterceptor,
) interceptor.ActivityInboundInterceptor {
	i := &activityMetricsActivityInterceptor{root: a}
	i.Next = next
	return i
}

type activityMetricsActivityInterceptor struct {
	interceptor.ActivityInboundInterceptorBase
	root *ActivityMetricsInterceptor
}

func (a *activityMetricsActivityInterceptor) ExecuteActivity(
	ctx context.Context,
	input *interceptor.ExecuteActivityInput,
) (interface{}, error) {
	activityType := "unknown_activity"
	if info := activity.GetInfo(ctx); info.ActivityType.Name != "" {
		activityType = info.ActivityType.Name
	}

	if len(input.Args) > 0 {
		a.root.recordArgsSize(input.Args, activityType)
	}

	// Execute the actual activity
	result, err := a.Next.ExecuteActivity(ctx, input)

	if err == nil && result != nil {
		a.root.recordResultSize(result, activityType)
	}

	return result, err
}
