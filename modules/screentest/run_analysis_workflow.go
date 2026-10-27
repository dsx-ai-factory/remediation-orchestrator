// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"errors"
	"fmt"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// ScreenTestRunAnalysisWorkflowName is the registered workflow name for the
// run-level analysis chain (regex -> agent fan-out -> recommendation).
const ScreenTestRunAnalysisWorkflowName = "prism-screentest-run-analysis-workflow"

// RunRecommendationScriptName is the Starlark script that owns the run-level
// PROMPT, CHOICES, and the agent.execute() call. Includes the .star suffix: the
// script store keys on the on-disk filename and the lookup is an exact-name
// match, so a suffix-less name never resolves.
const RunRecommendationScriptName = "run_recommendation.star"

// RunRecommendationFunctionName is the entrypoint the workflow invokes per run.
const RunRecommendationFunctionName = "classify_run"

// screentest_run_analyses.status lifecycle values. Mirrored in the DB CHECK on
// the column; runAnalysisStatuses guards writes against drift.
const (
	runAnalysisStatusPending   = "pending"
	runAnalysisStatusRunning   = "running"
	runAnalysisStatusCompleted = "completed"
	runAnalysisStatusFailed    = "failed"
)

// ScreenTestRunAnalysisArgs identifies the summary to analyze. The dispatcher
// supplies the summary_id of a completed screen-test run.
type ScreenTestRunAnalysisArgs struct {
	SummaryID int64
}

// ScreenTestRunAnalysisResult reports the terminal shape for observability and
// tests. Skipped is true when the master kill-switch was off.
type ScreenTestRunAnalysisResult struct {
	Skipped        bool
	Status         string
	Recommendation string
}

// classifyRunRecommendation maps (scriptErr, scriptResult) to the run-analysis
// status + recommendation + status_reason. Precedence mirrors the per-failure
// classifyAgentOutcome: scriptErr > "ERROR" sentinel > max-iterations >
// off-set choice > valid choice. A hard failure records status=failed with no
// recommendation; a max-iterations cap completes with the safe HOLD default
// rather than failing, since the run was analyzed but the agent could not
// conclude confidently. A script-side override stores the verdict it replaced in
// exempted_from and qualifies the recommendation in status_reason, which the
// detail view renders beside it — the same slot the max-iterations caveat uses.
func classifyRunRecommendation(scriptErr error, res scriptResult) (status, recommendation, statusReason string) {
	if scriptErr != nil {
		return runAnalysisStatusFailed, "", fmt.Sprintf("recommendation script error: %v", scriptErr)
	}
	if res.Choice == "ERROR" {
		return runAnalysisStatusFailed, "", "recommendation agent returned an internal error"
	}
	if res.MaxIterationsReached {
		return runAnalysisStatusCompleted, RunRecommendationHold, "agent reached max iterations without a confident recommendation"
	}
	if !IsValidRunRecommendation(res.Choice) {
		return runAnalysisStatusFailed, "", fmt.Sprintf("recommendation agent returned off-set choice %q", res.Choice)
	}
	if res.ExemptedFrom != "" {
		return runAnalysisStatusCompleted, res.Choice, fmt.Sprintf(
			"downgraded from %s: %s", res.ExemptedFrom, res.ExemptionReason)
	}
	return runAnalysisStatusCompleted, res.Choice, ""
}

// awaitAndDecodeRunRecommendation waits on the recommendation script child
// workflow and decodes its typed result, mirroring awaitAndDecodeScript for the
// run-level entrypoint. No DB writes.
func (m *Module) awaitAndDecodeRunRecommendation(ctx workflow.Context, childRes *core.ChildWorkflowResult, summaryID int64) (scriptResult, error) {
	if scriptErr := childRes.Future.Get(ctx, nil); scriptErr != nil {
		return scriptResult{}, scriptErr
	}
	queryRaw, queryErr := m.wfOps.QueryWorkflowResult(
		ctx, childRes.WorkflowID, childRes.RunID, RunRecommendationFunctionName, scriptrt.WorkFlowQueryName, true,
	)
	if queryErr != nil {
		return scriptResult{}, fmt.Errorf("query run recommendation result for summary %d: %w", summaryID, queryErr)
	}
	decoded, decodeErr := decodeAgentScriptResult(queryRaw)
	if decodeErr != nil {
		return scriptResult{}, fmt.Errorf("decode run recommendation result for summary %d: %w", summaryID, decodeErr)
	}
	return decoded, nil
}

