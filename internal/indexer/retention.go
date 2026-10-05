// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package indexer

import (
	"time"

	"go.temporal.io/sdk/workflow"
)

const (
	RetentionWorkflowName = "script-indexer-retention"

	// Retention periods
	SkippedWorkflowRetention = 7 * 24 * time.Hour  // 7 days for skip_indexing=TRUE runs
	EventRetention           = 90 * 24 * time.Hour // 90 days for events

	// Batch processing settings. The batch sizes are exported so the activity
	// implementation in scriptindexer deletes with the same sizes the workflow
	// plans for. Ceiling per hourly run: retentionMaxBatchesPerPhase *
	// RetentionBatchSize = 1M events, sized to outpace the busiest measured
	// cluster (~0.7M events/day ingest) with room to drain backlogs.
	RetentionBatchSize            = 5000        // Records per batch for events
	RetentionSkippedRunsBatchSize = 50          // Smaller batch for skipped runs due to CASCADE deletes
	retentionMaxBatchesPerPhase   = 200         // Max batches for each retention phase per workflow execution
	retentionBatchPause           = time.Second // Pause between activity calls
)

// RetentionCleanupArgs contains the arguments for the retention cleanup activity.
type RetentionCleanupArgs struct {
	Phase      string    `json:"phase"` // "skipped_runs" or "old_events"
	CutoffTime time.Time `json:"cutoff_time"`
}

// RetentionCleanupResult contains the result of a retention cleanup activity execution.
type RetentionCleanupResult struct {
	Deleted          int64 `json:"deleted"`
	BatchesProcessed int   `json:"batches_processed"`
	HasMore          bool  `json:"has_more"`
}

// RetentionWorkflowResult contains the result of the retention workflow execution.
type RetentionWorkflowResult struct {
	SkippedRunsDeleted int64         `json:"skipped_runs_deleted"`
	OldEventsDeleted   int64         `json:"old_events_deleted"`
	BatchesProcessed   int           `json:"batches_processed"`
	Duration           time.Duration `json:"duration"`
	StoppedEarly       bool          `json:"stopped_early"` // Hit max batches
}

// RetentionWorkflow is a Temporal workflow that performs retention cleanup in two phases:
// 1. Delete skip_indexing=TRUE workflow runs older than 7 days (events cascade deleted)
// 2. Delete events older than 90 days from non-skipped workflows (preserves run records)
func (idx *Indexer) RetentionWorkflow(ctx workflow.Context) (*RetentionWorkflowResult, error) {
	logger := workflow.GetLogger(ctx)
	startTime := workflow.Now(ctx)

	result := &RetentionWorkflowResult{}

	// Calculate cutoff times
	skippedCutoff := workflow.Now(ctx).Add(-SkippedWorkflowRetention)
	eventCutoff := workflow.Now(ctx).Add(-EventRetention)

	totalBatches := 0
	stoppedEarly := false

	// Phase 1: Delete skipped workflow runs (7-day retention)
	logger.Info("Starting retention phase 1: skipped workflow runs", "cutoff", skippedCutoff)

	phase1Batches := 0
	for phase1Batches < retentionMaxBatchesPerPhase {
		activityResult, err := idx.RetentionCleanupActivityFn(ctx, RetentionCleanupArgs{
			Phase:      "skipped_runs",
			CutoffTime: skippedCutoff,
		}).Get(ctx)
		if err != nil {
			logger.Error("Retention cleanup activity failed", "phase", "skipped_runs", "error", err)
			return nil, err
		}

		result.SkippedRunsDeleted += activityResult.Deleted
		phase1Batches += activityResult.BatchesProcessed
		totalBatches += activityResult.BatchesProcessed

		logger.Debug("Skipped runs cleanup batch completed",
			"deleted", activityResult.Deleted,
			"total_deleted", result.SkippedRunsDeleted,
			"batches", activityResult.BatchesProcessed,
			"phase_batches", phase1Batches,
			"total_batches", totalBatches,
			"has_more", activityResult.HasMore,
		)

		if !activityResult.HasMore {
			break
		}

		_ = workflow.Sleep(ctx, retentionBatchPause)
	}

	if phase1Batches >= retentionMaxBatchesPerPhase {
		stoppedEarly = true
	}

	// Phase 2: Delete old events (90-day retention)
	logger.Info("Starting retention phase 2: old events", "cutoff", eventCutoff)

	phase2Batches := 0
	for phase2Batches < retentionMaxBatchesPerPhase {
		activityResult, err := idx.RetentionCleanupActivityFn(ctx, RetentionCleanupArgs{
			Phase:      "old_events",
			CutoffTime: eventCutoff,
		}).Get(ctx)
		if err != nil {
			logger.Error("Retention cleanup activity failed", "phase", "old_events", "error", err)
			return nil, err
		}

		result.OldEventsDeleted += activityResult.Deleted
		phase2Batches += activityResult.BatchesProcessed
		totalBatches += activityResult.BatchesProcessed

		logger.Debug("Old events cleanup batch completed",
			"deleted", activityResult.Deleted,
			"total_deleted", result.OldEventsDeleted,
			"batches", activityResult.BatchesProcessed,
			"phase_batches", phase2Batches,
			"total_batches", totalBatches,
			"has_more", activityResult.HasMore,
		)

		if !activityResult.HasMore {
			break
		}

		_ = workflow.Sleep(ctx, retentionBatchPause)
	}

	if phase2Batches >= retentionMaxBatchesPerPhase {
		stoppedEarly = true
	}

	result.StoppedEarly = stoppedEarly
	result.BatchesProcessed = totalBatches
	result.Duration = workflow.Now(ctx).Sub(startTime)

	logger.Info("Retention workflow completed",
		"skipped_runs_deleted", result.SkippedRunsDeleted,
		"old_events_deleted", result.OldEventsDeleted,
		"total_batches", result.BatchesProcessed,
		"duration", result.Duration,
		"stopped_early", result.StoppedEarly,
	)

	return result, nil
}
