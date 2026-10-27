// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// FailureClassificationStore backs failure-classification reads and writes
// against the screentest_failure_classifications table. Pending = absence
// of a row; the table holds a row only once a classifier has acted on the
// failure. The compound PK (tenant_uuid, failure_id) enforces "first classifier
// wins" — every writer uses INSERT ... ON CONFLICT (tenant_uuid, failure_id) DO NOTHING, so a second
// classifier's INSERT no-ops.
type FailureClassificationStore struct {
	pool *pgxpool.Pool
}

// NewFailureClassificationStore returns a store bound to pool.
func NewFailureClassificationStore(pool *pgxpool.Pool) *FailureClassificationStore {
	return &FailureClassificationStore{pool: pool}
}

// WriteRegexClassificationArgs is the input to WriteRegexClassification.
type WriteRegexClassificationArgs struct {
	FailureID        int64
	Category         string
	Severity         string
	NormalizedReason string
	LikelyRootCause  string
	Confidence       float64
}

// WriteRegexClassification claims a failure for the regex classifier and
// stores the matched-rule outcome. failure_category, failure_severity,
// normalized_reason, and likely_root_cause are written to the parent
// screentest_test_failures row in the same transaction; they describe the
// failure, not the classification event. A no-op return (another classifier
// already owns the row, or this is a retry) is not an error.
func (s *FailureClassificationStore) WriteRegexClassification(ctx context.Context, args WriteRegexClassificationArgs) error {
	args.Category = normalizeCategory(args.Category)
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx for failure %d: %w", args.FailureID, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	insertTag, err := tx.Exec(ctx, `
		INSERT INTO screentest_failure_classifications (tenant_uuid, failure_id, state, source, confidence)
		VALUES (@tenant_uuid, @id, @state, @source, @confidence)
		ON CONFLICT (tenant_uuid, failure_id) DO NOTHING`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"id":          args.FailureID,
			"state":       results.ClassificationStateRegexMatched,
			"source":      results.ClassifierSourceRegex,
			"confidence":  args.Confidence,
		})
	if err != nil {
		return fmt.Errorf("insert regex classification for failure %d: %w", args.FailureID, err)
	}
	if insertTag.RowsAffected() == 0 {
		// PK conflict: another classifier owns the row. Skip the parent
		// UPDATE so its failure_category survives.
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit no-op regex classification for failure %d: %w", args.FailureID, err)
		}
		return nil
	}

	if _, err := tx.Exec(ctx, `
		UPDATE screentest_test_failures
		   SET failure_category   = @category,
		       failure_severity    = @severity,
		       normalized_reason   = @reason,
		       likely_root_cause   = @root_cause
		 WHERE tenant_uuid = @tenant_uuid
		   AND id = @id`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"id":          args.FailureID,
			"category":    args.Category,
			"severity":    args.Severity,
			"reason":      args.NormalizedReason,
			"root_cause":  args.LikelyRootCause,
		}); err != nil {
		return fmt.Errorf("update failure category for failure %d: %w", args.FailureID, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit regex classification for failure %d: %w", args.FailureID, err)
	}
	return nil
}

// MarkRegexUnmatched claims a failure for the regex classifier when no rule
// matched. source is left NULL so the agent classifier can advance the row
// to agent_classified via an UPDATE WHERE source IS NULL.
func (s *FailureClassificationStore) MarkRegexUnmatched(ctx context.Context, failureID int64) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO screentest_failure_classifications (tenant_uuid, failure_id, state, source)
		VALUES (@tenant_uuid, @id, @state, NULL)
		ON CONFLICT (tenant_uuid, failure_id) DO NOTHING`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"id":          failureID,
			"state":       results.ClassificationStateRegexUnmatched,
		}); err != nil {
		return fmt.Errorf("insert regex_unmatched for failure %d: %w", failureID, err)
	}
	return nil
}

// AcquireAgentLock claims a regex_unmatched row for the agent classifier,
// or re-acquires an agent_running row already held by the same workflow
// execution. Same-RunID reclaim is the worker-crash recovery path: a
// Temporal worker that crashes between activity ACK and workflow durable
// commit leaves the row in agent_running, and the activity retry within
// the same execution must be able to re-acquire its own claim to proceed.
//
// recovered_at is stamped only on the reclaim branch. The updated_at
// trigger (migration 126) doesn't fire on no-op state transitions, so
// recovered_at is the only operator-visible signal for orphan recovery.
//
// Empty RunID would stamp the empty string into the column and break the
// next same-RunID reclaim, so it's rejected at the boundary. failureID
// is intentionally not validated; the no-match SQL path is the same one
// sibling store methods use.
//
// Precondition: a regex classifier must have written a classification row
// first. The agent path fails closed on a missing row — it never creates
// rows from nothing.
//
// Out of scope: pre-migration rows with NULL claimer_run_id; orphans from
// a workflow that has continued-as-new or been manually replayed; and
// orphans from a child workflow canceled by a parent fan-out (e.g., the
// circuit-breaker path) — a canceled execution can't retry,
// so its same-RunID reclaim never fires. All three stay locked under the
// new SQL and require manual recovery.
func (s *FailureClassificationStore) AcquireAgentLock(ctx context.Context, failureID int64, runID string) (acquired bool, recovered bool, err error) {
	if runID == "" {
		return false, false, fmt.Errorf("acquire agent lock for failure %d: runID required", failureID)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, qerr := s.pool.Query(ctx, `
		UPDATE screentest_failure_classifications
		   SET state          = @new_state,
		       claimer_run_id = @run_id,
		       recovered_at   = CASE WHEN state = @new_state THEN NOW() ELSE recovered_at END
		 WHERE tenant_uuid = @tenant_uuid
		   AND failure_id = @id
		   AND (state = @from_state
		        OR (state = @new_state AND claimer_run_id = @run_id))
		RETURNING failure_id, recovered_at IS NOT NULL AS was_reclaim`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"id":          failureID,
			"new_state":   results.ClassificationStateAgentRunning,
			"from_state":  results.ClassificationStateRegexUnmatched,
			"run_id":      runID,
		})
	if qerr != nil {
		return false, false, fmt.Errorf("acquire agent lock for failure %d: %w", failureID, qerr)
	}
	defer rows.Close()
	if rows.Next() {
		var id int64
		var wasReclaim bool
		if scanErr := rows.Scan(&id, &wasReclaim); scanErr != nil {
			return false, false, fmt.Errorf("scan acquire-lock result for failure %d: %w", failureID, scanErr)
		}
		return true, wasReclaim, nil
	}
	if rerr := rows.Err(); rerr != nil {
		return false, false, fmt.Errorf("scan acquire-lock result for failure %d: %w", failureID, rerr)
	}
	return false, false, nil
}

