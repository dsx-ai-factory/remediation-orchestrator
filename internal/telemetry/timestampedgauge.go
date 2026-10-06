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
	"fmt"
	"time"

	"go.opentelemetry.io/otel/metric"
)

// Timestamped gauges are needed because many Remediation Orchestrator gauge-producing jobs run on
// only one worker at a time, while all workers continue exporting their last
// recorded gauge values on every collection interval. Without a freshness signal,
// stale worker-local values and fresh values are indistinguishable in queries.
//
// This utility records a companion "<gauge>_last_updated_timestamp" metric with the
// same attributes as the gauge value, so dashboards can reliably select the most
// recent sample via joins/max-over-timestamp query patterns.
//
// Example query pattern:
//
//	maestro_syncnoderegistry_nodes_synced_total
//	  and on (k8s_pod_name, datacenter_name)
//	  topk by (datacenter_name) (
//	    1,
//	    maestro_syncnoderegistry_nodes_synced_total_last_updated_timestamp
//	  )
//
// The unit is "s", so an exporter applying OpenTelemetry unit naming publishes
// this series with a "_seconds" suffix. Remediation Orchestrator's metrics reach Grafana through
// the OTLP collector, which does not add it, so the bare name is what queries
// there must use. Confirm against your own pipeline before writing a query.

// TimestampMetricSuffix is appended to a gauge metric name to form its
// companion "last updated" unix-millis metric.
const TimestampMetricSuffix = "_last_updated_timestamp"

// TimestampMetricName returns the default timestamp metric name for a gauge.
func TimestampMetricName(gaugeName string) string {
	return gaugeName + TimestampMetricSuffix
}

// TimestampedIntGaugeConfig controls how a TimestampedIntGauge is created.
type TimestampedIntGaugeConfig struct {
	// GaugeName is the primary gauge metric name.
	GaugeName string
	// GaugeDescription is the description for the primary gauge metric.
	GaugeDescription string
	// GaugeOptions are additional options for the primary gauge metric.
	GaugeOptions []metric.Int64GaugeOption

	// TimestampName overrides the default timestamp metric name.
	// If empty, "<GaugeName>_last_updated_timestamp" is used.
	TimestampName string
	// TimestampDescription overrides the default timestamp metric description.
	TimestampDescription string
	// TimestampOptions are additional options for the timestamp gauge metric.
	TimestampOptions []metric.Float64GaugeOption

	// Now overrides the current time source and is primarily intended for tests.
	// If nil, time.Now is used.
	Now func() time.Time
}

// TimestampedIntGauge records a gauge value and updates its corresponding
// "last updated" unix-seconds gauge in the same call.
type TimestampedIntGauge struct {
	gaugeName     string
	timestampName string
	gauge         metric.Int64Gauge
	timestamp     metric.Float64Gauge
	now           func() time.Time
}

// NewTimestampedIntGauge creates both an int gauge and its timestamp gauge.
func NewTimestampedIntGauge(meter metric.Meter, cfg TimestampedIntGaugeConfig) (*TimestampedIntGauge, error) {
	if cfg.GaugeName == "" {
		return nil, fmt.Errorf("gauge name is required")
	}

	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	timestampName := cfg.TimestampName
	if timestampName == "" {
		timestampName = TimestampMetricName(cfg.GaugeName)
	}

	gaugeOptions := append(
		[]metric.Int64GaugeOption{metric.WithDescription(cfg.GaugeDescription)},
		cfg.GaugeOptions...,
	)
	mainGauge, err := meter.Int64Gauge(cfg.GaugeName, gaugeOptions...)
	if err != nil {
		return nil, fmt.Errorf("failed to create gauge %s: %w", cfg.GaugeName, err)
	}

	timestampDescription := cfg.TimestampDescription
	if timestampDescription == "" {
		timestampDescription = fmt.Sprintf(
			"Unix timestamp in seconds for the last update of %s",
			cfg.GaugeName,
		)
	}

	timestampOptions := append(
		[]metric.Float64GaugeOption{
			metric.WithDescription(timestampDescription),
			metric.WithUnit("s"),
		},
		cfg.TimestampOptions...,
	)
	timestampGauge, err := meter.Float64Gauge(timestampName, timestampOptions...)
	if err != nil {
		return nil, fmt.Errorf("failed to create timestamp gauge %s: %w", timestampName, err)
	}

	return &TimestampedIntGauge{
		gaugeName:     cfg.GaugeName,
		timestampName: timestampName,
		gauge:         mainGauge,
		timestamp:     timestampGauge,
		now:           nowFn,
	}, nil
}

// Record records the gauge value and updates the timestamp gauge with unix
// seconds derived from the configured now function (defaulting to time.Now).
// Record options (for example, attributes) are applied to both metrics.
func (g *TimestampedIntGauge) Record(ctx context.Context, value int64, opts ...metric.RecordOption) {
	g.RecordAt(ctx, value, g.now(), opts...)
}

// RecordAt is identical to Record but lets the caller supply the timestamp
// explicitly. Workflow callers pass workflow.Now(ctx) to keep emission
// deterministic and to satisfy the workflowcheck linter, which flags
// time.Now in workflow code.
func (g *TimestampedIntGauge) RecordAt(ctx context.Context, value int64, at time.Time, opts ...metric.RecordOption) {
	g.gauge.Record(ctx, value, opts...)
	g.timestamp.Record(ctx, float64(at.UnixNano())/1e9, opts...)
}

// GaugeName returns the primary gauge metric name.
func (g *TimestampedIntGauge) GaugeName() string {
	return g.gaugeName
}

// TimestampName returns the timestamp gauge metric name.
func (g *TimestampedIntGauge) TimestampName() string {
	return g.timestampName
}
