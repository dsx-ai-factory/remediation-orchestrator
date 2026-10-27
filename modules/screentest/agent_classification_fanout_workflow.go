// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"fmt"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// AgentClassificationFanOutWorkflowName keeps child dispatch, worker registration,
// and dynamic-dispatch compatibility on the same Temporal workflow type.
const AgentClassificationFanOutWorkflowName = "prism-agent-classification-fanout-workflow"

// agentClassificationPerRunTokenBudget caps cumulative LLM token spend (input +
// output) across one summary's classifications. Once reached, the fan-out stops
// dispatching new work. Shadow-mode spend counts against the same budget.
const agentClassificationPerRunTokenBudget int64 = 500_000

// defaultMaxFailures is the circuit-breaker default: at most this many failures
// per summary are classified by the agent; the rest are marked agent_capped.
const defaultMaxFailures = 20

// fanOutHardMaxFailures caps MaxFailures regardless of caller input, symmetric
// with fanOutHardConcurrencyCap — a caller override can't
// dispatch the agent against an unbounded failure set.
const fanOutHardMaxFailures = 100

// fanOutHardConcurrencyCap bounds auto-computed parallelism regardless of failure
// count, protecting the LLM endpoint from a thundering herd.
const fanOutHardConcurrencyCap = 20

// fanOutMinConcurrency is the floor for auto-computed parallelism.
const fanOutMinConcurrency = 5

// AgentClassificationFanOutInput is the input to AgentClassificationFanOutWorkflow.
// MaxParallel and MaxFailures are auto-defaulted when non-positive:
// MaxParallel -> clamp(ceil(n/4), 5, 20), or 0 when n==0; MaxFailures -> 20.
type AgentClassificationFanOutInput struct {
	SummaryID   int64
	MaxParallel int
	MaxFailures int
}

// AgentClassificationSummaryResult is the per-summary fan-out outcome. Classified
// and Errored are child outcomes; Capped is failures the circuit breaker settled
// before dispatch; BudgetExhausted is failures the token-budget guard settled
// before dispatch. CategoryCounts is the per-category distribution of classified
// failures, kept so the downstream run analysis can surface minority signals
// (e.g. one gpu failure among nine infrastructure) rather than only a majority.
type AgentClassificationSummaryResult struct {
	Classified       int
	Errored          int
	Capped           int
	BudgetExhausted  int
	ShadowClassified int
	ShadowErrored    int
	CategoryCounts   map[string]int
}