// WriteAgentClassificationArgs is the input to WriteAgentClassification.
// State is the terminal classification state — one of agent_classified,
// agent_errored, agent_capped, or unclassifiable. Category is the
// LLM-chosen failure category. It is stored upper-cased regardless of
// input casing, populated only when State is agent_classified, and
// ignored otherwise. The classifications.confidence
// column is intentionally not part of this struct: the categorical agent
// does not emit a probability and the runtime does not expose logprobs,
// so agent rows leave confidence NULL. The regex path at
// WriteRegexClassification populates rule-weight confidence.
type WriteAgentClassificationArgs struct {
	FailureID   int64
	State       string
	Category    string
	Description string // LLM evidence-sentence; persisted to classifications.description
}

// WriteAgentClassification advances an agent_running row to its terminal
// state and, on agent_classified only, writes the chosen category back to
// the parent screentest_test_failures row in the same transaction.
//
// State -> source mapping per the schema's (state, source) coupling CHECK:
//   - agent_classified -> 'agent'
//   - agent_errored    -> 'agent'
//   - agent_capped     -> 'agent'
//   - unclassifiable   -> NULL  (the agent disclaimed; no source attribution)
//
// Idempotent on Temporal retry by the WHERE predicate: only the
// agent_running row transitions. A second call after the row has reached
// terminal state finds the WHERE clause excludes the UPDATE, RowsAffected
// is 0, no parent write fires, the tx commits as a no-op.
//
// Claim ownership is not re-verified here; AcquireAgentLock guarantees a
// single execution owns the agent_running row, so WHERE state =
// agent_running is sufficient. claimer_run_id is retained on terminal
// transition as audit metadata. A future parallel-classifier fan-out
// would need claimer_run_id = @run_id added to this WHERE.
func (s *FailureClassificationStore) WriteAgentClassification(ctx context.Context, args WriteAgentClassificationArgs) error {
	args.Category = normalizeCategory(args.Category)
	var source any
	switch args.State {
	case results.ClassificationStateAgentClassified,
		results.ClassificationStateAgentErrored,
		results.ClassificationStateAgentCapped:
		source = results.ClassifierSourceAgent
	case results.ClassificationStateUnclassifiable:
		source = nil
	default:
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid terminal state for agent classification: %q", args.State),
			"InvalidArgument", nil)
	}
	// agent_classified is the only state that writes a Category back to the
	// parent screentest_test_failures row; an empty Category here would
	// silently blank the parent's failure_category column. The workflow body
	// guarantees a non-empty Category by construction on this state, but the
	// store is a public API — a future caller that omits Category should fail
	// fast rather than corrupt parent data.
	if args.State == results.ClassificationStateAgentClassified && args.Category == "" {
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("category must be non-empty for state %q on failure %d", args.State, args.FailureID),
			"InvalidArgument", nil)
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx for agent classification of failure %d: %w", args.FailureID, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// description writes only when non-empty so a future caller that omits
	// it leaves any prior value alone (idempotent retry semantics).
	var description any
	if args.Description != "" {
		description = args.Description
	}

	tag, terr := tx.Exec(ctx, `
		UPDATE screentest_failure_classifications
		   SET state       = @state,
		       source      = @source,
		       description = COALESCE(@description, description)
		 WHERE tenant_uuid = @tenant_uuid
		   AND failure_id = @id
		   AND state      = @from_state`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"id":          args.FailureID,
			"state":       args.State,
			"source":      source,
			"description": description,
			"from_state":  results.ClassificationStateAgentRunning,
		})
	if terr != nil {
		return fmt.Errorf("update terminal agent state for failure %d: %w", args.FailureID, terr)
	}
	if tag.RowsAffected() == 0 {
		if cerr := tx.Commit(ctx); cerr != nil {
			return fmt.Errorf("commit no-op agent classification for failure %d: %w", args.FailureID, cerr)
		}
		return nil
	}

	if args.State == results.ClassificationStateAgentClassified {
		if _, perr := tx.Exec(ctx, `
			UPDATE screentest_test_failures
			   SET failure_category = @category
			 WHERE tenant_uuid = @tenant_uuid
			   AND id = @id`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID, "id": args.FailureID, "category": args.Category}); perr != nil {
			return fmt.Errorf("update failure_category for failure %d: %w", args.FailureID, perr)
		}
	}
	if cerr := tx.Commit(ctx); cerr != nil {
		return fmt.Errorf("commit agent classification for failure %d: %w", args.FailureID, cerr)
	}
	return nil
}

// WriteAgentClassificationMetricsArgs configures a metric-row insert.
// ModelName / EffortLevel empty means "agent ran, runtime didn't expose
// the value." AgentLabel is always non-empty (agent forces "default" when
// unset). NULL is reserved for non-agent row writers.
type WriteAgentClassificationMetricsArgs struct {
	FailureID    int64
	SummaryID    int64
	Iterations   int
	DurationMs   int64
	TokensInput  int64
	TokensOutput int64
	ModelName    string
	EffortLevel  string
	AgentLabel   string
}

// WriteAgentClassificationMetrics persists one row in screentest_classification_metrics
// describing the cost of a single per-failure agent classification. The
// step column is fixed to 'agent_classification' per the CHECK constraint
// on the table. failure_id and summary_id are both populated for per-failure
// rows (the CHECK allows summary-only rows for the run-level agent path).
//
// Idempotent on Temporal activity retry. The DB enforces uniqueness via the
// partial UNIQUE index on (tenant_uuid, failure_id, step) WHERE failure_id IS NOT NULL;
// ON CONFLICT DO NOTHING turns a duplicate INSERT into a silent no-op so
// per-run cost rollups like SUM(tokens_input + tokens_output), SUM(iterations),
// and AVG(duration_ms) stay accurate under any retry pattern.
func (s *FailureClassificationStore) WriteAgentClassificationMetrics(ctx context.Context, args WriteAgentClassificationMetricsArgs) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO screentest_classification_metrics
		  (tenant_uuid, failure_id, summary_id, step, tokens_input, tokens_output, iterations, duration_ms,
		   model_name, effort_level, agent_label)
		VALUES
		  (@tenant_uuid, @failure_id, @summary_id, 'agent_classification', @tokens_input, @tokens_output, @iterations, @duration_ms,
		   @model_name, @effort_level, @agent_label)
		ON CONFLICT (tenant_uuid, failure_id, step) WHERE failure_id IS NOT NULL DO NOTHING`,
		pgx.NamedArgs{
			"tenant_uuid":   tenantUUID,
			"failure_id":    args.FailureID,
			"summary_id":    args.SummaryID,
			"iterations":    args.Iterations,
			"duration_ms":   args.DurationMs,
			"tokens_input":  args.TokensInput,
			"tokens_output": args.TokensOutput,
			"model_name":    args.ModelName,
			"effort_level":  args.EffortLevel,
			"agent_label":   args.AgentLabel,
		}); err != nil {
		return fmt.Errorf("insert agent classification metrics for failure %d: %w", args.FailureID, err)
	}
	return nil
}

// WriteRunRecommendationMetrics persists the single run-level metric row for the
// recommendation agent: step='agent_recommendation', failure_id NULL (the table
// CHECK requires NULL failure_id for this step), summary_id set. args.FailureID
// is ignored — a run-level row is keyed by summary_id alone. Idempotent on Temporal activity
// retry via the partial UNIQUE on (summary_id, step) WHERE failure_id IS NULL,
// so a retry after a worker crash can't inflate the per-summary cost rollups.
func (s *FailureClassificationStore) WriteRunRecommendationMetrics(ctx context.Context, args WriteAgentClassificationMetricsArgs) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO screentest_classification_metrics
		  (tenant_uuid, failure_id, summary_id, step, tokens_input, tokens_output, iterations, duration_ms,
		   model_name, effort_level, agent_label)
		VALUES
		  (@tenant_uuid, NULL, @summary_id, 'agent_recommendation', @tokens_input, @tokens_output, @iterations, @duration_ms,
		   @model_name, @effort_level, @agent_label)
		ON CONFLICT (tenant_uuid, summary_id, step) WHERE failure_id IS NULL DO NOTHING`,
		pgx.NamedArgs{
			"tenant_uuid":   tenantUUID,
			"summary_id":    args.SummaryID,
			"iterations":    args.Iterations,
			"duration_ms":   args.DurationMs,
			"tokens_input":  args.TokensInput,
			"tokens_output": args.TokensOutput,
			"model_name":    args.ModelName,
			"effort_level":  args.EffortLevel,
			"agent_label":   args.AgentLabel,
		}); err != nil {
		return fmt.Errorf("insert run recommendation metrics for summary %d: %w", args.SummaryID, err)
	}
	return nil
}

