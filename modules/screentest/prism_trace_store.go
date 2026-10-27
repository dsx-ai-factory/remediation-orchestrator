// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// PRISM trace list read. Backs the PRISM Run Analysis page (GET /screen-test/prism-runs).

package screentest

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

const (
	ColPrismSummary       = "summary"
	ColPrismRunID         = "run_id"
	ColPrismWorkflow      = "workflow"
	ColPrismHostnames     = "hostnames"
	ColPrismTestType      = "test_type"
	ColPrismFailedTests   = "failed_over_total"
	ColPrismTimeline      = "timeline"
	ColPrismVerdict       = "verdict"
	ColPrismStatus        = "analysis_status"
	ColPrismTestTimestamp = "test_timestamp"
)

// Only agent_errored is a fan-out failure. Capped and budget-exhausted wrote
// no category but did not malfunction, so they report as not-classified and
// skipped rather than errors — matching the card chips.
var prismTraceAgentErrorStates = []string{
	results.ClassificationStateAgentErrored,
}

// States where a classification row exists but no category was written.
var prismTraceUnsettledStates = []string{
	results.ClassificationStateRegexUnmatched,
	results.ClassificationStateAgentRunning,
	results.ClassificationStateAgentCapped,
}

const (
	prismTraceDefaultPageSize = 25
	prismTraceMaxPageSize     = 200

	// Keeps (page-1)*pageSize clear of an int64 overflow.
	prismTraceMaxPage = math.MaxInt32
)

// Each key carries the expression to sort by inside the paged subquery and the
// column that expression surfaces as on the subquery's output.
var prismTraceSortColumns = map[string]struct{ Inner, Paged string }{
	ColPrismWorkflow:      {Inner: "w.workflow_id", Paged: "page.workflow_id"},
	ColPrismTestTimestamp: {Inner: "s.test_timestamp", Paged: "page.test_timestamp"},
}

// PrismTraceRow is one run summary with its parent-workflow context and analysis
// outcome. The two pointers separate "no analysis row" from "analyzed, no verdict".
type PrismTraceRow struct {
	SummaryID      int64     `db:"summary_id"`
	RunID          string    `db:"run_id"`
	WorkflowID     string    `db:"workflow_id"`
	Hostnames      []string  `db:"hostnames"`
	TestType       string    `db:"test_type"`
	FailedTests    int32     `db:"failed_tests"`
	TotalTests     int32     `db:"total_tests"`
	Recommendation *string   `db:"recommendation"`
	AnalysisStatus *string   `db:"analysis_status"`
	TestTimestamp  time.Time `db:"test_timestamp"`

	// NULL IS NOT NULL is false, so an absent analysis row reads false — use
	// AnalysisStatus to tell "no analysis" from "rule-decided".
	AgentDecided bool `db:"agent_decided"`

	// Never null: the lateral returns one row per summary, so a summary with no
	// failures reports zero rather than an absent group. The two error counts are
	// separate because the agent running and failing is a different fact from the
	// agent never running.
	FailureCount         int32 `db:"failure_count"`
	RegexCount           int32 `db:"regex_count"`
	AgentCount           int32 `db:"agent_count"`
	AgentErrorCount      int32 `db:"agent_error_count"`
	BudgetExhaustedCount int32 `db:"budget_exhausted_count"`
	UnclassifiableCount  int32 `db:"unclassifiable_count"`
	// Separates "no classification row ever written" from "row written, category
	// not settled yet" — the two need different copy on the rail and timeline.
	UnsettledCount int32 `db:"unsettled_count"`
}

// PrismTraceFilters are the list filters.
type PrismTraceFilters struct {
	Summary  string
	RunID    string
	Workflow string
	Hostname string

	Verdicts  []string
	Statuses  []string
	TestTypes []string
}

const (
	// Sentinel, not a column value: analyzed without reaching a recommendation.
	// A predicate on the analyses join.
	PrismTraceFilterNoVerdict = "no_verdict"
)

