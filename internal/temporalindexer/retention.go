// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalindexer

import (
	"context"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
)

const (
	TemporalRetentionWorkflowName = "temporal-runs-retention"
	TemporalRetentionScheduleID   = "temporal-runs-retention"

	TemporalRunRetention              = 2 * 365 * 24 * time.Hour // ~2 years
	temporalRetentionScheduleInterval = 24 * time.Hour

	temporalRetentionBatchSize        = 500
	temporalRetentionMaxBatchesPerRun = 100
	temporalRetentionBatchPause       = time.Second
)

type TemporalRetentionArgs struct {
	CutoffTime time.Time `json:"cutoff_time"`
}

type TemporalRetentionResult struct {
	DeletedWorkflowsCount int64 `json:"deleted_workflows_count"`
	BatchesProcessed      int   `json:"batches_processed"`
	HasMore               bool  `json:"has_more"`
}

type TemporalRetentionWorkflowResult struct {
	RunsDeleted      int64         `json:"runs_deleted"`
	BatchesProcessed int           `json:"batches_processed"`
	Duration         time.Duration `json:"duration"`
	StoppedEarly     bool          `json:"stopped_early"`
}

// temporalRetention holds the activity function reference so the workflow can call it.
type temporalRetention struct {
	cleanupActivityFn temporalutil.ExecuteActivityFunc[TemporalRetentionArgs, TemporalRetentionResult]
}

func (tr *temporalRetention) RetentionWorkflow(ctx workflow.Context) (*TemporalRetentionWorkflowResult, error) {
	logger := workflow.GetLogger(ctx)
	startTime := workflow.Now(ctx)

	cutoff := workflow.Now(ctx).Add(-TemporalRunRetention)
	result := &TemporalRetentionWorkflowResult{}

	logger.Info("Starting temporal runs retention workflow", "cutoff", cutoff)

	for batch := 0; batch < temporalRetentionMaxBatchesPerRun; batch++ {
		activityResult, err := tr.cleanupActivityFn(ctx, TemporalRetentionArgs{
			CutoffTime: cutoff,
		}).Get(ctx)
		if err != nil {
			logger.Error("Temporal retention cleanup activity failed", "error", err, "cutoff", cutoff, "batch", batch)
			return nil, err
		}

		result.RunsDeleted += activityResult.DeletedWorkflowsCount
		result.BatchesProcessed += activityResult.BatchesProcessed

		if !activityResult.HasMore {
			break
		}

		if batch == temporalRetentionMaxBatchesPerRun-1 {
			result.StoppedEarly = true
			// TODO: emit a metric when StoppedEarly is true so on-call can detect retention falling behind.
			break
		}

		_ = workflow.Sleep(ctx, temporalRetentionBatchPause)
	}

	result.Duration = workflow.Now(ctx).Sub(startTime)

	logger.Info("Temporal runs retention completed",
		"runs_deleted", result.RunsDeleted,
		"batches_processed", result.BatchesProcessed,
		"duration", result.Duration,
		"stopped_early", result.StoppedEarly,
	)

	return result, nil
}

// newTemporalRetentionCleanupActivity returns the activity function that deletes old runs.
func newTemporalRetentionCleanupActivity(store *TemporalStore) func(ctx context.Context, args TemporalRetentionArgs) (*TemporalRetentionResult, error) {
	return func(ctx context.Context, args TemporalRetentionArgs) (*TemporalRetentionResult, error) {
		deleted, hasMore, err := store.DeleteOldRunsBatch(ctx, args.CutoffTime, temporalRetentionBatchSize)
		if err != nil {
			return nil, err
		}

		return &TemporalRetentionResult{
			DeletedWorkflowsCount: deleted,
			BatchesProcessed:      1,
			HasMore:               hasMore,
		}, nil
	}
}
