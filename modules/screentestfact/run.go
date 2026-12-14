// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
	"errors"
	"fmt"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

// RunWorkflowName is the registered name of the workflow that runs a screen test.
const RunWorkflowName = ModuleName + "/run_screen_test"

type runScreenTestArgs struct {
	ID      string
	Context callbackExecution
	Options screenTestLaunchOptions
}

// runScreenTest creates its run record, then executes the selected script as a child
// and records the test's execution and outcome through activities.
func (m *Module) runScreenTest(ctx workflow.Context, args runScreenTestArgs) (_ *RunResult, err error) {
	execution := workflow.GetInfo(ctx).WorkflowExecution
	state := RunState{
		ID:         args.ID,
		WorkflowID: execution.ID,
		RunID:      execution.RunID,
		StartedAt:  workflow.Now(ctx),
	}
	// Finish saving the run before handling cancellation so a committed row can be finalized.
	createCtx, _ := workflow.NewDisconnectedContext(ctx)
	if _, err = m.createScreenTestRunActivityFn(createCtx, createScreenTestRunArgs{
		ID: state.ID, Context: args.Context, WorkflowID: state.WorkflowID, RunID: state.RunID, Options: args.Options,
	}).Get(createCtx); err != nil {
		return nil, fmt.Errorf("create screen test run: %w", err)
	}
	defer func() {
		if canceled := ctx.Err(); canceled != nil {
			err = canceled
		}
		switch {
		case temporal.IsCanceledError(err):
			state.Status = RunStatusCanceled
		case err != nil:
			state.Status = RunStatusFailed
		default:
			state.Status = RunStatusCompleted
		}
		if err != nil {
			state.Error = err.Error()
		}
		finishCtx, _ := workflow.NewDisconnectedContext(ctx)
		_, saveErr := m.updateScreenTestRunActivityFn(finishCtx, state,
			temporalutil.WithActivityMaximumAttempts(3), temporalutil.WithActivityScheduleToCloseTimeout(time.Minute)).Get(finishCtx)
		if saveErr != nil {
			err = errors.Join(err, fmt.Errorf("save final screen test state: %w", saveErr))
		}
	}()

	if err = ctx.Err(); err != nil {
		return nil, err
	}

	options, err := m.loadScreenTestRunActivityFn(ctx, loadScreenTestRunArgs{
		ID:         state.ID,
		WorkflowID: state.WorkflowID,
		RunID:      state.RunID,
		StartedAt:  state.StartedAt,
	}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("load screen test run: %w", err)
	}
	state.ScriptID = options.ScriptID
	child, err := m.executeChildWorkflow(ctx, core.WorkflowExecutionRequest{
		TaskQueue:    m.worker.TaskQueue(),
		ScriptName:   options.ScriptName,
		ScriptID:     options.ScriptID,
		WorkflowName: options.WorkflowName,
		WorkflowID:   ClampWorkflowID(state.WorkflowID+"-test", MaxWorkflowIDLength),
		Args:         options.LaunchArgs,
		Options: []core.ExecuteWorkflowOption{
			core.WithAuthoritativeWorkflowID(),
			core.WithParentClosePolicy(enums.PARENT_CLOSE_POLICY_REQUEST_CANCEL),
			core.WithCreatedBy(options.RequestedBy),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("start screen test workflow: %w", err)
	}
	state.TestWorkflowID = child.WorkflowID
	state.TestRunID = child.RunID
	state.Status = RunStatusRunning
	if _, err = m.updateScreenTestRunActivityFn(ctx, state).Get(ctx); err != nil {
		return nil, fmt.Errorf("save running screen test state: %w", err)
	}
	if err = child.Future.Get(ctx, nil); err != nil {
		return nil, fmt.Errorf("run screen test workflow: %w", err)
	}
	outcome, err := m.queryWorkflowResult(ctx, child.WorkflowID, child.RunID, options.WorkflowName, scriptrt.WorkFlowQueryName, true)
	if err != nil {
		// Script workflows that return None do not register a result query.
		var appErr *temporal.ApplicationError
		if !errors.As(err, &appErr) || appErr.Type() != "UnknownQueryType" {
			return nil, fmt.Errorf("read screen test outcome: %w", err)
		}
		outcome = nil
	}
	state.Outcome = outcome
	return &RunResult{Outcome: outcome}, nil
}