const (
	prismTraceHasAnalysisRow = "ra.summary_id IS NOT NULL"
	prismTraceNoVerdictRow   = "(ra.summary_id IS NOT NULL AND ra.recommendation IS NULL)"
)

// Both the list and detail queries scan into PrismTraceRow by column name, so
// the shared projection lives in one place to keep the two from drifting.
const prismTraceSelectColumns = `
		SELECT s.id AS summary_id,
		       s.run_id,
		       w.workflow_id,
		       COALESCE(g.node_hostnames, '{}') AS hostnames,
		       s.test_type,
		       s.failed_tests,
		       s.total_tests,
		       ra.recommendation,
		       ra.status AS analysis_status,
		       (ra.summary_text IS NOT NULL) AS agent_decided,
		       s.test_timestamp`

type ListPrismTraceRowsOptions struct {
	Filters  PrismTraceFilters
	SortBy   string
	SortDesc bool
	Page     int
	PageSize int
}

// prismTraceFromJoin walks summaries up to their parent workflow. Every leg
// carries tenant equality and every one is load-bearing. The group leg is
// LATERAL because run_id is not unique there; taking the newest keeps it 1:1.
// The analyses leg also skips runs that passed on their own. The table still
// holds analysis rows for some passing runs, and we never want to show a
// recommendation for a healthy node. Runs a human overrode to passing keep
// their analysis visible here: PRISM's verdict next to the human's disagreement
// is the signal for judging PRISM against itself (the report card still hides
// them — an operator acting on the node should not see a stale verdict).
const prismTraceFromJoin = `
	  FROM screentest_run_summaries s
	  JOIN LATERAL (
	           SELECT ng.tenant_uuid, ng.node_hostnames, ng.phase_run_id
	             FROM screentest_node_group_runs ng
	            WHERE ng.run_id = s.run_id
	              AND ng.tenant_uuid = s.tenant_uuid
	            ORDER BY ng.id DESC
	            LIMIT 1
	       ) g ON TRUE
	  JOIN screentest_phase_runs p      ON p.id = g.phase_run_id
	                                   AND p.tenant_uuid = g.tenant_uuid
	  JOIN screentest_runs w            ON w.run_id = p.screentest_run_id
	                                   AND w.tenant_uuid = p.tenant_uuid
	  LEFT JOIN screentest_run_analyses ra ON ra.summary_id = s.id
	                                     AND ra.tenant_uuid = s.tenant_uuid
	                                     AND (NOT s.overall_passed OR s.overridden)`

// sqlColRef is a schema-sourced column reference spliced into SQL text. Only
// untyped string constants convert to it implicitly, so passing a runtime
// value into prismTraceStagesJoin's fmt.Sprintf is a compile error unless the
// caller converts deliberately.
type sqlColRef string

// Counting keys off state rather than source: the state/source CHECK pairs
// source='agent' with agent_classified, agent_errored AND agent_capped, so
// counting by source would fold errors into successes.
//
// LATERAL rather than a grouped subquery joined afterwards, so tenant scoping
// filters before counting instead of guarding after, and the row set cannot fan
// out. Tenant equality on both inner joins is load-bearing: result_id and
// failure_id are unique per tenant, not globally.
//
// Joined onto the already-paged rows, not the full match set. COUNT(*) OVER()
// forces every matching row through a window step, and a join below that step
// runs for all of them, so counting there would aggregate three tables per match
// and discard everything past the page. Nothing filters or sorts on these counts,
// so they can be gathered last.
//
// The caller supplies the outer row's tenant and summary-id references (the
// list joins against its paged CTE, the detail read against the summary row).
func prismTraceStagesJoin(tenantCol, summaryIDCol sqlColRef) string {
	return fmt.Sprintf(`
	  LEFT JOIN LATERAL (
	        SELECT COUNT(*) AS failure_count,
	               COUNT(*) FILTER (WHERE c.state = @state_regex_matched) AS regex_count,
	               COUNT(*) FILTER (WHERE c.state = @state_agent_classified) AS agent_count,
	               COUNT(*) FILTER (WHERE c.state = ANY(@agent_error_states)) AS agent_error_count,
	               COUNT(*) FILTER (WHERE c.state = @state_budget_exhausted) AS budget_exhausted_count,
	               COUNT(*) FILTER (WHERE c.state = @state_unclassifiable) AS unclassifiable_count,
	               COUNT(*) FILTER (WHERE c.state = ANY(@unsettled_states)) AS unsettled_count
	          FROM screentest_run_results r
	          JOIN screentest_test_failures f ON f.result_id = r.id
	                                        AND f.tenant_uuid = r.tenant_uuid
	          LEFT JOIN screentest_failure_classifications c ON c.failure_id = f.id
	                                                       AND c.tenant_uuid = f.tenant_uuid
	         WHERE r.tenant_uuid = %s
	           AND r.summary_id = %s
	  ) stages ON TRUE`, tenantCol, summaryIDCol)
}