// failRunAnalysis records a failed terminal status, then returns the cause for
// Temporal to surface. The status write is best-effort on an already-failing
// path, but a write failure is joined into the returned error rather than
// swallowed, so neither failure is hidden.
func (m *Module) failRunAnalysis(ctx workflow.Context, summaryID int64, stage string, cause error) error {
	wrapped := fmt.Errorf("%s for summary %d: %w", stage, summaryID, cause)
	if _, werr := m.upsertRunAnalysisFn(ctx, UpsertRunAnalysisArgs{
		SummaryID:    summaryID,
		Status:       runAnalysisStatusFailed,
		StatusReason: fmt.Sprintf("%s failed: %v", stage, cause),
	}).Get(ctx); werr != nil {
		return errors.Join(wrapped, fmt.Errorf("run analysis status write for summary %d also failed: %w", summaryID, werr))
	}
	return wrapped
}

// ScreenTestRunAnalysisWorkflow chains the PRISM pipeline for one screen-test
// run: regex pre-classification, the per-failure agent fan-out, and the
// run-level recommendation agent, writing the outcome to
// screentest_run_analyses. The master failure_classification_enabled flag is
// the load-bearing kill-switch — read first via SideEffect; when off the
// workflow does nothing (no reads, writes, or dispatch). Each sub-step runs
// only when its own sub-flag is on. No GetVersion gate: under the pre-fix script
// name the child dispatch returns ErrRowNotFound within one workflow task, so no
// run-analysis execution is left mid-flight for Temporal to replay under the new
// binary. The zero-failure branch's classified-failures re-read carries no gate
// either: the exposed set is a workflow that recorded the pre-change branch's
// terminal upsert but had not yet closed at the deploy instant — the tail of a
// rare branch. Worst case is one wedged execution for one summary, cleared
// with a terminate, plus whatever row that upsert already committed (under the
// pre-change binary, a stale RETEST needing manual cleanup).
func (m *Module) ScreenTestRunAnalysisWorkflow(ctx workflow.Context, args ScreenTestRunAnalysisArgs) (*ScreenTestRunAnalysisResult, error) {
	if args.SummaryID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid summary_id: %d", args.SummaryID), "InvalidArgument", nil)
	}
	logger := workflow.GetLogger(ctx)

	flags, err := m.config.GetRunAnalysisFlags(ctx)
	if err != nil {
		return nil, err
	}

	// Master kill-switch: off means do nothing. Surface a stranded sub-flag so
	// the misconfiguration is visible to operators.
	if !flags.Master {
		if flags.Regex || flags.Agent || flags.Recommendation {
			logger.Info("screentest.run_analysis.skipped_master_off_sub_on",
				"summary_id", args.SummaryID,
				"regex_enabled", flags.Regex,
				"agent_enabled", flags.Agent,
				"recommendation_enabled", flags.Recommendation)
		}
		return &ScreenTestRunAnalysisResult{Skipped: true}, nil
	}

	if _, werr := m.upsertRunAnalysisFn(ctx, UpsertRunAnalysisArgs{
		SummaryID: args.SummaryID, Status: runAnalysisStatusRunning,
	}).Get(ctx); werr != nil {
		return nil, werr
	}

	// Regex pre-classification over the run's failures.
	var regexRes runRegexClassificationResult
	if flags.Regex {
		r, rerr := m.runRegexClassificationFn(ctx, runRegexClassificationArgs(args)).Get(ctx)
		if rerr != nil {
			return nil, m.failRunAnalysis(ctx, args.SummaryID, "regex classification", rerr)
		}
		if r != nil {
			regexRes = *r
		}
	}

	// Agent fan-out over the regex-unmatched failures. MaxParallel /
	// MaxFailures auto-default inside the fan-out when zero.
	var fanRes AgentClassificationSummaryResult
	if flags.Agent {
		// Deterministic child WorkflowID (one fan-out per summary), matching how
		// the fan-out IDs its own per-failure children.
		fut, childErr := m.tenantWorkflowExecutor.ExecuteChild(ctx, workflowexec.TenantChildRequest{
			ID: workflowexec.LogicalID(fmt.Sprintf("screentest-fanout-summary-%d", args.SummaryID)),
			Options: workflow.ChildWorkflowOptions{
				TaskQueue: m.Worker.TaskQueue(),
			},
		}, AgentClassificationFanOutWorkflowName,
			AgentClassificationFanOutInput{SummaryID: args.SummaryID})
		if childErr != nil {
			return nil, m.failRunAnalysis(ctx, args.SummaryID, "agent fan-out", childErr)
		}
		if ferr := fut.Get(ctx, &fanRes); ferr != nil {
			return nil, m.failRunAnalysis(ctx, args.SummaryID, "agent fan-out", ferr)
		}
	}

	return m.recommendRunOutcome(ctx, args, flags, regexRes, fanRes)
}

