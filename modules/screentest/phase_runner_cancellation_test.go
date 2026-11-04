// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func TestPhaseRunnerWorkflowCancellationDuringDispatchUploadDoesNotStartValidator(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	m, state := configurePhaseUploadTestModule(t, env, ValidatorResult{Result: true})
	poster := &publicationTestPoster{}
	configurePublicationTestModule(t, env, m, poster)
	canceledDuringUpload := false
	env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
		if info.ActivityType.Name == "screentest/publish_dispatch" {
			canceledDuringUpload = true
			env.CancelWorkflow()
		}
	})
	env.ExecuteWorkflow(func(ctx workflow.Context) (PhaseRunResult, error) {
		return PhaseRunnerWorkflow_v1(ctx, m, phaseUploadTestInput(t))
	})
	if err := env.GetWorkflowError(); !canceledDuringUpload || !temporal.IsCanceledError(err) {
		t.Fatalf("phase error = %v, want cancellation", err)
	}
	if state.childStarts != 0 || len(state.checkpoints) != 0 || len(state.validation) != 1 {
		t.Fatalf("canceled preflight reached execution: children=%d, checkpoints=%d, validations=%d", state.childStarts, len(state.checkpoints), len(state.validation))
	}
}

func TestPhaseRunnerBatchCheckpointCancellation(t *testing.T) {
	for _, test := range []struct {
		name           string
		cancelWorkflow bool
		checkpointErr  error
		ordinary       bool
		legacy         bool
	}{
		{name: "dispatch workflow cancellation", cancelWorkflow: true},
		{name: "dispatch activity cancellation", checkpointErr: temporal.NewCanceledError("checkpoint canceled")},
		{name: "ordinary workflow cancellation", cancelWorkflow: true, ordinary: true},
		{name: "legacy dispatch workflow cancellation", cancelWorkflow: true, legacy: true},
		{name: "dispatch checkpoint failure", checkpointErr: temporal.NewNonRetryableApplicationError("checkpoint unavailable", "CheckpointFailed", nil)},
	} {
		t.Run(test.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			m, state := configurePhaseUploadTestModule(t, env, ValidatorResult{Result: true})
			input := phaseUploadTestInput(t)
			if test.ordinary {
				input.Options.LaunchArgs = nil
				entrypoint, err := loadValidatorContractEntrypoint(t, "")
				if err != nil {
					t.Fatal(err)
				}
				ops := m.wfOps.(WorkflowOps)
				ops.GetEntrypointFn = func(workflow.Context, scriptrt.EntrypointType, string, string) (*scriptrt.Entrypoint, error) {
					return entrypoint, nil
				}
				m.wfOps = ops
			}
			if test.legacy {
				env.OnGetVersion(sharedStoreExecutionChangeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion).Once()
			}
			if test.checkpointErr != nil {
				env.OnActivity("screentest/checkpoint_group_batch", mock.Anything, mock.Anything).
					Return((*checkpointNodeGroupBatchInsertResult)(nil), test.checkpointErr).Once()
			}
			checkpointStarted := false
			env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
				if info.ActivityType.Name == "screentest/checkpoint_group_batch" {
					checkpointStarted = true
					if test.cancelWorkflow {
						env.CancelWorkflow()
					}
				}
			})
			var phaseErr error
			var contextCanceled bool
			env.ExecuteWorkflow(func(ctx workflow.Context) (PhaseRunResult, error) {
				result, err := PhaseRunnerWorkflow_v1(ctx, m, input)
				phaseErr, contextCanceled = err, ctx.Err() != nil
				return result, err
			})
			if !checkpointStarted || state.childStarts != 0 || len(state.checkpoints) != 0 || contextCanceled != test.cancelWorkflow {
				t.Fatalf("checkpoint did not interrupt execution: started=%t, children=%d, checkpoints=%d, canceled=%t", checkpointStarted, state.childStarts, len(state.checkpoints), contextCanceled)
			}
			wantCanceled := test.cancelWorkflow || temporal.IsCanceledError(test.checkpointErr)
			if phaseErr == nil || temporal.IsCanceledError(phaseErr) != wantCanceled || temporal.IsCanceledError(env.GetWorkflowError()) != wantCanceled {
				t.Fatalf("phase error = %v, workflow error = %v, want canceled=%t", phaseErr, env.GetWorkflowError(), wantCanceled)
			}
			if test.cancelWorkflow && (len(state.events) == 0 || state.events[len(state.events)-1].EventType != history.EventTypeCanceled) {
				t.Fatalf("workflow cancellation did not record a CANCELED phase: %+v", state.events)
			}
		})
	}
}