// AgentClassificationFanOutWorkflow classifies a summary's regex_unmatched
// failures with the per-failure agent, bounded by a concurrency cap, a
// circuit-breaker failure cap, and a per-run token budget. When shadow mode is
// enabled it additionally classifies the summary's regex_matched failures and
// records the agent's verdict in shadow_agent_category for later accuracy
// comparison against the regex winner, without touching the live classification.
//
// The FailureClassificationAgentEnabled check here is defense-in-depth; the
// master kill-switch is enforced one layer up at the dispatcher.
//
// Idempotent on Temporal retry: regex_unmatched is the only state the per-failure
// runner and the cap/budget marks transition from, so a re-run skips failures
// already settled into a terminal state.
func (m *Module) AgentClassificationFanOutWorkflow(ctx workflow.Context, input AgentClassificationFanOutInput) (*AgentClassificationSummaryResult, error) {
	res := &AgentClassificationSummaryResult{CategoryCounts: map[string]int{}}

	if input.SummaryID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid summary_id: %d", input.SummaryID),
			"InvalidArgument", nil)
	}

	// Defense-in-depth gate. Master enforcement lives at the dispatch site.
	agentEnabled, err := m.config.GetFailureClassificationAgentEnabled(ctx)
	if err != nil {
		return nil, err
	}
	if !agentEnabled {
		workflow.GetLogger(ctx).Info("screentest.agent_classification.fanout_skipped_agent_disabled",
			"summary_id", input.SummaryID)
		return res, nil
	}

	unmatched, err := m.getFailuresByStateFn(ctx, getFailuresByStateArgs{
		SummaryID: input.SummaryID,
		State:     results.ClassificationStateRegexUnmatched,
	}).Get(ctx)
	if err != nil {
		return nil, err
	}

	maxFailures := input.MaxFailures
	if maxFailures <= 0 {
		maxFailures = defaultMaxFailures
	}
	if maxFailures > fanOutHardMaxFailures {
		maxFailures = fanOutHardMaxFailures
	}

	// Circuit breaker: settle the failures beyond the cap as agent_capped without
	// dispatching them. Deterministic ASC-id order from the store means the same
	// tail is capped on every replay.
	failureIDs := unmatched.FailureIDs
	if len(failureIDs) > maxFailures {
		for _, id := range failureIDs[maxFailures:] {
			if _, capErr := m.markUnprocessedFailureTerminalFn(ctx, markUnprocessedFailureTerminalArgs{
				FailureID: id,
				State:     results.ClassificationStateAgentCapped,
			}).Get(ctx); capErr != nil {
				return nil, capErr
			}
			res.Capped++
		}
		failureIDs = failureIDs[:maxFailures]
	}

	maxParallel := resolveFanOutConcurrency(input.MaxParallel, len(failureIDs))

	// Seed cumulative spend from any prior-run metric rows so a retried fan-out
	// stays budget-aware.
	spent, err := m.currentSummarySpend(ctx, input.SummaryID)
	if err != nil {
		return nil, err
	}

	if err = m.fanOutClassifications(ctx, failureIDs, AgentClassificationModeProduction, maxParallel, input.SummaryID, &spent, res); err != nil {
		return nil, err
	}

	shadowEnabled, err := m.config.GetFailureClassificationShadowModeEnabled(ctx)
	if err != nil {
		return nil, err
	}
	if shadowEnabled {
		var matched *getFailuresByStateResult
		matched, err = m.getFailuresByStateFn(ctx, getFailuresByStateArgs{
			SummaryID: input.SummaryID,
			State:     results.ClassificationStateRegexMatched,
		}).Get(ctx)
		if err != nil {
			return nil, err
		}
		shadowParallel := resolveFanOutConcurrency(input.MaxParallel, len(matched.FailureIDs))
		if err = m.fanOutClassifications(ctx, matched.FailureIDs, AgentClassificationModeShadow, shadowParallel, input.SummaryID, &spent, res); err != nil {
			return nil, err
		}
	}

	// Guard OTEL emission against replay double-counting, matching the
	// orchestrator workflows' convention; the recorder is nil-safe on its own.
	if !workflow.IsReplaying(ctx) {
		m.recordFanOutMetrics(res)
	}
	workflow.GetLogger(ctx).Info("screentest.agent_classification.fanout_complete",
		"summary_id", input.SummaryID,
		"classified", res.Classified,
		"errored", res.Errored,
		"capped", res.Capped,
		"budget_exhausted", res.BudgetExhausted,
		"shadow_classified", res.ShadowClassified,
		"shadow_errored", res.ShadowErrored)
	return res, nil
}

// resolveFanOutConcurrency clamps an explicit MaxParallel to the hard cap or, when
// non-positive, auto-computes clamp(ceil(n/4), fanOutMinConcurrency, hard cap).
// n==0 yields 0 (nothing to dispatch); the fan-out loop returns on an empty set.
func resolveFanOutConcurrency(maxParallel, n int) int {
	if n == 0 {
		return 0
	}
	if maxParallel > 0 {
		if maxParallel > fanOutHardConcurrencyCap {
			return fanOutHardConcurrencyCap
		}
		return maxParallel
	}
	auto := (n + 3) / 4 // ceil(n/4)
	if auto < fanOutMinConcurrency {
		auto = fanOutMinConcurrency
	}
	if auto > fanOutHardConcurrencyCap {
		auto = fanOutHardConcurrencyCap
	}
	return auto
}

