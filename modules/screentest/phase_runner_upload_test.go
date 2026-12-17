// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/tracker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/testresultstore/routes"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

type phaseUploadTestState struct {
	contract         string
	checkpoints      []checkpointNodeGroupRunUpdateArgs
	events           []history.RecordEventArgs
	validation       []validateDispatchContractArgs
	publication      []publishDispatchArgs
	publicationError error
	childStarts      int
}

func configurePhaseUploadTestModule(t *testing.T, env *testsuite.TestWorkflowEnvironment, result ValidatorResult) (*Module, *phaseUploadTestState) {
	t.Helper()
	state := &phaseUploadTestState{contract: testDispatchDocument(t, nil)}
	entrypoint, err := loadValidatorContractEntrypoint(t, `, contract="dispatch"`)
	if err != nil {
		t.Fatal(err)
	}
	m := &Module{
		Worker: worker.NewMockWorker(),
		wfOps: WorkflowOps{
			GetEntrypointFn: func(workflow.Context, scriptrt.EntrypointType, string, string) (*scriptrt.Entrypoint, error) {
				return entrypoint, nil
			},
			ExecuteChildWorkflowFn: func(_ workflow.Context, request core.WorkflowExecutionRequest) (*core.ChildWorkflowResult, error) {
				state.childStarts++
				return &core.ChildWorkflowResult{WorkflowID: request.WorkflowID, RunID: "child-run", Future: &stubChildWorkflowFuture{}}, nil
			},
			QueryWorkflowResultFn: func(workflow.Context, string, string, string, string, bool) (any, error) {
				return result, nil
			},
		},
	}
	insert := func(context.Context, insertPhaseTemporalRunArgs) (*insertPhaseTemporalRunResult, error) {
		return &insertPhaseTemporalRunResult{}, nil
	}
	batchInsert := func(context.Context, checkpointNodeGroupBatchInsertArgs) (*checkpointNodeGroupBatchInsertResult, error) {
		return &checkpointNodeGroupBatchInsertResult{IDs: map[string]int64{"group-1": 1}}, nil
	}
	checkpoint := func(_ context.Context, args checkpointNodeGroupRunUpdateArgs) (*checkpointNodeGroupRunUpdateResult, error) {
		state.checkpoints = append(state.checkpoints, args)
		return &checkpointNodeGroupRunUpdateResult{}, nil
	}
	record := func(_ context.Context, args history.RecordEventArgs) (*history.RecordEventResult, error) {
		state.events = append(state.events, args)
		return &history.RecordEventResult{}, nil
	}
	recordBatch := func(_ context.Context, args history.BatchRecordEventForWorkflowArgs) (*history.RecordEventResult, error) {
		state.events = append(state.events, args.Events...)
		return &history.RecordEventResult{}, nil
	}
	validate := func(ctx context.Context, args validateDispatchContractArgs) (*validatedDispatch, error) {
		state.validation = append(state.validation, args)
		activities := dispatchValidationTestActivities(state.contract)
		return activities.validateDispatchContract(ctx, args)
	}
	publish := func(ctx context.Context, args publishDispatchArgs) (*struct{}, error) {
		state.publication = append(state.publication, args)
		if state.publicationError != nil {
			return nil, state.publicationError
		}
		activities := dispatchValidationTestActivities(state.contract)
		activities.publisher = m.sharedResultStore
		return activities.publishDispatch(ctx, args)
	}
	for name, fn := range map[string]any{
		"screentest/insert_phase_temporal_run":  insert,
		"screentest/checkpoint_group_batch":     batchInsert,
		"screentest/checkpoint_group":           checkpoint,
		"screentest/record_event":               record,
		"screentest/batch_record_event":         recordBatch,
		"screentest/validate_dispatch_contract": validate,
		"screentest/publish_dispatch":           publish,
	} {
		env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	timeout := temporalutil.DefaultFastTimeout
	m.insertPhaseTemporalRunFn = temporalutil.NewExecuteActivityFunc("screentest", "insert_phase_temporal_run", insert, timeout)
	m.checkpointNodeGroupBatchInsertFn = temporalutil.NewExecuteActivityFunc("screentest", "checkpoint_group_batch", batchInsert, timeout)
	m.checkpointNodeGroupRunUpdateFn = temporalutil.NewExecuteActivityFunc("screentest", "checkpoint_group", checkpoint, timeout)
	m.recordEventFn = temporalutil.NewExecuteActivityFunc("screentest", "record_event", record, timeout)
	m.batchRecordEventFn = temporalutil.NewExecuteActivityFunc[history.BatchRecordEventArgs, history.RecordEventResult]("screentest", "unused_batch", nil, timeout)
	m.batchRecordEventForWorkflowFn = temporalutil.NewExecuteActivityFunc("screentest", "batch_record_event", recordBatch, timeout)
	m.validateDispatchContractFn = temporalutil.NewExecuteActivityFunc("screentest", "validate_dispatch_contract", validate, timeout)
	m.publishDispatchFn = temporalutil.NewExecuteActivityFunc("screentest", "publish_dispatch", publish,
		temporalutil.Timeout{StartToClose: 10 * time.Second, ScheduleToClose: 30 * time.Second},
		temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{
			InitialInterval: time.Second, BackoffCoefficient: 2, MaximumInterval: 2 * time.Second, MaximumAttempts: 3,
		}))
	return m, state
}