// ListPrismTraceRows returns one page of rows plus the total matching count.
// Summaries with no analysis row are kept by the LEFT JOIN.
func (s *RunAnalysisStore) ListPrismTraceRows(ctx context.Context, opts ListPrismTraceRowsOptions) ([]*PrismTraceRow, int, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	args := pgx.NamedArgs{"tenant_uuid": tenantUUID}
	where := prismTraceWhere(opts.Filters, args)

	page, pageSize := clampPrismTracePage(opts.Page, opts.PageSize)
	args["limit"] = pageSize
	args["offset"] = (page - 1) * pageSize
	args["state_regex_matched"] = results.ClassificationStateRegexMatched
	args["state_agent_classified"] = results.ClassificationStateAgentClassified
	args["agent_error_states"] = prismTraceAgentErrorStates
	args["state_budget_exhausted"] = results.ClassificationStateBudgetExhausted
	args["state_unclassifiable"] = results.ClassificationStateUnclassifiable
	args["unsettled_states"] = prismTraceUnsettledStates

	innerOrder, pagedOrder := prismTraceOrderBy(opts.SortBy, opts.SortDesc)
	rows, err := s.pool.Query(ctx, `
		WITH page AS (`+prismTraceSelectColumns+`,
		       s.tenant_uuid,
		       COUNT(*) OVER() AS total_count`+
		prismTraceFromJoin+where+innerOrder+`
		 LIMIT @limit OFFSET @offset
		)
		SELECT page.summary_id,
		       page.run_id,
		       page.workflow_id,
		       page.hostnames,
		       page.test_type,
		       page.failed_tests,
		       page.total_tests,
		       page.recommendation,
		       page.analysis_status,
		       page.agent_decided,
		       page.test_timestamp,
		       stages.failure_count,
		       stages.regex_count,
		       stages.agent_count,
		       stages.agent_error_count,
		       stages.budget_exhausted_count,
		       stages.unclassifiable_count,
		       stages.unsettled_count,
		       page.total_count
		  FROM page`+prismTraceStagesJoin("page.tenant_uuid", "page.summary_id")+pagedOrder, args)
	if err != nil {
		return nil, 0, fmt.Errorf("querying PRISM trace rows: %w", err)
	}

	type rowWithCount struct {
		PrismTraceRow
		TotalCount int `db:"total_count"`
	}
	collected, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[rowWithCount])
	if err != nil {
		return nil, 0, fmt.Errorf("collecting PRISM trace rows: %w", err)
	}

	if len(collected) == 0 {
		return nil, 0, nil
	}
	out := make([]*PrismTraceRow, len(collected))
	for i, row := range collected {
		out[i] = &row.PrismTraceRow
	}
	// Every row carries the same window count.
	return out, collected[0].TotalCount, nil
}

// PrismTraceAvailability separates "no runs yet" from "runs, none classified".
type PrismTraceAvailability struct {
	HasRows     bool
	HasAnalyses bool
}

