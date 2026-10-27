// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Correction-capture observation metrics. These instruments make the writer's health queryable
// (write rate by category, error rate by kind, write latency) so a production
// cluster can alert on capture problems before correction_capture_enabled is
// flipped on. Kept apart from the per-failure classification metrics in
// screentest_metrics.go since they form a distinct observability subset and the
// instruments register together.
const (
	// MetricCorrectionsWritten counts operator corrections written, labelled by
	// operator_category (the 7-value operator label, or "none" for an
	// advance-only override) and mapped_from_override_category (the raw override
	// disposition). One increment per correction written; history events are
	// not counted separately.
	MetricCorrectionsWritten = "maestro_screentest_corrections_written_total"

	// MetricCorrectionsWriteErrors counts correction-write failures labelled by
	// error_kind (one of the skip/error paths in the correction writers) and
	// source (which writer hit it).
	MetricCorrectionsWriteErrors = "maestro_screentest_corrections_write_errors_total"

	// MetricCorrectionWriteDuration records the wall-clock latency of one
	// correction write call in seconds — a single upsert on the override path,
	// or one transactional batch from the correction endpoint.
	MetricCorrectionWriteDuration = "maestro_screentest_corrections_write_duration_seconds"

	// error_kind label values — the skip/error sites in
	// captureCorrectionsAfterOverride and the correction endpoint.
	correctionErrorEmptyOverrideCategory = "empty_override_category"
	correctionErrorLookup                = "lookup_error"
	correctionErrorUpsert                = "upsert_error"

	// source label values — which writer produced the error. Also persisted to
	// correction history's source column, so renaming one is a schema change.
	correctionSourceOverride = "override"
	correctionSourceDirect   = "direct"

	// operatorCategoryNone is the operator_category label value for an
	// advance-only override (no operator label supplied; the row stores NULL).
	operatorCategoryNone = "none"

	// mappedFromOverrideNone is the mapped_from_override_category label value
	// for a correction recorded directly by an operator, with no override
	// behind it (the row stores NULL).
	mappedFromOverrideNone = "none"
)

// registerCorrectionCaptureMetrics builds the correction-writer instruments onto
// m, split out of initMetrics so the instruments live next to the methods that
// record them.
func (m *ScreenTestMetrics) registerCorrectionCaptureMetrics(meter metric.Meter) error {
	var err error
	m.correctionsWrittenCounter, err = meter.Int64Counter(
		MetricCorrectionsWritten,
		metric.WithDescription("Operator corrections written, labelled by operator_category and mapped_from_override_category"),
	)
	if err != nil {
		return err
	}

	m.correctionsWriteErrorsCounter, err = meter.Int64Counter(
		MetricCorrectionsWriteErrors,
		metric.WithDescription("Operator-correction write failures labelled by error_kind and source"),
	)
	if err != nil {
		return err
	}

	// Sub-millisecond to a few seconds: a local INSERT is normally low-ms, with
	// headroom for a saturated pool or stuck DB (the writer imposes its own
	// 30s timeout).
	m.correctionWriteDurationHistogram, err = meter.Float64Histogram(
		MetricCorrectionWriteDuration,
		metric.WithDescription("Wall-clock duration of one correction write call in seconds"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5),
	)
	if err != nil {
		return err
	}

	return nil
}

// recordCorrectionWritten records one successful correction write of rows rows:
// it adds rows to the written counter (labelled by operator_category — "none"
// for an advance-only override — and mapped_from_override_category) and records
// a single write-latency sample, because the histogram measures one call, not
// one row. Nil-safe.
func (m *ScreenTestMetrics) recordCorrectionWritten(operatorCategory, mappedFromOverrideCategory string, rows int, durationSeconds float64) {
	if m == nil || rows <= 0 {
		return
	}
	opCat := operatorCategory
	if opCat == "" {
		opCat = operatorCategoryNone
	}
	mappedCat := mappedFromOverrideCategory
	if mappedCat == "" {
		mappedCat = mappedFromOverrideNone
	}
	if m.correctionsWrittenCounter != nil {
		m.correctionsWrittenCounter.Add(
			context.Background(),
			int64(rows),
			metric.WithAttributes(
				attribute.String("datacenter_name", m.datacenter),
				attribute.String("operator_category", opCat),
				attribute.String("mapped_from_override_category", mappedCat),
			),
		)
	}
	if m.correctionWriteDurationHistogram != nil {
		// Latency is not labelled by category — keep the histogram low-cardinality.
		m.correctionWriteDurationHistogram.Record(
			context.Background(),
			durationSeconds,
			metric.WithAttributes(attribute.String("datacenter_name", m.datacenter)),
		)
	}
}

// recordCorrectionWriteError increments the write-error counter for the given
// error_kind (a small bounded enum) and source (override or direct). Nil-safe.
func (m *ScreenTestMetrics) recordCorrectionWriteError(errorKind, source string) {
	if m == nil || m.correctionsWriteErrorsCounter == nil {
		return
	}
	m.correctionsWriteErrorsCounter.Add(
		context.Background(),
		1,
		metric.WithAttributes(
			attribute.String("datacenter_name", m.datacenter),
			attribute.String("error_kind", errorKind),
			attribute.String("source", source),
		),
	)
}
