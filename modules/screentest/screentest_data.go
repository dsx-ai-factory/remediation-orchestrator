// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

const (
	MaxTagsPerRun           = 16
	orchRunsDefaultPageSize = 25
	orchRunsMaxPageSize     = 250
	orchRunsMaxPage         = 10000
)

type ScreenTestRunStatus string

const (
	ScreenTestRunStatusNotStarted ScreenTestRunStatus = "NOT_STARTED"
	ScreenTestRunStatusRunning    ScreenTestRunStatus = "RUNNING"
	ScreenTestRunStatusCompleted  ScreenTestRunStatus = "COMPLETED"
	ScreenTestRunStatusFailed     ScreenTestRunStatus = "FAILED"
	ScreenTestRunStatusCanceled   ScreenTestRunStatus = "CANCELED"
	ScreenTestRunStatusTerminated ScreenTestRunStatus = "TERMINATED"
	ScreenTestRunStatusTimedOut   ScreenTestRunStatus = "TIMED_OUT"
)

// EqualFold reports whether s matches other case-insensitively. Use this instead of
// == when comparing against orchStatus, which may be title-case from the Temporal
// SDK proto String() ("Running") or uppercase from the DB path ("RUNNING").
func (s ScreenTestRunStatus) EqualFold(other string) bool {
	return strings.EqualFold(string(s), other)
}

// IsPending returns true if the status value indicates a run is in-flight,
// and is expected to emit further state changes.
func (s ScreenTestRunStatus) IsPending() bool {
	switch s {
	case ScreenTestRunStatusNotStarted, ScreenTestRunStatusRunning:
		return true
	default:
		return false
	}
}

var (
	ErrNotFound = errors.New("no result found")
	ErrNilDB    = errors.New("db is required")
)

// HostStatus represents the status of a host/node in a screen test result.
// These values correspond to the screentest_test_status PostgreSQL ENUM type
// defined in schema migration 069. Keep in sync with the DB enum.
type HostStatus string

const (
	// HostStatusPassed indicates the test passed for this host.
	HostStatusPassed HostStatus = "PASSED"
	// HostStatusFailed indicates the test failed (screen test failure).
	HostStatusFailed HostStatus = "FAILED"
	// HostStatusErrored indicates an infrastructure/setup error (not a test failure).
	HostStatusErrored HostStatus = "ERRORED"
	// HostStatusSkipped indicates the test was skipped for this host.
	HostStatusSkipped HostStatus = "SKIPPED"
	// HostStatusUnknown indicates the test status could not be determined.
	HostStatusUnknown HostStatus = "UNKNOWN"
	// HostStatusCancelled indicates the test was cancelled before completion.
	HostStatusCancelled HostStatus = "CANCELLED"
	// HostStatusRunning indicates the test is currently running. Added in migration 092.
	HostStatusRunning HostStatus = "RUNNING"
	// HostStatusScheduled indicates the test is scheduled but not yet running. Added in migration 092.
	HostStatusScheduled HostStatus = "SCHEDULED"
)

// HostStatusFilterOptions provides the standard filter options for host status
// in UI table dropdowns. Keys are the filter values, values are display labels.
// NOTE: Do NOT add an "All" entry here — for single-select filters the htmlutil
// table framework adds an "All" option automatically; for multi-select filters
// deselecting all options is equivalent to "show all".
var HostStatusFilterOptions = map[string]string{
	string(HostStatusFailed):  "Failures (ST)",
	string(HostStatusErrored): "Errors (Infra)",
	string(HostStatusPassed):  "Passed",
	string(HostStatusSkipped): "Skipped",
	string(HostStatusUnknown): "Unknown",
}

// HostStatusToBadgeStatus converts a HostStatus to an NV Elements badge status string.
// This provides consistent badge rendering for all screentest statuses across the product.
func HostStatusToBadgeStatus(status HostStatus) string {
	switch status {
	case HostStatusPassed:
		return "finished"
	case HostStatusFailed, HostStatusErrored:
		return "failed"
	case HostStatusSkipped, HostStatusCancelled:
		return "ignored"
	case HostStatusRunning:
		return "running"
	case HostStatusUnknown:
		return "unknown"
	default:
		return "unknown"
	}
}

type ScreenTestRun struct {
	WorkflowID        string               `db:"workflow_id"`
	ScriptID          *uuid.UUID           `db:"script_id"`
	RunID             string               `db:"run_id"`
	ScriptName        string               `db:"script_name"`
	EntrypointName    string               `db:"entrypoint_name"`
	NodeSelection     *NodeSelectionConfig `db:"node_selection"`
	MaxParallelTests  int                  `db:"max_parallel_tests"`
	FixedPhaseConfigs []FixedPhaseConfig   `db:"fixed_phase_configs"`
	SieveConfig       *SieveConfig         `db:"sieve_config"`
	LaunchArgs        map[string]any       `db:"launch_args"`
	Tags              []string             `db:"tags"`
	RequestedBy       string               `db:"requested_by"`
	CreatedAt         time.Time            `db:"created_at"`
	UpdatedAt         time.Time            `db:"updated_at"`

	Status            ScreenTestRunStatus `db:"status"`
	StartedAt         *time.Time          `db:"started_at"`
	CompletedAt       *time.Time          `db:"completed_at"`
	PhaseCount        *int                `db:"phase_count"`
	NodeCount         *int                `db:"node_count"`
	ResultGroupsCount *int                `db:"result_groups_count"`
	FailSummaries     []byte              `db:"fail_summaries"`
	ConvergedList     []byte              `db:"converged_list"`
	PassedNodeCount   *int                `db:"passed_node_count"`
	FailedNodeCount   *int                `db:"failed_node_count"`
	NodeHostnames     []string            `db:"node_hostnames"`
}

func (r *ScreenTestRun) toScreenTestOptions() *ScreenTestOptions {
	return &ScreenTestOptions{
		ScriptName:        r.ScriptName,
		ScriptID:          r.ScriptID,
		EntrypointName:    r.EntrypointName,
		NodeSelection:     r.NodeSelection,
		MaxParallelTests:  r.MaxParallelTests,
		FixedPhaseConfigs: r.FixedPhaseConfigs,
		SieveConfig:       r.SieveConfig,
		LaunchArgs:        r.LaunchArgs,
		Tags:              r.Tags,
		RequestedBy:       r.RequestedBy,
	}
}

type NodeGroupRun struct {
	ID              int64               `db:"id"`
	PhaseRunID      int64               `db:"phase_run_id"`
	WorkflowID      string              `db:"workflow_id"`
	RunID           string              `db:"run_id"`
	NodeHostnames   []string            `db:"node_hostnames"`
	GroupID         string              `db:"group_id"`
	GroupType       string              `db:"group_type"`
	Status          ScreenTestRunStatus `db:"status"`
	TestStatus      *HostStatus         `db:"test_status"`
	Error           *string             `db:"error"`
	ValidatorResult []byte              `db:"validator_result"`
	StartedAt       *time.Time          `db:"started_at"`
	CompletedAt     *time.Time          `db:"completed_at"`
}

// pgConn is an interface that can be satisfied by *pgx.Conn, *pgxpool.Pool or pgx.Tx
type pgConn interface {
	Exec(ctx context.Context, sql string, arguments ...interface{}) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, arguments ...interface{}) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...interface{}) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
}

