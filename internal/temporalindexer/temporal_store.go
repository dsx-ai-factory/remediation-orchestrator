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
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/indexer"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

// TemporalStore implements IndexerStore backed by the temporal_runs table.
// Each instance is scoped to a single workflow_type.
type TemporalStore struct {
	mainStore    store.Store
	pool         *pgxpool.Pool
	workflowType string
}

func NewTemporalStore(mainStore store.Store, pool *pgxpool.Pool, workflowType string) *TemporalStore {
	return &TemporalStore{mainStore: mainStore, pool: pool, workflowType: workflowType}
}

type temporalRunRow struct {
	// TenantUUID is a pointer so scans tolerate NULL: migration 151 adds the
	// column with a DEFAULT but defers SET NOT NULL, so the schema still
	// permits NULL until the follow-up migration validates and flips it.
	TenantUUID       *uuid.UUID `db:"tenant_uuid"`
	WorkflowID       string     `db:"workflow_id"`
	RunID            string     `db:"run_id"`
	WorkflowType     string     `db:"workflow_type"`
	Status           string     `db:"status"`
	StartedAt        time.Time  `db:"started_at"`
	CompletedAt      *time.Time `db:"completed_at"`
	LastAnalyzedAt   *time.Time `db:"last_analyzed_at"`
	IndexedByVersion int        `db:"indexed_by_version"`
	IndexingError    *string    `db:"indexing_error"`
	IndexingRetries  int        `db:"indexing_retries"`
}

func (r *temporalRunRow) toIndexerRun() *indexer.IndexerRun {
	return &indexer.IndexerRun{
		TenantUUID:       r.TenantUUID,
		WorkflowID:       r.WorkflowID,
		RunID:            r.RunID,
		WorkflowType:     r.WorkflowType,
		Status:           r.Status,
		StartedAt:        r.StartedAt,
		CompletedAt:      r.CompletedAt,
		LastAnalyzedAt:   r.LastAnalyzedAt,
		IndexedByVersion: r.IndexedByVersion,
		IndexingError:    r.IndexingError,
		IndexingRetries:  r.IndexingRetries,
	}
}

// temporalRunsWhereClause is the shared WHERE clause for identifying temporal_runs that need indexing.
// @running_cooldown_cutoff limits how often RUNNING workflows are re-checked; already-analyzed
// RUNNING rows are skipped until last_analyzed_at falls before the cutoff.
const temporalRunsWhereClause = `
		WHERE workflow_type = @workflow_type
		AND (
			indexing_retries < @max_retries
			OR indexing_error LIKE '%not found%'
		)
		AND (
			last_analyzed_at IS NULL
			OR (status = 'RUNNING' AND last_analyzed_at < @running_cooldown_cutoff)
			OR (status IN ('COMPLETED', 'FAILED', 'TERMINATED', 'CANCELED', 'TIMED_OUT', 'CONTINUED_AS_NEW')
			    AND completed_at IS NOT NULL
			    AND (last_analyzed_at IS NULL OR completed_at > last_analyzed_at))
		)`

func (ts *TemporalStore) GetRunsToIndex(ctx context.Context, limit int, runningCooldownCutoff time.Time) ([]*indexer.IndexerRun, error) {
	query := `
		SELECT tenant_uuid, workflow_id, run_id, workflow_type, status, started_at, completed_at,
		       last_analyzed_at, indexed_by_version, indexing_error, indexing_retries
		FROM temporal_runs` + temporalRunsWhereClause + `
		ORDER BY last_analyzed_at ASC NULLS FIRST
		LIMIT @limit`

	args := pgx.NamedArgs{
		"workflow_type":           ts.workflowType,
		"max_retries":             indexer.MaxRetryAttempts,
		"limit":                   limit,
		"running_cooldown_cutoff": runningCooldownCutoff,
	}

	rows, err := ts.pool.Query(ctx, query, args)
	if err != nil {
		return nil, err
	}

	rawRuns, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[temporalRunRow])
	if err != nil {
		return nil, err
	}

	result := make([]*indexer.IndexerRun, len(rawRuns))
	for i, r := range rawRuns {
		result[i] = r.toIndexerRun()
	}
	return result, nil
}

