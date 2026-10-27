// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"fmt"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
)

// runShadowClassification classifies a regex-won failure for accuracy comparison.
// It takes no lock (a regex_matched row can't be agent_running-locked) and never
// writes the live classification — only shadow_agent_category, and only when the
// agent reached a concrete category. It still records the token cost so the
// fan-out budget accounts for shadow spend (matched/unmatched are disjoint per
// summary, so no metrics-row collision with the production path).
func (m *Module) runShadowClassification(ctx workflow.Context, failureID int64) (*RunAgentClassificationWorkflowResult, error) {
	start := workflow.Now(ctx)

	details, detailsErr := m.getFailureDetailsFn(ctx, getFailureDetailsArgs{FailureID: failureID}).Get(ctx)
	if detailsErr != nil {
		return nil, fmt.Errorf("get failure details for failure %d: %w", failureID, detailsErr)
	}
	if details == nil {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("failure details returned nil for failure %d", failureID),
			"NotFound", nil)
	}

	// test_step is nullable; collapse nil to "" so the dispatched arg is a
	// string — a bare *string in the Args map panics scriptrt's conversion.
	testStep := ""
	if details.TestStep != nil {
		testStep = *details.TestStep
	}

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
			"mode":          AgentClassificationModeShadow,
		},
	}
	childRes, dispatchErr := m.wfOps.ExecuteChildWorkflow(ctx, scriptReq)
	if dispatchErr != nil {
		return nil, fmt.Errorf("dispatch agent classification script for failure %d: %w", failureID, dispatchErr)
	}

	sres, scriptErr := m.awaitAndDecodeScript(ctx, childRes, failureID)
	terminalState, category := classifyAgentOutcome(scriptErr, sres)

	var scriptErrMsg string
	if scriptErr != nil {
		scriptErrMsg = scriptErr.Error()
		workflow.GetLogger(ctx).Warn("screentest.agent_classification.shadow_script_error",
			"failure_id", failureID,
			"terminal_state", terminalState,
			"error", scriptErrMsg)
	}

	// Shadow only annotates the row when the agent produced a concrete
	// classification — agent_errored / agent_capped / unclassifiable carry no
	// category to compare against the regex winner. Best-effort: a failed
	// shadow write is an audit gap, not a correctness defect (the live
	// classification is the regex one, untouched), so it does not fail the run.
	if terminalState == results.ClassificationStateAgentClassified {
		if _, werr := m.writeShadowClassificationFn(ctx, writeShadowClassificationArgs{
			FailureID: failureID,
			Category:  category,
			Reasoning: sres.Description,
		}).Get(ctx); werr != nil {
			workflow.GetLogger(ctx).Warn("screentest.agent_classification.shadow_write_failed",
				"failure_id", failureID,
				"error", werr.Error())
		}
	}

	// Record cost so the fan-out's per-run token budget sees shadow spend.
	// Best-effort like the production metrics write: a sustained write failure
	// undercounts the budget by this row's tokens, but transient failures are
	// covered by the activity retry policy and a sustained DB outage would also
	// fail the budget read itself. The full entry-time idempotency guard (so a
	// workflow retry can't re-pay the LLM) is deferred to the dispatcher cycle,
	// where the retry policy that triggers it is defined.
	duration := workflow.Now(ctx).Sub(start)
	if _, merr := m.writeAgentClassificationMetricsFn(ctx, WriteAgentClassificationMetricsArgs{
		FailureID:    failureID,
		SummaryID:    details.SummaryID,
		Iterations:   sres.IterationsToChoice,
		DurationMs:   duration.Milliseconds(),
		TokensInput:  sres.TokensInput,
		TokensOutput: sres.TokensOutput,
		ModelName:    sres.Model,
		EffortLevel:  sres.EffortLevel,
		AgentLabel:   sres.AgentLabel,
	}).Get(ctx); merr != nil {
		workflow.GetLogger(ctx).Warn("screentest.agent_classification.shadow_metrics_write_failed",
			"failure_id", failureID,
			"error", merr.Error())
	}
	m.recordAgentClassificationMetrics(ctx, terminalState, category, AgentClassificationModeShadow, duration.Seconds(), sres)

	return &RunAgentClassificationWorkflowResult{
		Category:             category,
		State:                terminalState,
		IterationsToChoice:   sres.IterationsToChoice,
		MaxIterationsReached: sres.MaxIterationsReached,
		Error:                scriptErrMsg,
		Description:          sres.Description,
	}, nil
}
