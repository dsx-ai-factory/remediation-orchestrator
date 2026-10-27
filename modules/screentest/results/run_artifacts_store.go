// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// The read path behind GET /api/v1/screen-test/runs/{workflowID}/artifacts.
// Pages over artifacts rather than summaries so PageSize bounds the response:
// one run can declare up to MaxArtifactsPerRun of them. GetArtifactsForSummaries,
// which the report page uses, returns every artifact for the summaries handed to it.

// RunArtifactRow is one run-level artifact with the summary, child run and
// owning test it belongs to. Those come from the join and have no home on
// ScreentestRunArtifact.
type RunArtifactRow struct {
	ArtifactID         int64     `db:"artifact_id"`
	ProducerArtifactID string    `db:"producer_artifact_id"`
	SummaryID          int64     `db:"summary_id"`
	ResultID           *int64    `db:"result_id"`
	ChildRunID         string    `db:"child_run_id"`
	TestName           *string   `db:"test_name"`
	Name               string    `db:"name"`
	Location           string    `db:"location"`
	Type               string    `db:"type"`
	CreatedAt          time.Time `db:"created_at"`
}

// GetArtifactsForWorkflowPage carries the rows and the unpaginated count
// together because both are read under one snapshot; handing them back
// separately would let has_more disagree with the rows a caller received.
type GetArtifactsForWorkflowPage struct {
	Rows       []*RunArtifactRow
	TotalCount int
}

// GetArtifactsForWorkflow retrieves the run-level artifacts recorded across an
// orchestration's runs, paginated. TotalCount is the unpaginated match count and
// is counted separately from the page, so it stays correct past the last page.
func (s *Store) GetArtifactsForWorkflow(
	ctx context.Context,
	orchestrationWorkflowID string,
	page int,
	pageSize int,
) (*GetArtifactsForWorkflowPage, error) {
	if orchestrationWorkflowID == "" {
		return nil, fmt.Errorf("orchestrationWorkflowID cannot be empty")
	}
	if page <= 0 {
		page = 1
	}
	if page > MaxPage {
		page = MaxPage
	}
	if pageSize <= 0 {
		pageSize = defaultPageSize
	}
	if pageSize > MaxPageSize {
		pageSize = MaxPageSize
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	args := pgx.NamedArgs{
		"orchestration_workflow_id": orchestrationWorkflowID,
		"tenant_uuid":               tenantUUID,
		"limit":                     pageSize,
		"offset":                    (page - 1) * pageSize,
	}

	// The owning result is optional: artifacts no test referenced are run-level.
	const artifactJoins = `
		FROM screentest_run_artifacts a
		JOIN screentest_run_summaries s ON s.id = a.summary_id AND s.tenant_uuid = a.tenant_uuid
		JOIN child_runs cr ON cr.run_id = s.run_id
		LEFT JOIN screentest_run_results rr ON rr.id = a.result_id AND rr.tenant_uuid = a.tenant_uuid
		WHERE a.tenant_uuid = @tenant_uuid`

	// Count and page must share a snapshot: StoreResult replaces a summary's
	// artifacts wholesale while an orchestration is active. REPEATABLE READ
	// keeps TotalCount, Rows, and HasMore internally consistent for this response.
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return nil, fmt.Errorf("GetArtifactsForWorkflow: failed to begin read transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var totalCount int
	if scanErr := tx.QueryRow(ctx, orchestrationChildRunsCTE+`
		SELECT COUNT(*)`+artifactJoins, args).Scan(&totalCount); scanErr != nil {
		return nil, fmt.Errorf("GetArtifactsForWorkflow: failed to count: %w", scanErr)
	}

	// Within a run, a.id is insertion order, which is the order the producer
	// declared the artifacts. Names are producer paths that the API reduces to
	// base names, so sorting by them would read as arbitrary to the caller.
	rows, err := tx.Query(ctx, orchestrationChildRunsCTE+`
		SELECT
			a.id AS artifact_id,
			a.artifact_id AS producer_artifact_id,
			a.summary_id,
			a.result_id,
			s.run_id AS child_run_id,
			rr.test_name,
			a.name,
			a.location,
			a.type,
			a.created_at`+artifactJoins+`
		ORDER BY s.test_timestamp ASC, s.id ASC, a.id ASC
		LIMIT @limit OFFSET @offset`, args)
	if err != nil {
		return nil, fmt.Errorf("GetArtifactsForWorkflow: failed to query: %w", err)
	}

	collected, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[RunArtifactRow])
	if err != nil {
		return nil, fmt.Errorf("GetArtifactsForWorkflow: failed to scan rows: %w", err)
	}
	if commitErr := tx.Commit(ctx); commitErr != nil {
		return nil, fmt.Errorf("GetArtifactsForWorkflow: failed to commit read transaction: %w", commitErr)
	}

	return &GetArtifactsForWorkflowPage{Rows: collected, TotalCount: totalCount}, nil
}
