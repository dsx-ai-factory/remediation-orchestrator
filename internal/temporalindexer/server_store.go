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
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

// ServerStore provides queries across all workflow types for the temporal indexer server.
type ServerStore struct {
	pool *pgxpool.Pool
}

func NewServerStore(pool *pgxpool.Pool) *ServerStore {
	return &ServerStore{pool: pool}
}

// TemporalWorkflowRun represents a row from temporal_runs for the server/dashboard.
type TemporalWorkflowRun struct {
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
	ParentWorkflowID string     `db:"parent_workflow_id"`
	ParentRunID      string     `db:"parent_run_id"`
	PreviousRunID    string     `db:"previous_run_id"`
	RuntimeSeconds   *int       `db:"runtime_seconds"`
}

// RuntimeDisplay returns a human-readable duration string.
func (r *TemporalWorkflowRun) RuntimeDisplay() string {
	if r.RuntimeSeconds == nil {
		return ""
	}
	d := time.Duration(*r.RuntimeSeconds) * time.Second
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
}

// These getters let *TemporalWorkflowRun satisfy indexer.IndexedRun.
func (r *TemporalWorkflowRun) GetLastAnalyzedAt() *time.Time { return r.LastAnalyzedAt }
func (r *TemporalWorkflowRun) GetIndexingError() *string     { return r.IndexingError }
func (r *TemporalWorkflowRun) GetIndexingRetries() int       { return r.IndexingRetries }
func (r *TemporalWorkflowRun) GetStatus() string             { return r.Status }
func (r *TemporalWorkflowRun) GetCompletedAt() *time.Time    { return r.CompletedAt }
func (r *TemporalWorkflowRun) GetIndexedByVersion() int      { return r.IndexedByVersion }

// WorkflowRunsOptions contains query parameters for filtering temporal workflow runs.
type WorkflowRunsOptions struct {
	WorkflowType        string
	WorkflowID          string
	WorkflowStatus      string
	AnalysisStatus      string // analyzed, pending, error
	IndexingErrorFilter string
	Page                int
	PageSize            int
	SortColumn          string
	SortDir             string
}

// WorkflowRunsResult contains the results and pagination info.
type WorkflowRunsResult struct {
	Workflows  []*TemporalWorkflowRun
	TotalCount int
}

// GetWorkflowRuns returns temporal workflow runs with filtering and pagination.
func (s *ServerStore) GetWorkflowRuns(ctx context.Context, opts WorkflowRunsOptions) (*WorkflowRunsResult, error) {
	if opts.Page < 1 {
		opts.Page = 1
	}
	if opts.PageSize < 1 {
		opts.PageSize = 50
	}

	validSortColumns := map[string]bool{
		"workflow_id":      true,
		"workflow_type":    true,
		"started_at":       true,
		"status":           true,
		"completed_at":     true,
		"last_analyzed_at": true,
	}
	sortColumn := "started_at"
	if opts.SortColumn != "" && validSortColumns[opts.SortColumn] {
		sortColumn = opts.SortColumn
	}
	sortDir := "DESC"
	if opts.SortDir == "asc" {
		sortDir = "ASC"
	}
	orderByClause := sortColumn + " " + sortDir

	tenantFilter := "tenant_uuid = @tenant_uuid"
	baseQuery := `
		SELECT
			workflow_id, run_id, workflow_type, status,
			started_at, completed_at, last_analyzed_at,
			indexed_by_version, indexing_error, indexing_retries,
			COALESCE(parent_workflow_id, '') AS parent_workflow_id,
			COALESCE(parent_run_id, '') AS parent_run_id,
			COALESCE(previous_run_id, '') AS previous_run_id,
			CASE
				WHEN completed_at IS NOT NULL THEN
					EXTRACT(EPOCH FROM (completed_at - started_at))::int
				ELSE
					EXTRACT(EPOCH FROM (NOW() - started_at))::int
			END as runtime_seconds
		FROM temporal_runs
		WHERE ` + tenantFilter

	countQuery := `SELECT COUNT(*) FROM temporal_runs WHERE ` + tenantFilter

	var conditions []string
	args := pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	}

	if opts.WorkflowType != "" {
		conditions = append(conditions, "workflow_type = @workflow_type")
		args["workflow_type"] = opts.WorkflowType
	}

	if opts.WorkflowID != "" {
		conditions = append(conditions, "LOWER(workflow_id) LIKE LOWER(@workflow_id_filter)")
		args["workflow_id_filter"] = "%" + opts.WorkflowID + "%"
	}

	if opts.WorkflowStatus != "" {
		switch opts.WorkflowStatus {
		case "INDEXING_ERROR":
			conditions = append(conditions, "indexing_error IS NOT NULL")
		default:
			conditions = append(conditions, "status = @workflow_status")
			args["workflow_status"] = opts.WorkflowStatus
		}
	}

	if opts.IndexingErrorFilter != "" {
		switch opts.IndexingErrorFilter {
		case "has_error":
			conditions = append(conditions, "indexing_error IS NOT NULL")
		case "no_error":
			conditions = append(conditions, "indexing_error IS NULL")
		}
	}

	if opts.AnalysisStatus != "" {
		switch opts.AnalysisStatus {
		case "analyzed":
			conditions = append(conditions, "last_analyzed_at IS NOT NULL")
		case "pending":
			conditions = append(conditions, "last_analyzed_at IS NULL AND indexing_error IS NULL")
		case "error":
			conditions = append(conditions, "indexing_error IS NOT NULL")
		}
	}

	if len(conditions) > 0 {
		whereClause := " AND " + strings.Join(conditions, " AND ")
		baseQuery += whereClause
		countQuery += whereClause
	}

	baseQuery += " ORDER BY " + orderByClause

	args["limit"] = opts.PageSize
	args["offset"] = (opts.Page - 1) * opts.PageSize
	baseQuery += " LIMIT @limit OFFSET @offset"

	var total int
	if err := s.pool.QueryRow(ctx, countQuery, args).Scan(&total); err != nil {
		return nil, fmt.Errorf("failed to get total count: %w", err)
	}

	rows, err := s.pool.Query(ctx, baseQuery, args)
	if err != nil {
		return nil, fmt.Errorf("failed to query temporal runs: %w", err)
	}

	workflows, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[TemporalWorkflowRun])
	if err != nil {
		return nil, fmt.Errorf("failed to collect temporal runs: %w", err)
	}

	return &WorkflowRunsResult{
		Workflows:  workflows,
		TotalCount: total,
	}, nil
}