func phaseUploadTestInput(t *testing.T) PhaseRunInput {
	t.Helper()
	return PhaseRunInput{
		ScreenTestRunID: "dispatch-run",
		Groups:          []*tracker.NodeGroup{{ID: "group-1", Nodes: []string{"node-1"}}},
		Options: ScreenTestOptions{
			EntrypointName: createEntrypointName("validate"), ScriptName: "validator.star", MaxParallelTests: 1,
			LaunchArgs:        map[string]any{sharedresultstore.DispatchContractLaunchArg: testDispatchDocument(t, nil)},
			FixedPhaseConfigs: []FixedPhaseConfig{{PhaseName: "single", PhaseType: fixedPhaseTypeSingle}},
		},
		PhaseName: "single",
	}
}

func TestPhaseRunnerHandsOffResultPublicationWithoutChangingTestVerdicts(t *testing.T) {
	for _, test := range []struct {
		name        string
		passed      bool
		uploadFails bool
	}{
		{name: "passing test", passed: true},
		{name: "passing test survives dispatch upload failure", passed: true, uploadFails: true},
		{name: "failed test"},
		{name: "failed test survives dispatch upload failure", uploadFails: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			env, logs := newPublicationTestEnvironment(t)
			validatorResult := ValidatorResult{Result: test.passed, ResultRecord: publicationTestDocuments().Record}
			if !test.passed {
				validatorResult.FailedTest = "sample-check"
				validatorResult.FailureReason = "test metric exceeded its limit"
			}
			m, state := configurePhaseUploadTestModule(t, env, validatorResult)
			poster := &publicationTestPoster{responses: map[string]httpmodule.Response{}}
			if test.uploadFails {
				poster.responses[routes.DispatchesPath] = httpmodule.Response{StatusCode: 403}
			}
			configurePublicationTestModule(t, env, m, poster)
			preparations := 0
			env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
				if info.ActivityType.Name == "screentest/prepare_dispatch_record" {
					preparations++
				}
			})
			env.ExecuteWorkflow(func(ctx workflow.Context) (PhaseRunResult, error) {
				return PhaseRunnerWorkflow_v1(ctx, m, phaseUploadTestInput(t))
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("phase workflow failed instead of returning separate outcomes: %v", err)
			}
			var result PhaseRunResult
			if err := env.GetWorkflowResult(&result); err != nil {
				t.Fatal(err)
			}
			group := result.Results["group-1"]
			if (group.Error == "") != test.passed || group.ValidatorResult == nil || group.ValidatorResult.Result != test.passed {
				t.Fatalf("validator outcome changed: %+v", group)
			}
			if len(group.NodeResults) != 0 {
				t.Fatalf("upload introduced node failures: %+v", group.NodeResults)
			}
			if warned := strings.Contains(logs.String(), `level=WARN msg="failed to publish validated dispatch"`); warned != test.uploadFails {
				t.Fatalf("dispatch publication warning = %t, want %t: %s", warned, test.uploadFails, logs.String())
			}
			if preparations != 0 || len(poster.calls) != 1 || poster.calls[0] != routes.DispatchesPath {
				t.Fatalf("phase performed result publication: preparations=%d, uploads=%v", preparations, poster.calls)
			}
			if group.ValidatorResult.ResultRecord == nil || *group.ValidatorResult.ResultRecord != *validatorResult.ResultRecord {
				t.Fatalf("phase did not hand off the original result file: %+v", group.ValidatorResult)
			}
			if result.DispatchPublication == nil || result.DispatchPublication.Dispatch != testValidatedDispatch() || result.DispatchPublication.Config != publicationTestDestination(t) {
				t.Fatalf("phase did not hand off its dispatch and publication configuration: %+v", result.DispatchPublication)
			}
			checkpoint := state.checkpoints[len(state.checkpoints)-1]
			wantStatus, wantEvent := HostStatusFailed, history.EventTypeFailed
			if test.passed {
				wantStatus, wantEvent = HostStatusPassed, history.EventTypePassed
			}
			if checkpoint.Status != ScreenTestRunStatusCompleted || checkpoint.TestStatus != wantStatus {
				t.Fatalf("checkpoint statuses = %s/%s, want completed/%s", checkpoint.Status, checkpoint.TestStatus, wantStatus)
			}
			if test.passed {
				if checkpoint.Error != nil {
					t.Fatalf("passing group would be counted as failed in the runs list: %q", *checkpoint.Error)
				}
			} else if checkpoint.Error == nil || *checkpoint.Error != group.Error {
				t.Fatalf("checkpoint error = %v, want only validator error %q", checkpoint.Error, group.Error)
			}
			if len(state.events) == 0 || state.events[len(state.events)-1].EventType != wantEvent {
				t.Fatalf("phase event affected by upload outcome: %+v", state.events)
			}
		})
	}
}