func Insert(ctx context.Context, db pgConn, run *ScreenTestRun) error {
	if len(run.Tags) > MaxTagsPerRun {
		return fmt.Errorf("too many tags: %d exceeds the maximum of %d", len(run.Tags), MaxTagsPerRun)
	}

	query := `
		INSERT INTO screentest_runs (
			tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, script_id, node_selection, max_parallel_tests, fixed_phase_configs, sieve_config, launch_args, requested_by, created_at, updated_at
		) VALUES (
			@tenant_uuid, @workflow_id, @run_id, @script_name, @entrypoint_name, @script_id, @node_selection, @max_parallel_tests, @fixed_phase_configs, @sieve_config, @launch_args, @requested_by, @created_at, @updated_at
		)
	`

	args := pgx.NamedArgs{
		// tenant_uuid is resolved from context (HTTP middleware or Temporal
		// activity propagator); falls back to the default tenant when absent
		// during the single-tenant rollout window.
		"tenant_uuid":         tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"workflow_id":         run.WorkflowID,
		"run_id":              run.RunID,
		"script_name":         run.ScriptName,
		"entrypoint_name":     run.EntrypointName,
		"script_id":           run.ScriptID,
		"node_selection":      run.NodeSelection,
		"max_parallel_tests":  run.MaxParallelTests,
		"fixed_phase_configs": run.FixedPhaseConfigs,
		"sieve_config":        run.SieveConfig,
		"launch_args":         run.LaunchArgs,
		"requested_by":        run.RequestedBy,
		"created_at":          run.CreatedAt,
		"updated_at":          run.UpdatedAt,
	}

	tx, err := db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx, query, args)
	if err != nil {
		return fmt.Errorf("failed to insert screentest run: %w", err)
	}

	if tag.RowsAffected() == 0 {
		return fmt.Errorf("failed to insert screentest run: no rows affected")
	}

	if len(run.Tags) > 0 {
		err = insertTags(ctx, tx, run)
		if err != nil {
			return fmt.Errorf("failed to insert screentest tags: %w", err)
		}
	}

	err = tx.Commit(ctx)
	if err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

// AddNodesToRun creates database records linking a run to a list of hostnames

func AddNodesToRun(ctx context.Context, db pgConn, runID string, hostnames []string) error {
	query := `INSERT INTO screentest_runs_nodes (tenant_uuid, run_id, hostname) SELECT @tenant_uuid, @run_id, UNNEST(@hostnames::text[])`
	args := pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"run_id":      runID,
		"hostnames":   hostnames,
	}
	_, err := db.Exec(ctx, query, args)
	return err
}

func getRunHostnames(ctx context.Context, db pgConn, runID string) ([]string, error) {
	rows, err := db.Query(ctx, `SELECT hostname FROM screentest_runs_nodes WHERE tenant_uuid = @tenant_uuid AND run_id = @run_id ORDER BY hostname`,
		pgx.NamedArgs{
			"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
			"run_id":      runID,
		})
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	hostnames, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("failed to collect screentest run hostnames: %w", err)
	}
	return hostnames, nil
}

func insertTags(ctx context.Context, tx pgx.Tx, run *ScreenTestRun) error {
	// Resolve once and use everywhere so the tag rows, the run_tag rows,
	// and the inner id lookup all share the same tenant. Without tenant on
	// the inner SELECT a same-value tag in another tenant would pick its
	// id, and the outer INSERT would either FK-fail or attach state under
	// the wrong tenant.
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	insertTagsQry := `
		INSERT INTO screentest_tags (tenant_uuid, value)
		SELECT @tenant_uuid, UNNEST(@values::text[])
		ON CONFLICT (tenant_uuid, value) DO NOTHING`
	_, err := tx.Exec(ctx, insertTagsQry, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"values":      run.Tags,
	})
	if err != nil {
		return fmt.Errorf("failed to insert screentest tags: %w", err)
	}

	linkTagsQry := `
		INSERT INTO screentest_run_tag (tenant_uuid, run_id, tag_id)
		SELECT @tenant_uuid, @run_id, id
		FROM screentest_tags
		WHERE tenant_uuid = @tenant_uuid AND value = ANY(@values)`
	_, err = tx.Exec(ctx, linkTagsQry, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"run_id":      run.RunID,
		"values":      run.Tags,
	})
	if err != nil {
		return fmt.Errorf("failed to link screentest tags: %w", err)
	}
	return nil
}

func GetScreenTestRun(ctx context.Context, db pgConn, runID string) (*ScreenTestRun, error) {
	if runID == "" {
		return nil, errors.New("runID is required")
	}

	query := `
		with tags as (
			SELECT screentest_tags.value FROM screentest_tags
			RIGHT JOIN screentest_run_tag ON screentest_tags.id = screentest_run_tag.tag_id
			   AND screentest_tags.tenant_uuid = screentest_run_tag.tenant_uuid
			WHERE screentest_run_tag.tenant_uuid = @tenant_uuid
			  AND screentest_run_tag.run_id = @run_id
			ORDER BY screentest_tags.value ASC
		)
		SELECT
			workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, fixed_phase_configs, sieve_config, launch_args, requested_by, created_at, updated_at,
			status, started_at, completed_at, script_id, phase_count, node_count, result_groups_count, fail_summaries, converged_list, passed_node_count, failed_node_count,
			ARRAY(SELECT value FROM tags) as tags,
			COALESCE((SELECT ARRAY_AGG(srn.hostname ORDER BY srn.hostname) FROM screentest_runs_nodes srn WHERE srn.run_id = screentest_runs.run_id AND srn.tenant_uuid = @tenant_uuid), ARRAY[]::text[]) AS node_hostnames
		FROM
			screentest_runs
		WHERE
			tenant_uuid = @tenant_uuid AND run_id = @run_id
	`
	rows, err := db.Query(ctx, query, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"run_id":      runID,
	})
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	run, err := pgx.CollectOneRow(rows, pgx.RowToStructByName[ScreenTestRun])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("run not found: %w", pgx.ErrNoRows)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to scan screentest run: %w", err)
	}

	return &run, nil
}

func GetLatestScreenTestRun(ctx context.Context, db pgConn, workflowID string) (*ScreenTestRun, error) {
	if workflowID == "" {
		return nil, errors.New("workflowID is required")
	}

	query := `
		WITH run_tags AS (
			SELECT
				srt.run_id,
				ARRAY_AGG(st.value ORDER BY st.value ASC) as tags
			FROM screentest_run_tag srt
			JOIN screentest_tags st ON srt.tag_id = st.id AND srt.tenant_uuid = st.tenant_uuid
			WHERE srt.tenant_uuid = @tenant_uuid
			  AND srt.run_id IN (SELECT run_id FROM screentest_runs WHERE tenant_uuid = @tenant_uuid AND workflow_id = @workflow_id)
			GROUP BY srt.run_id
		)
		SELECT
			sr.workflow_id, sr.run_id, sr.script_name, sr.entrypoint_name, sr.node_selection,
			sr.max_parallel_tests, sr.fixed_phase_configs, sr.sieve_config, sr.launch_args,
			sr.requested_by, sr.created_at, sr.updated_at,
			sr.status, sr.started_at, sr.completed_at, sr.script_id, sr.phase_count, sr.node_count,
			sr.result_groups_count, sr.fail_summaries, sr.converged_list, sr.passed_node_count, sr.failed_node_count,
			COALESCE(rt.tags, ARRAY[]::text[]) as tags,
			COALESCE((SELECT ARRAY_AGG(srn.hostname ORDER BY srn.hostname) FROM screentest_runs_nodes srn WHERE srn.run_id = sr.run_id AND srn.tenant_uuid = @tenant_uuid), ARRAY[]::text[]) AS node_hostnames
		FROM screentest_runs sr
		LEFT JOIN run_tags rt ON sr.run_id = rt.run_id
		WHERE sr.tenant_uuid = @tenant_uuid AND sr.workflow_id = @workflow_id
		ORDER BY sr.created_at DESC
		LIMIT 1
	`
	rows, err := db.Query(ctx, query, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"workflow_id": workflowID,
	})
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	run, err := pgx.CollectOneRow(rows, pgx.RowToStructByName[ScreenTestRun])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to scan screentest run: %w", err)
	}
	return &run, nil
}