func TestPhaseRunnerCancellationPreservesConcurrentFailure(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	m, _ := configurePhaseUploadTestModule(t, env, ValidatorResult{Result: true})
	var cancel workflow.CancelFunc
	ops := m.wfOps.(WorkflowOps)
	ops.QueryWorkflowResultFn = func(workflow.Context, string, string, string, string, bool) (any, error) {
		cancel()
		return nil, temporal.NewNonRetryableApplicationError("validator result lookup failed", "QueryFailed", nil)
	}
	m.wfOps = ops
	var phaseErr error
	var contextCanceled bool
	env.ExecuteWorkflow(func(ctx workflow.Context) (PhaseRunResult, error) {
		ctx, cancel = workflow.WithCancel(ctx)
		result, err := PhaseRunnerWorkflow_v1(ctx, m, phaseUploadTestInput(t))
		phaseErr, contextCanceled = err, ctx.Err() != nil
		return result, err
	})
	if !contextCanceled || phaseErr == nil || temporal.IsCanceledError(phaseErr) || !strings.Contains(phaseErr.Error(), "validator result lookup failed") {
		t.Fatalf("cancellation replaced the query failure: canceled=%t, phase error=%v", contextCanceled, phaseErr)
	}
}

func TestPhaseRunnerLateCancellationPreservesCompletedResult(t *testing.T) {
	for _, test := range []struct {
		name     string
		dispatch bool
	}{
		{name: "ordinary phase retains completed result"},
		{name: "supported dispatch retains completed result", dispatch: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			m, state := configurePhaseUploadTestModule(t, env, ValidatorResult{Result: true})
			input := phaseUploadTestInput(t)
			if !test.dispatch {
				input.Options.LaunchArgs = nil
				entrypoint, err := loadValidatorContractEntrypoint(t, "")
				if err != nil {
					t.Fatal(err)
				}
				ops := m.wfOps.(WorkflowOps)
				ops.GetEntrypointFn = func(workflow.Context, scriptrt.EntrypointType, string, string) (*scriptrt.Entrypoint, error) {
					return entrypoint, nil
				}
				m.wfOps = ops
			}
			canceledAfterResult := false
			env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, args converter.EncodedValues) {
				if info.ActivityType.Name != "screentest/batch_record_event" || canceledAfterResult {
					return
				}
				var batch history.BatchRecordEventForWorkflowArgs
				if err := args.Get(&batch); err != nil {
					t.Error(err)
					return
				}
				for _, event := range batch.Events {
					if event.Hostname != nil && *event.Hostname == "node-1" && event.EventType == history.EventTypePassed {
						canceledAfterResult = true
						env.CancelWorkflow()
						return
					}
				}
			})
			var result PhaseRunResult
			var phaseErr error
			var contextCanceled bool
			env.ExecuteWorkflow(func(ctx workflow.Context) (PhaseRunResult, error) {
				result, phaseErr = PhaseRunnerWorkflow_v1(ctx, m, input)
				contextCanceled = ctx.Err() != nil
				return result, phaseErr
			})
			if !canceledAfterResult || !contextCanceled {
				t.Fatal("cancellation did not reach the phase during its completed-node history write")
			}
			if phaseErr != nil || env.GetWorkflowError() != nil {
				t.Fatalf("completed phase changed its return behavior: phase error = %v, workflow error = %v", phaseErr, env.GetWorkflowError())
			}
			group := result.Results["group-1"]
			if group.Canceled || group.Error != "" || group.ValidatorResult == nil || !group.ValidatorResult.Result {
				t.Fatalf("late cancellation changed completed validator outcome: %+v", result)
			}
			checkpoint := state.checkpoints[len(state.checkpoints)-1]
			if checkpoint.Status != ScreenTestRunStatusCompleted || checkpoint.TestStatus != HostStatusPassed {
				t.Fatalf("late cancellation changed completed checkpoint: %+v", checkpoint)
			}
		})
	}
}