// MarkUnprocessedFailureTerminal transitions a regex_unmatched failure directly
// to a terminal state without running the agent: agent_capped (circuit breaker,
// source='agent' per the coupling CHECK even though no LLM ran) or budget_exhausted
// (per-run token budget spent, source NULL). The WHERE state='regex_unmatched'
// guard makes retries idempotent.
func (s *FailureClassificationStore) MarkUnprocessedFailureTerminal(ctx context.Context, failureID int64, state string) error {
	var source any
	switch state {
	case results.ClassificationStateAgentCapped:
		source = results.ClassifierSourceAgent
	case results.ClassificationStateBudgetExhausted:
		source = nil
	default:
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid unprocessed-terminal state %q for failure %d", state, failureID),
			"InvalidArgument", nil)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	if _, err := s.pool.Exec(ctx, `
		UPDATE screentest_failure_classifications
		   SET state  = @state,
		       source = @source
		 WHERE tenant_uuid = @tenant_uuid
		   AND failure_id = @id
		   AND state      = @from_state`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"id":          failureID,
			"state":       state,
			"source":      source,
			"from_state":  results.ClassificationStateRegexUnmatched,
		}); err != nil {
		return fmt.Errorf("mark unprocessed failure %d terminal (%s): %w", failureID, state, err)
	}
	return nil
}

// WriteShadowClassification records the agent's category and reasoning in
// shadow_agent_category / shadow_agent_reasoning on a regex-won row for accuracy
// comparison, without touching the live classification. shadow_agent_confidence
// stays NULL (the agent emits no calibrated probability); empty reasoning is
// stored as NULL, not an empty string (NULLIF). The WHERE guard is
// load-bearing: state='regex_matched' keeps shadow off the live agent path, and
// shadow_agent_category IS NULL makes it idempotent. It touches no state column,
// so the updated_at trigger never fires.
func (s *FailureClassificationStore) WriteShadowClassification(ctx context.Context, failureID int64, category, reasoning string) error {
	if category == "" {
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("shadow category must be non-empty for failure %d", failureID),
			"InvalidArgument", nil)
	}
	category = normalizeCategory(category)
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	if _, err := s.pool.Exec(ctx, `
		UPDATE screentest_failure_classifications
		   SET shadow_agent_category = @category,
		       shadow_agent_reasoning = NULLIF(@reasoning, '')
		 WHERE tenant_uuid = @tenant_uuid
		   AND failure_id = @id
		   AND state = @matched
		   AND shadow_agent_category IS NULL`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"id":          failureID,
			"category":    category,
			"reasoning":   reasoning,
			"matched":     results.ClassificationStateRegexMatched,
		}); err != nil {
		return fmt.Errorf("write shadow classification for failure %d: %w", failureID, err)
	}
	return nil
}

// SumAgentClassificationTokensForSummary returns the cumulative LLM token spend
// (input + output) across every per-failure agent classification recorded for the
// summary.
//
// The failure_id IS NOT NULL filter scopes the sum to per-failure rows, so the
// budget stays correct even if a future writer adds run-level (failure_id NULL)
// rows the table's two-shape model permits.
func (s *FailureClassificationStore) SumAgentClassificationTokensForSummary(ctx context.Context, summaryID int64) (int64, error) {
	var total int64
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	if err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(tokens_input + tokens_output), 0)
		  FROM screentest_classification_metrics
		 WHERE tenant_uuid = @tenant_uuid
		   AND summary_id  = @summary_id
		   AND failure_id IS NOT NULL`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"summary_id":  summaryID,
		}).Scan(&total); err != nil {
		return 0, fmt.Errorf("sum agent classification tokens for summary %d: %w", summaryID, err)
	}
	return total, nil
}

// GetCanonicalCategoryForFailure returns the failure's persisted category, or ""
// when none has been written yet. It resolves the already_claimed case — a prior
// execution committed the terminal write but its workflow history was not durable —
// where the category lives on the parent screentest_test_failures row even though
// the workflow result can't surface it.
func (s *FailureClassificationStore) GetCanonicalCategoryForFailure(ctx context.Context, failureID int64) (string, error) {
	var category *string
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	if err := s.pool.QueryRow(ctx, `
		SELECT failure_category
		  FROM screentest_test_failures
		 WHERE tenant_uuid = @tenant_uuid
		   AND id = @id`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"id":          failureID,
		}).Scan(&category); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", fmt.Errorf("get canonical category for failure %d: %w", failureID, err)
	}
	if category == nil {
		return "", nil
	}
	return *category, nil
}

// GetCanonicalCategoriesForFailures returns the persisted category for each
// given failure ID, keyed by failure_id, with "" for a failure that exists but
// has no category yet. A requested ID absent from the map does not exist for
// this tenant, which lets a caller reject it as a client error instead of
// discovering it as a foreign-key violation mid-write.
func (s *FailureClassificationStore) GetCanonicalCategoriesForFailures(ctx context.Context, failureIDs []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(failureIDs))
	if len(failureIDs) == 0 {
		return out, nil
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT id, COALESCE(failure_category, '') AS failure_category
		  FROM screentest_test_failures
		 WHERE tenant_uuid = @tenant_uuid
		   AND id = ANY(@ids)`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"ids":         failureIDs,
		})
	if err != nil {
		return nil, fmt.Errorf("query canonical categories by failure ids: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var category string
		if err := rows.Scan(&id, &category); err != nil {
			return nil, fmt.Errorf("scan canonical categories by failure ids: %w", err)
		}
		out[id] = category
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate canonical categories by failure ids: %w", err)
	}
	return out, nil
}

