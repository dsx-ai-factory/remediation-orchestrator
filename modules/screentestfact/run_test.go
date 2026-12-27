// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

func TestRunScreenTest(t *testing.T) {
	for _, tc := range []struct {
		name               string
		outcome            any
		createErr          error
		startErr           error
		childErr           error
		queryErr           error
		runningErr         error
		finalErr           error
		cancel             bool
		cancelDuringCreate bool
		wantStatus         RunStatus
		wantError          string
	}{
		{name: "opaque outcome", outcome: map[string]any{"diagnostic": "check finished", "nodes": []any{"node-001"}}, wantStatus: RunStatusCompleted},
		{name: "false outcome", outcome: false, wantStatus: RunStatusCompleted},
		{name: "nil outcome", wantStatus: RunStatusCompleted},
		{name: "None without a query", queryErr: temporal.NewNonRetryableApplicationError("query not registered", "UnknownQueryType", nil), wantStatus: RunStatusCompleted},
		{name: "run creation failed", createErr: errors.New("run unavailable"), wantError: "run unavailable"},
		{name: "canceled before run creation returns", cancelDuringCreate: true, wantStatus: RunStatusCanceled},
		{name: "start failed", startErr: errors.New("unable to start test"), wantStatus: RunStatusFailed, wantError: "unable to start test"},
		{name: "child failed", childErr: errors.New("test did not execute"), wantStatus: RunStatusFailed, wantError: "test did not execute"},
		{name: "child canceled", childErr: temporal.NewCanceledError(), wantStatus: RunStatusCanceled},
		{name: "query failed", queryErr: errors.New("outcome unavailable"), wantStatus: RunStatusFailed, wantError: "outcome unavailable"},
		{name: "running update canceled", runningErr: temporal.NewCanceledError(), wantStatus: RunStatusCanceled},
		{name: "canceled", cancel: true, wantStatus: RunStatusCanceled},
		{name: "terminal save failed", finalErr: errors.New("save unavailable"), wantStatus: RunStatusCompleted, wantError: "save unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := uuid.NewString()
			const wrapperID = "screen-test-wrapper"
			const childID = wrapperID + "-test"
			scriptID := uuid.New()
			options := screenTestLaunchOptions{
				ScriptName:   "verify.star",
				ScriptID:     &scriptID,
				WorkflowName: "check_nodes",
				LaunchArgs:   map[string]any{"nodes": []any{"node-001"}, "verbose": false},
			}
			if tc.name == "nil outcome" {
				options.LaunchArgs = nil
			}
			launchOptions := options
			launchOptions.ScriptID = nil
			callback := callbackExecution{WorkflowID: "fact-callback", RunID: "fact-callback-run"}
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: wrapperID})
			const createActivity = "create_screen_test_run"
			const loadActivity = "load_screen_test_run"
			const updateActivity = "update_screen_test_run"
			m := &Module{
				worker: workertest.NewRecordingWorker(),
				createScreenTestRunActivityFn: temporalutil.NewExecuteActivityFunc[createScreenTestRunArgs, struct{}](
					ModuleName, createActivity, nil, temporalutil.DefaultFastTimeout),
				loadScreenTestRunActivityFn: temporalutil.NewExecuteActivityFunc[loadScreenTestRunArgs, screenTestLaunchOptions](
					ModuleName, loadActivity, nil, temporalutil.DefaultFastTimeout),
				updateScreenTestRunActivityFn: temporalutil.NewExecuteActivityFunc[RunState, struct{}](
					ModuleName, updateActivity, nil, temporalutil.DefaultFastTimeout),
			}
			var steps []string
			var created createScreenTestRunArgs
			env.RegisterActivityWithOptions(func(ctx context.Context, args createScreenTestRunArgs) (*struct{}, error) {
				steps = append(steps, "create")
				created = args
				execution := activity.GetInfo(ctx).WorkflowExecution
				if args.WorkflowID != execution.ID || args.RunID != execution.RunID {
					return nil, temporal.NewNonRetryableApplicationError("run creation must use the tracking workflow execution", "InvalidRunExecution", nil)
				}
				if tc.createErr != nil {
					return nil, temporal.NewNonRetryableApplicationError(tc.createErr.Error(), "CreateFailed", tc.createErr)
				}
				if tc.cancelDuringCreate {
					env.CancelWorkflow()
				}
				return &struct{}{}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + createActivity})
			var loaded loadScreenTestRunArgs
			env.RegisterActivityWithOptions(func(_ context.Context, args loadScreenTestRunArgs) (*screenTestLaunchOptions, error) {
				steps = append(steps, "load")
				loaded = args
				return &options, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + loadActivity})
			var states []RunState
			env.RegisterActivityWithOptions(func(_ context.Context, state RunState) (*struct{}, error) {
				states = append(states, state)
				if tc.cancel && state.Status == RunStatusRunning {
					env.CancelWorkflow()
				}
				if state.Status == RunStatusRunning && tc.runningErr != nil {
					return nil, tc.runningErr
				}
				if state.Status != RunStatusRunning && tc.finalErr != nil {
					return nil, temporal.NewNonRetryableApplicationError(tc.finalErr.Error(), "SaveFailed", tc.finalErr)
				}
				return &struct{}{}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + updateActivity})
			childWorkflow := func(ctx workflow.Context) error {
				if tc.cancel {
					return workflow.Await(ctx, func() bool { return false })
				}
				return tc.childErr
			}
			env.RegisterWorkflow(childWorkflow)
			var starts []core.WorkflowExecutionRequest
			m.executeChildWorkflow = func(ctx workflow.Context, req core.WorkflowExecutionRequest) (*core.ChildWorkflowResult, error) {
				steps = append(steps, "start")
				starts = append(starts, req)
				if tc.startErr != nil {
					return nil, tc.startErr
				}
				var opts core.ExecuteWorkflowOptions
				for _, option := range req.Options {
					option(&opts)
				}
				if !opts.AuthoritativeWorkflowID || opts.ParentClosePolicy != enums.PARENT_CLOSE_POLICY_REQUEST_CANCEL {
					return nil, fmt.Errorf("unexpected child options: %+v", opts)
				}
				childCtx := workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{
					WorkflowID: req.WorkflowID, ParentClosePolicy: opts.ParentClosePolicy,
				})
				future := workflow.ExecuteChildWorkflow(childCtx, childWorkflow)
				var execution workflow.Execution
				if err := future.GetChildWorkflowExecution().Get(ctx, &execution); err != nil {
					return nil, err
				}
				return &core.ChildWorkflowResult{Future: future, WorkflowID: execution.ID, RunID: execution.RunID}, nil
			}
			m.queryWorkflowResult = func(_ workflow.Context, workflowID, runID, workflowName, queryName string, failUnknown bool) (any, error) {
				if workflowID != childID || runID == "" || workflowName != options.WorkflowName || queryName != scriptrt.WorkFlowQueryName || !failUnknown {
					return nil, fmt.Errorf("unexpected result query for %s/%s", workflowID, runID)
				}
				return tc.outcome, tc.queryErr
			}

			env.ExecuteWorkflow(m.runScreenTest, runScreenTestArgs{ID: id, Context: callback, Options: launchOptions})
			err := env.GetWorkflowError()
			switch {
			case tc.wantStatus == RunStatusCanceled:
				if !temporal.IsCanceledError(err) {
					t.Fatalf("workflow error = %v, want cancellation", err)
				}
			case tc.wantError != "":
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("workflow error = %v, want %q", err, tc.wantError)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				var result RunResult
				if err := env.GetWorkflowResult(&result); err != nil || !reflect.DeepEqual(result.Outcome, tc.outcome) {
					t.Fatalf("workflow result = %+v, %v, want %v", result, err, tc.outcome)
				}
			}
			if created.ID != id || created.Context != callback || created.WorkflowID != wrapperID || created.RunID == "" ||
				!reflect.DeepEqual(created.Options, launchOptions) {
				t.Fatalf("run creation = %+v, want tracking execution, callback %+v and launch options %+v", created, callback, launchOptions)
			}
			if tc.createErr != nil {
				if !reflect.DeepEqual(steps, []string{"create"}) || len(starts) != 0 || len(states) != 0 {
					t.Fatalf("failed run creation continued: steps = %v, starts = %d, states = %+v", steps, len(starts), states)
				}
				return
			}
			if tc.cancelDuringCreate {
				if !reflect.DeepEqual(steps, []string{"create"}) || len(starts) != 0 || len(states) != 1 {
					t.Fatalf("canceled creation must only finalize its run: steps = %v, starts = %d, states = %+v", steps, len(starts), states)
				}
				final := states[0]
				if final.Status != RunStatusCanceled || final.ID != id || final.WorkflowID != wrapperID || final.RunID != created.RunID || final.Error == "" {
					t.Fatalf("canceled creation left invalid final state: %+v", final)
				}
				return
			}
			if !reflect.DeepEqual(steps, []string{"create", "load", "start"}) || loaded.RunID != created.RunID {
				t.Fatalf("run execution order = %v, create = %+v, load = %+v", steps, created, loaded)
			}
			if loaded.ID != id || loaded.WorkflowID != wrapperID || loaded.RunID == "" || loaded.StartedAt.IsZero() {
				t.Fatalf("run load = %+v, want wrapper identity and start time", loaded)
			}
			if len(starts) != 1 {
				t.Fatalf("child starts = %d, want one", len(starts))
			}
			start := starts[0]
			if start.WorkflowID != childID || start.TaskQueue != m.worker.TaskQueue() || start.ScriptName != options.ScriptName ||
				start.ScriptID == nil || *start.ScriptID != scriptID || start.WorkflowName != options.WorkflowName || !reflect.DeepEqual(start.Args, options.LaunchArgs) {
				t.Fatalf("child start = %+v, want saved script and arguments with workflow ID %s", start, childID)
			}
			wantStates := 2
			if tc.startErr != nil {
				wantStates = 1
			}
			if len(states) != wantStates {
				t.Fatalf("saved states = %+v, want %d", states, wantStates)
			}
			final := states[len(states)-1]
			if final.Status != tc.wantStatus || final.ID != id || final.WorkflowID != wrapperID || final.RunID != loaded.RunID ||
				final.ScriptID == nil || *final.ScriptID != scriptID || !final.StartedAt.Equal(loaded.StartedAt) || !reflect.DeepEqual(final.Outcome, tc.outcome) {
				t.Fatalf("final state = %+v, want %s with wrapper identity and outcome %v", final, tc.wantStatus, tc.outcome)
			}
			if wantStates == 2 && (states[0].Status != RunStatusRunning || states[0].ID != id || final.TestWorkflowID != childID || final.TestRunID == "" ||
				states[0].TestWorkflowID != final.TestWorkflowID || states[0].TestRunID != final.TestRunID) {
				t.Fatalf("saved states = %+v, want running and final state with identical child IDs", states)
			}
			if tc.wantStatus == RunStatusCompleted && final.Error != "" || tc.wantStatus != RunStatusCompleted && final.Error == "" {
				t.Fatalf("final error = %q does not match status %s", final.Error, tc.wantStatus)
			}
		})
	}
}
