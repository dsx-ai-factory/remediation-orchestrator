// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// RunAnalysisStore backs the run-level analysis flow: the read activities it
// consumes (classified-failures for a summary, topology context for the
// summary's hostnames, per-node breakfix + recent-failure history fanned
// across every hostname in the run) plus the single screentest_run_analyses
// upsert that records the run-level recommendation.
type RunAnalysisStore struct {
	pool *pgxpool.Pool
}

// NewRunAnalysisStore returns a store bound to pool.
func NewRunAnalysisStore(pool *pgxpool.Pool) *RunAnalysisStore {
	return &RunAnalysisStore{pool: pool}
}

// runAnalysisExcerptChars caps the error_message excerpt in the run-level
// PROMPT shape; full error_message remains available via GetFailureDetails.
const runAnalysisExcerptChars = 500

// ClassifiedFailure is the row-shape returned by GetClassifiedFailures —
// every column the run-level analysis PROMPT reads. Distinct from
// results.ScreentestTestFailure to keep this read independent of the parser
// model lifecycle and to surface the JOIN'd classification fields without
// an N+1.
//
// Confidence is *float64 because screentest_failure_classifications.confidence
// is nullable: the agent path writes NULL while the regex path writes
// rule-weight floats (0.60-0.90). ClassifierSource is *string for the same
// reason (regex_unmatched leaves source NULL — that state is filtered out
// of this read but the column type matches the schema).
//
// NormalizedReason is what evidenceBasis reads to tell a category backed by
// matched error text from the same category inferred from a test name. There
// is no rule-ID column, so the reason string is the only handle. NULL for an
// agent classification: no writer outside the regex path sets it.
type ClassifiedFailure struct {
	FailureID              int64     `db:"failure_id"`
	Hostname               string    `db:"hostname"`
	TestName               string    `db:"test_name"`
	ErrorMessageExcerpt    string    `db:"error_message_excerpt"`
	ClassificationCategory *string   `db:"classification_category"`
	OperatorCategory       *string   `db:"operator_category"`
	NormalizedReason       *string   `db:"normalized_reason"`
	ClassifierSource       *string   `db:"classifier_source"`
	Confidence             *float64  `db:"confidence"`
	ClassificationState    string    `db:"classification_state"`
	CreatedAt              time.Time `db:"created_at"`
}

