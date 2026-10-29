// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/sliceutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// The read path behind GET /api/v1/screen-test/test-results. Separate from
// GetTests so the two UI pages built on it do not pay for the identity join.

// ColChildRunID is this API's name for screentest_run_summaries.run_id. The UI
// page calls the same column ColRunID.
const ColChildRunID = "child_run_id"

// TestResultRow is one row of the test results API. It differs from TestRow by
// carrying DatacenterNodeID and by never being filtered on hostname.
type TestResultRow struct {
	// TestTimestamp is the execution timestamp of the test run, from screentest_run_summaries.
	TestTimestamp    time.Time `db:"test_timestamp"`
	Hostname         string    `db:"hostname"`
	DatacenterNodeID *string   `db:"datacenter_node_id"` // Nullable: no group history recorded for the run
	TestType         string    `db:"test_type"`
	TestName         string    `db:"test_name"`
	PhaseName        string    `db:"phase_name"`
	TestStep         *string   `db:"test_step"`
	HostStatus       string    `db:"host_status"`
	ResultStatus     string    `db:"result_status"` // screentest_run_results.status (per-result), distinct from per-node host_status
	ChildRunID       string    `db:"child_run_id"`  // Temporal run ID of the group child workflow, not the orchestration's
	WorkflowID       *string   `db:"workflow_id"`   // Nullable: may be nil for child workflow runs
	Tags             []string  `db:"tags"`
	ResultID         int64     `db:"result_id"`
	Overridden       bool      `db:"overridden"`
}

// GetTestResultsOptions contains filter options for the test results API query.
//
// Time range semantics match GetTestsOptions:
//   - Both zero: no time filter — all rows returned.
//   - Both non-zero: rows where test_timestamp BETWEEN FromTime AND ToTime.
//   - FromTime non-zero, ToTime zero: ToTime is set to time.Now() automatically.
//   - ToTime non-zero, FromTime zero: the BETWEEN clause uses the zero time as the
//     lower bound (effectively no lower bound). The CTE time filters are omitted
//     because subtracting from the zero time produces a near-epoch bound.
type GetTestResultsOptions struct {
	// StatusFilter is a comma-separated list of per-host statuses to filter by (e.g., "FAILED,ERRORED")
	StatusFilter string
	// DatacenterNodeIDFilter is an exact datacenter node ID match
	DatacenterNodeIDFilter string
	// WorkflowIDFilter is an exact match on the parent orchestration's workflow ID
	WorkflowIDFilter string
	// ChildRunIDFilter is an exact match on the group child workflow's Temporal run ID
	ChildRunIDFilter string
	// TagsFilter is a list of tags to filter by (array overlap)
	TagsFilter []string
	// FromTime is the start of the time range
	FromTime time.Time
	// ToTime is the end of the time range
	ToTime time.Time
	// SortColumn is the column to sort by
	SortColumn string
	// SortDir is the sort direction ("asc" or "desc")
	SortDir string
	// Page is the 1-based page number
	Page int
	// PageSize is the number of rows per page
	PageSize int
}

// GetTestResultsPage contains the query results with pagination info.
type GetTestResultsPage struct {
	Rows       []*TestResultRow
	TotalCount int
}

