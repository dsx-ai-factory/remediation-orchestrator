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

// The read path behind GET /api/v1/screen-test/runs/{workflowID}/failures.
// Pages over failures rather than summaries so PageSize bounds the response: one
// summary can carry a failure per test per node. GetFailures, which the report
// page uses, returns every failure for the summaries handed to it.

// RunFailureRow is one failure with the summary and child run it belongs to.
// Those two come from the join and have no home on ScreentestTestFailure.
type RunFailureRow struct {
	FailureID                 int64     `db:"failure_id"`
	SummaryID                 int64     `db:"summary_id"`
	ResultID                  int64     `db:"result_id"`
	ChildRunID                string    `db:"child_run_id"`
	TestName                  string    `db:"test_name"`
	TestStep                  *string   `db:"test_step"`
	ErrorMessage              string    `db:"error_message"`
	NormalizedReason          *string   `db:"normalized_reason"`
	FailureCategory           *string   `db:"failure_category"`
	OperatorCategory          *string   `db:"operator_category"`
	FailureSeverity           *string   `db:"failure_severity"`
	LikelyRootCause           *string   `db:"likely_root_cause"`
	ClassificationState       string    `db:"classification_state"`
	ClassifierSource          *string   `db:"classifier_source"`
	ClassificationDescription *string   `db:"classification_description"`
	Overridden                bool      `db:"overridden"`
	CreatedAt                 time.Time `db:"created_at"`
}

// GetFailuresForWorkflowPage contains one page of failures with the total match count.
type GetFailuresForWorkflowPage struct {
	Rows       []*RunFailureRow
	TotalCount int
}

// GetFailuresForWorkflow retrieves the failures recorded across an orchestration's
// runs, paginated. TotalCount is the unpaginated match count and is counted
// separately from the page, so it stays correct past the last page.
func (s *Store) GetFailuresForWorkflow(
	ctx context.Context,
	orchestrationWorkflowID string,
	page int,
	pageSize int,
) (*GetFailuresForWorkflowPage, error) {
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
		"pending_state":             ClassificationStatePending,
	}

	const failureJoins = `
		FROM screentest_test_failures f
		JOIN screentest_run_results rr ON rr.id = f.result_id AND rr.tenant_uuid = f.tenant_uuid
		JOIN screentest_run_summaries s ON s.id = rr.summary_id AND s.tenant_uuid = rr.tenant_uuid
		JOIN child_runs cr ON cr.run_id = s.run_id
		LEFT JOIN screentest_failure_classifications c
			ON c.tenant_uuid = f.tenant_uuid AND c.failure_id = f.id
		LEFT JOIN screentest_classification_corrections cc
			ON cc.tenant_uuid = f.tenant_uuid AND cc.failure_id = f.id
		WHERE f.tenant_uuid = @tenant_uuid`

	// Count and page must share a snapshot: classification and result writers can
	// commit while an orchestration is active. REPEATABLE READ keeps TotalCount,
	// Rows, and HasMore internally consistent for this response.
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return nil, fmt.Errorf("GetFailuresForWorkflow: failed to begin read transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var totalCount int
	if scanErr := tx.QueryRow(ctx, orchestrationChildRunsCTE+`
		SELECT COUNT(*)`+failureJoins, args).Scan(&totalCount); scanErr != nil {
		return nil, fmt.Errorf("GetFailuresForWorkflow: failed to count: %w", scanErr)
	}

	rows, err := tx.Query(ctx, orchestrationChildRunsCTE+`
		SELECT
			f.id AS failure_id,
			rr.summary_id,
			f.result_id,
			s.run_id AS child_run_id,
			f.test_name,
			f.test_step,
			f.error_message,
			f.normalized_reason,
			f.failure_category,
			cc.operator_category,
			f.failure_severity,
			f.likely_root_cause,
			COALESCE(c.state, @pending_state) AS classification_state,
			c.source AS classifier_source,
			c.description AS classification_description,
			rr.overridden,
			f.created_at`+failureJoins+`
		ORDER BY s.test_timestamp ASC, s.id ASC, f.id ASC
		LIMIT @limit OFFSET @offset`, args)
	if err != nil {
		return nil, fmt.Errorf("GetFailuresForWorkflow: failed to query: %w", err)
	}

	collected, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[RunFailureRow])
	if err != nil {
		return nil, fmt.Errorf("GetFailuresForWorkflow: failed to scan rows: %w", err)
	}
	if commitErr := tx.Commit(ctx); commitErr != nil {
		return nil, fmt.Errorf("GetFailuresForWorkflow: failed to commit read transaction: %w", commitErr)
	}

	return &GetFailuresForWorkflowPage{Rows: collected, TotalCount: totalCount}, nil
}