func TestPhaseRunnerSkipsPublicationOutsideSupportedDispatchExecutions(t *testing.T) {
	for _, mode := range []string{"no contract", "NPI contract", "wrong dispatch argument type", "unmarked pinned validator", "old recorded dispatch"} {
		t.Run(mode, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			m, state := configurePhaseUploadTestModule(t, env, ValidatorResult{Result: true})
			poster := &publicationTestPoster{}
			configurePublicationTestModule(t, env, m, poster)
			input := phaseUploadTestInput(t)
			var entrypoint *scriptrt.Entrypoint
			if mode == "old recorded dispatch" {
				env.OnGetVersion(sharedStoreExecutionChangeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion).Once()
			} else {
				var entrypointErr error
				entrypoint, entrypointErr = loadValidatorContractEntrypoint(t, "")
				if entrypointErr != nil {
					t.Fatal(entrypointErr)
				}
				ops := m.wfOps.(WorkflowOps)
				ops.GetEntrypointFn = func(workflow.Context, scriptrt.EntrypointType, string, string) (*scriptrt.Entrypoint, error) {
					return entrypoint, nil
				}
				m.wfOps = ops
				env.OnGetVersion(sharedStoreExecutionChangeID, workflow.DefaultVersion, 1).Return(func(string, workflow.Version, workflow.Version) workflow.Version {
					t.Error("ordinary validator reached the dispatch version marker")
					return workflow.DefaultVersion
				}).Maybe()
			}
			var pinnedRead bool
			switch mode {
			case "no contract":
				input.Options.LaunchArgs = nil
			case "NPI contract":
				input.Options.LaunchArgs[sharedresultstore.DispatchContractLaunchArg] = "[invocation]\n"
				input.Options.LaunchArgs["dispatch_schema"] = "npi-contract/0.2"
			case "wrong dispatch argument type":
				input.Options.LaunchArgs[sharedresultstore.DispatchContractLaunchArg] = 97
			case "unmarked pinned validator":
				scriptID := entrypoint.ScriptID()
				input.Options.ScriptID = &scriptID
				input.Options.ScriptName = entrypoint.ScriptName()
				input.Options.EntrypointName = entrypoint.Name()
				input.Options.LaunchArgs[sharedresultstore.DispatchContractLaunchArg] = testDispatchDocument(t, nil)
				input.Options.LaunchArgs["contract"] = "dispatch"
				ops := m.wfOps.(WorkflowOps)
				ops.GetEntrypointsByScriptIDFn = func(_ workflow.Context, requested uuid.UUID, _ scriptrt.EntrypointType) ([]*scriptrt.Entrypoint, error) {
					pinnedRead = true
					if requested != scriptID {
						t.Errorf("script ID = %s, want pinned %s", requested, scriptID)
					}
					return []*scriptrt.Entrypoint{entrypoint}, nil
				}
				m.wfOps = ops
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) (PhaseRunResult, error) { return PhaseRunnerWorkflow_v1(ctx, m, input) })
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			var result PhaseRunResult
			if err := env.GetWorkflowResult(&result); err != nil {
				t.Fatal(err)
			}
			if len(poster.calls) != 0 || result.Results["group-1"].Error != "" || result.DispatchPublication != nil {
				t.Fatalf("non-dispatch or replay path published: calls=%v, result=%+v", poster.calls, result)
			}
			if len(state.validation) != 0 || len(state.publication) != 0 || state.childStarts != 1 {
				t.Fatalf("ordinary or recorded run added dispatch work: validations=%d, children=%d", len(state.validation), state.childStarts)
			}
			if mode == "unmarked pinned validator" && !pinnedRead {
				t.Fatal("phase did not resolve its pinned validator for execution")
			}
			env.AssertExpectations(t)
		})
	}
}

