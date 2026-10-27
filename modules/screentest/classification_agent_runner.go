// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// AgentClassificationWorkflowName is the registered workflow name for the
// per-failure agent classification runner. Exposed so downstream
// orchestration (the per-summary fan-out workflow) can dispatch via
// workflow.ExecuteChildWorkflow.
const AgentClassificationWorkflowName = "prism-agent-classification-workflow"

// AgentClassificationScriptName is the Starlark script that owns the PROMPT,
// CHOICES, tool wrappers, and the agent.execute() call site. Includes the .star
// suffix: the script store keys on the on-disk filename and the lookup is an
// exact-name match, so a suffix-less name never resolves.
const AgentClassificationScriptName = "failure_classification.star"

// AgentClassificationFunctionName is the entrypoint inside the script that
// the runner invokes per failure.
const AgentClassificationFunctionName = "classify_failure"

// agentClassificationDefaultLookbackDays is the node-history window the script
// passes to screentest.get_node_failure_history.
const agentClassificationDefaultLookbackDays = 30

// agentAlreadyClaimedState is the workflow-result sentinel (not a DB state)
// returned when AcquireAgentLock finds the row already past regex_unmatched.
const agentAlreadyClaimedState = "already_claimed"

// AgentClassificationMode selects the invocation mode of the per-failure
// agent classification runner. The two declared values are the only ones the
// workflow accepts; an empty Mode defaults to production.
type AgentClassificationMode string

const (
	// AgentClassificationModeProduction is the default invocation mode — DB
	// writes target the real classification_state / failure_category columns.
	AgentClassificationModeProduction AgentClassificationMode = "production"

	// AgentClassificationModeShadow tags an invocation for shadow-mode
	// auditing. The runner plumbs the mode into agent.execute()'s
	// debug_metadata so /system/agents can filter shadow runs from production.
	// Shadow-mode DB writes to shadow_agent_* columns are owned separately;
	// the runner itself only changes the debug_metadata tag based on mode.
	AgentClassificationModeShadow AgentClassificationMode = "shadow"
)

// RunAgentClassificationWorkflowArgs is the input to RunAgentClassificationWorkflow.
type RunAgentClassificationWorkflowArgs struct {
	FailureID int64
	Mode      AgentClassificationMode
}

// RunAgentClassificationWorkflowResult is the per-failure classification
// outcome surfaced to the fan-out workflow. State is one of the
// migration-126 terminal states plus the "already_claimed" sentinel for
// the no-op replay path. Error is set on Go-side failures
// (child-workflow / query / decode) and empty when agent_errored came from
// the script's own ERROR sentinel — that distinction lets the aggregator
// bucket failures by cause.
type RunAgentClassificationWorkflowResult struct {
	Category             string
	State                string
	IterationsToChoice   int
	MaxIterationsReached bool
	Error                string
	Description          string
}

type acquireAgentLockArgs struct {
	FailureID int64
	// RunID stamps the agent_running lock for same-execution
	// orphan recovery on activity retry.
	RunID string
}

// acquireAgentLockResult.Acquired is false when the row is past
// regex_unmatched — caller must short-circuit, not re-run the agent.
// Recovered separates the same-RunID reclaim branch so the workflow body
// can emit a distinct operator-observability signal.
type acquireAgentLockResult struct {
	Acquired  bool
	Recovered bool
}

// Empty result types required by temporalutil.RegisterActivity's (*O, error) signature.
type (
	writeAgentClassificationResult        struct{}
	writeAgentClassificationMetricsResult struct{}
)

// scriptResult is the typed projection of a failure_classification.star
// entrypoint return value. Decoded via JSON roundtrip from the map[string]any
// returned by the Temporal Query handler. Required-field validation runs
// after unmarshal so a missing or empty `choice` surfaces as an explicit
// error rather than a silent default classification.
type scriptResult struct {
	Choice               string `json:"choice"`
	Description          string `json:"description"`
	IterationsToChoice   int    `json:"iterations_to_choice"`
	MaxIterationsReached bool   `json:"max_iterations_reached"`
	TokensInput          int64  `json:"tokens_input,omitempty"`
	TokensOutput         int64  `json:"tokens_output,omitempty"`
	Model                string `json:"model,omitempty"`
	EffortLevel          string `json:"effort_level,omitempty"`
	AgentLabel           string `json:"agent_label,omitempty"`
	// ExemptedFrom is the verdict the script overrode, empty when it did not.
	// Without it the stored recommendation silently stops being the agent's.
	// ExemptionReason is the script's clause for why, so a second exemption
	// case cannot leave the stored reason describing the first.
	ExemptedFrom    string `json:"exempted_from,omitempty"`
	ExemptionReason string `json:"exemption_reason,omitempty"`
}

