// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package indexer

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/telemetry"
)

const (
	// MetricIndexingDelay tracks indexing delays with a "delay_type" attribute.
	//
	// Delay Types:
	//   - from_start:        Time from workflow start to first analysis (initial only)
	//   - from_completion:   Time from workflow completion to analysis (terminal only)
	//   - between_analysis:  Time between consecutive analysis runs (re-analysis only)
	//
	// Why Each Matters:
	//   | delay_type       | SLO Question                                              |
	//   |------------------|-----------------------------------------------------------|
	//   | from_start       | How fast do we first observe new workflows?               |
	//   | between_analysis | How often are we refreshing data for running workflows?   |
	//   | from_completion  | How fast do we capture the final state after completion?  |
	//
	// Note: A completed workflow that was previously analyzed will record BOTH
	// between_analysis (time since last analysis) AND from_completion (time since
	// workflow finished). These measure different things - a workflow may complete
	// 1 second after an analysis, then wait 14 minutes for the next analysis run.
	//
	// A check that skips the replay records no sample.
	MetricIndexingDelay = "maestro_scriptindexer_indexing_delay_seconds"

	// MetricIndexingOperationsTotal tracks total indexing operations by result
	MetricIndexingOperationsTotal = "maestro_scriptindexer_indexing_operations_total"

	// MetricWorkflowQueueSize tracks workflow counts with a "type" attribute:
	// - type="pending": total workflows waiting to be indexed
	// - type="batch": workflows in the current processing batch
	MetricWorkflowQueueSize = "maestro_scriptindexer_workflow_queue_size"

	// MetricRetentionDeletedTotal tracks retention cleanup deletions by type:
	// - type="skipped_runs": workflow runs with skip_indexing=TRUE
	// - type="old_events": events older than retention period
	MetricRetentionDeletedTotal = "maestro_scriptindexer_retention_deleted_total"
)

// IndexerMetrics holds the OTel metrics for the indexer.
type IndexerMetrics struct {
	meter                   metric.Meter
	indexingDelay           metric.Float64Histogram
	indexingOperationsTotal metric.Int64Counter
	workflowQueueSize       *telemetry.TimestampedIntGauge
	retentionDeletedTotal   metric.Int64Counter
}