func GetScreenTestRunsById(ctx context.Context, db pgConn, runIds []string) ([]ScreenTestRun, error) {
	if len(runIds) == 0 {
		return []ScreenTestRun{}, nil
	}

	query := `
		WITH run_tags AS (
			SELECT
				srt.run_id,
				ARRAY_AGG(st.value ORDER BY st.value ASC) as tags
			FROM screentest_run_tag srt
			JOIN screentest_tags st ON srt.tag_id = st.id AND srt.tenant_uuid = st.tenant_uuid
			WHERE srt.tenant_uuid = @tenant_uuid
			  AND srt.run_id IN (
			      SELECT run_id FROM screentest_runs
			      WHERE tenant_uuid = @tenant_uuid AND run_id = ANY(@run_ids)
			  )
			GROUP BY srt.run_id
		)
		SELECT
			sr.workflow_id, sr.run_id, sr.script_name, sr.entrypoint_name, sr.node_selection,
			sr.max_parallel_tests, sr.fixed_phase_configs, sr.sieve_config, sr.launch_args,
			sr.requested_by, sr.created_at, sr.updated_at,
			sr.status, sr.started_at, sr.completed_at, sr.script_id, sr.phase_count, sr.node_count,
			sr.result_groups_count, sr.fail_summaries, sr.converged_list, sr.passed_node_count, sr.failed_node_count,
			COALESCE(rt.tags, ARRAY[]::text[]) as tags
		FROM screentest_runs sr
		LEFT JOIN run_tags rt ON sr.run_id = rt.run_id
		WHERE sr.tenant_uuid = @tenant_uuid AND sr.run_id = ANY(@run_ids)
		ORDER BY sr.created_at DESC
	`
	rows, err := db.Query(ctx, query, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"run_ids":     runIds,
	})
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	screenTestRuns := []ScreenTestRun{}
	for rows.Next() {
		var screenTestRun ScreenTestRun
		err = rows.Scan(
			&screenTestRun.WorkflowID,
			&screenTestRun.RunID,
			&screenTestRun.ScriptName,
			&screenTestRun.EntrypointName,
			&screenTestRun.NodeSelection,
			&screenTestRun.MaxParallelTests,
			&screenTestRun.FixedPhaseConfigs,
			&screenTestRun.SieveConfig,
			&screenTestRun.LaunchArgs,
			&screenTestRun.RequestedBy,
			&screenTestRun.CreatedAt,
			&screenTestRun.UpdatedAt,
			&screenTestRun.Status,
			&screenTestRun.StartedAt,
			&screenTestRun.CompletedAt,
			&screenTestRun.ScriptID,
			&screenTestRun.PhaseCount,
			&screenTestRun.NodeCount,
			&screenTestRun.ResultGroupsCount,
			&screenTestRun.FailSummaries,
			&screenTestRun.ConvergedList,
			&screenTestRun.PassedNodeCount,
			&screenTestRun.FailedNodeCount,
			&screenTestRun.Tags,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan screentest run: %w", err)
		}
		screenTestRuns = append(screenTestRuns, screenTestRun)
	}
	return screenTestRuns, rows.Err()
}

type (
	// NodeSelectionFilter narrows list results using stored node_selection JSON.
	// Every non-empty field list must match (AND across explicit_nodes, slurm_reservation).
	NodeSelectionFilter struct {
		SlurmReservation []string `json:"slurm_reservation,omitempty"`
		ExplicitNodes    []string `json:"explicit_nodes,omitempty"`
	}

	GetScreenTestOrchestrationRunsArgs struct {
		CreatedAfter        time.Time
		CreatedBefore       time.Time
		Statuses            []ScreenTestRunStatus
		WorkflowID          []string
		RunID               string
		Tags                []string
		EntrypointName      []string
		ScriptName          []string
		RequestedBy         []string
		NodeHostnamePrefix  string
		NodeSelectionFilter *NodeSelectionFilter
		SubscribedBy        string
		PageSize            int
		Page                int
		CreatedAtSortDir    string
		// IncludeGroupStats populates GroupStats, off by default because the
		// extra fan-out is wasted on callers that do not read the counts.
		IncludeGroupStats bool
	}

	GetScreenTestOrchestrationRunsResult struct {
		ScreenTestRuns []ScreenTestRun `json:"screen_test_runs"`
		TotalResults   int             `json:"total_results"`
		Page           int             `json:"page"`
		PageSize       int             `json:"page_size"`
		// GroupStats is keyed by run_id and absent for a run with no node
		// group rows. It sits here rather than on ScreenTestRun because the
		// other queries decode that struct with pgx.RowToStructByName, which
		// fails on a field they do not select.
		GroupStats map[string]ScreenTestRunGroupStats `json:"group_stats,omitempty"`
	}

	// ScreenTestRunGroupStats counts one orchestration's node group rows, one
	// per group per phase. It exists because passed_node_count and
	// failed_node_count cannot tell a broken run from a healthy one: a run
	// whose validator never reached a test reports zero for both, and so can a
	// run that converged nothing.
	ScreenTestRunGroupStats struct {
		Total int `json:"total"`
		// Failed excludes canceled groups, which Canceled carries instead.
		Failed   int `json:"failed"`
		Canceled int `json:"canceled"`
		// FirstError is the earliest failed group's error, truncated, and
		// never a canceled group's.
		FirstError string `json:"first_error,omitempty"`
	}
)

// runGroupErrorPreviewLen caps the triage hint on each run row: the errors are
// raw remote stderr, and a page holds up to 250 runs.
const runGroupErrorPreviewLen = 200