// decodeAgentScriptResult JSON-roundtrips an opaque any (typically the
// Starlark dict surfaced by the runtime's Query handler) into a typed
// scriptResult and validates the required choice field. Matches the
// JSON-roundtrip decoder pattern used by phase_runner_workflow_v1.go
// and scriptnoderegistrypopulator/module.go for the same Starlark-Query
// surface; the post-unmarshal Choice check enforces the strict-error policy
// the per-failure agent contract requires (any signature drift surfaces as
// a terminal-state error rather than a silent default classification).
func decodeAgentScriptResult(raw any) (scriptResult, error) {
	var res scriptResult
	jsonData, err := json.Marshal(raw)
	if err != nil {
		return res, fmt.Errorf("marshal script result: %w", err)
	}
	if err := json.Unmarshal(jsonData, &res); err != nil {
		return res, fmt.Errorf("unmarshal script result: %w", err)
	}
	if res.Choice == "" {
		return res, fmt.Errorf("script result missing required field 'choice' or empty: %s", jsonData)
	}
	return res, nil
}

// logRecoveryWriteErr logs failures of the best-effort agent_errored
// recovery write. The workflow propagates the primary error to Temporal
// regardless; this log gives operators a signal when the recovery write
// itself fails and the row stays in agent_running. AcquireAgentLock's
// same-RunID reclaim recovers it on retry within the same execution.
func logRecoveryWriteErr(ctx workflow.Context, writeErr error, failureID int64, primary string) {
	if writeErr == nil {
		return
	}
	workflow.GetLogger(ctx).Error("screentest.agent_classification.recovery_write_failed",
		"failure_id", failureID,
		"primary_error", primary,
		"recovery_error", writeErr.Error())
}

// classifyAgentOutcome maps (scriptErr, scriptResult) to a terminal state +
// lowercased category. Precedence: scriptErr > Choice=="ERROR" >
// MaxIterationsReached > Choice=="UNKNOWN" > off-set Choice > valid Choice.
// Choice=="ERROR" is agent.execute()'s sentinel for an internal child-workflow
// failure that the script forwards with err=nil — the runner has to
// disambiguate it from a real classification.
func classifyAgentOutcome(scriptErr error, res scriptResult) (state, category string) {
	if scriptErr != nil {
		return results.ClassificationStateAgentErrored, ""
	}
	if res.Choice == "ERROR" {
		return results.ClassificationStateAgentErrored, ""
	}
	if res.MaxIterationsReached {
		return results.ClassificationStateAgentCapped, ""
	}
	if res.Choice == "UNKNOWN" {
		return results.ClassificationStateUnclassifiable, ""
	}
	// Defense-in-depth: agent.execute()'s choices kwarg enforces the
	// canonical category set on the LLM side, but a script-side drift or
	// unexpected runtime path could leak through. An off-set choice
	// routes to agent_errored so the row stays consistent with the
	// classification taxonomy.
	if !IsValidClassificationCategory(res.Choice) {
		return results.ClassificationStateAgentErrored, ""
	}
	return results.ClassificationStateAgentClassified, strings.ToLower(res.Choice)
}

// acquireAgentLock is the activity shim around
// FailureClassificationStore.AcquireAgentLock. RunID validation is
// defense-in-depth — the current dispatcher always supplies a non-empty
// RunID — but the check stays so a future direct caller gets
// NonRetryableApplicationError instead of a retryable wrapped error.
func (sta *screentestActivities) acquireAgentLock(ctx context.Context, args acquireAgentLockArgs) (*acquireAgentLockResult, error) {
	if args.FailureID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid failure_id: %d", args.FailureID),
			"InvalidArgument", nil)
	}
	if args.RunID == "" {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid run_id for failure %d", args.FailureID),
			"InvalidArgument", nil)
	}
	acquired, recovered, err := sta.module.classificationStore.AcquireAgentLock(ctx, args.FailureID, args.RunID)
	if err != nil {
		return nil, err
	}
	return &acquireAgentLockResult{Acquired: acquired, Recovered: recovered}, nil
}