// childFuture pairs a dispatched per-failure classification child with the
// failure it classifies so the FIFO drain can bucket the result.
type childFuture struct {
	failureID int64
	future    workflow.ChildWorkflowFuture
}

// fanOutClassifications dispatches one RunAgentClassificationWorkflow child per
// failure with bounded FIFO concurrency (mirrors phase_runner_workflow_default's
// inFlight + drain idiom). Before each dispatch it checks the per-run token
// budget; once spent meets the budget it stops dispatching. In production mode
// the not-yet-dispatched failures are settled budget_exhausted; in shadow mode
// dispatch simply stops and the regex_matched rows stay untouched.
//
// The budget is a soft ceiling: spent is refreshed from recorded metric rows
// after each drain, but up to maxParallel-1 in-flight children have not yet
// recorded their cost when the gate is evaluated, so the run can overshoot the
// budget by roughly maxParallel times the per-classification cost. Tightening
// this would require the child result to carry token counts (it does not today).
func (m *Module) fanOutClassifications(
	ctx workflow.Context,
	failureIDs []int64,
	mode AgentClassificationMode,
	maxParallel int,
	summaryID int64,
	spent *int64,
	res *AgentClassificationSummaryResult,
) error {
	if len(failureIDs) == 0 {
		return nil
	}

	inFlight := make([]childFuture, 0, maxParallel)

	drainOne := func() error {
		cf := inFlight[0]
		inFlight = inFlight[1:]
		var childRes RunAgentClassificationWorkflowResult
		if err := cf.future.Get(ctx, &childRes); err != nil {
			// Workflow cancellation propagates — the run is being torn down, so
			// don't keep draining or mis-bucket it as a classification error.
			if temporal.IsCanceledError(err) {
				return err
			}
			// A child that exhausts its retries is bucketed as errored so one
			// failure can't sink the whole run; the others continue.
			workflow.GetLogger(ctx).Warn("screentest.agent_classification.child_failed",
				"failure_id", cf.failureID,
				"mode", string(mode),
				"error", err.Error())
			if mode == AgentClassificationModeShadow {
				res.ShadowErrored++
			} else {
				res.Errored++
			}
			return nil
		}
		return m.bucketChildResult(ctx, cf.failureID, &childRes, mode, res)
	}

	for i := 0; i < len(failureIDs); i++ {
		if *spent >= agentClassificationPerRunTokenBudget {
			if mode == AgentClassificationModeShadow {
				// Shadow stops without touching the regex_matched rows.
				workflow.GetLogger(ctx).Info("screentest.agent_classification.shadow_budget_exhausted",
					"summary_id", summaryID, "remaining", len(failureIDs)-i)
				break
			}
			for _, id := range failureIDs[i:] {
				if _, mErr := m.markUnprocessedFailureTerminalFn(ctx, markUnprocessedFailureTerminalArgs{
					FailureID: id,
					State:     results.ClassificationStateBudgetExhausted,
				}).Get(ctx); mErr != nil {
					return mErr
				}
				res.BudgetExhausted++
			}
			break
		}

		childOpts := workflow.ChildWorkflowOptions{
			TaskQueue: m.Worker.TaskQueue(),
		}
		// Dispatch by registered name (not a method reference) so the child
		// routes under the dynamic loader, where RunAgentClassificationWorkflow
		// is not natively registered. The name equals the static-loader
		// registration alias, so this is replay-safe for in-flight executions.
		future, err := m.tenantWorkflowExecutor.ExecuteChild(ctx, workflowexec.TenantChildRequest{
			ID:      workflowexec.LogicalID(childWorkflowID(mode, failureIDs[i])),
			Options: childOpts,
		}, AgentClassificationWorkflowName, RunAgentClassificationWorkflowArgs{
			FailureID: failureIDs[i],
			Mode:      mode,
		})
		if err != nil {
			return fmt.Errorf("failed to prepare classification for failure %d: %w", failureIDs[i], err)
		}
		inFlight = append(inFlight, childFuture{failureID: failureIDs[i], future: future})

		if len(inFlight) >= maxParallel {
			if err := drainOne(); err != nil {
				return err
			}
			s, err := m.currentSummarySpend(ctx, summaryID)
			if err != nil {
				return err
			}
			*spent = s
		}
	}

	for len(inFlight) > 0 {
		if err := drainOne(); err != nil {
			return err
		}
	}
	// Refresh spend once after draining so a subsequent phase (shadow) sees the
	// production phase's full cost.
	s, err := m.currentSummarySpend(ctx, summaryID)
	if err != nil {
		return err
	}
	*spent = s
	return nil
}