// recommendRunOutcome turns the settled classification (regex + the agent
// fan-out) into the run-level outcome written to screentest_run_analyses. The
// fan-out is pure enrichment: it classifies more of the regex-unmatched rows
// but never gates the outcome, so only regex and recommendation short-circuit
// here, not the agent.
func (m *Module) recommendRunOutcome(ctx workflow.Context, args ScreenTestRunAnalysisArgs, flags RunAnalysisFlags, regexRes runRegexClassificationResult, fanRes AgentClassificationSummaryResult) (*ScreenTestRunAnalysisResult, error) {
	logger := workflow.GetLogger(ctx)

	if !flags.Recommendation {
		// Classification-only run: complete without a recommendation.
		if _, werr := m.upsertRunAnalysisFn(ctx, UpsertRunAnalysisArgs{
			SummaryID: args.SummaryID, Status: runAnalysisStatusCompleted,
		}).Get(ctx); werr != nil {
			return nil, werr
		}
		return &ScreenTestRunAnalysisResult{Status: runAnalysisStatusCompleted}, nil
	}

	// Regex is the only failure-pull source: the agent fan-out classifies the
	// rows the regex step leaves as regex_unmatched, so with regex off nothing
	// is classified regardless of the agent flag. Default to HOLD and flag the
	// misconfiguration rather than reading the run as failure-free.
	if !flags.Regex {
		logger.Info("screentest.run_analysis.skipped_recommendation_without_classifier",
			"summary_id", args.SummaryID, "regex_enabled", flags.Regex, "agent_enabled", flags.Agent)
		if _, werr := m.upsertRunAnalysisFn(ctx, UpsertRunAnalysisArgs{
			SummaryID: args.SummaryID, Status: runAnalysisStatusCompleted,
			Recommendation: RunRecommendationHold, StatusReason: "regex disabled — no failures classified",
		}).Get(ctx); werr != nil {
			return nil, werr
		}
		return &ScreenTestRunAnalysisResult{Status: runAnalysisStatusCompleted, Recommendation: RunRecommendationHold}, nil
	}

	// Regex only looks at failures that have no classification row yet, so
	// Matched+Unmatched counts what this run classified — not the run's full
	// failure count. A retry whose first attempt classified everything sees
	// zero here.
	total := regexRes.Matched + regexRes.Unmatched
	gotCategory := regexRes.Matched + fanRes.Classified
	if total == 0 {
		// The classifiers found nothing to label. Either the run has no
		// failure rows at all, or this is a retry and the first attempt
		// already classified everything before crashing. The DB tells the
		// two apart.
		prior, perr := m.getClassifiedFailuresFn(ctx, getClassifiedFailuresArgs(args)).Get(ctx)
		if perr != nil {
			return nil, m.failRunAnalysis(ctx, args.SummaryID, "read classified failures", perr)
		}
		if len(prior.Failures) == 0 && prior.Pending == 0 {
			// The run did not pass, yet it has no failure records. Usually the
			// non-passing tests ERRORED — the machinery around them broke
			// before they produced a result (harness crash, unreachable node,
			// a child workflow that never started) — though the v1 parser can
			// also record a FAILED test with no failure row when the result
			// carries no message. Either way no failure details exist, so
			// write no verdict — a RETEST here would be a made-up one. To tell
			// this row apart from the lookalikes: the HOLD above means the
			// classifiers were turned off, and an errored analysis also has no
			// recommendation but has status=failed instead of completed.
			if _, werr := m.upsertRunAnalysisFn(ctx, UpsertRunAnalysisArgs{
				SummaryID: args.SummaryID, Status: runAnalysisStatusCompleted,
				StatusReason: "nothing to analyze — no failure details were recorded for the non-passing tests (e.g. they errored: harness crash, unreachable node)",
			}).Get(ctx); werr != nil {
				return nil, werr
			}
			return &ScreenTestRunAnalysisResult{Status: runAnalysisStatusCompleted}, nil
		}
		// This is a retry and the run's failures already have classification
		// rows. Rebuild the counts from the DB — settled outcomes plus the
		// still-pending ones (budget_exhausted and friends) — so the ratio
		// covers every failure, exactly as the first attempt saw them, and
		// feed that to the recommendation step below so the run still gets a
		// verdict.
		total = len(prior.Failures) + prior.Pending
		gotCategory = 0
		for _, f := range prior.Failures {
			if f.ClassificationCategory != nil {
				gotCategory++
			}
		}
	}
	// (total - gotCategory) is every failure that got no category, including
	// budget_exhausted. Every uncategorized failure pushes toward HOLD.
	unclassifiedRatio := float64(total-gotCategory) / float64(total)

	scriptReq := core.WorkflowExecutionRequest{
		ScriptName:   RunRecommendationScriptName,
		WorkflowName: RunRecommendationFunctionName,
		TaskQueue:    m.Worker.TaskQueue(),
		Args: map[string]any{
			"summary_id":         args.SummaryID,
			"total_failures":     total,
			"classified_count":   gotCategory,
			"unclassified_ratio": unclassifiedRatio,
		},
	}
	recStart := workflow.Now(ctx)
	childRes, dispatchErr := m.wfOps.ExecuteChildWorkflow(ctx, scriptReq)
	if dispatchErr != nil {
		return nil, m.failRunAnalysis(ctx, args.SummaryID, "dispatch recommendation script", dispatchErr)
	}

	sres, scriptErr := m.awaitAndDecodeRunRecommendation(ctx, childRes, args.SummaryID)
	// A recommendation-script failure is recorded (status=failed) and the
	// workflow completes, unlike a regex/fan-out failure that aborts:
	// classification already succeeded, so the run is analyzed.
	status, recommendation, statusReason := classifyRunRecommendation(scriptErr, sres)
	if scriptErr != nil {
		logger.Warn("screentest.run_analysis.recommendation_script_error",
			"summary_id", args.SummaryID, "error", scriptErr.Error())
	}
	if _, werr := m.upsertRunAnalysisFn(ctx, UpsertRunAnalysisArgs{
		SummaryID:      args.SummaryID,
		Status:         status,
		Recommendation: recommendation,
		SummaryText:    sres.Description,
		StatusReason:   statusReason,
		ExemptedFrom:   sres.ExemptedFrom,
	}).Get(ctx); werr != nil {
		return nil, werr
	}

	// Record the recommendation agent's cost only when the script produced a
	// usable result — on script error sres is zero-valued, so recording would
	// log a phantom zero-cost run. The OTEL emission is a workflow-body side
	// effect, so guard it behind !IsReplaying; the DB write is a replay-safe activity.
	if scriptErr == nil {
		recDuration := workflow.Now(ctx).Sub(recStart)
		if !workflow.IsReplaying(ctx) {
			m.metrics.recordAgentRecommendationMetrics(recDuration.Seconds(), sres.IterationsToChoice, sres.TokensInput, sres.TokensOutput)
		}
		if _, merr := m.writeRunRecommendationMetricsFn(ctx, WriteAgentClassificationMetricsArgs{
			SummaryID:    args.SummaryID,
			Iterations:   sres.IterationsToChoice,
			DurationMs:   recDuration.Milliseconds(),
			TokensInput:  sres.TokensInput,
			TokensOutput: sres.TokensOutput,
			ModelName:    sres.Model,
			EffortLevel:  sres.EffortLevel,
			AgentLabel:   sres.AgentLabel,
		}).Get(ctx); merr != nil {
			// Best-effort, mirroring the per-failure metrics write: the
			// recommendation is already persisted, so a missing row is a
			// dashboard gap, not a correctness defect.
			logger.Warn("screentest.run_analysis.recommendation_metrics_write_failed",
				"summary_id", args.SummaryID, "error", merr.Error())
		}
	}
	return &ScreenTestRunAnalysisResult{Status: status, Recommendation: recommendation}, nil
}