// writeAgentClassification is the thin activity shim around
// FailureClassificationStore.WriteAgentClassification. Activity args reuse
// the store args type directly — the activity boundary adds input validation
// and propagates store errors unchanged, so a parallel arg type would only
// duplicate the contract without adding context.
func (sta *screentestActivities) writeAgentClassification(ctx context.Context, args WriteAgentClassificationArgs) (*writeAgentClassificationResult, error) {
	if args.FailureID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid failure_id: %d", args.FailureID),
			"InvalidArgument", nil)
	}
	if err := sta.module.classificationStore.WriteAgentClassification(ctx, args); err != nil {
		return nil, err
	}
	return &writeAgentClassificationResult{}, nil
}

// writeAgentClassificationMetrics persists one row in
// screentest_classification_metrics. First-write wins on Temporal
// retry via the partial UNIQUE index.
func (sta *screentestActivities) writeAgentClassificationMetrics(ctx context.Context, args WriteAgentClassificationMetricsArgs) (*writeAgentClassificationMetricsResult, error) {
	if args.FailureID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid failure_id: %d", args.FailureID),
			"InvalidArgument", nil)
	}
	if args.SummaryID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid summary_id: %d", args.SummaryID),
			"InvalidArgument", nil)
	}
	if err := sta.module.classificationStore.WriteAgentClassificationMetrics(ctx, args); err != nil {
		return nil, err
	}
	return &writeAgentClassificationMetricsResult{}, nil
}

// recordAgentClassificationMetrics emits the per-invocation OTEL series for a
// completed classification. Guarded against Temporal replay double-counting; the
// recorders are nil-safe.
func (m *Module) recordAgentClassificationMetrics(ctx workflow.Context, state, category string, mode AgentClassificationMode, durationSeconds float64, sres scriptResult) {
	if workflow.IsReplaying(ctx) {
		return
	}
	// Label matches stored casing so dashboards see one vocabulary from both paths.
	m.metrics.recordAgentClassificationOutcome(state, normalizeCategory(category), mode)
	m.metrics.recordAgentClassificationDuration(durationSeconds, mode)
	m.metrics.recordAgentClassificationIterations(sres.IterationsToChoice, mode)
	m.metrics.recordAgentClassificationTokens(sres.TokensInput, sres.TokensOutput, mode)
}

// recordAgentClassificationOutcomeGuarded emits the outcome counter (always) and,
// when recordDuration is set, the duration histogram — for the early-exit paths
// that have no script result: the already-claimed fast return (outcome only) and
// the agent_errored error paths (outcome + duration). Guarded against replay.
func (m *Module) recordAgentClassificationOutcomeGuarded(ctx workflow.Context, state string, mode AgentClassificationMode, recordDuration bool, durationSeconds float64) {
	if workflow.IsReplaying(ctx) {
		return
	}
	m.metrics.recordAgentClassificationOutcome(state, "", mode)
	if recordDuration {
		m.metrics.recordAgentClassificationDuration(durationSeconds, mode)
	}
}