func TestPhaseRunnerPublishesDispatchBeforeValidatorAndPinsDestination(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	m, state := configurePhaseUploadTestModule(t, env, ValidatorResult{Result: true, ResultRecord: publicationTestDocuments().Record})
	poster := &publicationTestPoster{}
	configurePublicationTestModule(t, env, m, poster)
	ops := m.wfOps.(WorkflowOps)
	start := ops.ExecuteChildWorkflowFn
	ops.ExecuteChildWorkflowFn = func(ctx workflow.Context, request core.WorkflowExecutionRequest) (*core.ChildWorkflowResult, error) {
		if len(state.validation) != 1 || len(poster.calls) != 1 || poster.calls[0] != routes.DispatchesPath {
			t.Fatalf("validator started before dispatch publication: validations=%d, calls=%v", len(state.validation), poster.calls)
		}
		if got := state.validation[0].Nodes; len(got) != 1 || got[0] != "node-1" {
			t.Fatalf("validated nodes = %v, want actual group node-1", got)
		}
		validation := state.validation[0]
		if validation.RunID != "dispatch-run" {
			t.Fatalf("validation reference = %+v, want recorded run ID", validation)
		}
		payload, err := json.Marshal(validation)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(payload), "example-test:smoke") || strings.Contains(string(payload), "message-1") {
			t.Fatalf("dispatch body entered activity input: %s", payload)
		}
		launchArgs, ok := request.Args["launch_args"].(map[string]any)
		if !ok || launchArgs[sharedresultstore.DispatchContractLaunchArg] != state.contract {
			t.Fatalf("validator did not receive the original contract: %v", request.Args)
		}
		changed := *publicationTestConfig()
		changed.BaseURL = "https://other-store.example.com?tenant=other"
		var configErr error
		m.sharedResultStore, configErr = sharedresultstore.New(&changed, poster, workertest.NewRecordingWorker())
		if configErr != nil {
			return nil, configErr
		}
		return start(ctx, request)
	}
	m.wfOps = ops
	env.ExecuteWorkflow(func(ctx workflow.Context) (PhaseRunResult, error) {
		return PhaseRunnerWorkflow_v1(ctx, m, phaseUploadTestInput(t))
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var result PhaseRunResult
	if err := env.GetWorkflowResult(&result); err != nil {
		t.Fatal(err)
	}
	if result.DispatchPublication == nil || result.DispatchPublication.Dispatch != testValidatedDispatch() || result.DispatchPublication.Config != publicationTestDestination(t) {
		t.Fatalf("phase handoff used changed configuration: %+v", result.DispatchPublication)
	}
	if len(poster.urls) != 1 {
		t.Fatalf("requests = %v, want only dispatch publication", poster.urls)
	}
	for _, endpoint := range poster.urls {
		if endpoint != publicationTestConfig().BaseURL {
			t.Errorf("publication used changed configuration: %s", endpoint)
		}
	}
	if state.childStarts != 1 || len(state.events) == 0 || state.events[len(state.events)-1].EventType != history.EventTypePassed {
		t.Fatalf("dispatch did not finish successfully: children=%d, events=%+v", state.childStarts, state.events)
	}
}

func TestPhaseRunnerDisabledPublishingStillValidatesWithoutStorage(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	m, state := configurePhaseUploadTestModule(t, env, ValidatorResult{Result: true})
	var err error
	m.sharedResultStore, err = sharedresultstore.New(nil, nil, workertest.NewRecordingWorker())
	if err != nil {
		t.Fatal(err)
	}
	env.ExecuteWorkflow(func(ctx workflow.Context) (PhaseRunResult, error) {
		return PhaseRunnerWorkflow_v1(ctx, m, phaseUploadTestInput(t))
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var result PhaseRunResult
	if err := env.GetWorkflowResult(&result); err != nil {
		t.Fatal(err)
	}
	if len(state.validation) != 1 || len(state.publication) != 0 || state.childStarts != 1 ||
		result.Results["group-1"].Error != "" || result.DispatchPublication != nil {
		t.Fatalf("disabled publishing changed execution: validations=%+v, children=%d, result=%+v", state.validation, state.childStarts, result)
	}
}

func TestPhaseRunnerDispatchPreflightFailureDoesNotStartValidator(t *testing.T) {
	for _, test := range []struct {
		name         string
		change       func(*PhaseRunInput, *phaseUploadTestState)
		want         string
		wantCalls    int
		registration string
	}{
		{name: "missing payload", change: func(input *PhaseRunInput, _ *phaseUploadTestState) {
			input.Options.LaunchArgs = nil
		}, want: "requires a string dispatch_contract"},
		{name: "wrong payload type", change: func(input *PhaseRunInput, _ *phaseUploadTestState) {
			input.Options.LaunchArgs[sharedresultstore.DispatchContractLaunchArg] = 97
		}, want: "requires a string dispatch_contract"},
		{name: "different actual nodes", change: func(input *PhaseRunInput, _ *phaseUploadTestState) {
			input.Groups[0].Nodes = []string{"node-2"}
		}, want: "do not match locked nodes", wantCalls: 1},
		{name: "different declared framework", registration: `, contract="dispatch", dispatch_framework="sample-framework"`, change: func(_ *PhaseRunInput, state *phaseUploadTestState) {
			state.contract = strings.Replace(state.contract, `"message_id":`, `"framework":{"name":"other-framework"},"message_id":`, 1)
		}, want: "must match the validator framework", wantCalls: 1},
		{name: "node lock override", change: func(input *PhaseRunInput, _ *phaseUploadTestState) {
			input.Options.NodeLockMode = NodeLockBestEffort
		}, want: "requires all_or_nothing node locking"},
		{name: "multiple actual groups", change: func(input *PhaseRunInput, _ *phaseUploadTestState) {
			input.Groups = append(input.Groups, &tracker.NodeGroup{ID: "group-2", Nodes: []string{"node-2"}})
		}, want: "exactly one node group"},
	} {
		t.Run(test.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			m, state := configurePhaseUploadTestModule(t, env, ValidatorResult{Result: true})
			if test.registration != "" {
				entrypoint, err := loadValidatorContractEntrypoint(t, test.registration)
				if err != nil {
					t.Fatal(err)
				}
				ops := m.wfOps.(WorkflowOps)
				ops.GetEntrypointFn = func(workflow.Context, scriptrt.EntrypointType, string, string) (*scriptrt.Entrypoint, error) {
					return entrypoint, nil
				}
				m.wfOps = ops
			}
			poster := &publicationTestPoster{}
			configurePublicationTestModule(t, env, m, poster)
			input := phaseUploadTestInput(t)
			test.change(&input, state)
			env.ExecuteWorkflow(func(ctx workflow.Context) (PhaseRunResult, error) {
				return PhaseRunnerWorkflow_v1(ctx, m, input)
			})
			if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), test.want) || !isDispatchPreflightFailure(err) {
				t.Fatalf("phase error = %v, want classified dispatch preflight failure %q", err, test.want)
			}
			if state.childStarts != 0 || len(state.checkpoints) != 0 || len(state.validation) != test.wantCalls {
				t.Fatalf("invalid dispatch reached execution: children=%d, checkpoints=%d, validations=%d", state.childStarts, len(state.checkpoints), len(state.validation))
			}
			if len(poster.calls) != 0 {
				t.Fatalf("invalid dispatch made requests: %v", poster.calls)
			}
			if len(state.events) == 0 || state.events[len(state.events)-1].EventType != history.EventTypeFailed {
				t.Fatalf("preflight failure did not record FAILED phase: %+v", state.events)
			}
		})
	}
}