// GetTestResults retrieves screen test results keyed by datacenter node ID, with
// filtering, sorting, and pagination.
func (s *Store) GetTestResults(ctx context.Context, opts GetTestResultsOptions) (*GetTestResultsPage, error) {
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.Page > MaxPage {
		opts.Page = MaxPage
	}
	if opts.PageSize <= 0 {
		opts.PageSize = defaultPageSize
	}
	if opts.PageSize > MaxPageSize {
		opts.PageSize = MaxPageSize
	}
	if opts.SortColumn == "" {
		opts.SortColumn = ColTestTimestamp
	}
	if opts.SortDir == "" {
		opts.SortDir = "desc"
	}
	hasTimeFilter := !opts.FromTime.IsZero() || !opts.ToTime.IsZero()
	if hasTimeFilter && opts.ToTime.IsZero() {
		opts.ToTime = time.Now()
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	var statuses []string
	if opts.StatusFilter != "" {
		statuses = sliceutil.SplitAndTrim(opts.StatusFilter)
		if err := validateStatuses(statuses, validTestStatuses); err != nil {
			return nil, err
		}
	}

	validSortColumns := map[string]string{
		ColTestTimestamp: "s.test_timestamp",
		ColHostname:      "n.hostname",
		ColTestName:      "r.test_name",
		ColPhaseName:     "COALESCE(pwl.phase_name, '')",
		ColHostStatus:    "COALESCE(n.host_status::text, 'UNKNOWN')",
		ColResultStatus:  "r.status::text",
		ColChildRunID:    "s.run_id",
	}
	sortCol, ok := validSortColumns[opts.SortColumn]
	if !ok {
		sortCol = "s.test_timestamp"
	}

	sortDir := "DESC"
	if opts.SortDir == "asc" {
		sortDir = "ASC"
	}

	offset := (opts.Page - 1) * opts.PageSize

	tagFilterClause := ""
	if len(opts.TagsFilter) > 0 {
		tagFilterClause = `
		  AND EXISTS (
			SELECT 1 FROM screentest_run_tag srt
			JOIN screentest_tags st ON srt.tag_id = st.id AND st.tenant_uuid = @tenant_uuid
			WHERE srt.run_id = COALESCE(pwl.parent_run_id, s.run_id) AND srt.tenant_uuid = @tenant_uuid AND st.value = ANY(@tags)
		  )`
	}

	statusFilterClause := "TRUE"
	if len(statuses) > 0 {
		statusFilterClause = "COALESCE(n.host_status::text, 'UNKNOWN') = ANY(@statuses)"
	}

	// parent_workflow_lookup CTE bridges child workflow run_ids to parent workflow_id
	// via screentest_history. NOT MATERIALIZED lets PostgreSQL inline the CTE so the
	// planner can push outer join predicates (run_id equality) down into the CTE scan
	// rather than fully materializing all group→orchestration pairs first.
	// idx_screentest_history_orchestration_id covers the self-join on orchestration_id.
	//
	// The CTE time filter uses only FromTime (not ToTime alone) because the subtraction
	// @from_time - 1 day is only meaningful when FromTime is explicitly set; a zero
	// FromTime (0001-01-01) produces a near-epoch lower bound that is semantically wrong.
	cteTimeFilter := ""
	if !opts.FromTime.IsZero() {
		cteTimeFilter = fmt.Sprintf(
			"AND h_child.occurred_at >= (@from_time::timestamptz - INTERVAL '%d days')",
			historyTimeBufferDays,
		)
	}
	parentWorkflowLookupCTE := fmt.Sprintf(`parent_workflow_lookup AS NOT MATERIALIZED (
		SELECT DISTINCT ON (h_child.run_id)
			h_child.run_id AS child_run_id,
			r_parent.workflow_id AS parent_workflow_id,
			r_parent.run_id AS parent_run_id,
			h_child.phase_name AS phase_name
		FROM screentest_history h_child
		JOIN screentest_history h_parent ON h_child.orchestration_id = h_parent.orchestration_id
			AND h_parent.entity_type = 'orchestration'
			AND h_parent.tenant_uuid = @tenant_uuid
		JOIN screentest_runs r_parent ON h_parent.run_id = r_parent.run_id AND r_parent.tenant_uuid = @tenant_uuid
		WHERE h_child.entity_type = 'group'
		  AND h_child.tenant_uuid = @tenant_uuid
		  %s
		ORDER BY h_child.run_id, h_parent.occurred_at DESC
	)`, cteTimeFilter)

	// node_identity_lookup reads the node ID recorded when the run happened. The
	// results tables key nodes by hostname, and a hostname outlives the hardware
	// behind it, so resolving against the registry now would misattribute old runs.
	identityFilters := ""
	if !opts.FromTime.IsZero() {
		identityFilters += fmt.Sprintf(
			"AND h.occurred_at >= (@from_time::timestamptz - INTERVAL '%d days')\n\t\t  ",
			historyTimeBufferDays,
		)
	}
	// Deliberately repeated from the outer WHERE, which the planner cannot push in
	// here: without it the whole tenant's group history is scanned per query.
	if opts.DatacenterNodeIDFilter != "" {
		identityFilters += "AND h.datacenter_node_id = @datacenter_node_id\n\t\t  "
	}
	nodeIdentityLookupCTE := fmt.Sprintf(`node_identity_lookup AS NOT MATERIALIZED (
		SELECT DISTINCT ON (h.run_id, split_part(h.hostname, '.', 1))
			h.run_id AS run_id,
			split_part(h.hostname, '.', 1) AS hostname,
			h.datacenter_node_id AS datacenter_node_id
		FROM screentest_history h
		WHERE h.entity_type = 'group'
		  AND h.tenant_uuid = @tenant_uuid
		  AND h.datacenter_node_id IS NOT NULL
		  %s
		ORDER BY h.run_id, split_part(h.hostname, '.', 1), h.occurred_at DESC, h.id DESC
	)`, identityFilters)

	timeFilterClause := ""
	if hasTimeFilter {
		timeFilterClause = "AND s.test_timestamp BETWEEN @from_time AND @to_time"
	}

	// Added only when set: the generic plan of a cached prepared statement cannot
	// fold `@x = '' OR ...`, so it plans the whole tenant as a handful of rows.
	idFilterClause := ""
	if opts.DatacenterNodeIDFilter != "" {
		idFilterClause += "AND nid.datacenter_node_id = @datacenter_node_id\n\t\t  "
	}
	if opts.ChildRunIDFilter != "" {
		idFilterClause += "AND s.run_id = @child_run_id\n\t\t  "
	}
	if opts.WorkflowIDFilter != "" {
		idFilterClause += "AND pwl.parent_workflow_id = @workflow_id\n\t\t  "
	}

	countQuery := fmt.Sprintf(`
		WITH %s,
		%s
		SELECT COUNT(*)
		FROM screentest_run_results_nodes n
		JOIN screentest_run_results r ON r.id = n.result_id AND r.tenant_uuid = @tenant_uuid
		JOIN screentest_run_summaries s ON s.id = r.summary_id AND s.tenant_uuid = @tenant_uuid
		LEFT JOIN parent_workflow_lookup pwl ON pwl.child_run_id = s.run_id
		LEFT JOIN node_identity_lookup nid ON nid.run_id = s.run_id AND nid.hostname = n.hostname
		LEFT JOIN screentest_test_failures f ON f.result_id = r.id AND f.tenant_uuid = @tenant_uuid
		WHERE n.tenant_uuid = @tenant_uuid
		  AND %s
		  %s
		  %s
		  %s
	`, parentWorkflowLookupCTE, nodeIdentityLookupCTE, statusFilterClause, idFilterClause, timeFilterClause, tagFilterClause)

	args := pgx.NamedArgs{
		"tenant_uuid":        tenantUUID,
		"statuses":           statuses,
		"datacenter_node_id": opts.DatacenterNodeIDFilter,
		"child_run_id":       opts.ChildRunIDFilter,
		"workflow_id":        opts.WorkflowIDFilter,
		"tags":               sliceutil.NilIfEmpty(opts.TagsFilter),
		"from_time":          opts.FromTime,
		"to_time":            opts.ToTime,
		"limit":              opts.PageSize,
		"offset":             offset,
	}

	var totalCount int
	if err := s.pool.QueryRow(ctx, countQuery, args).Scan(&totalCount); err != nil {
		return nil, fmt.Errorf("GetTestResults: failed to count: %w", err)
	}

	dataQuery := fmt.Sprintf(`
		WITH run_tags AS (
			SELECT srt.run_id, ARRAY_AGG(st.value ORDER BY st.value) AS tags
			FROM screentest_run_tag srt
			JOIN screentest_tags st ON srt.tag_id = st.id AND st.tenant_uuid = @tenant_uuid
			WHERE srt.tenant_uuid = @tenant_uuid
			GROUP BY srt.run_id
		),
		%s,
		%s
		SELECT
			s.test_timestamp,
			n.hostname,
			nid.datacenter_node_id,
			s.test_type,
			r.test_name,
			f.test_step,
			COALESCE(pwl.phase_name, '') AS phase_name,
			COALESCE(n.host_status::text, 'UNKNOWN') as host_status,
			r.status::text as result_status,
			s.run_id AS child_run_id,
			pwl.parent_workflow_id as workflow_id,
			COALESCE(rt.tags, ARRAY[]::TEXT[]) as tags,
			r.id as result_id,
			r.overridden
		FROM screentest_run_results_nodes n
		JOIN screentest_run_results r ON r.id = n.result_id AND r.tenant_uuid = @tenant_uuid
		JOIN screentest_run_summaries s ON s.id = r.summary_id AND s.tenant_uuid = @tenant_uuid
		LEFT JOIN parent_workflow_lookup pwl ON pwl.child_run_id = s.run_id
		LEFT JOIN node_identity_lookup nid ON nid.run_id = s.run_id AND nid.hostname = n.hostname
		LEFT JOIN run_tags rt ON rt.run_id = COALESCE(pwl.parent_run_id, s.run_id)
		LEFT JOIN screentest_test_failures f ON f.result_id = r.id AND f.tenant_uuid = @tenant_uuid
		WHERE n.tenant_uuid = @tenant_uuid
		  AND %s
		  %s
		  %s
		  %s
		-- Tiebreaker: the failures LEFT JOIN fans out to |nodes|x|failures| rows per result;
		-- (r.id, n.id, f.id) is unique per output row because each is a bigserial PK.
		ORDER BY %s %s, r.id ASC, n.id ASC, f.id ASC
		LIMIT @limit OFFSET @offset
	`, parentWorkflowLookupCTE, nodeIdentityLookupCTE, statusFilterClause, idFilterClause, timeFilterClause, tagFilterClause, sortCol, sortDir)

	rows, err := s.pool.Query(ctx, dataQuery, args)
	if err != nil {
		return nil, fmt.Errorf("GetTestResults: failed to query: %w", err)
	}

	collected, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[TestResultRow])
	if err != nil {
		return nil, fmt.Errorf("GetTestResults: failed to scan result rows: %w", err)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("GetTestResults: rows error: %w", err)
	}

	return &GetTestResultsPage{
		Rows:       collected,
		TotalCount: totalCount,
	}, nil
}