// RunAgentClassificationWorkflow classifies one screen-test failure via the
// per-failure agent. Acquires the classification-row lock, loads details,
// dispatches the Starlark script as a child workflow, queries its structured
// return, maps to a terminal state, writes state + parent failure_category,
// and records per-invocation cost + OTEL observations.
//
// RunID for the agent_running lock is captured from this execution, not
// propagated through args. A future fan-out parent must not plumb a parent
// RunID — same-RunID reclaim depends on the child execution's RunID being
// the claim owner.
//
// Mode plumbs into agent.execute()'s debug_metadata so /system/agents can
// filter shadow runs; shadow-mode DB writes live in the separate shadow-hook
// design.
func (m *Module) RunAgentClassificationWorkflow(ctx workflow.Context, args RunAgentClassificationWorkflowArgs) (*RunAgentClassificationWorkflowResult, error) {
	if args.FailureID <= 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid failure_id: %d", args.FailureID),
			"InvalidArgument", nil)
	}
	mode := args.Mode
	if mode == "" {
		mode = AgentClassificationModeProduction
	}

	// A regex_matched row can't take the agent_running lock, so shadow mode runs
	// a separate lock-free path.
	if mode == AgentClassificationModeShadow {
		return m.runShadowClassification(ctx, args.FailureID)
	}

	start := workflow.Now(ctx)

	// Claim. Store already wraps the error — don't double-wrap. No GetVersion
	// gate covers the activity arg-shape addition and the new recovery branch
	// below: both shipped before any production caller existed, so no in-flight
	// replay history spans them.
	runID := workflow.GetInfo(ctx).WorkflowExecution.RunID
	lockRes, lockErr := m.acquireAgentLockFn(ctx, acquireAgentLockArgs{FailureID: args.FailureID, RunID: runID}).Get(ctx)
	if lockErr != nil {
		return nil, lockErr
	}
	if lockRes == nil || !lockRes.Acquired {
		m.recordAgentClassificationOutcomeGuarded(ctx, agentAlreadyClaimedState, mode, false, 0)
		return &RunAgentClassificationWorkflowResult{State: agentAlreadyClaimedState}, nil
	}
	if lockRes.Recovered {
		// updated_at trigger doesn't bump on no-op state transitions, so
		// the counter + log here are the only operator-visible signals.
		if !workflow.IsReplaying(ctx) {
			m.metrics.recordAgentClassificationRecovery()
		}
		workflow.GetLogger(ctx).Info("screentest.agent_classification.orphan_recovered",
			"failure_id", args.FailureID,
			"run_id", runID)
	}

	// Load failure details. On error, drive the classification row to agent_errored
	// before propagating so the row does not get stranded in agent_running.
	details, detailsErr := m.getFailureDetailsFn(ctx, getFailureDetailsArgs{FailureID: args.FailureID}).Get(ctx)
	if detailsErr != nil {
		_, recErr := m.writeAgentClassificationFn(ctx, WriteAgentClassificationArgs{
			FailureID: args.FailureID, State: results.ClassificationStateAgentErrored,
		}).Get(ctx)
		logRecoveryWriteErr(ctx, recErr, args.FailureID, "getFailureDetails")
		m.recordAgentClassificationOutcomeGuarded(ctx, results.ClassificationStateAgentErrored, mode, true, workflow.Now(ctx).Sub(start).Seconds())
		return nil, fmt.Errorf("getFailureDetails for failure %d: %w", args.FailureID, detailsErr)
	}
	if details == nil {
		_, recErr := m.writeAgentClassificationFn(ctx, WriteAgentClassificationArgs{
			FailureID: args.FailureID, State: results.ClassificationStateAgentErrored,
		}).Get(ctx)
		logRecoveryWriteErr(ctx, recErr, args.FailureID, "getFailureDetails returned nil")
		m.recordAgentClassificationOutcomeGuarded(ctx, results.ClassificationStateAgentErrored, mode, true, workflow.Now(ctx).Sub(start).Seconds())
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("getFailureDetails returned nil for failure %d", args.FailureID),
			"NotFound", nil)
	}

	// test_step is nullable; collapse nil to "" so the dispatched arg is a
	// string — a bare *string in the Args map panics scriptrt's conversion.
	testStep := ""
	if details.TestStep != nil {
		testStep = *details.TestStep
	}

	// Dispatch the Starlark script as a child workflow. The wfOps helper
	// handles script loading, scriptrt.Args preparation, validation, and the
	// ExecuteChildWorkflow call against ScriptWorkflowName under the hood.
	scriptReq := core.WorkflowExecutionRequest{
		ScriptName:   AgentClassificationScriptName,
		WorkflowName: AgentClassificationFunctionName,
		TaskQueue:    m.Worker.TaskQueue(),
		Args: map[string]any{
			"failure_id":    details.FailureID,
			"test_name":     details.TestName,
			"test_step":     testStep,
			"error_message": details.ErrorMessage,
			"hostname":      details.Hostname,
			"lookback_days": agentClassificationDefaultLookbackDays,
			"mode":          mode,
		},
	}
	childRes, dispatchErr := m.wfOps.ExecuteChildWorkflow(ctx, scriptReq)
	if dispatchErr != nil {
		_, recErr := m.writeAgentClassificationFn(ctx, WriteAgentClassificationArgs{
			FailureID: args.FailureID, State: results.ClassificationStateAgentErrored,
		}).Get(ctx)
		logRecoveryWriteErr(ctx, recErr, args.FailureID, "ExecuteChildWorkflow")
		m.recordAgentClassificationOutcomeGuarded(ctx, results.ClassificationStateAgentErrored, mode, true, workflow.Now(ctx).Sub(start).Seconds())
		return nil, fmt.Errorf("dispatch agent classification script for failure %d: %w", args.FailureID, dispatchErr)
	}

	sres, scriptErr := m.awaitAndDecodeScript(ctx, childRes, args.FailureID)

	// Map outcome to terminal state.
	terminalState, category := classifyAgentOutcome(scriptErr, sres)

	// Surface Go-side script errors so they are discoverable in workflow
	// logs (for ops) and propagated in the Result (for the fan-out
	// aggregator's per-cause bucketing). The script's "ERROR" sentinel
	// path leaves scriptErr nil and is intentionally excluded here.
	var scriptErrMsg string
	if scriptErr != nil {
		scriptErrMsg = scriptErr.Error()
		workflow.GetLogger(ctx).Warn("screentest.agent_classification.script_error",
			"failure_id", args.FailureID,
			"terminal_state", terminalState,
			"error", scriptErrMsg)
	}

	// Write terminal classification state + parent failure_category. The
	// classifications.confidence column is intentionally left NULL on
	// agent rows: the categorical agent does not emit a probability and
	// the runtime does not expose token logprobs, so there is no honest
	// value to write. The existing operator UI handles NULL gracefully
	// (display "—"). The regex path independently populates confidence
	// with rule weights via WriteRegexClassification.
	if _, werr := m.writeAgentClassificationFn(ctx, WriteAgentClassificationArgs{
		FailureID:   args.FailureID,
		State:       terminalState,
		Category:    category,
		Description: sres.Description,
	}).Get(ctx); werr != nil {
		// Even though the terminal-state DB write failed, the agent's
		// classification attempt itself completed. Record the outcome so
		// the OTEL counter does not miss this invocation; on Temporal
		// retry the row is still at agent_running (not regex_unmatched),
		// so the retry would record only already_claimed and the original
		// outcome would be lost from the counter. Aligns with the
		// early-error metric-recording in the dispatch / details paths.
		m.recordAgentClassificationMetrics(ctx, terminalState, category, mode, workflow.Now(ctx).Sub(start).Seconds(), sres)
		return nil, fmt.Errorf("writeAgentClassification for failure %d: %w", args.FailureID, werr)
	}

	// Record per-invocation metrics. Failures here are non-fatal — the
	// classification has already been written; a missing metric row is a
	// dashboard gap, not a correctness defect. Log the write error so
	// operators can spot the gap.
	duration := workflow.Now(ctx).Sub(start)
	if _, merr := m.writeAgentClassificationMetricsFn(ctx, WriteAgentClassificationMetricsArgs{
		FailureID:    args.FailureID,
		SummaryID:    details.SummaryID,
		Iterations:   sres.IterationsToChoice,
		DurationMs:   duration.Milliseconds(),
		TokensInput:  sres.TokensInput,
		TokensOutput: sres.TokensOutput,
		ModelName:    sres.Model,
		EffortLevel:  sres.EffortLevel,
		AgentLabel:   sres.AgentLabel,
	}).Get(ctx); merr != nil {
		// Metrics write is best-effort: a missing row is a dashboard gap, not
		// a correctness defect, and the canonical workflow-body convention
		// for non-fatal secondary writes is Warn (see phase_runner_workflow_default's
		// checkpoint-write failures).
		workflow.GetLogger(ctx).Warn("screentest.agent_classification.metrics_write_failed",
			"failure_id", args.FailureID,
			"error", merr.Error())
	}
	m.recordAgentClassificationMetrics(ctx, terminalState, category, mode, duration.Seconds(), sres)

	return &RunAgentClassificationWorkflowResult{
		Category:             category,
		State:                terminalState,
		IterationsToChoice:   sres.IterationsToChoice,
		MaxIterationsReached: sres.MaxIterationsReached,
		Error:                scriptErrMsg,
		Description:          sres.Description,
	}, nil
}

