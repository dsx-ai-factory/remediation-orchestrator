// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	metricScreenTestParserCount = "maestro_screen_test_parser_count"

	// Attribute keys emitted by Record
	attrKeySchemaVersion = "schema_version"
	attrKeyStatus        = "status"
	attrKeyFailureStage  = "failure_stage"

	// Status attribute values
	StatusSuccess = "success"
	StatusFailure = "failure"
)

// ParserMetrics records OTel metrics for screentest result parsing.
type ParserMetrics struct {
	parseTotal metric.Int64Counter
	datacenter string
}

// NewParserMetrics creates a ParserMetrics that records OTel metrics for screentest result parsing.
// A nil *ParserMetrics is safe to use; Record is a no-op on nil.
func NewParserMetrics(datacenter string) (*ParserMetrics, error) {
	meter := otel.GetMeterProvider().Meter(
		"maestro-screentest-parser",
		metric.WithInstrumentationVersion("1.0.0"),
	)
	return initParserMetrics(meter, datacenter)
}

func initParserMetrics(meter metric.Meter, datacenter string) (*ParserMetrics, error) {
	counter, err := meter.Int64Counter(
		metricScreenTestParserCount,
		metric.WithDescription("Total number of screentest parse attempts. "+
			"for a schema_version (semver or 'unknown') "+
			"with a status ('success' or 'failure') "+
			"and a failure_stage ('' on success, or 'version_detection', 'schema_validation', 'parsing')."),
	)
	if err != nil {
		return nil, err
	}
	return &ParserMetrics{parseTotal: counter, datacenter: datacenter}, nil
}

// Record increments the parse counter. Safe to call on a nil receiver.
func (m *ParserMetrics) Record(ctx context.Context, schemaVersion, status, failureStage string) {
	if m == nil || m.parseTotal == nil {
		return
	}
	m.parseTotal.Add(ctx, 1, metric.WithAttributes(
		attribute.String(attrKeySchemaVersion, schemaVersion),
		attribute.String(attrKeyStatus, status),
		attribute.String(attrKeyFailureStage, failureStage),
		attribute.String("datacenter_name", m.datacenter),
	))
}