func (ts *TemporalStore) CountPendingIndexing(ctx context.Context, runningCooldownCutoff time.Time) (int64, error) {
	query := `SELECT COUNT(*) FROM temporal_runs` + temporalRunsWhereClause

	args := pgx.NamedArgs{
		"workflow_type":           ts.workflowType,
		"max_retries":             indexer.MaxRetryAttempts,
		"running_cooldown_cutoff": runningCooldownCutoff,
	}

	var count int64
	err := ts.pool.QueryRow(ctx, query, args).Scan(&count)
	return count, err
}

func (ts *TemporalStore) GetIndexerRun(ctx context.Context, workflowID, runID string) (*indexer.IndexerRun, error) {
	query := `
		SELECT tenant_uuid, workflow_id, run_id, workflow_type, status, started_at, completed_at,
		       last_analyzed_at, indexed_by_version, indexing_error, indexing_retries
		FROM temporal_runs
		WHERE workflow_id = @workflow_id AND run_id = @run_id
		  AND tenant_uuid = @tenant_uuid`

	args := pgx.NamedArgs{
		"workflow_id": workflowID,
		"run_id":      runID,
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	}

	rows, err := ts.pool.Query(ctx, query, args)
	if err != nil {
		return nil, err
	}

	r, err := pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByName[temporalRunRow])
	if err != nil {
		return nil, err
	}

	return r.toIndexerRun(), nil
}

// DeleteOldRunsBatch deletes terminal temporal_runs older than cutoff.
// Uses FOR UPDATE SKIP LOCKED to avoid contention.
// idx_temporal_runs_retention is an expression index on (status, COALESCE(completed_at, created_at))
// to match the COALESCE in the WHERE clause.
//
// Note: purging CONTINUED_AS_NEW runs could theoretically break the workflow
// relationship chain if a successor run with the same workflow ID is still within
// the retention window. With a 2-year cutoff this is extremely unlikely in practice.
func (ts *TemporalStore) DeleteOldRunsBatch(ctx context.Context, cutoffTime time.Time, batchSize int) (deleted int64, hasMore bool, err error) {
	query := `
		WITH to_delete AS (
			SELECT workflow_id, run_id FROM temporal_runs
			WHERE status IN ('COMPLETED', 'FAILED', 'TERMINATED', 'CANCELED', 'TIMED_OUT', 'CONTINUED_AS_NEW')
			  AND COALESCE(completed_at, created_at) < @cutoff_time
			ORDER BY COALESCE(completed_at, created_at)
			LIMIT @batch_size
			FOR UPDATE SKIP LOCKED
		)
		DELETE FROM temporal_runs
		WHERE (workflow_id, run_id) IN (SELECT workflow_id, run_id FROM to_delete)`

	args := pgx.NamedArgs{
		"cutoff_time": cutoffTime,
		"batch_size":  batchSize,
	}

	tag, err := ts.pool.Exec(ctx, query, args)
	if err != nil {
		return 0, false, fmt.Errorf("failed to delete old temporal runs: %w", err)
	}

	deleted = tag.RowsAffected()
	hasMore = deleted == int64(batchSize)
	return deleted, hasMore, nil
}

func (ts *TemporalStore) UpdateRun(ctx context.Context, workflowID, runID string, update *indexer.IndexerRunUpdate) error {
	query := `
		UPDATE temporal_runs SET
			status             = @status,
			completed_at       = @completed_at,
			last_analyzed_at   = @last_analyzed_at,
			indexed_by_version = @indexed_by_version,
			indexing_error     = @indexing_error,
			indexing_retries   = @indexing_retries,
			updated_at         = NOW()
		WHERE workflow_id = @workflow_id AND run_id = @run_id
		  AND tenant_uuid = @tenant_uuid`

	args := pgx.NamedArgs{
		"workflow_id":        workflowID,
		"run_id":             runID,
		"status":             update.Status,
		"completed_at":       update.CompletedAt,
		"last_analyzed_at":   update.LastAnalyzedAt,
		"indexed_by_version": update.IndexedByVersion,
		"indexing_error":     update.IndexingError,
		"indexing_retries":   update.IndexingRetries,
		"tenant_uuid":        tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	}

	_, err := ts.pool.Exec(ctx, query, args)
	return err
}