// GetFailuresWithoutClassifications returns every screentest_test_failures
// row for the given summary that has no row in screentest_failure_classifications
// — i.e., not yet processed by any classifier. Deterministic ordering
// (ASC by failure id) is required for Temporal replay safety.
func (s *FailureClassificationStore) GetFailuresWithoutClassifications(ctx context.Context, summaryID int64) ([]*results.ScreentestTestFailure, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT f.id, f.result_id, f.test_name, f.test_step, f.error_message,
		       f.normalized_reason, f.failure_category, f.failure_severity, f.likely_root_cause,
		       f.created_at
		FROM screentest_test_failures f
		JOIN screentest_run_results r ON f.result_id = r.id AND r.tenant_uuid = f.tenant_uuid
		LEFT JOIN screentest_failure_classifications c ON c.failure_id = f.id AND c.tenant_uuid = f.tenant_uuid
		WHERE f.tenant_uuid = @tenant_uuid
		  AND r.summary_id = @summary_id
		  AND c.failure_id IS NULL
		ORDER BY f.id ASC`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"summary_id":  summaryID,
		})
	if err != nil {
		return nil, fmt.Errorf("query failures without classifications for summary %d: %w", summaryID, err)
	}
	failures, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[results.ScreentestTestFailure])
	if err != nil {
		return nil, fmt.Errorf("scan failures without classifications for summary %d: %w", summaryID, err)
	}
	return failures, nil
}

// GetFailuresByState returns every screentest_test_failures row for the given
// summary whose classification is in the requested state. Deterministic
// ordering (ASC by failure id) is required for Temporal replay safety.
// An unknown state returns a non-retryable InvalidArgument error so typos
// surface immediately instead of as a silent empty result.
func (s *FailureClassificationStore) GetFailuresByState(ctx context.Context, summaryID int64, state string) ([]*results.ScreentestTestFailure, error) {
	if !results.IsValidClassificationState(state) {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("unknown classification state: %q", state), "InvalidArgument", nil)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT f.id, f.result_id, f.test_name, f.test_step, f.error_message,
		       f.normalized_reason, f.failure_category, f.failure_severity, f.likely_root_cause,
		       f.created_at
		FROM screentest_test_failures f
		JOIN screentest_run_results r ON f.result_id = r.id AND r.tenant_uuid = f.tenant_uuid
		JOIN screentest_failure_classifications c ON c.failure_id = f.id AND c.tenant_uuid = f.tenant_uuid
		WHERE f.tenant_uuid = @tenant_uuid
		  AND r.summary_id = @summary_id
		  AND c.state = @state
		ORDER BY f.id ASC`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"summary_id":  summaryID,
			"state":       state,
		})
	if err != nil {
		return nil, fmt.Errorf("query failures by state %q for summary %d: %w", state, summaryID, err)
	}
	failures, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[results.ScreentestTestFailure])
	if err != nil {
		return nil, fmt.Errorf("scan failures by state %q for summary %d: %w", state, summaryID, err)
	}
	return failures, nil
}

// FailureDetails is the read-model returned by GetFailureDetails: the fields
// the per-failure classification agent's PROMPT inspects when classifying a
// single failure.
// Distinct from results.ScreentestTestFailure to keep the activity surface
// independent from the parser model lifecycle.
type FailureDetails struct {
	FailureID    int64     `db:"failure_id"`
	ErrorMessage string    `db:"error_message"`
	TestName     string    `db:"test_name"`
	TestStep     *string   `db:"test_step"`
	Hostname     string    `db:"hostname"`
	SummaryID    int64     `db:"summary_id"`
	CreatedAt    time.Time `db:"created_at"`
}

// GetFailureDetails returns a single failure's diagnostic shape. Returns
// (nil, nil) when no row exists with that id; activities translate that to
// a NotFound non-retryable error. Any DB error is propagated.
//
// Hostname is read from screentest_run_results_nodes via the result_id JOIN.
// For multi-host failures the COALESCE(MIN(...)) deterministically picks the
// lexicographically first hostname so callers receive a single representative
// host, restricted to peers that actually contributed (PASSED/SKIPPED
// excluded; NULL passes for v1 ingestion). Run-level (multi-host) reads use
// a different read path entirely.
func (s *FailureClassificationStore) GetFailureDetails(ctx context.Context, failureID int64) (*FailureDetails, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT f.id           AS failure_id,
		       f.error_message,
		       f.test_name,
		       f.test_step,
		       COALESCE(MIN(n.hostname), '') AS hostname,
		       r.summary_id,
		       f.created_at
		  FROM screentest_test_failures f
		  JOIN screentest_run_results r ON f.result_id = r.id AND r.tenant_uuid = f.tenant_uuid
		  LEFT JOIN screentest_run_results_nodes n
		         ON n.result_id = r.id
		        AND n.tenant_uuid = r.tenant_uuid
		        AND (n.host_status IS NULL OR n.host_status NOT IN ('PASSED', 'SKIPPED'))
		 WHERE f.tenant_uuid = @tenant_uuid
		   AND f.id = @failure_id
		 GROUP BY f.id, f.error_message, f.test_name, f.test_step, r.summary_id, f.created_at`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"failure_id":  failureID,
		})
	if err != nil {
		return nil, fmt.Errorf("query failure details for %d: %w", failureID, err)
	}
	row, err := pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByName[FailureDetails])
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("scan failure details for %d: %w", failureID, err)
	}
	return row, nil
}

// GetClassificationsByFailureIDs returns the classification row for each given
// failure ID that has one, keyed by failure_id. Failures with no row (pending —
// never classified) are simply absent from the map. Read-only; surfaces PRISM's
// per-failure output (source, confidence, agent evidence, shadow verdict) so a
// human can review and evaluate the classifier on the report.
func (s *FailureClassificationStore) GetClassificationsByFailureIDs(ctx context.Context, failureIDs []int64) (map[int64]*results.FailureClassification, error) {
	out := make(map[int64]*results.FailureClassification, len(failureIDs))
	if len(failureIDs) == 0 {
		return out, nil
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT failure_id, state, source, confidence, description,
		       shadow_agent_category, shadow_agent_confidence, shadow_agent_reasoning,
		       created_at, updated_at
		  FROM screentest_failure_classifications
		 WHERE tenant_uuid = @tenant_uuid
		   AND failure_id = ANY(@ids)`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"ids":         failureIDs,
		})
	if err != nil {
		return nil, fmt.Errorf("query classifications by failure ids: %w", err)
	}
	classifications, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[results.FailureClassification])
	if err != nil {
		return nil, fmt.Errorf("scan classifications by failure ids: %w", err)
	}
	for _, c := range classifications {
		out[c.FailureID] = c
	}
	return out, nil
}