func GetScreenTestOrchestrationRuns(ctx context.Context, db pgConn, args GetScreenTestOrchestrationRunsArgs) (*GetScreenTestOrchestrationRunsResult, error) {
	if db == nil {
		return nil, ErrNilDB
	}

	page := args.Page
	if page < 1 {
		page = 1
	}
	pageSize := args.PageSize
	if pageSize <= 0 {
		pageSize = orchRunsDefaultPageSize
	}
	if pageSize > orchRunsMaxPageSize {
		pageSize = orchRunsMaxPageSize
	}
	offset := (page - 1) * pageSize

	sortDir := "DESC"
	switch args.CreatedAtSortDir {
	case "asc":
		sortDir = "ASC"
	case "desc", "":
		sortDir = "DESC"
	}

	filterArgs := pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	}
	where := "WHERE sr.tenant_uuid = @tenant_uuid"

	if !args.CreatedAfter.IsZero() {
		where += " AND sr.created_at >= @createdAfter"
		filterArgs["createdAfter"] = args.CreatedAfter
	}
	if !args.CreatedBefore.IsZero() {
		where += " AND sr.created_at <= @createdBefore"
		filterArgs["createdBefore"] = args.CreatedBefore
	}
	if runID := strings.TrimSpace(args.RunID); runID != "" {
		where += " AND sr.run_id = @runID"
		filterArgs["runID"] = runID
	}
	if tagVals := normalizeStrings(args.Tags); len(tagVals) > 0 {
		where += ` AND EXISTS (
			SELECT 1 FROM screentest_run_tag srt
			INNER JOIN screentest_tags st
			  ON st.id = srt.tag_id AND st.tenant_uuid = srt.tenant_uuid
			WHERE srt.tenant_uuid = sr.tenant_uuid
			  AND srt.run_id = sr.run_id
			  AND st.value = ANY(@tags)
		)`
		filterArgs["tags"] = tagVals
	}
	if len(args.Statuses) > 0 {
		statusStrs := make([]string, len(args.Statuses))
		for i, s := range args.Statuses {
			statusStrs[i] = string(s)
		}
		where += " AND sr.status = ANY(@status::screentest_workflow_status[])"
		filterArgs["status"] = statusStrs
	}
	where = appendAndAnyClause(where, filterArgs, "workflow_id", "workflowID", args.WorkflowID)
	where = appendAndAnyClause(where, filterArgs, "entrypoint_name", "entrypointNames", args.EntrypointName)
	where = appendAndAnyClause(where, filterArgs, "script_name", "scriptNames", args.ScriptName)
	where = appendAndAnyClause(where, filterArgs, "requested_by", "requestedBy", args.RequestedBy)
	if nsf := normalizeNodeSelectionFilter(args.NodeSelectionFilter); nsf != nil {
		where = appendNodeSelectionFilterWhere(where, filterArgs, nsf)
	}
	if prefix := strings.TrimSpace(args.NodeHostnamePrefix); prefix != "" {
		where += ` AND EXISTS (
			SELECT 1 FROM screentest_runs_nodes srn
			WHERE srn.run_id = sr.run_id
			  AND srn.tenant_uuid = sr.tenant_uuid
			  AND srn.hostname ILIKE @nodeHostnamePrefix || '%' ESCAPE '\'
		)`
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix)
		filterArgs["nodeHostnamePrefix"] = escaped
	}
	if args.SubscribedBy != "" {
		where += ` AND EXISTS (
			SELECT 1 FROM screentest_subscriptions ss
			WHERE ss.run_id = sr.run_id AND ss.tenant_uuid = sr.tenant_uuid AND ss.user_email = @subscribedBy
		)`
		filterArgs["subscribedBy"] = args.SubscribedBy
	}

	filterArgs["pageSize"] = pageSize
	filterArgs["offset"] = offset
	filterArgs["groupErrorPreviewLen"] = runGroupErrorPreviewLen

	// Callers that do not want the stats get typed NULLs in the same columns,
	// so one row struct serves both shapes.
	groupStatsCTE := ""
	groupStatsSelect := `NULL::bigint AS group_total, NULL::bigint AS group_failed,
			NULL::bigint AS group_canceled, NULL::text AS first_group_error,`
	groupStatsJoin := ""
	if args.IncludeGroupStats {
		groupStatsCTE = `,
		-- error, not test_status, marks a failed group: it is written on every
		-- failure the phase runner observes, while test_status is nullable and
		-- lands on FAILED for a preflight failure rather than ERRORED. The
		-- cancel path writes an error too, hence the separate count.
		group_stats AS (
			SELECT
				pr.screentest_run_id AS run_id,
				COUNT(*) AS group_total,
				COUNT(*) FILTER (
					WHERE COALESCE(ngr.error, '') <> '' AND ngr.status <> 'CANCELED'
				) AS group_failed,
				COUNT(*) FILTER (WHERE ngr.status = 'CANCELED') AS group_canceled,
				(ARRAY_AGG(LEFT(ngr.error, @groupErrorPreviewLen) ORDER BY ngr.id ASC)
					FILTER (
						WHERE COALESCE(ngr.error, '') <> '' AND ngr.status <> 'CANCELED'
					))[1] AS first_group_error
			FROM screentest_phase_runs pr
			INNER JOIN screentest_node_group_runs ngr
				ON ngr.tenant_uuid = pr.tenant_uuid AND ngr.phase_run_id = pr.id
			WHERE pr.tenant_uuid = @tenant_uuid
			  AND pr.screentest_run_id IN (SELECT run_id FROM paginated_runs)
			GROUP BY pr.screentest_run_id
		)`
		groupStatsSelect = `gs.group_total, gs.group_failed, gs.group_canceled, gs.first_group_error,`
		groupStatsJoin = "LEFT JOIN group_stats gs ON gs.run_id = sr.run_id"
	}

	rows, err := db.Query(ctx, `
		WITH paginated_runs AS (
			SELECT sr.tenant_uuid, sr.run_id, COUNT(*) OVER() AS total_count
			FROM screentest_runs sr
			`+where+`
			ORDER BY sr.created_at `+sortDir+`, sr.run_id `+sortDir+`
			LIMIT @pageSize OFFSET @offset
		),
		run_tags AS (
			SELECT srt.run_id, ARRAY_AGG(st.value ORDER BY st.value ASC) AS tags
			FROM screentest_run_tag srt
			INNER JOIN screentest_tags st ON st.id = srt.tag_id AND st.tenant_uuid = srt.tenant_uuid
			WHERE srt.tenant_uuid = @tenant_uuid
			  AND srt.run_id IN (SELECT run_id FROM paginated_runs)
			GROUP BY srt.run_id
		),
		run_nodes AS (
			SELECT srn.run_id, ARRAY_AGG(srn.hostname ORDER BY srn.hostname ASC) AS node_hostnames
			FROM screentest_runs_nodes srn
			WHERE srn.tenant_uuid = @tenant_uuid
			  AND srn.run_id IN (SELECT run_id FROM paginated_runs)
			GROUP BY srn.run_id
		)`+groupStatsCTE+`
		SELECT
			sr.workflow_id, sr.run_id, sr.script_name, sr.entrypoint_name, sr.node_selection,
			sr.max_parallel_tests, sr.fixed_phase_configs, sr.sieve_config, sr.launch_args,
			sr.requested_by, sr.created_at, sr.updated_at,
			sr.status, sr.started_at, sr.completed_at, sr.script_id, sr.phase_count, sr.node_count,
			sr.result_groups_count, sr.fail_summaries, sr.converged_list, sr.passed_node_count, sr.failed_node_count,
			COALESCE(rt.tags, ARRAY[]::text[]) AS tags,
			COALESCE(rn.node_hostnames, ARRAY[]::text[]) AS node_hostnames,
			`+groupStatsSelect+`
			pr.total_count
		FROM screentest_runs sr
		INNER JOIN paginated_runs pr ON pr.run_id = sr.run_id AND pr.tenant_uuid = sr.tenant_uuid
		LEFT JOIN run_tags rt ON rt.run_id = sr.run_id
		LEFT JOIN run_nodes rn ON rn.run_id = sr.run_id
		`+groupStatsJoin+`
		ORDER BY sr.created_at `+sortDir+`, sr.run_id `+sortDir,
		filterArgs,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to query screen test runs: %w", err)
	}

	type screenTestRunWithCount struct {
		ScreenTestRun
		GroupTotal      *int    `db:"group_total"`
		GroupFailed     *int    `db:"group_failed"`
		GroupCanceled   *int    `db:"group_canceled"`
		FirstGroupError *string `db:"first_group_error"`
		TotalCount      int     `db:"total_count"`
	}
	rowsWithCount, err := pgx.CollectRows(rows, pgx.RowToStructByName[screenTestRunWithCount])
	if err != nil {
		return nil, err
	}

	var total int
	runs := make([]ScreenTestRun, len(rowsWithCount))
	groupStats := make(map[string]ScreenTestRunGroupStats)
	for i, r := range rowsWithCount {
		if i == 0 {
			total = r.TotalCount
		}
		runs[i] = r.ScreenTestRun
		// Absent rather than zero when a run recorded no groups at all, so
		// "nothing was ever dispatched" stays distinct from "groups ran and
		// none failed".
		if r.GroupTotal != nil {
			stats := ScreenTestRunGroupStats{Total: *r.GroupTotal}
			if r.GroupFailed != nil {
				stats.Failed = *r.GroupFailed
			}
			if r.GroupCanceled != nil {
				stats.Canceled = *r.GroupCanceled
			}
			if r.FirstGroupError != nil {
				stats.FirstError = *r.FirstGroupError
			}
			groupStats[r.RunID] = stats
		}
	}

	return &GetScreenTestOrchestrationRunsResult{
		ScreenTestRuns: runs,
		TotalResults:   total,
		Page:           page,
		PageSize:       pageSize,
		GroupStats:     groupStats,
	}, nil
}

// appendAndAnyClause appends an ANY filter to a WHERE clause.
// col must always be a hardcoded string literal — never pass user input as col.
func appendAndAnyClause(where string, filterArgs pgx.NamedArgs, col, arg string, values []string) string {
	trimmed := normalizeStrings(values)
	if len(trimmed) == 0 {
		return where
	}
	filterArgs[arg] = trimmed
	return where + " AND sr." + col + " = ANY(@" + arg + ")"
}

func appendNodeSelectionFilterWhere(where string, filterArgs pgx.NamedArgs, f *NodeSelectionFilter) string {
	where += " AND jsonb_typeof(sr.node_selection) = 'object'"
	if len(f.SlurmReservation) > 0 {
		filterArgs["nodeFilterSlurmReservation"] = f.SlurmReservation
		where += " AND (sr.node_selection->>'slurm_reservation') = ANY(@nodeFilterSlurmReservation)"
	}
	if len(f.ExplicitNodes) > 0 {
		filterArgs["nodeFilterExplicitNodes"] = f.ExplicitNodes
		where += ` AND EXISTS (
			SELECT 1 FROM unnest(@nodeFilterExplicitNodes::text[]) AS f(n)
			WHERE COALESCE(sr.node_selection->'explicit_nodes', '[]'::jsonb) @> to_jsonb(f.n)
		)`
	}
	return where
}

func normalizeNodeSelectionFilter(f *NodeSelectionFilter) *NodeSelectionFilter {
	if f == nil {
		return nil
	}
	slurm := normalizeStrings(f.SlurmReservation)
	explicit := normalizeStrings(f.ExplicitNodes)
	if len(slurm) == 0 && len(explicit) == 0 {
		return nil
	}
	return &NodeSelectionFilter{
		SlurmReservation: slurm,
		ExplicitNodes:    explicit,
	}
}

func normalizeStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, v := range values {
		if t := strings.TrimSpace(v); t != "" {
			out = append(out, t)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

type UpdateScreentestRunArgs struct {
	RunID             string
	Status            *ScreenTestRunStatus
	StartedAt         *time.Time
	CompletedAt       *time.Time
	ScriptID          *uuid.UUID
	PhaseCount        *int
	NodeCount         *int
	ResultGroupsCount *int
	FailSummaries     []byte
	ConvergedList     []byte
	PassedNodeCount   *int
	FailedNodeCount   *int
}

func UpdateScreentestRun(ctx context.Context, db pgConn, args UpdateScreentestRunArgs) error {
	if db == nil {
		return ErrNilDB
	}
	if args.RunID == "" {
		return errors.New("runID is required")
	}
	var setClauses []string
	namedArgs := pgx.NamedArgs{
		"run_id":      args.RunID,
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	}

	if args.Status != nil {
		setClauses = append(setClauses, "status = @status")
		namedArgs["status"] = *args.Status
	}
	if args.StartedAt != nil {
		setClauses = append(setClauses, "started_at = @started_at")
		namedArgs["started_at"] = *args.StartedAt
	}
	if args.CompletedAt != nil {
		setClauses = append(setClauses, "completed_at = @completed_at")
		namedArgs["completed_at"] = *args.CompletedAt
	}
	if args.ScriptID != nil {
		setClauses = append(setClauses, "script_id = @script_id")
		namedArgs["script_id"] = *args.ScriptID
	}
	if args.PhaseCount != nil {
		setClauses = append(setClauses, "phase_count = @phase_count")
		namedArgs["phase_count"] = *args.PhaseCount
	}
	if args.NodeCount != nil {
		setClauses = append(setClauses, "node_count = @node_count")
		namedArgs["node_count"] = *args.NodeCount
	}
	if args.ResultGroupsCount != nil {
		setClauses = append(setClauses, "result_groups_count = @result_groups_count")
		namedArgs["result_groups_count"] = *args.ResultGroupsCount
	}
	if args.FailSummaries != nil {
		setClauses = append(setClauses, "fail_summaries = @fail_summaries")
		namedArgs["fail_summaries"] = args.FailSummaries
	}
	if args.ConvergedList != nil {
		setClauses = append(setClauses, "converged_list = @converged_list")
		namedArgs["converged_list"] = args.ConvergedList
	}
	if args.PassedNodeCount != nil {
		setClauses = append(setClauses, "passed_node_count = @passed_node_count")
		namedArgs["passed_node_count"] = *args.PassedNodeCount
	}
	if args.FailedNodeCount != nil {
		setClauses = append(setClauses, "failed_node_count = @failed_node_count")
		namedArgs["failed_node_count"] = *args.FailedNodeCount
	}

	if len(setClauses) == 0 {
		return nil
	}

	query := fmt.Sprintf(
		"UPDATE screentest_runs SET %s WHERE tenant_uuid = @tenant_uuid AND run_id = @run_id",
		strings.Join(setClauses, ", "),
	)

	tag, err := db.Exec(ctx, query, namedArgs)
	if err != nil {
		return fmt.Errorf("failed to update screentest run: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("failed to update screentest run %s: no rows affected", args.RunID)
	}
	return nil
}

func UpdateScreenTestRunTags(ctx context.Context, db pgConn, runID string, tags []string) error {
	if runID == "" {
		return errors.New("runID is required")
	}
	if len(tags) > MaxTagsPerRun {
		return fmt.Errorf("too many tags: %d exceeds the maximum of %d", len(tags), MaxTagsPerRun)
	}
	// validate that the run exists
	run, err := GetScreenTestRun(ctx, db, runID)
	if err != nil {
		return fmt.Errorf("failed to get screentest run: %w", err)
	}
	existingTags := make(map[string]struct{})
	for _, tag := range run.Tags {
		existingTags[tag] = struct{}{}
	}

	desiredTags := make(map[string]struct{})
	for _, tag := range tags {
		desiredTags[tag] = struct{}{}
	}

	tagsToAdd := make([]string, 0)
	tagsToRemove := make([]string, 0)
	for tag := range desiredTags {
		if _, ok := existingTags[tag]; !ok {
			tagsToAdd = append(tagsToAdd, tag)
		}
	}
	for tag := range existingTags {
		if _, ok := desiredTags[tag]; !ok {
			tagsToRemove = append(tagsToRemove, tag)
		}
	}

	if len(tagsToRemove) == 0 && len(tagsToAdd) == 0 {
		// nothing to do
		return nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	tx, err := db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	if len(tagsToRemove) > 0 {
		_, err = tx.Exec(ctx, `
			DELETE FROM screentest_run_tag
			WHERE tenant_uuid = @tenant_uuid
			  AND run_id = @run_id
			  AND tag_id = ANY(
			      SELECT id FROM screentest_tags
			      WHERE tenant_uuid = @tenant_uuid AND value = ANY(@values))`,
			pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
				"run_id":      runID,
				"values":      tagsToRemove,
			})
		if err != nil {
			return fmt.Errorf("failed to remove screentest tags: %w", err)
		}

		_, err = tx.Exec(ctx, `
			DELETE FROM screentest_tags t
			WHERE t.tenant_uuid = @tenant_uuid
			  AND t.value = ANY(@values)
			  AND NOT EXISTS (
			      SELECT 1 FROM screentest_run_tag rt
			      WHERE rt.tenant_uuid = t.tenant_uuid AND rt.tag_id = t.id)`,
			pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
				"values":      tagsToRemove,
			})
		if err != nil {
			return fmt.Errorf("failed to cleanup orphaned tags: %w", err)
		}
	}

	if len(tagsToAdd) > 0 {
		_, err = tx.Exec(ctx, `
			INSERT INTO screentest_tags (tenant_uuid, value)
			SELECT @tenant_uuid, UNNEST(@values::text[])
			ON CONFLICT (tenant_uuid, value) DO NOTHING`,
			pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
				"values":      tagsToAdd,
			})
		if err != nil {
			return fmt.Errorf("failed to ensure screentest tags exist: %w", err)
		}

		_, err = tx.Exec(ctx, `
			INSERT INTO screentest_run_tag (tenant_uuid, run_id, tag_id)
			SELECT @tenant_uuid, @run_id, id
			FROM screentest_tags
			WHERE tenant_uuid = @tenant_uuid AND value = ANY(@values)`,
			pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
				"run_id":      runID,
				"values":      tagsToAdd,
			})
		if err != nil {
			return fmt.Errorf("failed to add screentest tags: %w", err)
		}
	}

	err = tx.Commit(ctx)
	if err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

// GetLatestRunForNode returns the most recent screentest run that included the given hostname
// If no run has included that node, returns ErrNotFound
func GetLatestRunForNode(ctx context.Context, db pgConn, hostname string) (*ScreenTestRun, error) {
	if hostname == "" {
		return nil, errors.New("hostname is required")
	}

	query := `
		WITH run_tags AS (
			SELECT
				srt.run_id,
				ARRAY_AGG(st.value ORDER BY st.value ASC) as tags
			FROM screentest_run_tag srt
			JOIN screentest_tags st ON srt.tag_id = st.id AND srt.tenant_uuid = st.tenant_uuid
			WHERE srt.tenant_uuid = @tenant_uuid
			GROUP BY srt.run_id
		)
		SELECT
			sr.workflow_id, sr.run_id, sr.script_name, sr.entrypoint_name, sr.node_selection,
			sr.max_parallel_tests, sr.fixed_phase_configs, sr.sieve_config, sr.launch_args,
			sr.requested_by, sr.created_at, sr.updated_at,
			sr.status, sr.started_at, sr.completed_at, sr.script_id, sr.phase_count, sr.node_count,
			sr.result_groups_count, sr.fail_summaries, sr.converged_list, sr.passed_node_count, sr.failed_node_count,
			COALESCE(rt.tags, ARRAY[]::text[]) as tags,
			COALESCE((SELECT ARRAY_AGG(srn2.hostname ORDER BY srn2.hostname) FROM screentest_runs_nodes srn2 WHERE srn2.run_id = sr.run_id AND srn2.tenant_uuid = @tenant_uuid), ARRAY[]::text[]) AS node_hostnames
		FROM screentest_runs sr
		JOIN screentest_runs_nodes srn ON sr.run_id = srn.run_id AND sr.tenant_uuid = srn.tenant_uuid
		LEFT JOIN run_tags rt ON sr.run_id = rt.run_id
		WHERE sr.tenant_uuid = @tenant_uuid AND srn.hostname = @hostname
		ORDER BY sr.created_at DESC
		LIMIT 1
	`

	rows, err := db.Query(ctx, query, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"hostname":    hostname,
	})
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	run, err := pgx.CollectOneRow(rows, pgx.RowToStructByName[ScreenTestRun])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to scan latest run for node %s: %w", hostname, err)
	}

	return &run, nil
}

