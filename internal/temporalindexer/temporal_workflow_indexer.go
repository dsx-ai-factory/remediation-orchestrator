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

	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/indexer"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflowexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflownames"
)

const (
	TemporalWorkflowIndexerWorkflowName = "temporal-workflow-indexer"
	TemporalWorkflowIndexerScheduleID   = "temporal-workflow-indexer"
	TemporalBulkReindexWorkflowName     = "temporal-bulk-reindex-workflow"
)

// TemporalWorkflowTypesToIndex is the list of workflow types tracked in temporal_runs.
// Add new workflow types here to include them in indexing.
var TemporalWorkflowTypesToIndex = []string{
	core.ScriptWorkflowName,
	workflownames.ScreenTestOrchestration,
	workflownames.ScreenTestPhase,
}

// TemporalWorkflowIndexer indexes multiple Temporal workflow types into temporal_runs.
// One Indexer per workflow type is created; all are driven by a single combined workflow.
type TemporalWorkflowIndexer struct {
	indexers []*indexer.Indexer
	batchFns []temporalutil.ExecuteActivityFunc[indexer.IndexBatchActivityArgs, indexer.IndexBatchActivityResult]
}

// NewTemporalWorkflowIndexer creates one Indexer per workflow type, registers their
// activities and the combined workflow with the worker.
func NewTemporalWorkflowIndexer(
	mainStore store.Store,
	pool *pgxpool.Pool,
	temporalClient client.Client,
	workflowTypes []string,
	config indexer.IndexerConfig,
	w worker.Worker,
) *TemporalWorkflowIndexer {
	twi := &TemporalWorkflowIndexer{}
	noopIndexFn := func(_ context.Context, _ *indexer.IndexerRun) error { return nil }
	for _, wfType := range workflowTypes {
		ts := NewTemporalStore(mainStore, pool, wfType)
		idx := indexer.NewIndexer(ts, temporalClient, nil, wfType, noopIndexFn, config)
		twi.indexers = append(twi.indexers, idx)
		fn := temporalutil.RegisterActivity(w, "temporal-workflow-indexer", "index-batch-"+wfType,
			idx.IndexBatchActivity, temporalutil.DefaultSlowTimeout)
		twi.batchFns = append(twi.batchFns, fn)
	}
	w.RegisterWorkflow(TemporalWorkflowIndexerWorkflowName, twi.IndexerWorkflow)

	// Register bulk reindex using the first indexer (GetIndexerRun is unscoped by workflow_type).
	if len(twi.indexers) > 0 {
		idx := twi.indexers[0]
		idx.BulkReindexActivityFn = temporalutil.RegisterActivity(w,
			"temporal-workflow-indexer", "bulk-reindex",
			idx.BulkReindexActivity, temporalutil.DefaultSlowTimeout)
		w.RegisterWorkflow(TemporalBulkReindexWorkflowName, idx.BulkReindexWorkflow)
	}

	return twi
}

// IndexerWorkflow runs each store's batch activity in sequence until all queues are empty
// or MaxBatchesPerRun batches have been processed per workflow type.
func (twi *TemporalWorkflowIndexer) IndexerWorkflow(ctx workflow.Context, args indexer.IndexBatchArgs) (*indexer.IndexBatchResult, error) {
	maxBatches := args.MaxBatches
	if maxBatches <= 0 {
		maxBatches = indexer.MaxBatchesPerRun
	}
	total := 0
	activityArgs := indexer.IndexBatchActivityArgs{BatchSize: args.BatchSize}
	for _, batchFn := range twi.batchFns {
		for batchCount := 0; batchCount < maxBatches; batchCount++ {
			result, err := batchFn(ctx, activityArgs).Get(ctx)
			if err != nil {
				workflow.GetLogger(ctx).Error("batch activity failed", "error", err)
				break
			}
			if result.RunningCooldownCutoff != nil {
				activityArgs.RunningCooldownCutoff = result.RunningCooldownCutoff
			}
			total += result.ProcessedCount
			if result.ProcessedCount == 0 {
				break
			}
			if batchCount < maxBatches-1 {
				workflow.Sleep(ctx, indexer.BatchPauseDuration)
			}
		}
	}
	return &indexer.IndexBatchResult{ProcessedCount: total}, nil
}

// SetupTemporalWorkflowIndexer wires the temporal workflow indexer for the given
// workflow types, registers the driving schedule, and registers HTTP routes on mux.
func SetupTemporalWorkflowIndexer(ctx context.Context, mainStore store.Store, pool *pgxpool.Pool, tc client.Client, config indexer.IndexerConfig, workflowTypes []string, w worker.Worker, mux *authz.AuthorizedMux, workflowLogsBaseURL string, tenantWorkflowExecutor *workflowexec.TenantExecutor) error {
	NewTemporalWorkflowIndexer(mainStore, pool, tc, workflowTypes, config, w)
	newScriptBackfill(pool, w)

	serverStore := NewServerStore(pool)
	server := NewServer(serverStore, tc, w.TaskQueue(), workflowLogsBaseURL, tenantWorkflowExecutor)
	server.RegisterRoutes(mux)

	// Register temporal runs retention workflow + activity.
	// Uses a store without workflow_type scoping since retention applies to all types.
	retentionStore := &TemporalStore{pool: pool}
	retention := &temporalRetention{}
	retention.cleanupActivityFn = temporalutil.RegisterActivity(w,
		"temporal-workflow-indexer", "retention-cleanup",
		newTemporalRetentionCleanupActivity(retentionStore),
		temporalutil.Timeout{StartToClose: 30 * time.Minute},
	)
	w.RegisterWorkflow(TemporalRetentionWorkflowName, retention.RetentionWorkflow)

	if err := workflowexec.Global().CreateOrUpdateSchedule(ctx, tc, workflowexec.GlobalScheduleRequest{
		ID:       TemporalWorkflowIndexerScheduleID,
		ActionID: TemporalWorkflowIndexerScheduleID + "-run",
		Options: client.ScheduleOptions{
			Spec: client.ScheduleSpec{
				Intervals: []client.ScheduleIntervalSpec{{Every: config.PollInterval}},
			},
			Action: &client.ScheduleWorkflowAction{
				Workflow:  TemporalWorkflowIndexerWorkflowName,
				TaskQueue: w.TaskQueue(),
			},
		},
	}); err != nil {
		return err
	}

	return workflowexec.Global().CreateOrUpdateSchedule(ctx, tc, workflowexec.GlobalScheduleRequest{
		ID:       TemporalRetentionScheduleID,
		ActionID: TemporalRetentionScheduleID + "-run",
		Options: client.ScheduleOptions{
			Spec: client.ScheduleSpec{
				Intervals: []client.ScheduleIntervalSpec{{Every: temporalRetentionScheduleInterval}},
				Jitter:    time.Hour,
			},
			Action: &client.ScheduleWorkflowAction{
				Workflow:  TemporalRetentionWorkflowName,
				TaskQueue: w.TaskQueue(),
			},
		},
	})
}