// GetOperatorCategoriesForFailures returns the operator's corrected category for
// each given failure that has one, keyed by failure_id. Failures with no
// correction are absent. Kept separate from GetClassificationsByFailureIDs
// because that read's row type is shared by several queries that do not join
// corrections.
func (s *FailureClassificationStore) GetOperatorCategoriesForFailures(ctx context.Context, failureIDs []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(failureIDs))
	if len(failureIDs) == 0 {
		return out, nil
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT failure_id, operator_category
		  FROM screentest_classification_corrections
		 WHERE tenant_uuid = @tenant_uuid
		   AND failure_id = ANY(@ids)
		   AND operator_category IS NOT NULL`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "ids": failureIDs})
	if err != nil {
		return nil, fmt.Errorf("query operator categories by failure ids: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var category string
		if err := rows.Scan(&id, &category); err != nil {
			return nil, fmt.Errorf("scan operator categories by failure ids: %w", err)
		}
		out[id] = category
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate operator categories by failure ids: %w", err)
	}
	return out, nil
}

// SimilarPastFailure is the read-model returned by GetSimilarPastFailures:
// the fields the per-failure classification agent uses as few-shot examples
// for classifying a new failure with the same test_name.
//
// OperatorCategory is the operator's PRISM judgment in the full 7-value
// taxonomy (screentest_classification_corrections.operator_category), never
// the original (potentially wrong) PRISM classification. The operator_category
// IS NOT NULL filter (only rows an operator actually labeled) prevents the
// "poisoned feedback" failure mode where uncorrected misclassifications or
// node-advance-only rows enter the few-shot input.
type SimilarPastFailure struct {
	FailureID           int64     `db:"failure_id"`
	ErrorMessageExcerpt string    `db:"error_message_excerpt"`
	OperatorCategory    string    `db:"operator_category"`
	CorrectedAt         time.Time `db:"corrected_at"`
}

const (
	similarPastFailuresLookback    = 90 * 24 * time.Hour
	similarPastFailureExcerptChars = 500
)

// GetSimilarPastFailures returns operator-labeled classifications for
// failures with the given test_name in the last 90 days, most-recent
// first. Only rows with a non-NULL operator_category are returned. Empty
// test_name returns an empty slice (no error) — the agent handles "no signal
// from corrections" by classifying from error_message.
//
// The read is deliberately clean-only: a row with no operator_category was an
// advance-only override (the operator moved the node without labeling the
// failure), so it carries no reviewed judgment and including it would feed
// poisoned few-shot examples.
//
// No Go-side row cap: the 90-day lookback + test_name filter is the
// natural bound. corrections is an operator-written table, so volume is
// bounded by operator activity (low). Token-budget shaping for downstream
// LLM consumers belongs at the PROMPT layer (Starlark grouping) or the
// fan-out workflow, not as a magic Go-side cap. The summary-wide fan-out in
// run_analysis_store.go is the exception: it carries hosts times failures.
func (s *FailureClassificationStore) GetSimilarPastFailures(ctx context.Context, testName string) ([]*SimilarPastFailure, error) {
	if testName == "" {
		return nil, nil
	}
	cutoff := time.Now().Add(-similarPastFailuresLookback)
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT f.id  AS failure_id,
		       LEFT(f.error_message, @excerpt_chars) AS error_message_excerpt,
		       cc.operator_category,
		       cc.corrected_at
		  FROM screentest_classification_corrections cc
		  JOIN screentest_test_failures f ON f.id = cc.failure_id AND f.tenant_uuid = cc.tenant_uuid
		 WHERE cc.tenant_uuid      = @tenant_uuid
		   AND f.test_name        = @test_name
		   AND cc.corrected_at   >= @cutoff
		   AND cc.operator_category IS NOT NULL
		 ORDER BY cc.corrected_at DESC, f.id DESC`,
		pgx.NamedArgs{
			"tenant_uuid":   tenantUUID,
			"test_name":     testName,
			"cutoff":        cutoff,
			"excerpt_chars": similarPastFailureExcerptChars,
		})
	if err != nil {
		return nil, fmt.Errorf("query similar past failures for %q: %w", testName, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[SimilarPastFailure])
	if err != nil {
		return nil, fmt.Errorf("scan similar past failures for %q: %w", testName, err)
	}
	return out, nil
}

// FailureSummaryClassification is a row returned by GetClassificationsForSummaries.
type FailureSummaryClassification struct {
	FailureID           int64    `db:"failure_id"`
	SummaryID           int64    `db:"summary_id"`
	TestName            string   `db:"test_name"`
	Hostname            string   `db:"hostname"`
	Category            *string  `db:"classification_category"` // canonical uppercase; nil = unclassified, no chip
	ClassifierSource    *string  `db:"classifier_source"`
	ClassificationState *string  `db:"classification_state"`
	Confidence          *float64 `db:"confidence"`
	Description         *string  `db:"description"`
	OperatorCategory    *string  `db:"operator_category"`
	// NormalizedReason and LikelyRootCause live on screentest_test_failures (not
	// the classification row). They populate the analysis subrow's "why" column
	// for regex rows, which carry no free-text description.
	NormalizedReason *string `db:"normalized_reason"`
	LikelyRootCause  *string `db:"likely_root_cause"`
}