type ScriptEntrypointPair struct {
	ScriptName     string `db:"script_name"`
	EntrypointName string `db:"entrypoint_name"`
}

func GetScreenTestScriptEntrypointPairs(ctx context.Context, db pgConn) ([]ScriptEntrypointPair, error) {
	rows, err := db.Query(ctx, `
		SELECT DISTINCT script_name, entrypoint_name
		FROM screentest_runs
		WHERE tenant_uuid = @tenant_uuid AND script_name <> '' AND entrypoint_name <> ''
		ORDER BY script_name, entrypoint_name`,
		pgx.NamedArgs{"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)})
	if err != nil {
		return nil, fmt.Errorf("failed to query script/entrypoint pairs: %w", err)
	}
	pairs, err := pgx.CollectRows(rows, pgx.RowToStructByName[ScriptEntrypointPair])
	if err != nil {
		return nil, fmt.Errorf("failed to collect script/entrypoint pairs: %w", err)
	}
	return pairs, nil
}

type GetTagsOptions struct {
	Search string
	Limit  int
}

func GetTags(ctx context.Context, db pgConn, opts GetTagsOptions) ([]string, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	query := `
		SELECT st.value
		FROM screentest_tags st
		JOIN screentest_run_tag srt ON srt.tag_id = st.id
			AND srt.tenant_uuid = st.tenant_uuid
		WHERE st.value ILIKE @search
		  AND st.tenant_uuid = @tenant_uuid
		GROUP BY st.value
		ORDER BY MAX(srt.created_at) DESC, st.value ASC`
	if opts.Limit > 0 {
		query += " LIMIT @limit"
	}
	args := pgx.NamedArgs{
		"search":      "%" + opts.Search + "%",
		"limit":       opts.Limit,
		"tenant_uuid": tenantUUID,
	}
	rows, err := db.Query(ctx, query, args)
	if err != nil {
		return nil, fmt.Errorf("failed to get screentest tags: %w", err)
	}
	defer rows.Close()

	// read all tags into a slice
	tags := []string{}
	for rows.Next() {
		var tag string
		err = rows.Scan(&tag)
		if err != nil {
			return nil, fmt.Errorf("failed to scan screentest tag: %w", err)
		}
		tags = append(tags, tag)
	}

	return tags, nil
}

type InsertPhaseRunArgs struct {
	ScreenTestRunID string
	WorkflowID      string
	RunID           string
	PhaseNumber     int
	PhaseName       string
	StartedAt       time.Time
	Input           []byte
}

func InsertPhaseRun(ctx context.Context, db pgConn, args InsertPhaseRunArgs) (int64, error) {
	if db == nil {
		return 0, ErrNilDB
	}
	if args.ScreenTestRunID == "" {
		return 0, errors.New("ScreenTestRunID is required")
	}
	if args.WorkflowID == "" {
		return 0, errors.New("WorkflowID is required")
	}
	if args.RunID == "" {
		return 0, errors.New("RunID is required")
	}
	if args.PhaseNumber <= 0 {
		return 0, errors.New("PhaseNumber must be positive")
	}
	if args.StartedAt.IsZero() {
		return 0, errors.New("StartedAt is required")
	}

	var id int64
	err := db.QueryRow(ctx, `
		INSERT INTO screentest_phase_runs
			(tenant_uuid, screentest_run_id, workflow_id, run_id, phase_number, phase_name, status, started_at, input)
		VALUES
			(@tenant_uuid, @screentest_run_id, @workflow_id, @run_id, @phase_number, @phase_name, @status, @started_at, @input)
		-- Self-assignment is intentional: makes RETURNING id work on conflict for Temporal activity idempotency.
		ON CONFLICT (tenant_uuid, screentest_run_id, phase_number) DO UPDATE SET screentest_run_id = EXCLUDED.screentest_run_id
		RETURNING id
	`, pgx.NamedArgs{
		"tenant_uuid":       tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"screentest_run_id": args.ScreenTestRunID,
		"workflow_id":       args.WorkflowID,
		"run_id":            args.RunID,
		"phase_number":      args.PhaseNumber,
		"phase_name":        args.PhaseName,
		"status":            ScreenTestRunStatusRunning,
		"started_at":        args.StartedAt,
		"input":             args.Input,
	}).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("failed to insert phase run: %w", err)
	}
	return id, nil
}

type UpdatePhaseRunArgs struct {
	ID          int64
	Status      ScreenTestRunStatus
	CompletedAt time.Time
	PhaseState  []byte
}

func UpdatePhaseRun(ctx context.Context, db pgConn, args UpdatePhaseRunArgs) error {
	if db == nil {
		return ErrNilDB
	}
	if args.ID == 0 {
		return errors.New("ID is required")
	}
	if args.Status == "" {
		return errors.New("Status is required")
	}
	if args.CompletedAt.IsZero() {
		return errors.New("CompletedAt is required")
	}
	if args.PhaseState == nil {
		args.PhaseState = []byte("{}")
	}
	rows, err := db.Exec(ctx, `
		UPDATE screentest_phase_runs
		SET status = @status, completed_at = @completed_at, phase_state = @phase_state
		WHERE tenant_uuid = @tenant_uuid AND id = @id
	`, pgx.NamedArgs{
		"id":           args.ID,
		"tenant_uuid":  tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"status":       args.Status,
		"completed_at": args.CompletedAt,
		"phase_state":  args.PhaseState,
	})
	if err != nil {
		return fmt.Errorf("failed to update phase run (id=%d): %w", args.ID, err)
	}
	if rows.RowsAffected() == 0 {
		return fmt.Errorf("phase run (id=%d): %w", args.ID, ErrNotFound)
	}
	return nil
}

type ScreenTestPhaseRun struct {
	PhaseID         int64               `db:"id"`
	ScreenTestRunID string              `db:"screentest_run_id"`
	WorkflowID      string              `db:"workflow_id"`
	RunID           string              `db:"run_id"`
	PhaseNumber     int                 `db:"phase_number"`
	PhaseName       string              `db:"phase_name"`
	Status          ScreenTestRunStatus `db:"status"`
	StartedAt       *time.Time          `db:"started_at"`
	CompletedAt     *time.Time          `db:"completed_at"`
	PhaseState      []byte              `db:"phase_state"`
	Input           []byte              `db:"input"`
}

func GetPhaseRunsByScreenTestRunID(ctx context.Context, db pgConn, runID string) ([]ScreenTestPhaseRun, error) {
	if db == nil {
		return nil, ErrNilDB
	}
	rows, err := db.Query(ctx, `
		SELECT id, screentest_run_id, workflow_id, run_id, phase_number, phase_name, status, started_at, completed_at, phase_state, input
		FROM screentest_phase_runs
		WHERE tenant_uuid = @tenant_uuid AND screentest_run_id = @run_id
		ORDER BY phase_number ASC
	`, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"run_id":      runID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query phase runs: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[ScreenTestPhaseRun])
}

func GetPhaseRunByNumber(ctx context.Context, db pgConn, runID string, phaseNumber int) (*ScreenTestPhaseRun, error) {
	if db == nil {
		return nil, ErrNilDB
	}
	rows, err := db.Query(ctx, `
		SELECT id, screentest_run_id, workflow_id, run_id, phase_number, phase_name, status, started_at, completed_at, phase_state, input
		FROM screentest_phase_runs
		WHERE tenant_uuid = @tenant_uuid AND screentest_run_id = @run_id AND phase_number = @phase_number
	`, pgx.NamedArgs{
		"tenant_uuid":  tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"run_id":       runID,
		"phase_number": phaseNumber,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query phase run: %w", err)
	}
	run, err := pgx.CollectOneRow(rows, pgx.RowToStructByName[ScreenTestPhaseRun])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to scan phase run: %w", err)
	}
	return &run, nil
}

func GetLatestScreenTestRunIDByWorkflowID(ctx context.Context, db pgConn, workflowID string) (string, error) {
	if db == nil {
		return "", ErrNilDB
	}
	var runID string
	err := db.QueryRow(ctx, `SELECT run_id FROM screentest_runs WHERE tenant_uuid = @tenant_uuid AND workflow_id = @workflow_id ORDER BY created_at DESC LIMIT 1`,
		pgx.NamedArgs{
			"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
			"workflow_id": workflowID,
		}).Scan(&runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("workflow %s: %w", workflowID, ErrNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("failed to get run_id for workflow %s: %w", workflowID, err)
	}
	return runID, nil
}

type NodeGroupRunRow struct {
	WorkflowID    string
	RunID         string
	NodeHostnames []string
	GroupID       string
	GroupType     string
	Status        ScreenTestRunStatus
	TestStatus    HostStatus
	Error         *string
}

type InsertNodeGroupRunsBatchArgs struct {
	PhaseRunID string
	Rows       []NodeGroupRunRow
}

type nodeGroupRunCols struct {
	workflowIDs   []string
	runIDs        []string
	nodeHostnames []string
	groupIDs      []string
	groupTypes    []string
	statuses      []string
	testStatuses  []string
	errors        []*string
}

// InsertNodeGroupRunsBatch inserts multiple node group runs for a phase in a single query.
// Returns a map of group_id to database id. Idempotent: re-inserting a row with the same
// (phase_run_id, group_id) returns the existing id without modifying the row.
func InsertNodeGroupRunsBatch(ctx context.Context, db pgConn, args InsertNodeGroupRunsBatchArgs) (map[string]int64, error) {
	if db == nil {
		return nil, ErrNilDB
	}
	if len(args.Rows) == 0 {
		return map[string]int64{}, nil
	}

	n := len(args.Rows)
	cols := nodeGroupRunCols{
		workflowIDs:   make([]string, n),
		runIDs:        make([]string, n),
		nodeHostnames: make([]string, n),
		groupIDs:      make([]string, n),
		groupTypes:    make([]string, n),
		statuses:      make([]string, n),
		testStatuses:  make([]string, n),
		errors:        make([]*string, n),
	}
	for i, row := range args.Rows {
		cols.workflowIDs[i] = row.WorkflowID
		cols.runIDs[i] = row.RunID
		cols.nodeHostnames[i] = "{" + strings.Join(row.NodeHostnames, ",") + "}"
		cols.groupIDs[i] = row.GroupID
		cols.groupTypes[i] = row.GroupType
		cols.statuses[i] = string(row.Status)
		cols.testStatuses[i] = string(row.TestStatus)
		cols.errors[i] = row.Error
	}

	rows, err := db.Query(ctx, `
		INSERT INTO screentest_node_group_runs
			(tenant_uuid, phase_run_id, workflow_id, run_id, node_hostnames, status, test_status, group_id, group_type, error)
		SELECT
			@tenant_uuid,
			(SELECT id FROM screentest_phase_runs WHERE tenant_uuid = @tenant_uuid AND workflow_id = @phase_run_id),
			unnest(@workflow_ids::text[]),
			unnest(@run_ids::text[]),
			unnest(@node_hostnames::text[])::text[],
			unnest(@statuses::text[])::screentest_workflow_status,
			unnest(@test_statuses::text[])::screentest_test_status,
			unnest(@group_ids::text[]),
			unnest(@group_types::text[]),
			unnest(@errors::text[])
		-- Self-assignment is intentional: makes RETURNING id work on conflict for Temporal activity idempotency.
		ON CONFLICT (tenant_uuid, phase_run_id, group_id) DO UPDATE SET phase_run_id = EXCLUDED.phase_run_id
		RETURNING id, group_id
	`, pgx.NamedArgs{
		"tenant_uuid":    tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"phase_run_id":   args.PhaseRunID,
		"workflow_ids":   cols.workflowIDs,
		"run_ids":        cols.runIDs,
		"node_hostnames": cols.nodeHostnames,
		"statuses":       cols.statuses,
		"test_statuses":  cols.testStatuses,
		"group_ids":      cols.groupIDs,
		"group_types":    cols.groupTypes,
		"errors":         cols.errors,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to insert node group runs: %w", err)
	}
	defer rows.Close()

	result := make(map[string]int64, len(args.Rows))
	for rows.Next() {
		var id int64
		var groupID string
		if err := rows.Scan(&id, &groupID); err != nil {
			return nil, fmt.Errorf("failed to scan node group run: %w", err)
		}
		result[groupID] = id
	}
	return result, rows.Err()
}

type UpdateNodeGroupRunArgs struct {
	ID              int64
	Status          ScreenTestRunStatus
	TestStatus      HostStatus
	Error           *string
	ValidatorResult []byte
	CompletedAt     *time.Time
	RunID           *string
	StartedAt       *time.Time
}

func UpdateNodeGroupRun(ctx context.Context, db pgConn, args UpdateNodeGroupRunArgs) error {
	if db == nil {
		return ErrNilDB
	}
	if args.ID == 0 {
		return errors.New("ID is required")
	}
	namedArgs := pgx.NamedArgs{
		"id":          args.ID,
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	}
	setClauses := []string{"status = @status", "test_status = @test_status"}
	namedArgs["status"] = args.Status
	namedArgs["test_status"] = args.TestStatus
	if args.Error != nil {
		setClauses = append(setClauses, "error = @error")
		namedArgs["error"] = *args.Error
	}
	if args.ValidatorResult != nil {
		setClauses = append(setClauses, "validator_result = @validator_result")
		namedArgs["validator_result"] = args.ValidatorResult
	}
	if args.CompletedAt != nil {
		setClauses = append(setClauses, "completed_at = @completed_at")
		namedArgs["completed_at"] = *args.CompletedAt
	}
	if args.RunID != nil {
		setClauses = append(setClauses, "run_id = @run_id")
		namedArgs["run_id"] = *args.RunID
	}
	if args.StartedAt != nil {
		setClauses = append(setClauses, "started_at = @started_at")
		namedArgs["started_at"] = *args.StartedAt
	}
	tag, err := db.Exec(ctx,
		fmt.Sprintf("UPDATE screentest_node_group_runs SET %s WHERE tenant_uuid = @tenant_uuid AND id = @id",
			strings.Join(setClauses, ", ")),
		namedArgs)
	if err != nil {
		return fmt.Errorf("failed to update node group run: %w", err)
	}
	// A wrong-tenant call would match zero rows; without this guard
	// checkpointNodeGroupRunUpdate would treat nil as success and the
	// workflow would advance even though the node-group row never moved.
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("node group run (id=%d): %w", args.ID, ErrNotFound)
	}
	return nil
}

type GetNodeGroupRunsByPhaseIDArgs struct {
	PhaseID int64
	Limit   int
	Offset  int
}

// GetNodeGroupRunsByPhaseID returns all node group runs for the given phase, ordered by id ascending.
// If args.Limit > 0, results are paginated using Limit and Offset.
func GetNodeGroupRunsByPhaseID(ctx context.Context, db pgConn, args GetNodeGroupRunsByPhaseIDArgs) ([]NodeGroupRun, error) {
	if db == nil {
		return nil, ErrNilDB
	}
	query := `
		SELECT id, phase_run_id, workflow_id, run_id, node_hostnames, group_id, group_type,
		       status, test_status, error, validator_result, started_at, completed_at
		FROM screentest_node_group_runs
		WHERE tenant_uuid = @tenant_uuid AND phase_run_id = @phase_id
		ORDER BY id ASC
	`
	namedArgs := pgx.NamedArgs{
		"phase_id":    args.PhaseID,
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	}
	if args.Limit > 0 {
		query += " LIMIT @limit OFFSET @offset"
		namedArgs["limit"] = args.Limit
		namedArgs["offset"] = args.Offset
	}
	rows, err := db.Query(ctx, query, namedArgs)
	if err != nil {
		return nil, fmt.Errorf("failed to query node group runs: %w", err)
	}
	result, err := pgx.CollectRows(rows, pgx.RowToStructByName[NodeGroupRun])
	if err != nil {
		return nil, fmt.Errorf("failed to scan node group runs: %w", err)
	}
	return result, nil
}

func GetNodeGroupRunByRunID(ctx context.Context, db pgConn, runID string) (*NodeGroupRun, error) {
	if db == nil {
		return nil, ErrNilDB
	}
	if runID == "" {
		return nil, errors.New("runID is required")
	}
	rows, err := db.Query(ctx, `
		SELECT id, phase_run_id, workflow_id, run_id, node_hostnames, group_id, group_type,
		       status, test_status, error, validator_result, started_at, completed_at
		FROM screentest_node_group_runs
		WHERE tenant_uuid = @tenant_uuid AND run_id = @run_id
	`, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"run_id":      runID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query node group run: %w", err)
	}
	defer rows.Close()
	run, err := pgx.CollectOneRow(rows, pgx.RowToStructByName[NodeGroupRun])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to scan node group run: %w", err)
	}
	return &run, nil
}

// NodeGroupRunWithPhase is a node group run carrying the phase it belongs to.
// The phase fields come from the join and are not columns on the node group row.
type NodeGroupRunWithPhase struct {
	NodeGroupRun
	ScreenTestRunID string `db:"screentest_run_id"`
	PhaseNumber     int    `db:"phase_number"`
	PhaseName       string `db:"phase_name"`
}

type GetNodeGroupRunsByWorkflowIDArgs struct {
	WorkflowID string
	// PhaseNumber, when non-nil, restricts the result to that phase.
	PhaseNumber *int
	Page        int
	PageSize    int
}

type GetNodeGroupRunsByWorkflowIDResult struct {
	NodeGroupRuns []NodeGroupRunWithPhase
	TotalResults  int
	Page          int
	PageSize      int
}

// GetNodeGroupRunsByWorkflowID returns the node group runs of every phase of an
// orchestration, oldest phase first and oldest group first within a phase.
//
// A validator that fails before any test executes records its reason on the
// node group row and nowhere else, so the results tables stay empty for that
// run. The other readers of that column are narrower — group_counts truncates
// one error per run, and the phase detail page covers a single phase.
//
// Scoping is by workflow ID rather than run ID so that every attempt of a
// re-run orchestration is returned; screentest_run_id on each row lets a caller
// partition them back out.
func GetNodeGroupRunsByWorkflowID(ctx context.Context, db pgConn, args GetNodeGroupRunsByWorkflowIDArgs) (*GetNodeGroupRunsByWorkflowIDResult, error) {
	if db == nil {
		return nil, ErrNilDB
	}
	if strings.TrimSpace(args.WorkflowID) == "" {
		return nil, errors.New("workflowID is required")
	}

	page := args.Page
	if page < 1 {
		page = 1
	}
	pageSize := args.PageSize
	if pageSize <= 0 {
		pageSize = orchRunsDefaultPageSize
	}
	if pageSize > results.MaxPageSize {
		pageSize = results.MaxPageSize
	}

	namedArgs := pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"workflow_id": args.WorkflowID,
		"pageSize":    pageSize,
		"offset":      (page - 1) * pageSize,
	}

	where := "WHERE sr.tenant_uuid = @tenant_uuid AND sr.workflow_id = @workflow_id"
	if args.PhaseNumber != nil {
		where += " AND pr.phase_number = @phase_number"
		namedArgs["phase_number"] = *args.PhaseNumber
	}

	rows, err := db.Query(ctx, `
		SELECT
			ngr.id, ngr.phase_run_id, ngr.workflow_id, ngr.run_id, ngr.node_hostnames,
			ngr.group_id, ngr.group_type, ngr.status, ngr.test_status, ngr.error,
			ngr.validator_result, ngr.started_at, ngr.completed_at,
			pr.screentest_run_id,
			pr.phase_number,
			COALESCE(pr.phase_name, '') AS phase_name,
			COUNT(*) OVER() AS total_count
		FROM screentest_runs sr
		INNER JOIN screentest_phase_runs pr
			ON pr.tenant_uuid = sr.tenant_uuid AND pr.screentest_run_id = sr.run_id
		INNER JOIN screentest_node_group_runs ngr
			ON ngr.tenant_uuid = pr.tenant_uuid AND ngr.phase_run_id = pr.id
		`+where+`
		ORDER BY pr.phase_number ASC, ngr.id ASC
		LIMIT @pageSize OFFSET @offset
	`, namedArgs)
	if err != nil {
		return nil, fmt.Errorf("failed to query node group runs: %w", err)
	}

	type nodeGroupRunWithCount struct {
		NodeGroupRunWithPhase
		TotalCount int `db:"total_count"`
	}
	rowsWithCount, err := pgx.CollectRows(rows, pgx.RowToStructByName[nodeGroupRunWithCount])
	if err != nil {
		return nil, fmt.Errorf("failed to scan node group runs: %w", err)
	}

	var total int
	groups := make([]NodeGroupRunWithPhase, len(rowsWithCount))
	for i, r := range rowsWithCount {
		if i == 0 {
			total = r.TotalCount
		}
		groups[i] = r.NodeGroupRunWithPhase
	}

	return &GetNodeGroupRunsByWorkflowIDResult{
		NodeGroupRuns: groups,
		TotalResults:  total,
		Page:          page,
		PageSize:      pageSize,
	}, nil
}