func TestPhaseRunnerWaitsForDispatchPublicationRetries(t *testing.T) {
	env, logs := newPublicationTestEnvironment(t)
	m, state := configurePhaseUploadTestModule(t, env, ValidatorResult{Result: true, ResultRecord: publicationTestDocuments().Record})
	poster := &publicationTestPoster{responses: map[string]httpmodule.Response{routes.DispatchesPath: {StatusCode: 503}}}
	configurePublicationTestModule(t, env, m, poster)
	env.ExecuteWorkflow(func(ctx workflow.Context) (PhaseRunResult, error) {
		return PhaseRunnerWorkflow_v1(ctx, m, phaseUploadTestInput(t))
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("ordinary publication failure failed the phase: %v", err)
	}
	var result PhaseRunResult
	if err := env.GetWorkflowResult(&result); err != nil {
		t.Fatal(err)
	}
	group := result.Results["group-1"]
	if !strings.Contains(logs.String(), `level=WARN msg="failed to publish validated dispatch"`) || !strings.Contains(logs.String(), "HTTP status 503") {
		t.Fatalf("retry exhaustion did not produce a local warning: %s", logs.String())
	}
	if group.Error != "" || group.ValidatorResult == nil || !group.ValidatorResult.Result || len(group.NodeResults) != 0 {
		t.Fatalf("upload retries changed the passing validator outcome: %+v", group)
	}
	if len(poster.calls) != 3 {
		t.Fatalf("publication calls = %v, want three dispatch attempts", poster.calls)
	}
	for _, path := range poster.calls {
		if path != routes.DispatchesPath {
			t.Fatalf("phase published a result record: %v", poster.calls)
		}
	}
	if len(state.validation) != 1 || state.validation[0].RunID != "dispatch-run" {
		t.Fatalf("publication retries repeated or changed dispatch validation: %+v", state.validation)
	}
	checkpoint := state.checkpoints[len(state.checkpoints)-1]
	if checkpoint.Status != ScreenTestRunStatusCompleted || checkpoint.TestStatus != HostStatusPassed || checkpoint.Error != nil {
		t.Fatalf("passing group would be reported as failed after upload retries: %+v", checkpoint)
	}
	if len(state.events) == 0 || state.events[len(state.events)-1].EventType != history.EventTypePassed {
		t.Fatalf("upload retries changed the phase verdict: %+v", state.events)
	}
}