// GetClassificationsForSummaries returns failures for the given summaries with their classification data. An empty input returns (nil, nil).
func (s *FailureClassificationStore) GetClassificationsForSummaries(ctx context.Context, summaryIDs []int64) ([]*FailureSummaryClassification, error) {
	if len(summaryIDs) == 0 {
		return nil, nil
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT f.id                                       AS failure_id,
		       r.summary_id,
		       f.test_name,
		       COALESCE(n.hostname, '')                   AS hostname,
		       f.failure_category                         AS classification_category,
		       c.source                                   AS classifier_source,
		       c.state                                    AS classification_state,
		       c.confidence,
		       c.description,
		       f.normalized_reason,
		       f.likely_root_cause,
		       cc.operator_category
		  FROM screentest_test_failures f
		  JOIN screentest_run_results r
		       ON r.id = f.result_id AND r.tenant_uuid = f.tenant_uuid
		  LEFT JOIN screentest_failure_classifications c
		       ON c.failure_id = f.id AND c.tenant_uuid = f.tenant_uuid
		  LEFT JOIN screentest_classification_corrections cc
		       ON cc.failure_id = f.id AND cc.tenant_uuid = f.tenant_uuid
		  LEFT JOIN screentest_run_results_nodes n
		       ON n.result_id = r.id AND n.tenant_uuid = r.tenant_uuid
		      AND (n.host_status IS NULL OR n.host_status NOT IN ('PASSED', 'SKIPPED'))
		 WHERE f.tenant_uuid = @tenant_uuid
		   AND r.summary_id = ANY(@summary_ids)
		 GROUP BY f.tenant_uuid, f.id, r.summary_id,
		          c.tenant_uuid, c.failure_id,
		          cc.tenant_uuid, cc.failure_id, cc.operator_category,
		          n.hostname
		 ORDER BY r.summary_id ASC, f.id ASC`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"summary_ids": summaryIDs,
		})
	if err != nil {
		return nil, fmt.Errorf("query classifications for summaries: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[FailureSummaryClassification])
	if err != nil {
		return nil, fmt.Errorf("scan classifications for summaries: %w", err)
	}
	return out, nil
}

// failureClassificationRow is the flat scan target for
// GetFailuresWithClassificationsForSummary. The output type nests three structs,
// which the row mapper cannot fill directly, so the query collects into this and
// the caller assembles. Classification and correction columns are pointers because
// both joins are LEFT.
type failureClassificationRow struct {
	ID               int64     `db:"id"`
	ResultID         int64     `db:"result_id"`
	TestName         string    `db:"test_name"`
	TestStep         *string   `db:"test_step"`
	ErrorMessage     string    `db:"error_message"`
	NormalizedReason *string   `db:"normalized_reason"`
	FailureCategory  *string   `db:"failure_category"`
	FailureSeverity  *string   `db:"failure_severity"`
	LikelyRootCause  *string   `db:"likely_root_cause"`
	CreatedAt        time.Time `db:"created_at"`

	State                 *string    `db:"state"`
	Source                *string    `db:"source"`
	Confidence            *float64   `db:"confidence"`
	Description           *string    `db:"description"`
	ShadowAgentCategory   *string    `db:"shadow_agent_category"`
	ShadowAgentConfidence *float64   `db:"shadow_agent_confidence"`
	ShadowAgentReasoning  *string    `db:"shadow_agent_reasoning"`
	ClaimedAt             *time.Time `db:"claimed_at"`
	ClassifiedAt          *time.Time `db:"classified_at"`

	CorrectedBy                *string    `db:"corrected_by"`
	CorrectedAt                *time.Time `db:"corrected_at"`
	OperatorCategory           *string    `db:"operator_category"`
	OriginalCategory           *string    `db:"original_category"`
	MappedFromOverrideCategory *string    `db:"mapped_from_override_category"`

	Hostnames []string `db:"hostnames"`
}

// GetFailuresWithClassificationsForSummary returns every failure for the summary
// regardless of classification state; len equals the total failure count. A nil
// Classification means the failure is pending (no classification row exists yet).
// A zero-failure summary returns an empty non-nil slice.
func (s *FailureClassificationStore) GetFailuresWithClassificationsForSummary(
	ctx context.Context, summaryID int64,
) ([]*results.FailureWithClassification, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT f.id, f.result_id, f.test_name, f.test_step, f.error_message,
		       f.normalized_reason, f.failure_category, f.failure_severity, f.likely_root_cause,
		       f.created_at,
		       c.state, c.source, c.confidence, c.description,
		       c.shadow_agent_category, c.shadow_agent_confidence, c.shadow_agent_reasoning,
		       c.created_at AS claimed_at, c.updated_at AS classified_at,
		       cc.corrected_by, cc.corrected_at, cc.operator_category,
		       cc.original_category, cc.mapped_from_override_category,
		       nodes.hostnames
		  FROM screentest_test_failures f
		  JOIN screentest_run_results r
		       ON r.id = f.result_id AND r.tenant_uuid = f.tenant_uuid
		  LEFT JOIN screentest_failure_classifications c
		       ON c.failure_id = f.id AND c.tenant_uuid = f.tenant_uuid
		  LEFT JOIN screentest_classification_corrections cc
		       ON cc.failure_id = f.id AND cc.tenant_uuid = f.tenant_uuid
		  LEFT JOIN LATERAL (
		       SELECT COALESCE(array_agg(DISTINCT rn.hostname ORDER BY rn.hostname), '{}') AS hostnames
		         FROM screentest_run_results_nodes rn
		        WHERE rn.result_id = f.result_id AND rn.tenant_uuid = f.tenant_uuid
		          AND (rn.host_status IS NULL OR rn.host_status NOT IN ('PASSED', 'SKIPPED'))
		  ) nodes ON TRUE
		 WHERE f.tenant_uuid = @tenant_uuid
		   AND r.summary_id = @summary_id
		 ORDER BY f.id ASC`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "summary_id": summaryID})
	if err != nil {
		return nil, fmt.Errorf("query failures with classifications for summary %d: %w", summaryID, err)
	}
	scanned, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[failureClassificationRow])
	if err != nil {
		return nil, fmt.Errorf("scan failures with classifications for summary %d: %w", summaryID, err)
	}

	out := make([]*results.FailureWithClassification, 0, len(scanned))
	for _, r := range scanned {
		f := &results.ScreentestTestFailure{ID: r.ID, ResultID: r.ResultID, CreatedAt: r.CreatedAt}
		f.TestName = r.TestName
		f.TestStep = r.TestStep
		f.ErrorMessage = r.ErrorMessage
		f.NormalizedReason = r.NormalizedReason
		f.FailureCategory = r.FailureCategory
		f.FailureSeverity = r.FailureSeverity
		f.LikelyRootCause = r.LikelyRootCause

		row := &results.FailureWithClassification{Failure: f, Hostnames: r.Hostnames}
		// (tenant_uuid, failure_id) is the classifications PK, so the LEFT JOIN matches
		// at most one row — the len() contract above depends on that. state, created_at
		// and updated_at are NOT NULL (migration 126), so the derefs below are safe.
		if r.State != nil {
			row.Classification = &results.FailureClassification{
				FailureID:             r.ID,
				State:                 *r.State,
				Source:                r.Source,
				Confidence:            r.Confidence,
				Description:           r.Description,
				ShadowAgentCategory:   r.ShadowAgentCategory,
				ShadowAgentConfidence: r.ShadowAgentConfidence,
				ShadowAgentReasoning:  r.ShadowAgentReasoning,
				CreatedAt:             *r.ClaimedAt,
				UpdatedAt:             *r.ClassifiedAt,
			}
		}
		// UNIQUE (tenant_uuid, failure_id) (migration 175) bounds this join to one
		// row likewise. corrected_at is NOT NULL (migration 120), so it marks row
		// presence; corrected_by is NULL when the author is unknown.
		if r.CorrectedAt != nil {
			var correctedBy string
			if r.CorrectedBy != nil {
				correctedBy = *r.CorrectedBy
			}
			row.Correction = &results.ClassificationCorrection{
				OperatorCategory:           r.OperatorCategory,
				OriginalCategory:           r.OriginalCategory,
				MappedFromOverrideCategory: r.MappedFromOverrideCategory,
				CorrectedBy:                correctedBy,
				CorrectedAt:                *r.CorrectedAt,
			}
		}
		out = append(out, row)
	}
	return out, nil
}

// NodeRecentScreentestFailure summarizes a single screentest failure for
// the per-node history bundle. ClassificationState is COALESCE'd to
// 'pending' so an unclassified failure (no row in
// screentest_failure_classifications) is visibly pending in the read-model.
type NodeRecentScreentestFailure struct {
	FailureID           int64     `db:"failure_id"`
	TestName            string    `db:"test_name"`
	ErrorMessageExcerpt string    `db:"error_message_excerpt"`
	CreatedAt           time.Time `db:"created_at"`
	ClassificationState string    `db:"classification_state"`
}

// NodeFailureHistory is the bundle returned by GetNodeFailureHistory and by
// the summary-wide GetNodeFailureHistoryBySummary: a
// breakfix-event count + last-event timestamp from node_history and the
// hostname's recent screentest failures, both windowed to the last 30 days.
type NodeFailureHistory struct {
	BreakfixCount  int64                          `db:"breakfix_count"`
	LastBreakfixAt *time.Time                     `db:"last_breakfix_at"`
	RecentFailures []*NodeRecentScreentestFailure `db:"-"`
	// RecentFailureCount is how many failures the window holds. It exceeds
	// len(RecentFailures) only for the summary-wide read, which returns the
	// newest few per host.
	RecentFailureCount int64 `db:"-"`
}