// GetClassifiedFailures returns every failure for the summary with a
// classification outcome the run-level analysis can act on — regex_matched,
// agent_classified, agent_errored, agent_capped, unclassifiable.
// regex_unmatched (pending-with-row, awaiting the agent path), agent_running
// (in-flight), and budget_exhausted (the fan-out skipped the failure once the
// per-run token budget was spent — no category produced, symmetric with
// regex_unmatched) are excluded. The run-level partial-results signal counts
// budget_exhausted from the fan-out result, not from this read.
//
// Hostname is COALESCE(MIN(...))'d from screentest_run_results_nodes to pick
// a deterministic representative host for multi-host failures, restricted
// to peers that actually contributed (PASSED/SKIPPED excluded; NULL passes
// for v1 ingestion). Deterministic ORDER BY failure_id ASC for Temporal
// replay safety. TODO: migrate to datacenter_node_id.
func (s *RunAnalysisStore) GetClassifiedFailures(ctx context.Context, summaryID int64) ([]*ClassifiedFailure, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT f.id AS failure_id,
		       COALESCE(MIN(n.hostname), '') AS hostname,
		       f.test_name,
		       LEFT(f.error_message, @excerpt_chars) AS error_message_excerpt,
		       f.failure_category   AS classification_category,
		       cc.operator_category,
		       f.normalized_reason,
		       c.source             AS classifier_source,
		       c.confidence,
		       c.state              AS classification_state,
		       f.created_at
		  FROM screentest_test_failures f
		  JOIN screentest_run_results r ON f.result_id = r.id AND r.tenant_uuid = f.tenant_uuid
		  JOIN screentest_failure_classifications c ON c.failure_id = f.id AND c.tenant_uuid = f.tenant_uuid
		  LEFT JOIN screentest_classification_corrections cc
		         ON cc.failure_id = f.id AND cc.tenant_uuid = f.tenant_uuid
		  LEFT JOIN screentest_run_results_nodes n
		         ON n.result_id = r.id
		        AND n.tenant_uuid = r.tenant_uuid
		        AND (n.host_status IS NULL OR n.host_status NOT IN ('PASSED', 'SKIPPED'))
		 WHERE f.tenant_uuid = @tenant_uuid
		   AND r.summary_id = @summary_id
		   AND c.state NOT IN (@regex_unmatched, @agent_running, @budget_exhausted)
		 -- Group by each table's full compound PK (tenant_uuid, id / failure_id)
		 -- so the ungrouped f.* and c.* columns stay functionally determined
		 -- with the tenant-scoped compound PKs.
		 -- cc is grouped by the selected column, not its key: Postgres derives
		 -- functional dependency only from a PRIMARY KEY, and the corrections
		 -- PK is (tenant_uuid, id). Its UNIQUE (tenant_uuid, failure_id) still
		 -- caps the join at one row per failure, so this cannot split one.
		 GROUP BY f.tenant_uuid, f.id, c.tenant_uuid, c.failure_id, cc.operator_category
		 ORDER BY f.id ASC`,
		pgx.NamedArgs{
			"tenant_uuid":      tenantUUID,
			"summary_id":       summaryID,
			"excerpt_chars":    runAnalysisExcerptChars,
			"regex_unmatched":  results.ClassificationStateRegexUnmatched,
			"agent_running":    results.ClassificationStateAgentRunning,
			"budget_exhausted": results.ClassificationStateBudgetExhausted,
		})
	if err != nil {
		return nil, fmt.Errorf("query classified failures for summary %d: %w", summaryID, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[ClassifiedFailure])
	if err != nil {
		return nil, fmt.Errorf("scan classified failures for summary %d: %w", summaryID, err)
	}
	return out, nil
}

// CountPendingClassifications returns how many of the summary's failures sit
// in a state with no settled outcome — regex_unmatched (awaiting the agent),
// agent_running (in-flight), budget_exhausted (skipped once the token budget
// ran out). These are exactly the rows GetClassifiedFailures excludes; a
// retried analysis needs both numbers so its unclassified ratio counts every
// failure, not just the settled ones.
func (s *RunAnalysisStore) CountPendingClassifications(ctx context.Context, summaryID int64) (int, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	var count int
	if err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*)
		  FROM screentest_test_failures f
		  JOIN screentest_run_results r ON f.result_id = r.id AND r.tenant_uuid = f.tenant_uuid
		  JOIN screentest_failure_classifications c ON c.failure_id = f.id AND c.tenant_uuid = f.tenant_uuid
		 WHERE f.tenant_uuid = @tenant_uuid
		   AND r.summary_id = @summary_id
		   AND c.state IN (@regex_unmatched, @agent_running, @budget_exhausted)`,
		pgx.NamedArgs{
			"tenant_uuid":      tenantUUID,
			"summary_id":       summaryID,
			"regex_unmatched":  results.ClassificationStateRegexUnmatched,
			"agent_running":    results.ClassificationStateAgentRunning,
			"budget_exhausted": results.ClassificationStateBudgetExhausted,
		}).Scan(&count); err != nil {
		return 0, fmt.Errorf("count pending classifications for summary %d: %w", summaryID, err)
	}
	return count, nil
}

// RunAnalysisRow is the read projection of one screentest_run_analyses row.
// Recommendation, SummaryText and StatusReason are *string because the columns
// store NULL for an empty recommendation (the CHECK rejects the empty string)
// and for absent reasoning text; Status is NOT NULL (column default pending).
type RunAnalysisRow struct {
	SummaryID      int64   `db:"summary_id"`
	Status         string  `db:"status"`
	Recommendation *string `db:"recommendation"`
	SummaryText    *string `db:"summary_text"`
	StatusReason   *string `db:"status_reason"`
}