// awaitAndDecodeScript waits for the script child, queries its structured return,
// and decodes it. The query runs only when the child succeeded: the runtime
// registers the result handler only on the entrypoint's err==nil path, so querying
// a failed entrypoint would fail with UnknownQueryType. Returns the first error
// (child / query / decode) for the caller to map via classifyAgentOutcome. No DB
// writes — shared by the production and shadow paths.
func (m *Module) awaitAndDecodeScript(ctx workflow.Context, childRes *core.ChildWorkflowResult, failureID int64) (scriptResult, error) {
	if scriptErr := childRes.Future.Get(ctx, nil); scriptErr != nil {
		return scriptResult{}, scriptErr
	}
	queryRaw, queryErr := m.wfOps.QueryWorkflowResult(
		ctx, childRes.WorkflowID, childRes.RunID, AgentClassificationFunctionName, scriptrt.WorkFlowQueryName, true,
	)
	if queryErr != nil {
		return scriptResult{}, fmt.Errorf("query agent classification result for failure %d: %w", failureID, queryErr)
	}
	decoded, decodeErr := decodeAgentScriptResult(queryRaw)
	if decodeErr != nil {
		return scriptResult{}, fmt.Errorf("decode agent classification result for failure %d: %w", failureID, decodeErr)
	}
	return decoded, nil
}