// bucketChildResult records a completed child's outcome into res. On the
// already_claimed sentinel it resolves the failure's canonical category from the
// DB so a concurrently-finished classification is counted under its real category
// instead of as unresolved.
func (m *Module) bucketChildResult(
	ctx workflow.Context,
	failureID int64,
	childRes *RunAgentClassificationWorkflowResult,
	mode AgentClassificationMode,
	res *AgentClassificationSummaryResult,
) error {
	if mode == AgentClassificationModeShadow {
		if childRes.State == results.ClassificationStateAgentClassified {
			res.ShadowClassified++
		} else {
			res.ShadowErrored++
		}
		return nil
	}

	switch childRes.State {
	case results.ClassificationStateAgentClassified:
		res.Classified++
		// Normalize so a run that hits both arms does not split one category
		// across two casings.
		res.CategoryCounts[normalizeCategory(childRes.Category)]++
	case agentAlreadyClaimedState:
		canonical, err := m.getCanonicalCategoryFn(ctx, getCanonicalCategoryArgs{FailureID: failureID}).Get(ctx)
		if err != nil {
			return err
		}
		if canonical != nil && canonical.Category != "" {
			res.Classified++
			res.CategoryCounts[normalizeCategory(canonical.Category)]++
		} else {
			// Empty canonical means the prior run settled to a no-category state
			// (errored/capped/unclassifiable). WriteAgentClassification commits the
			// state and parent category in one tx, so an agent_classified row can't
			// be missing its category — Errored is correct, not a silent miscount.
			res.Errored++
		}
	default:
		// agent_errored, agent_capped (max iterations), unclassifiable: the
		// child ran but produced no usable classification.
		res.Errored++
	}
	return nil
}

// currentSummarySpend reads cumulative agent token spend for the summary.
func (m *Module) currentSummarySpend(ctx workflow.Context, summaryID int64) (int64, error) {
	sum, err := m.sumAgentClassificationTokensFn(ctx, sumAgentClassificationTokensArgs{SummaryID: summaryID}).Get(ctx)
	if err != nil {
		return 0, err
	}
	return sum.Total, nil
}

// recordFanOutMetrics emits the run-level outcome counters. PRISM keeps no
// per-run DB metric row (the classification_metrics table has no outcome columns
// and per-failure rows already carry cost); these counters are the run-level
// observability surface.
func (m *Module) recordFanOutMetrics(res *AgentClassificationSummaryResult) {
	m.metrics.recordFanOutOutcome("classified", res.Classified)
	m.metrics.recordFanOutOutcome("errored", res.Errored)
	m.metrics.recordFanOutOutcome("capped", res.Capped)
	m.metrics.recordFanOutOutcome("budget_exhausted", res.BudgetExhausted)
	m.metrics.recordFanOutOutcome("shadow_classified", res.ShadowClassified)
	m.metrics.recordFanOutOutcome("shadow_errored", res.ShadowErrored)
}

// childWorkflowID is the deterministic per-failure child id. The mode suffix
// keeps production and shadow children in separate id namespaces; determinism
// makes the dispatch replay-safe and a parent retry reclaim-safe.
func childWorkflowID(mode AgentClassificationMode, failureID int64) string {
	if mode == AgentClassificationModeShadow {
		return fmt.Sprintf("agent-classification-shadow-%d", failureID)
	}
	return fmt.Sprintf("agent-classification-%d", failureID)
}