// GetRunAnalysesForNonPassingSummaries returns the run-level analysis row for each summary
// in summaryIDs that has one, keyed by summary_id. summary_id is UNIQUE per run,
// so a map gives O(1) per-summary lookup. Summaries without a row are absent
// from the map (not yet analyzed) — read with comma-ok. Empty input returns a
// non-nil empty map with no query. root_cause_synthesis is deliberately not read;
// adding it is additive.
//
// Analyses for passing runs are left out. The table still holds analysis
// rows for some passing runs, and the report card must not show a
// recommendation for a healthy node. That includes runs overridden to
// passing — unlike the PRISM trace join (prismTraceFromJoin), which keeps
// those visible for the PRISM-versus-human comparison. Callers already treat
// a missing entry as "no analysis".
func (s *RunAnalysisStore) GetRunAnalysesForNonPassingSummaries(ctx context.Context, summaryIDs []int64) (map[int64]*RunAnalysisRow, error) {
	if len(summaryIDs) == 0 {
		return map[int64]*RunAnalysisRow{}, nil
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT ra.summary_id, ra.status, ra.recommendation, ra.summary_text, ra.status_reason
		  FROM screentest_run_analyses ra
		  JOIN screentest_run_summaries s ON s.id = ra.summary_id
		                                 AND s.tenant_uuid = ra.tenant_uuid
		 WHERE ra.tenant_uuid = @tenant_uuid
		   AND ra.summary_id = ANY(@summary_ids)
		   AND NOT s.overall_passed`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "summary_ids": summaryIDs})
	if err != nil {
		return nil, fmt.Errorf("query run analyses for %d summaries: %w", len(summaryIDs), err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[RunAnalysisRow])
	if err != nil {
		return nil, fmt.Errorf("scan run analyses for %d summaries: %w", len(summaryIDs), err)
	}
	out := make(map[int64]*RunAnalysisRow, len(list))
	for _, r := range list {
		out[r.SummaryID] = r
	}
	return out, nil
}

// runAnalysisStatuses mirrors the screentest_run_analyses.status CHECK set so
// the workflow fails fast on a bad status before the DB rejects it with a less
// actionable constraint error. "pending" is the column default and is accepted
// for completeness even though the workflow only writes running/completed/failed.
var runAnalysisStatuses = map[string]struct{}{
	"pending":   {},
	"running":   {},
	"completed": {},
	"failed":    {},
}

// UpsertRunAnalysisArgs is the input to UpsertRunAnalysis. Recommendation is
// empty for status=running and for a classification-only completion (run
// recommendation disabled); when set it must be a canonical RunRecommendation.
// Empty SummaryText / RootCauseSynthesis / StatusReason write NULL.
type UpsertRunAnalysisArgs struct {
	SummaryID          int64
	Status             string
	Recommendation     string
	SummaryText        string
	RootCauseSynthesis string
	StatusReason       string
	// ExemptedFrom is the recommendation a script-side rule overrode, empty
	// when it overrode nothing.
	ExemptedFrom string
}

// UpsertRunAnalysis writes the single screentest_run_analyses row for a
// summary. The run-level analysis workflow calls it at status=running on entry
// and again with the terminal status (+ recommendation). summary_id is UNIQUE,
// so ON CONFLICT keeps one row per run and the call is idempotent on Temporal
// retry. Empty Recommendation is stored NULL — the recommendation CHECK rejects
// an empty string, so the conversion is load-bearing, not cosmetic.
func (s *RunAnalysisStore) UpsertRunAnalysis(ctx context.Context, args UpsertRunAnalysisArgs) error {
	if args.SummaryID <= 0 {
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid summary_id: %d", args.SummaryID), "InvalidArgument", nil)
	}
	if _, ok := runAnalysisStatuses[args.Status]; !ok {
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid run analysis status: %q", args.Status), "InvalidArgument", nil)
	}
	if args.Recommendation != "" && !IsValidRunRecommendation(args.Recommendation) {
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid recommendation: %q", args.Recommendation), "InvalidArgument", nil)
	}

	// Nullable text columns: store NULL rather than '' so the recommendation
	// CHECK passes and the audit columns stay clean.
	nullIfEmpty := func(v string) any {
		if v == "" {
			return nil
		}
		return v
	}

	if _, err := s.pool.Exec(ctx, `
		INSERT INTO screentest_run_analyses
		  (tenant_uuid, summary_id, status, recommendation, summary_text, root_cause_synthesis, status_reason, exempted_from, updated_at)
		VALUES (@tenant_uuid, @summary_id, @status, @recommendation, @summary_text, @root_cause_synthesis, @status_reason, @exempted_from, NOW())
		ON CONFLICT (tenant_uuid, summary_id) DO UPDATE SET
		  status               = EXCLUDED.status,
		  recommendation       = EXCLUDED.recommendation,
		  summary_text         = EXCLUDED.summary_text,
		  root_cause_synthesis = EXCLUDED.root_cause_synthesis,
		  status_reason        = EXCLUDED.status_reason,
		  exempted_from        = EXCLUDED.exempted_from,
		  updated_at           = NOW()`,
		pgx.NamedArgs{
			"tenant_uuid":          tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
			"summary_id":           args.SummaryID,
			"status":               args.Status,
			"recommendation":       nullIfEmpty(args.Recommendation),
			"summary_text":         nullIfEmpty(args.SummaryText),
			"root_cause_synthesis": nullIfEmpty(args.RootCauseSynthesis),
			"status_reason":        nullIfEmpty(args.StatusReason),
			"exempted_from":        nullIfEmpty(args.ExemptedFrom),
		}); err != nil {
		return fmt.Errorf("upsert run analysis for summary %d: %w", args.SummaryID, err)
	}
	return nil
}

// GetHostnamesForSummary returns every hostname participating in the
// summary's node group. Deterministic ORDER BY hostname ASC for Temporal
// replay safety. Empty / missing summary returns an empty slice (no error).
//
// Sourced from screentest_history, which carries one group-level row per node
// under the group workflow's run_id, the same run_id the summary carries.
// screentest_runs_nodes holds the orchestration's nodes, a wider set than the
// summary's group, and screentest_run_results_nodes holds only the hosts that
// carried a failure.
//
// No event-type filter: the launch events are what enumerate the full group,
// and a node whose terminal event never landed still took part.
//
// The hostname is folded here rather than trusted, because history rows are
// stored exactly as the caller supplied them. The results tables this list is
// matched against are folded on write, so the two only line up if this side is
// normalized at the read.
func (s *RunAnalysisStore) GetHostnamesForSummary(ctx context.Context, summaryID int64) ([]string, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT split_part(h.hostname, '.', 1) AS hostname
		  FROM screentest_run_summaries srs
		  JOIN screentest_history h
		    ON h.run_id = srs.run_id
		   AND h.tenant_uuid = @tenant_uuid
		 WHERE srs.tenant_uuid = @tenant_uuid
		   AND srs.id = @summary_id
		   AND h.entity_type = 'group'
		   AND h.hostname IS NOT NULL
		 ORDER BY 1 ASC`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "summary_id": summaryID})
	if err != nil {
		return nil, fmt.Errorf("query hostnames for summary %d: %w", summaryID, err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, fmt.Errorf("scan hostname for summary %d: %w", summaryID, err)
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iter hostnames for summary %d: %w", summaryID, err)
	}
	return out, nil
}