// nodeBreakfixCounts is the row-shape returned by the breakfix-aggregation
// SELECT — kept as a named (lowercase) helper type because pgx scanner
// generics ([T any]) work most reliably against named types.
type nodeBreakfixCounts struct {
	BreakfixCount  int64      `db:"breakfix_count"`
	LastBreakfixAt *time.Time `db:"last_breakfix_at"`
}

const nodeFailureHistoryExcerptChars = 500

// GetNodeFailureHistory returns the node's breakfix-event count, last breakfix
// timestamp, and recent screentest failures within the caller-supplied lookback
// window. Empty hostname or non-positive lookback is the caller's
// responsibility to reject; this method assumes both are valid and returns the
// all-zero shape for an unknown hostname (no error).
//
// No Go-side cap on recent_failures: the lookback window + hostname filter is
// the natural bound. Token-budget shaping for downstream LLM consumers
// belongs at the PROMPT layer (Starlark grouping) or the fan-out workflow,
// not as a magic Go-side cap. The summary-wide fan-out in
// run_analysis_store.go is the exception: it carries hosts times failures.
//
// Cross-domain read: this method joins screentest_test_failures and
// node_history because the consumer is the classification pipeline. The
// store already owns cross-table reads (GetFailuresByState reads
// screentest_run_results), so a node_history read for the same caller
// stays in the same store rather than spawning a parallel struct.
//
// Hostname is the only identifier currently available on
// screentest_run_results_nodes and node_history (migration 016 renamed
// node_history.node_id -> hostname; screentest_test_failures has no
// node-identity column of its own). Hostnames can be reused across hardware
// (notably on AWS), so historical lookups by hostname can over- or
// under-count when a name has been recycled. The proper long-term fix is to
// thread datacenter_node_id through screentest schema + node_history; this
// requires a project-wide audit since every existing
// node_history query in the repo (history/, slurm/, screentest/) keys on
// hostname today.
//
// Callers reach this through an agent tool and may pass either spelling.
//
// Reads are tenant-scoped: both node_history and the screentest
// tables carry tenant_uuid, so a tenant never sees another tenant's node
// history. Hostname recycling within a tenant remains unresolved — the proper
// fix threads datacenter_node_id through the screentest schema + node_history.
func (s *FailureClassificationStore) GetNodeFailureHistory(ctx context.Context, hostname string, lookback time.Duration) (*NodeFailureHistory, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	cutoff := time.Now().Add(-lookback)
	host := parser.ShortHostname(hostname)

	bxRows, err := s.pool.Query(ctx, `
		SELECT COUNT(*) AS breakfix_count,
		       MAX(occurred_at) AS last_breakfix_at
		  FROM node_history
		 WHERE tenant_uuid   = @tenant_uuid
		   AND hostname      = @hostname
		   AND event_type   = 'ENTERED_BREAKFIX'
		   AND occurred_at >= @cutoff`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "hostname": host, "cutoff": cutoff})
	if err != nil {
		return nil, fmt.Errorf("query breakfix history for %q: %w", hostname, err)
	}
	bx, err := pgx.CollectExactlyOneRow(bxRows, pgx.RowToAddrOfStructByName[nodeBreakfixCounts])
	if err != nil {
		return nil, fmt.Errorf("scan breakfix history for %q: %w", hostname, err)
	}

	// EXISTS semi-join (not JOIN) — screentest_run_results_nodes has no UNIQUE
	// constraint on (result_id, hostname), so a JOIN can fan out a single
	// failure into multiple rows when the same hostname is recorded twice
	// for the same result_id (rare today, schema-permitted, brittle to
	// future ingestion changes). EXISTS guarantees one row per failure.
	// Excludes per-host PASSED/SKIPPED peers; NULL passes for v1.
	frRows, err := s.pool.Query(ctx, `
		SELECT f.id  AS failure_id,
		       f.test_name,
		       LEFT(f.error_message, @excerpt_chars) AS error_message_excerpt,
		       f.created_at,
		       COALESCE(c.state, @pending_state) AS classification_state
		  FROM screentest_test_failures f
		  LEFT JOIN screentest_failure_classifications c ON c.failure_id = f.id AND c.tenant_uuid = f.tenant_uuid
		 WHERE f.tenant_uuid = @tenant_uuid
		   AND EXISTS (
		           SELECT 1 FROM screentest_run_results_nodes n
		            WHERE n.result_id = f.result_id
		              AND n.tenant_uuid = f.tenant_uuid
		              AND n.hostname  = @hostname
		              AND (n.host_status IS NULL OR n.host_status NOT IN ('PASSED', 'SKIPPED'))
		       )
		   AND f.created_at >= @cutoff
		 ORDER BY f.created_at DESC, f.id DESC`,
		pgx.NamedArgs{
			"tenant_uuid":   tenantUUID,
			"hostname":      host,
			"cutoff":        cutoff,
			"excerpt_chars": nodeFailureHistoryExcerptChars,
			"pending_state": results.ClassificationStatePending,
		})
	if err != nil {
		return nil, fmt.Errorf("query recent failures for %q: %w", hostname, err)
	}
	recent, err := pgx.CollectRows(frRows, pgx.RowToAddrOfStructByName[NodeRecentScreentestFailure])
	if err != nil {
		return nil, fmt.Errorf("scan recent failures for %q: %w", hostname, err)
	}

	return &NodeFailureHistory{
		BreakfixCount:      bx.BreakfixCount,
		LastBreakfixAt:     bx.LastBreakfixAt,
		RecentFailures:     recent,
		RecentFailureCount: int64(len(recent)),
	}, nil
}

// UpsertCorrectionArgs is one entry in an UpsertCorrections batch.
//
// OriginalCategory is the classifier's own category for the same failure. It is
// stored upper-cased so agreement compares directly with OperatorCategory.
type UpsertCorrectionArgs struct {
	FailureID        int64
	OperatorCategory string
	OriginalCategory *string
	// MappedFromOverrideCategory is set only by the override path.
	MappedFromOverrideCategory string
	// CorrectedBy empty means the author is unknown; it is stored as NULL,
	// which DISTINCT-author agreement counting skips.
	CorrectedBy string
	// Source is the write path, correctionSourceDirect or
	// correctionSourceOverride. It must match MappedFromOverrideCategory,
	// which only the override path sets.
	Source string
}

// ErrCorrectionConflict means at least one target row was already labeled, so
// the guarded batch was not applied. The Confirm path maps it to HTTP 409.
var ErrCorrectionConflict = errors.New("correction target already labeled")