func (s *RunAnalysisStore) GetPrismTraceAvailability(ctx context.Context) (PrismTraceAvailability, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	var out PrismTraceAvailability
	if err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1`+prismTraceFromJoin+` WHERE s.tenant_uuid = @tenant_uuid),
		        EXISTS (SELECT 1`+prismTraceFromJoin+` WHERE s.tenant_uuid = @tenant_uuid
		                                                AND `+prismTraceHasAnalysisRow+`)`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID}).Scan(&out.HasRows, &out.HasAnalyses); err != nil {
		return PrismTraceAvailability{}, fmt.Errorf("checking PRISM trace availability: %w", err)
	}
	return out, nil
}

// PrismTraceDetail adds the parent-run fields the detail header needs.
// RunID (embedded) is the summary's child run; ParentRunID is the workflow
// the operator started.
type PrismTraceDetail struct {
	PrismTraceRow
	ScriptName     string `db:"script_name"`
	EntrypointName string `db:"entrypoint_name"`
	WorkflowStatus string `db:"workflow_status"`
	ParentRunID    string `db:"parent_run_id"`
	// Workflow wall-clock bounds; the temporal button scopes its Grafana link
	// with them instead of the component's 7-day fallback.
	WorkflowStartedAt   *time.Time `db:"workflow_started_at"`
	WorkflowCompletedAt *time.Time `db:"workflow_completed_at"`
	// OverallPassed separates "the run passed, so analysis was withheld" from
	// "never analyzed" when the analysis columns come back NULL. Overridden
	// tells the two passing shapes apart: a run overridden to passing was
	// eligible for analysis, so its missing analysis row must not be
	// explained away as "the run passed".
	OverallPassed bool    `db:"overall_passed"`
	Overridden    bool    `db:"overridden"`
	SummaryText   *string `db:"summary_text"`
	StatusReason  *string `db:"status_reason"`
}

// GetPrismTraceDetail returns one summary's detail row, or (nil, nil) when the
// summary does not exist for the tenant.
func (s *RunAnalysisStore) GetPrismTraceDetail(ctx context.Context, summaryID int64) (*PrismTraceDetail, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	args := pgx.NamedArgs{"summary_id": summaryID, "tenant_uuid": tenantUUID}
	args["state_regex_matched"] = results.ClassificationStateRegexMatched
	args["state_agent_classified"] = results.ClassificationStateAgentClassified
	args["agent_error_states"] = prismTraceAgentErrorStates
	args["state_budget_exhausted"] = results.ClassificationStateBudgetExhausted
	args["state_unclassifiable"] = results.ClassificationStateUnclassifiable
	args["unsettled_states"] = prismTraceUnsettledStates
	rows, err := s.pool.Query(ctx, prismTraceSelectColumns+`,
		       stages.failure_count,
		       stages.regex_count,
		       stages.agent_count,
		       stages.agent_error_count,
		       stages.budget_exhausted_count,
		       stages.unclassifiable_count,
		       stages.unsettled_count,
		       w.script_name,
		       w.entrypoint_name,
		       w.status AS workflow_status,
		       w.run_id AS parent_run_id,
		       w.started_at AS workflow_started_at,
		       w.completed_at AS workflow_completed_at,
		       s.overall_passed,
		       s.overridden,
		       ra.summary_text,
		       ra.status_reason`+
		prismTraceFromJoin+prismTraceStagesJoin("s.tenant_uuid", "s.id")+`
		 WHERE s.id = @summary_id AND s.tenant_uuid = @tenant_uuid`,
		args)
	if err != nil {
		return nil, fmt.Errorf("querying PRISM trace detail: %w", err)
	}
	detail, err := pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByName[PrismTraceDetail])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("collecting PRISM trace detail: %w", err)
	}
	return detail, nil
}

func prismTraceWhere(f PrismTraceFilters, args pgx.NamedArgs) string {
	predicates := []string{"s.tenant_uuid = @tenant_uuid", prismTraceHasAnalysisRow}

	if f.Summary != "" {
		// The cell displays "#123", so a pasted prefix must still match.
		predicates = append(predicates, "s.id::text ~ @summary_filter")
		args["summary_filter"] = strings.TrimPrefix(f.Summary, "#")
	}
	if f.RunID != "" {
		predicates = append(predicates, "s.run_id ~* @run_id_filter")
		args["run_id_filter"] = f.RunID
	}
	if f.Workflow != "" {
		predicates = append(predicates, "w.workflow_id ~* @workflow_filter")
		args["workflow_filter"] = f.Workflow
	}
	if f.Hostname != "" {
		// Per element: flattening to "a,b" would break anchored patterns.
		predicates = append(predicates,
			"EXISTS (SELECT 1 FROM unnest(g.node_hostnames) h WHERE h ~* @hostname_filter)")
		args["hostname_filter"] = f.Hostname
	}
	if len(f.TestTypes) > 0 {
		predicates = append(predicates, "s.test_type = ANY(@test_type_filter)")
		args["test_type_filter"] = f.TestTypes
	}
	if p := prismTraceAnyOf("ra.recommendation", "verdict_filter", f.Verdicts, args); p != "" {
		predicates = append(predicates, p)
	}
	if p := prismTraceAnyOf("ra.status", "status_filter", f.Statuses, args); p != "" {
		predicates = append(predicates, p)
	}

	return "\n WHERE " + strings.Join(predicates, "\n   AND ")
}

// prismTraceAnyOf matches column against a multi-select selection. Sentinels are
// join predicates rather than values, so selections OR rather than narrow.
func prismTraceAnyOf(column, argName string, selected []string, args pgx.NamedArgs) string {
	var values, alternatives []string
	for _, v := range selected {
		switch v {
		case "":
		case PrismTraceFilterNoVerdict:
			alternatives = append(alternatives, prismTraceNoVerdictRow)
		default:
			values = append(values, v)
		}
	}
	if len(values) > 0 {
		args[argName] = values
		alternatives = append(alternatives, column+" = ANY(@"+argName+")")
	}

	switch len(alternatives) {
	case 0:
		return ""
	case 1:
		return alternatives[0]
	default:
		return "(" + strings.Join(alternatives, " OR ") + ")"
	}
}

// prismTraceOrderBy falls back to newest-first on an unknown key. summary_id
// breaks ties so pagination stays stable when summaries share a timestamp.
//
// The paged clause is not redundant: joining a subquery does not carry its row
// order, so the outer query must re-sort. Dropping it looks harmless because the
// nested-loop plan happens to emit rows in order, which means no test catches the
// omission and the rows reorder only once the planner picks a different shape.
func prismTraceOrderBy(sortBy string, desc bool) (inner, paged string) {
	col, ok := prismTraceSortColumns[sortBy]
	if !ok {
		return "\n ORDER BY s.test_timestamp DESC, s.id DESC",
			"\n ORDER BY page.test_timestamp DESC, page.summary_id DESC"
	}
	direction := "ASC"
	if desc {
		direction = "DESC"
	}
	return fmt.Sprintf("\n ORDER BY %s %s, s.id DESC", col.Inner, direction),
		fmt.Sprintf("\n ORDER BY %s %s, page.summary_id DESC", col.Paged, direction)
}

// clampPrismTracePage bounds the window. A page past the end returns no rows
// rather than the last page.
func clampPrismTracePage(page, pageSize int) (int, int) {
	if pageSize <= 0 {
		pageSize = prismTraceDefaultPageSize
	}
	if pageSize > prismTraceMaxPageSize {
		pageSize = prismTraceMaxPageSize
	}
	if page <= 0 {
		page = 1
	}
	if page > prismTraceMaxPage {
		page = prismTraceMaxPage
	}
	return page, pageSize
}