func updateScreenTestRunScriptID(ctx context.Context, db pgConn, runID string, scriptID *uuid.UUID) error {
	if runID == "" {
		return errors.New("runID is required")
	}

	if scriptID == nil {
		return errors.New("scriptID is required")
	}

	query := `UPDATE screentest_runs SET script_id = @script_id WHERE tenant_uuid = @tenant_uuid AND run_id = @run_id AND script_id IS DISTINCT FROM @script_id`
	args := pgx.NamedArgs{
		"script_id":   *scriptID,
		"run_id":      runID,
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	}
	_, err := db.Exec(ctx, query, args)
	if err != nil {
		return fmt.Errorf("failed to update screentest run script ID: %w", err)
	}
	return nil
}

// ToggleSubscription adds or removes a subscription for a user on a run.
// Returns true if subscribed after the toggle, false if unsubscribed.
func ToggleSubscription(ctx context.Context, db pgConn, userEmail string, runID string) (bool, error) {
	if db == nil {
		return false, ErrNilDB
	}
	var subscribed bool
	err := db.QueryRow(ctx, `
		WITH del AS (
			DELETE FROM screentest_subscriptions
			WHERE tenant_uuid = @tenant_uuid AND user_email = @user_email AND run_id = @run_id
			RETURNING 1
		)
		INSERT INTO screentest_subscriptions (tenant_uuid, user_email, run_id)
		SELECT @tenant_uuid, @user_email, @run_id
		WHERE NOT EXISTS (SELECT 1 FROM del)
		RETURNING true`,
		pgx.NamedArgs{
			"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
			"user_email":  userEmail,
			"run_id":      runID,
		},
	).Scan(&subscribed)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("failed to toggle subscription: %w", err)
	}
	return subscribed, nil
}