// correctionUpsertBase is shared by UpsertCorrections and the guarded variant
// so the two paths never drift on columns, COALESCE stickiness, or the history
// arm. Data-modifying CTEs share a snapshot; neither arm may read the other's
// target table.
const correctionUpsertBase = `
	WITH input AS (
		SELECT
			@tenant_uuid::uuid AS tenant_uuid,
			unnest(@failure_ids::bigint[]) AS failure_id,
			unnest(@operator_categories::text[]) AS operator_category,
			unnest(@original_categories::text[]) AS original_category,
			unnest(@mapped_from_override_categories::text[]) AS mapped_from_override_category,
			unnest(@corrected_by::text[]) AS corrected_by,
			unnest(@sources::text[]) AS source,
			@corrected_at::timestamptz AS corrected_at
	),
	hist AS (
		INSERT INTO screentest_classification_correction_history
			(tenant_uuid, failure_id, operator_category, original_category, mapped_from_override_category, source, corrected_by, corrected_at)
		SELECT tenant_uuid, failure_id, operator_category, original_category, mapped_from_override_category, source, corrected_by, corrected_at
		FROM input
	)
	INSERT INTO screentest_classification_corrections
		(tenant_uuid, failure_id, operator_category, original_category, mapped_from_override_category, corrected_by, corrected_at)
	SELECT tenant_uuid, failure_id, operator_category, original_category, mapped_from_override_category, corrected_by, corrected_at
	FROM input
	ON CONFLICT (tenant_uuid, failure_id) DO UPDATE SET
		original_category             = COALESCE(
			NULLIF(UPPER(screentest_classification_corrections.original_category), ''),
			EXCLUDED.original_category),
		operator_category             = EXCLUDED.operator_category,
		mapped_from_override_category = COALESCE(EXCLUDED.mapped_from_override_category, screentest_classification_corrections.mapped_from_override_category),
		corrected_by                  = EXCLUDED.corrected_by,
		corrected_at                  = EXCLUDED.corrected_at`

// Confirm may only update rows without an operator label.
const correctionUpsertGuardUncorrected = correctionUpsertBase + `
	WHERE screentest_classification_corrections.operator_category IS NULL`

type correctionColumns struct {
	failureIDs         []int64
	operatorCategories []string
	originalCategories []*string
	mappedFromOverride []*string
	correctedBy        []*string
	sources            []string
}

func buildCorrectionColumns(argsList []UpsertCorrectionArgs) (correctionColumns, error) {
	n := len(argsList)
	seen := make(map[int64]struct{}, n)
	cols := correctionColumns{
		failureIDs:         make([]int64, 0, n),
		operatorCategories: make([]string, 0, n),
		originalCategories: make([]*string, 0, n),
		mappedFromOverride: make([]*string, 0, n),
		correctedBy:        make([]*string, 0, n),
		sources:            make([]string, 0, n),
	}
	for _, args := range argsList {
		if _, dup := seen[args.FailureID]; dup {
			return correctionColumns{}, fmt.Errorf("duplicate failure id %d in correction batch", args.FailureID)
		}
		seen[args.FailureID] = struct{}{}
		if args.OperatorCategory == "" {
			return correctionColumns{}, fmt.Errorf("failure id %d: operator category is required", args.FailureID)
		}
		if args.Source != correctionSourceDirect && args.Source != correctionSourceOverride {
			return correctionColumns{}, fmt.Errorf("failure id %d: invalid correction source %q", args.FailureID, args.Source)
		}
		if (args.Source == correctionSourceOverride) != (args.MappedFromOverrideCategory != "") {
			return correctionColumns{}, fmt.Errorf("failure id %d: source %q is incoherent with mapped_from_override_category %q",
				args.FailureID, args.Source, args.MappedFromOverrideCategory)
		}
		// NULL for a correction with no override behind it, so the upsert keeps
		// whatever a prior override recorded.
		var mappedFromOverride *string
		if args.MappedFromOverrideCategory != "" {
			mappedFromOverride = &args.MappedFromOverrideCategory
		}
		var originalCategory *string
		if args.OriginalCategory != nil && *args.OriginalCategory != "" {
			upper := normalizeCategory(*args.OriginalCategory)
			originalCategory = &upper
		}
		// NULL, not "", so DISTINCT-author counting skips unknown authors.
		var correctedBy *string
		if args.CorrectedBy != "" {
			correctedBy = &args.CorrectedBy
		}
		cols.failureIDs = append(cols.failureIDs, args.FailureID)
		cols.operatorCategories = append(cols.operatorCategories, args.OperatorCategory)
		cols.originalCategories = append(cols.originalCategories, originalCategory)
		cols.mappedFromOverride = append(cols.mappedFromOverride, mappedFromOverride)
		cols.correctedBy = append(cols.correctedBy, correctedBy)
		cols.sources = append(cols.sources, args.Source)
	}
	return cols, nil
}

func (c correctionColumns) namedArgs(ctx context.Context) pgx.NamedArgs {
	return pgx.NamedArgs{
		"tenant_uuid":                     tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"failure_ids":                     c.failureIDs,
		"operator_categories":             c.operatorCategories,
		"original_categories":             c.originalCategories,
		"mapped_from_override_categories": c.mappedFromOverride,
		"corrected_by":                    c.correctedBy,
		"sources":                         c.sources,
		"corrected_at":                    time.Now().UTC(),
	}
}

// UpsertCorrections applies a batch atomically: a history event plus a
// current-label upsert per entry. It does not reject stale writes.
//
// Not idempotent: retries append extra history events, so count agreement by
// distinct corrected_by. Conflicts keep and normalize the first original
// category, filling it if absent; empty override sources do not clear existing
// values. Failure IDs must be unique in the batch.
func (s *FailureClassificationStore) UpsertCorrections(ctx context.Context, argsList []UpsertCorrectionArgs) error {
	if len(argsList) == 0 {
		return nil
	}
	cols, err := buildCorrectionColumns(argsList)
	if err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, correctionUpsertBase, cols.namedArgs(ctx)); err != nil {
		return fmt.Errorf("upsert %d corrections: %w", len(cols.failureIDs), err)
	}
	return nil
}

// UpsertCorrectionsIfUncorrected writes the batch only if every target
// row is still uncorrected. The whole batch lands or none does: a shortfall in
// affected rows means a row was already labeled, so it rolls back with
// ErrCorrectionConflict — including the history events, so a rejected batch
// leaves no trace. Use UpsertCorrections for Edit and overrides.
func (s *FailureClassificationStore) UpsertCorrectionsIfUncorrected(ctx context.Context, argsList []UpsertCorrectionArgs) error {
	if len(argsList) == 0 {
		return nil
	}
	cols, err := buildCorrectionColumns(argsList)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx for guarded correction batch: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, correctionUpsertGuardUncorrected, cols.namedArgs(ctx))
	if err != nil {
		return fmt.Errorf("guarded upsert %d corrections: %w", len(cols.failureIDs), err)
	}
	// A fresh insert counts; a conflict on a labeled row does not (its DO UPDATE
	// WHERE is false), so RowsAffected < n means a stale overwrite.
	if tag.RowsAffected() != int64(len(cols.failureIDs)) {
		return ErrCorrectionConflict
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit guarded correction batch: %w", err)
	}
	return nil
}