// GetFailedHostnamesForSummary returns the distinct hostnames that
// participated in at least one failure under the summary, sourced from
// screentest_run_results_nodes via the per-result join. Excludes per-host
// PASSED/SKIPPED peers on multi-host results; NULL passes for v1.
// Deterministic ORDER BY hostname ASC. SELECT DISTINCT collapses the
// natural fan-out when multiple failures share a hostname.
func (s *RunAnalysisStore) GetFailedHostnamesForSummary(ctx context.Context, summaryID int64) ([]string, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT n.hostname
		  FROM screentest_test_failures f
		  JOIN screentest_run_results r ON f.result_id = r.id AND r.tenant_uuid = f.tenant_uuid
		  JOIN screentest_run_results_nodes n ON n.result_id = r.id AND n.tenant_uuid = r.tenant_uuid
		 WHERE f.tenant_uuid = @tenant_uuid
		   AND r.summary_id = @summary_id
		   AND (n.host_status IS NULL OR n.host_status NOT IN ('PASSED', 'SKIPPED'))
		 ORDER BY n.hostname ASC`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "summary_id": summaryID})
	if err != nil {
		return nil, fmt.Errorf("query failed hostnames for summary %d: %w", summaryID, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, fmt.Errorf("scan failed hostname for summary %d: %w", summaryID, err)
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iter failed hostnames for summary %d: %w", summaryID, err)
	}
	return out, nil
}

// runAnalysisHistoryLookback is the window applied to node_history +
// recent screentest failures when the run-level analysis flow asks for
// per-host history. 30 days matches the canonical PRISM PROMPT window.
// Hardcoded here (rather than threaded from the caller) because the
// Starlark binding for this read is summary-scoped: callers don't pass
// lookback_days. Callers that need a different window use the
// per-hostname GetNodeFailureHistory which is caller-parameterized.
const runAnalysisHistoryLookback = 30 * 24 * time.Hour

// summaryRecentFailuresPerHost caps the excerpts each host contributes to the
// summary-wide bundle. A failure is recorded against every host sharing its
// result, so this read carries hosts times failures where the per-hostname
// reads carry one host's. Serialized, 35 hosts over 20 failures reach 448 KB
// and a 72-node rack 921 KB, against a consumer that forwards the result into
// a prompt.
const summaryRecentFailuresPerHost = 10

// HostnameFailureHistory uses slice form (not map) so the Temporal codec
// serializes in deterministic order — required for replay safety.
type HostnameFailureHistory struct {
	Hostname string
	History  NodeFailureHistory
}

// GetNodeFailureHistoryBySummary fans the per-host history bundle across
// every hostname in the summary's run. Returned list is sorted ASC by
// hostname for Temporal replay determinism. Hosts with zero events surface
// with the all-zero shape so the PROMPT sees the full inventory.
//
// Hostname-keyed lookup over-/under-counts when names get recycled across
// hardware (notably on AWS); long-term fix is to thread datacenter_node_id
// through screentest schema + node_history.
func (s *RunAnalysisStore) GetNodeFailureHistoryBySummary(ctx context.Context, summaryID int64) ([]HostnameFailureHistory, error) {
	hostnames, err := s.GetHostnamesForSummary(ctx, summaryID)
	if err != nil {
		return nil, err
	}
	if len(hostnames) == 0 {
		return nil, nil
	}
	cutoff := time.Now().Add(-runAnalysisHistoryLookback)

	bxByHost, err := s.queryBreakfixCountsByHost(ctx, hostnames, cutoff)
	if err != nil {
		return nil, fmt.Errorf("get node failure history by summary %d: %w", summaryID, err)
	}

	recentByHost, totalsByHost, err := s.queryRecentFailuresByHost(ctx, hostnames, cutoff)
	if err != nil {
		return nil, fmt.Errorf("get node failure history by summary %d: %w", summaryID, err)
	}

	out := make([]HostnameFailureHistory, 0, len(hostnames))
	for _, h := range hostnames {
		bx := bxByHost[h] // zero value when host has no events
		out = append(out, HostnameFailureHistory{
			Hostname: h,
			History: NodeFailureHistory{
				BreakfixCount:      bx.BreakfixCount,
				LastBreakfixAt:     bx.LastBreakfixAt,
				RecentFailures:     recentByHost[h],
				RecentFailureCount: totalsByHost[h],
			},
		})
	}
	return out, nil
}

// Distinct from nodeBreakfixCounts (not embedded) so pgx scanner generics
// ([T any]) work against a flat-named struct.
type breakfixCountsByHost struct {
	Hostname       string     `db:"hostname"`
	BreakfixCount  int64      `db:"breakfix_count"`
	LastBreakfixAt *time.Time `db:"last_breakfix_at"`
}

// Hostname-keyed read on node_history — recycled hostnames misattribute
// historical events; TODO: migrate to datacenter_node_id.
func (s *RunAnalysisStore) queryBreakfixCountsByHost(ctx context.Context, hostnames []string, cutoff time.Time) (map[string]nodeBreakfixCounts, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT hostname,
		       COUNT(*)         AS breakfix_count,
		       MAX(occurred_at) AS last_breakfix_at
		  FROM node_history
		 WHERE tenant_uuid   = @tenant_uuid
		   AND hostname     = ANY(@hostnames)
		   AND event_type   = 'ENTERED_BREAKFIX'
		   AND occurred_at >= @cutoff
		 GROUP BY hostname`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "hostnames": hostnames, "cutoff": cutoff})
	if err != nil {
		return nil, fmt.Errorf("breakfix counts: %w", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByName[breakfixCountsByHost])
	if err != nil {
		return nil, fmt.Errorf("breakfix counts scan: %w", err)
	}
	out := make(map[string]nodeBreakfixCounts, len(list))
	for _, b := range list {
		out[b.Hostname] = nodeBreakfixCounts{BreakfixCount: b.BreakfixCount, LastBreakfixAt: b.LastBreakfixAt}
	}
	return out, nil
}