// GetSubscribedRunIDs returns the set of run IDs that a user is subscribed to,
// scoped to the given run IDs (for efficient batch lookup on the list page).
func GetSubscribedRunIDs(ctx context.Context, db pgConn, userEmail string, runIDs []string) (map[string]bool, error) {
	if db == nil {
		return nil, ErrNilDB
	}
	result := make(map[string]bool, len(runIDs))
	if len(runIDs) == 0 {
		return result, nil
	}
	rows, err := db.Query(ctx,
		`SELECT run_id FROM screentest_subscriptions WHERE tenant_uuid = @tenant_uuid AND user_email = @user_email AND run_id = ANY(@run_ids)`,
		pgx.NamedArgs{
			"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
			"user_email":  userEmail,
			"run_ids":     runIDs,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("failed to query subscriptions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("failed to scan subscription: %w", err)
		}
		result[id] = true
	}
	return result, rows.Err()
}

// GetSubscribers returns the email addresses of all users subscribed to a run.
func GetSubscribers(ctx context.Context, db pgConn, runID string) ([]string, error) {
	if db == nil {
		return nil, ErrNilDB
	}
	rows, err := db.Query(ctx,
		`SELECT user_email FROM screentest_subscriptions WHERE tenant_uuid = @tenant_uuid AND run_id = @run_id`,
		pgx.NamedArgs{
			"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
			"run_id":      runID,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("failed to query subscribers: %w", err)
	}
	defer rows.Close()
	var emails []string
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return nil, fmt.Errorf("failed to scan subscriber: %w", err)
		}
		emails = append(emails, email)
	}
	return emails, rows.Err()
}