// NewIndexerMetrics creates and registers metrics for the indexer
// using the provided OTel meter.
func NewIndexerMetrics(meter metric.Meter) (*IndexerMetrics, error) {
	// Bucket boundaries for indexing delay (in seconds)
	// Covers short delays (seconds) to long delays (days)
	delayBoundaries := []float64{
		1,                // 1 second
		5,                // 5 seconds
		10,               // 10 seconds
		30,               // 30 seconds
		60,               // 1 minute
		60 * 2,           // 2 minutes
		60 * 5,           // 5 minutes
		60 * 10,          // 10 minutes
		60 * 15,          // 15 minutes
		60 * 30,          // 30 minutes
		60 * 60,          // 1 hour
		60 * 60 * 2,      // 2 hours
		60 * 60 * 4,      // 4 hours
		60 * 60 * 8,      // 8 hours
		60 * 60 * 12,     // 12 hours
		60 * 60 * 24,     // 24 hours
		60 * 60 * 24 * 2, // 48 hours
		60 * 60 * 24 * 7, // 7 days
	}

	indexingDelay, err := meter.Float64Histogram(
		MetricIndexingDelay,
		metric.WithDescription("Indexing delay in seconds by delay_type (from_start, from_completion, between_analysis)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(delayBoundaries...),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create indexing delay histogram: %w", err)
	}

	indexingOperationsTotal, err := meter.Int64Counter(
		MetricIndexingOperationsTotal,
		metric.WithDescription("Total number of indexing operations by result (success, unchanged, error, expired)"),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create indexing operations counter: %w", err)
	}

	workflowQueueSize, err := telemetry.NewTimestampedIntGauge(meter, telemetry.TimestampedIntGaugeConfig{
		GaugeName:        MetricWorkflowQueueSize,
		GaugeDescription: "Number of workflows by queue type (pending=waiting to be indexed, batch=currently being processed)",
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create workflow queue size gauge: %w", err)
	}

	retentionDeletedTotal, err := meter.Int64Counter(
		MetricRetentionDeletedTotal,
		metric.WithDescription("Total records deleted by retention cleanup by type (skipped_runs, old_events)"),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create retention deleted counter: %w", err)
	}

	return &IndexerMetrics{
		meter:                   meter,
		indexingDelay:           indexingDelay,
		indexingOperationsTotal: indexingOperationsTotal,
		workflowQueueSize:       workflowQueueSize,
		retentionDeletedTotal:   retentionDeletedTotal,
	}, nil
}

// RecordIndexingSuccess records metrics for a successfully indexed workflow
func (m *IndexerMetrics) RecordIndexingSuccess(ctx context.Context, status string, startedAt time.Time, completedAt, lastAnalyzedAt *time.Time, extraAttrs ...attribute.KeyValue) {
	if m == nil {
		return
	}

	now := time.Now()

	// Determine if this is a first-time analysis or re-analysis
	isReanalysis := lastAnalyzedAt != nil
	analysisType := "initial"
	if isReanalysis {
		analysisType = "reanalysis"
	}

	baseAttrs := append(append([]attribute.KeyValue(nil), extraAttrs...),
		attribute.String("workflow_status", status),
		attribute.String("analysis_type", analysisType),
	)

	if isReanalysis {
		// Record delay between analysis runs (only for re-analysis)
		delayBetweenAnalysis := now.Sub(*lastAnalyzedAt).Seconds()
		attrs := append(baseAttrs, attribute.String("delay_type", "between_analysis"))
		m.indexingDelay.Record(ctx, delayBetweenAnalysis, metric.WithAttributes(attrs...))
	} else {
		// Record delay from start (only for initial analysis)
		delayFromStart := now.Sub(startedAt).Seconds()
		attrs := append(baseAttrs, attribute.String("delay_type", "from_start"))
		m.indexingDelay.Record(ctx, delayFromStart, metric.WithAttributes(attrs...))
	}

	// Record delay from completion (only for completed workflows)
	if completedAt != nil && IsTerminalStatus(status) {
		delayFromCompletion := now.Sub(*completedAt).Seconds()
		attrs := append(baseAttrs, attribute.String("delay_type", "from_completion"))
		m.indexingDelay.Record(ctx, delayFromCompletion, metric.WithAttributes(attrs...))
	}

	// Record operation count
	opAttrs := append(baseAttrs, attribute.String("result", "success"))
	m.indexingOperationsTotal.Add(ctx, 1, metric.WithAttributes(opAttrs...))
}

// RecordIndexingError records metrics for a failed indexing attempt
func (m *IndexerMetrics) RecordIndexingError(ctx context.Context, status, errorType string, extraAttrs ...attribute.KeyValue) {
	if m == nil {
		return
	}

	attrs := append(append([]attribute.KeyValue(nil), extraAttrs...),
		attribute.String("workflow_status", status),
		attribute.String("result", "error"),
		attribute.String("error_type", errorType),
	)

	m.indexingOperationsTotal.Add(ctx, 1, metric.WithAttributes(attrs...))
}

// RecordIndexingExpired records metrics for an expired workflow
func (m *IndexerMetrics) RecordIndexingExpired(ctx context.Context, lastKnownStatus string, extraAttrs ...attribute.KeyValue) {
	if m == nil {
		return
	}

	attrs := append(append([]attribute.KeyValue(nil), extraAttrs...),
		attribute.String("workflow_status", lastKnownStatus),
		attribute.String("result", "expired"),
	)

	m.indexingOperationsTotal.Add(ctx, 1, metric.WithAttributes(attrs...))
}

// RecordIndexingUnchanged records metrics for a run that needed no replay
func (m *IndexerMetrics) RecordIndexingUnchanged(ctx context.Context, status string, extraAttrs ...attribute.KeyValue) {
	if m == nil {
		return
	}

	attrs := append(append([]attribute.KeyValue(nil), extraAttrs...),
		attribute.String("workflow_status", status),
		attribute.String("result", "unchanged"),
	)

	m.indexingOperationsTotal.Add(ctx, 1, metric.WithAttributes(attrs...))
}

// RecordWorkflowQueueSize records workflow queue sizes with a type attribute
// type can be "pending" (total waiting) or "batch" (currently processing)
func (m *IndexerMetrics) RecordWorkflowQueueSize(ctx context.Context, queueType string, count int64) {
	if m == nil {
		return
	}

	attrs := []attribute.KeyValue{
		attribute.String("type", queueType),
	}

	m.workflowQueueSize.Record(ctx, count, metric.WithAttributes(attrs...))
}

// RecordRetentionDeleted records the number of records deleted by retention cleanup.
// deleteType should be "skipped_runs" or "old_events".
func (m *IndexerMetrics) RecordRetentionDeleted(ctx context.Context, deleteType string, count int64) {
	if m == nil {
		return
	}

	attrs := []attribute.KeyValue{
		attribute.String("type", deleteType),
	}

	m.retentionDeletedTotal.Add(ctx, count, metric.WithAttributes(attrs...))
}