func (s *RunAnalysisStore) queryRecentFailuresByHost(ctx context.Context, hostnames []string, cutoff time.Time) (map[string][]*NodeRecentScreentestFailure, map[string]int64, error) {
	// Pre-dedupe screentest_run_results_nodes via a DISTINCT subquery
	// before the JOIN — the table has no UNIQUE on (result_id, hostname),
	// so a plain JOIN would fan out a single failure into multiple rows
	// when the same hostname is recorded twice.
	// Excludes per-host PASSED/SKIPPED peers; NULL passes for v1.
	// Hostname-keyed read. TODO: migrate to datacenter_node_id.
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT hostname, failure_id, test_name, error_message_excerpt,
		       created_at, classification_state, total_failures
		  FROM (
		SELECT n.hostname,
		       f.id  AS failure_id,
		       f.test_name,
		       LEFT(f.error_message, @excerpt_chars) AS error_message_excerpt,
		       f.created_at,
		       COALESCE(c.state, @pending_state) AS classification_state,
		       COUNT(*)     OVER (PARTITION BY n.hostname) AS total_failures,
		       ROW_NUMBER() OVER (PARTITION BY n.hostname
		                              ORDER BY f.created_at DESC, f.id DESC) AS rn
		  FROM screentest_test_failures f
		  JOIN (SELECT DISTINCT tenant_uuid, result_id, hostname
		          FROM screentest_run_results_nodes
		         WHERE tenant_uuid = @tenant_uuid
		           AND hostname = ANY(@hostnames)
		           AND (host_status IS NULL OR host_status NOT IN ('PASSED', 'SKIPPED'))) n
		         ON n.result_id = f.result_id AND n.tenant_uuid = f.tenant_uuid
		  LEFT JOIN screentest_failure_classifications c ON c.failure_id = f.id AND c.tenant_uuid = f.tenant_uuid
		 WHERE f.tenant_uuid = @tenant_uuid
		   AND f.created_at >= @cutoff
		       ) ranked
		 WHERE rn <= @per_host_limit
		 ORDER BY hostname ASC, created_at DESC, failure_id DESC`,
		pgx.NamedArgs{
			"tenant_uuid":    tenantUUID,
			"hostnames":      hostnames,
			"cutoff":         cutoff,
			"excerpt_chars":  nodeFailureHistoryExcerptChars,
			"pending_state":  results.ClassificationStatePending,
			"per_host_limit": summaryRecentFailuresPerHost,
		})
	if err != nil {
		return nil, nil, fmt.Errorf("recent failures: %w", err)
	}
	type frRow struct {
		Hostname            string    `db:"hostname"`
		FailureID           int64     `db:"failure_id"`
		TestName            string    `db:"test_name"`
		ErrorMessageExcerpt string    `db:"error_message_excerpt"`
		CreatedAt           time.Time `db:"created_at"`
		ClassificationState string    `db:"classification_state"`
		TotalFailures       int64     `db:"total_failures"`
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByName[frRow])
	if err != nil {
		return nil, nil, fmt.Errorf("recent failures scan: %w", err)
	}
	out := make(map[string][]*NodeRecentScreentestFailure, len(list))
	totals := make(map[string]int64, len(list))
	for _, r := range list {
		out[r.Hostname] = append(out[r.Hostname], &NodeRecentScreentestFailure{
			FailureID:           r.FailureID,
			TestName:            r.TestName,
			ErrorMessageExcerpt: r.ErrorMessageExcerpt,
			CreatedAt:           r.CreatedAt,
			ClassificationState: r.ClassificationState,
		})
		totals[r.Hostname] = r.TotalFailures
	}
	return out, totals, nil
}
