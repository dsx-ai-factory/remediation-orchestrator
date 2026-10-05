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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/indexer"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

const ScriptRunsBackfillWorkflowName = "script-runs-temporal-backfill-workflow"

// ScriptBackfillBatchArgs controls one invocation of the backfill workflow.
// StartedAfter and StartedBefore are optional; when set they restrict which
// script_workflow_runs rows are eligible, useful for targeted testing.
type ScriptBackfillBatchArgs struct {
	BatchSize     int        `json:"batch_size,omitempty"`
	MaxBatches    int        `json:"max_batches,omitempty"`
	StartedAfter  *time.Time `json:"started_after,omitempty"`
	StartedBefore *time.Time `json:"started_before,omitempty"`
}

type ScriptBackfillBatchResult struct {
	ProcessedCount int `json:"processed_count"`
}

type scriptBackfill struct {
	pool       *pgxpool.Pool
	backfillFn temporalutil.ExecuteActivityFunc[ScriptBackfillBatchArgs, ScriptBackfillBatchResult]
}

func newScriptBackfill(pool *pgxpool.Pool, w worker.Worker) *scriptBackfill {
	sb := &scriptBackfill{pool: pool}
	sb.backfillFn = temporalutil.RegisterActivity(w,
		"temporal-workflow-indexer", "script-runs-backfill",
		sb.batchActivity, temporalutil.DefaultSlowTimeout)
	w.RegisterWorkflow(ScriptRunsBackfillWorkflowName, sb.BackfillWorkflow)
	return sb
}

// batchActivity finds up to BatchSize rows in script_workflow_runs that are
// absent from temporal_runs and inserts them. It reads all fields directly from
// the source table so no Temporal API call is needed (expired runs are safe).
// Returns the number of rows actually inserted; zero means the backfill is done.
func (sb *scriptBackfill) batchActivity(ctx context.Context, args ScriptBackfillBatchArgs) (*ScriptBackfillBatchResult, error) {
	batchSize := args.BatchSize
	if batchSize <= 0 {
		batchSize = indexer.DefaultIndexerConfig().BatchSize
	}

	tag, err := sb.pool.Exec(ctx, `
		WITH to_backfill AS (
			SELECT swr.tenant_uuid, swr.workflow_id, swr.run_id, swr.status, swr.started_at, swr.completed_at, swr.previous_run_id
			FROM script_workflow_runs swr
			LEFT JOIN temporal_runs tr
			    ON tr.tenant_uuid = swr.tenant_uuid
			   AND tr.workflow_id = swr.workflow_id
			   AND tr.run_id = swr.run_id
			WHERE tr.workflow_id IS NULL
			  AND swr.skip_indexing = false
			  AND (@started_after::timestamptz IS NULL OR swr.started_at > @started_after)
			  AND (@started_before::timestamptz IS NULL OR swr.started_at < @started_before)
			ORDER BY swr.created_at ASC
			LIMIT @batch_size
		)
		INSERT INTO temporal_runs (tenant_uuid, workflow_id, run_id, workflow_type, status, started_at, completed_at, previous_run_id)
		SELECT tenant_uuid, workflow_id, run_id, @workflow_type, status, started_at, completed_at, previous_run_id
		FROM to_backfill
		ON CONFLICT (tenant_uuid, workflow_id, run_id) DO NOTHING`,
		pgx.NamedArgs{
			"batch_size":     batchSize,
			"workflow_type":  core.ScriptWorkflowName,
			"started_after":  args.StartedAfter,
			"started_before": args.StartedBefore,
		},
	)
	if err != nil {
		return nil, err
	}

	return &ScriptBackfillBatchResult{ProcessedCount: int(tag.RowsAffected())}, nil
}

// BackfillWorkflow loops calling batchActivity until no rows remain or MaxBatches
// is reached, then stops. Trigger it manually; it is not scheduled.
func (sb *scriptBackfill) BackfillWorkflow(ctx workflow.Context, args ScriptBackfillBatchArgs) (*ScriptBackfillBatchResult, error) {
	maxBatches := args.MaxBatches
	if maxBatches <= 0 {
		maxBatches = indexer.MaxBatchesPerRun
	}
	total := 0
	for batchCount := 0; batchCount < maxBatches; batchCount++ {
		result, err := sb.backfillFn(ctx, args).Get(ctx)
		if err != nil {
			return nil, err
		}
		total += result.ProcessedCount
		if result.ProcessedCount == 0 {
			break
		}
		if batchCount < maxBatches-1 {
			workflow.Sleep(ctx, indexer.BatchPauseDuration)
		}
	}
	return &ScriptBackfillBatchResult{ProcessedCount: total}, nil
}
