// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	enums "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/patterns"
	signalstoremod "github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

func newTestSignalstoreModule(w worker.Worker) *signalstoremod.Module {
	return signalstoremod.New(&signalstoremod.ModuleConfig{}, w, &mockSignalstoreClient{}, nil, "")
}

func TestCleanupAtScriptLoadAndExecute(t *testing.T) {
	for _, tc := range []struct {
		name      string
		version   workflow.Version
		wantCalls int
	}{
		{name: "existing workflow", version: workflow.DefaultVersion, wantCalls: 2},
		{name: "new workflow", version: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &Module{}
			m.registerActivities(worker.NewMockWorker())
			rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithBuiltin(workflows.NewModule(nil)), scriptrt.WithModule("mqtt", m)))
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.OnGetVersion(cleanupVersion, workflow.DefaultVersion, 1).Return(tc.version)
			calls := 0
			env.RegisterActivityWithOptions(func(ctx context.Context, args deregisterWorkflowArgs) (*deregisterWorkflowResult, error) {
				calls++
				if args.WorkflowID == "" || args.RunID == "" {
					t.Fatal("cleanup did not identify the workflow run")
				}
				return noopDeregisterWorkflow(ctx, args)
			}, activity.RegisterOptions{Name: "mqtt/deregister-workflow"})
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				session, err := rt.LoadScript(&scriptrt.Script{Name: "mqtt.star", Contents: "def main():\n    return 'ok'\n"}, scriptrt.WithWorkflowContext(ctx))
				if err != nil {
					return err
				}
				main, err := session.GetGlobal("main")
				if err != nil {
					return err
				}
				_, err = session.Execute(main, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(ctx))
				return err
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if calls != tc.wantCalls {
				t.Fatalf("deregister activity calls = %d, want %d", calls, tc.wantCalls)
			}
			env.AssertExpectations(t)
		})
	}
}

func TestOnTopicWaitReceivesSignal(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	created := 0
	env.RegisterActivityWithOptions(func(context.Context, any) (*signalstoremod.CreateSignalResult, error) {
		created++
		return &signalstoremod.CreateSignalResult{SignalName: "mqtt-signal"}, nil
	}, activity.RegisterOptions{Name: "signalstore/create_signal"})
	env.RegisterDelayedCallback(func() { env.SignalWorkflow("mqtt-signal", "payload") }, time.Second)
	env.ExecuteWorkflow(func(ctx workflow.Context) (any, error) {
		src := &OnTopicEventSource{topic: "sensors/temp"}
		return patterns.Select(ctx, []*patterns.Conditional{{When: patterns.NewConstant(src), Then: patterns.NewConstant("received")}}, &patterns.Options{Scenario: "mqtt"}).Value(ctx, nil)
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := env.GetWorkflowResult(&got); err != nil || got != "received" || created != 1 {
		t.Fatalf("wait result=%q creation=%d err=%v", got, created, err)
	}
}

func TestLegacyMQTTRegistrationAndExecution(t *testing.T) {
	w := workertest.NewRecordingWorker()
	_, err := NewModule(&ModuleConfig{BrokerURL: "tcp://127.0.0.1:1"}, w, newTestSignalstoreModule(w), slogt.New(t))
	if err != nil {
		t.Fatal(err)
	}
	if w.Workflows[legacyWorkflowName] == nil || w.Activities["mqtt/deregister-workflow"] == nil || w.Activities["mqtt/ensure-connected"] == nil {
		t.Fatalf("missing registered legacy workflow or activities: workflows=%v activities=%v", w.Workflows, w.Activities)
	}
	if w.Activities["mqtt/register"] != nil {
		t.Fatal("removed registration activity is still registered")
	}

	env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivityWithOptions(w.Activities["mqtt/deregister-workflow"], activity.RegisterOptions{Name: "mqtt/deregister-workflow"})
	result, err := env.ExecuteActivity("mqtt/deregister-workflow", deregisterWorkflowArgs{WorkflowID: "wf", RunID: "run"})
	if err != nil {
		t.Fatalf("legacy cleanup activity: %v", err)
	}
	var cleanup deregisterWorkflowResult
	err = result.Get(&cleanup)
	if err != nil {
		t.Fatal(err)
	}
	env.RegisterActivityWithOptions(w.Activities["mqtt/ensure-connected"], activity.RegisterOptions{Name: "mqtt/ensure-connected"})
	_, err = env.ExecuteActivity("mqtt/ensure-connected", ensureConnectedArgs{})
	assertLegacyFailure := func(err error) {
		t.Helper()
		var app *temporal.ApplicationError
		if !errors.As(err, &app) || !app.NonRetryable() || app.Type() != "LegacyMQTTActivity" {
			t.Fatalf("legacy connection error = %v, want nonretryable LegacyMQTTActivity", err)
		}
	}
	assertLegacyFailure(err)

	workflowEnv := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	workflowEnv.RegisterWorkflowWithOptions(w.Workflows[legacyWorkflowName], workflow.RegisterOptions{Name: legacyWorkflowName})
	workflowEnv.RegisterActivityWithOptions(w.Activities["mqtt/ensure-connected"], activity.RegisterOptions{Name: "mqtt/ensure-connected"})
	workflowEnv.ExecuteWorkflow(legacyWorkflowName)
	assertLegacyFailure(workflowEnv.GetWorkflowError())
}

func TestNewModuleNoSideEffects(t *testing.T) {
	cfg := &ModuleConfig{BrokerURL: "tcp://test:1883"}
	w := worker.NewMockWorker()
	m, err := NewModule(cfg, w, newTestSignalstoreModule(w), slogt.New(t))
	if err != nil {
		t.Fatalf("NewModule failed: %v", err)
	}
	if m.runtime == nil {
		t.Fatal("expected runtime after NewModule")
	}
}

func TestCollectorActivityRetryDelayIsBoundedAcrossAttempts(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	m := &Module{}
	m.registerActivities(worker.NewMockWorker())

	var attempts atomic.Int32
	env.RegisterActivityWithOptions(func(context.Context, collectorState) (*collectorState, error) {
		if attempts.Add(1) <= 8 {
			return nil, errors.New("broker unavailable")
		}
		return &collectorState{}, nil
	}, activity.RegisterOptions{Name: collectActivityName})
	workflowFn := func(ctx workflow.Context) (time.Duration, error) {
		start := workflow.Now(ctx)
		_, err := m.collectFn(ctx, collectorState{}).Get(ctx)
		return workflow.Now(ctx).Sub(start), err
	}
	env.RegisterWorkflow(workflowFn)
	env.ExecuteWorkflow(workflowFn)
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var elapsed time.Duration
	if err := env.GetWorkflowResult(&elapsed); err != nil {
		t.Fatal(err)
	}
	if got := attempts.Load(); got != 9 {
		t.Fatalf("collector attempts = %d, want 9", got)
	}
	// The registered cap prevents default backoff from stretching a broker
	// outage into minutes between attempts.
	if elapsed >= 100*time.Second {
		t.Fatalf("collector retry time = %s, want less than 100s", elapsed)
	}
}

func TestNewModuleRequiresSignalstore(t *testing.T) {
	cfg := &ModuleConfig{BrokerURL: "tcp://test:1883"}
	if _, err := NewModule(cfg, worker.NewMockWorker(), nil, slogt.New(t)); err == nil {
		t.Fatal("expected NewModule to fail without a signalstore module")
	}
}

func TestScheduleSpecs(t *testing.T) {
	cfg := &ModuleConfig{BrokerURL: "tcp://test:1883"}
	w := worker.NewMockWorker()
	m, err := NewModule(cfg, w, newTestSignalstoreModule(w), slogt.New(t))
	if err != nil {
		t.Fatalf("NewModule failed: %v", err)
	}

	specs := m.ScheduleSpecs("test-queue")
	if len(specs) != 1 {
		t.Fatalf("expected 1 schedule spec, got %d", len(specs))
	}

	spec := specs[0]
	if spec.ID != collectScheduleID {
		t.Errorf("expected schedule ID %q, got %q", collectScheduleID, spec.ID)
	}
	if spec.Overlap != enums.SCHEDULE_OVERLAP_POLICY_SKIP {
		t.Errorf("overlap = %v, want SKIP", spec.Overlap)
	}

	action, ok := spec.Action.(*client.ScheduleWorkflowAction)
	if !ok {
		t.Fatal("expected ScheduleWorkflowAction")
	}
	if action.Workflow != collectLauncherWorkflowName {
		t.Errorf("expected workflow %q, got %q", collectLauncherWorkflowName, action.Workflow)
	}
	if len(action.Args) != 0 {
		t.Errorf("launcher arguments = %v, want none", action.Args)
	}
	if action.TaskQueue != "test-queue" {
		t.Errorf("expected task queue %q, got %q", "test-queue", action.TaskQueue)
	}
}

func TestCollectorScheduleRecreationKeepsOneTenantOwner(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	tc := temporaltest.GetSharedTemporal(t, temporaltest.WithContextPropagators(tenantcontext.NewPropagator())).GetClient()
	queue := "mqtt-owner-" + uuid.NewString()
	tenantUUIDs := map[string]string{"alpha": uuid.NewString(), "beta": uuid.NewString()}
	executor := workflowexec.NewTenantExecutor(workflowexec.ModeMulti)
	registrationWorker := worker.NewMockWorker()
	m, err := NewModule(&ModuleConfig{BrokerURL: "tcp://127.0.0.1:1"}, registrationWorker, newTestSignalstoreModule(registrationWorker), slogt.New(t), WithTenantWorkflowExecutor(executor))
	if err != nil {
		t.Fatal(err)
	}
	w := worker.NewTemporalWorker(tc, queue)
	w.RegisterWorkflow(collectLauncherWorkflowName, m.collectLauncherWorkflow)
	w.RegisterWorkflow(collectWorkflowName, m.collectWorkflow)
	type collection struct {
		tenant, workflowID, runID string
		previous                  collectorState
	}
	collected := make(chan collection, 8)
	w.RegisterActivity(collectActivityName, func(ctx context.Context, previous collectorState) (*collectorState, error) {
		info := activity.GetInfo(ctx)
		tenantID := tenantcontext.TenantIDFromActivityContext(ctx)
		collected <- collection{tenant: tenantID, workflowID: info.WorkflowExecution.ID, runID: info.WorkflowExecution.RunID, previous: previous}
		if tenantID == "alpha" && len(previous.Topics) == 0 {
			return &collectorState{Topics: []string{"checkpoint"}}, nil
		}
		<-ctx.Done()
		return nil, ctx.Err()
	})
	stop, err := w.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	newSchedule := func(tenantID string) (string, client.ScheduleHandle) {
		t.Helper()
		tenantCtx := tenantcontext.WithTenantIDInContext(tenantcontext.WithTenantUUIDInContext(ctx, tenantUUIDs[tenantID]), tenantID)
		spec := m.ScheduleSpecs(queue)[0]
		spec.ID = ""
		action := *spec.Action.(*client.ScheduleWorkflowAction)
		action.ID = ""
		spec.Action = &action
		id, createErr := executor.CreateOrUpdateSchedule(tenantCtx, tc, workflowexec.TenantScheduleRequest{
			ID: workflowexec.LogicalID(collectScheduleID), ActionID: workflowexec.LogicalID(collectScheduleID), Options: spec,
		})
		if createErr != nil {
			t.Fatal(createErr)
		}
		h := tc.ScheduleClient().GetHandle(tenantCtx, id)
		t.Cleanup(func() {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cleanupCancel()
			_ = h.Delete(cleanupCtx)
		})
		return id, h
	}
	trigger := func(h client.ScheduleHandle) {
		t.Helper()
		if triggerErr := h.Trigger(ctx, client.ScheduleTriggerOptions{}); triggerErr != nil {
			t.Fatal(triggerErr)
		}
	}
	waitCollection := func(tenantID string) collection {
		t.Helper()
		select {
		case got := <-collected:
			if got.tenant != tenantID {
				t.Fatalf("collector tenant = %q, want %q", got.tenant, tenantID)
			}
			return got
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return collection{}
		}
	}

	id, schedule := newSchedule("alpha")
	trigger(schedule)
	first := waitCollection("alpha")
	successor := waitCollection("alpha")
	if first.workflowID != successor.workflowID || first.runID == successor.runID || len(successor.previous.Topics) != 1 || successor.previous.Topics[0] != "checkpoint" {
		t.Fatalf("collector Continue-As-New state: first=%+v successor=%+v", first, successor)
	}
	history := tc.GetWorkflowHistory(ctx, successor.workflowID, successor.runID, false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	started, err := history.Next()
	if err != nil {
		t.Fatal(err)
	}
	input := started.GetWorkflowExecutionStartedEventAttributes().GetInput().GetPayloads()
	if len(input) != 1 {
		t.Fatalf("collector Continue-As-New inputs = %d, want one topic-only checkpoint", len(input))
	}
	var checkpoint map[string][]string
	if decodeErr := json.Unmarshal(input[0].GetData(), &checkpoint); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	topics, ok := checkpoint["Topics"]
	if len(checkpoint) != 1 || !ok || !slices.Equal(topics, []string{"checkpoint"}) {
		t.Fatalf("collector Continue-As-New input = %v, want topic filters only", checkpoint)
	}
	firstRun, err := tc.DescribeWorkflowExecution(ctx, first.workflowID, first.runID)
	if err != nil {
		t.Fatal(err)
	}
	parent := firstRun.WorkflowExecutionInfo.ParentExecution
	if parent == nil {
		t.Fatal("collector has no attached launcher")
	}
	parentRun, err := tc.DescribeWorkflowExecution(ctx, parent.WorkflowId, parent.RunId)
	if err != nil || parentRun.GetWorkflowExecutionInfo().GetStatus() != enums.WORKFLOW_EXECUTION_STATUS_RUNNING {
		t.Fatalf("launcher did not wait across child Continue-As-New: status=%v err=%v", parentRun.GetWorkflowExecutionInfo().GetStatus(), err)
	}
	if deleteErr := schedule.Delete(ctx); deleteErr != nil {
		t.Fatal(deleteErr)
	}
	owner, err := tc.DescribeWorkflowExecution(ctx, first.workflowID, "")
	if err != nil || owner.GetWorkflowExecutionInfo().GetStatus() != enums.WORKFLOW_EXECUTION_STATUS_RUNNING {
		t.Fatalf("schedule deletion stopped the collector: status=%v err=%v", owner.GetWorkflowExecutionInfo().GetStatus(), err)
	}

	recreatedID, recreated := newSchedule("alpha")
	if recreatedID != id {
		t.Fatalf("recreated schedule ID = %q, want %q", recreatedID, id)
	}
	trigger(recreated)
	var duplicateParent client.WorkflowRun
	deadline := time.Now().Add(10 * time.Second)
	for duplicateParent == nil && time.Now().Before(deadline) {
		desc, describeErr := recreated.Describe(ctx)
		if describeErr != nil {
			t.Fatal(describeErr)
		}
		for _, action := range desc.Info.RecentActions {
			if result := action.StartWorkflowResult; result != nil {
				duplicateParent = tc.GetWorkflow(ctx, result.WorkflowID, result.FirstExecutionRunID)
				break
			}
		}
	}
	if duplicateParent == nil {
		t.Fatal("recreated schedule never started its launcher")
	}
	if resultErr := duplicateParent.Get(ctx, nil); resultErr != nil {
		t.Fatalf("duplicate schedule failed instead of yielding: %v", resultErr)
	}
	select {
	case unexpected := <-collected:
		t.Fatalf("duplicate schedule started another collector: %+v", unexpected)
	default:
	}
	_, otherSchedule := newSchedule("beta")
	trigger(otherSchedule)
	other := waitCollection("beta")
	if other.workflowID == first.workflowID {
		t.Fatalf("other tenant shared collector %q", other.workflowID)
	}
	if cancelErr := tc.CancelWorkflow(ctx, parent.WorkflowId, parent.RunId); cancelErr != nil {
		t.Fatal(cancelErr)
	}
	if resultErr := tc.GetWorkflow(ctx, first.workflowID, "").Get(ctx, nil); resultErr == nil {
		t.Fatal("child completed normally after attached parent cancellation")
	}
	owner, err = tc.DescribeWorkflowExecution(ctx, first.workflowID, "")
	if err != nil || owner.GetWorkflowExecutionInfo().GetStatus() == enums.WORKFLOW_EXECUTION_STATUS_RUNNING {
		t.Fatalf("child remained active after parent cancellation: status=%v err=%v", owner.GetWorkflowExecutionInfo().GetStatus(), err)
	}
	otherOwner, err := tc.DescribeWorkflowExecution(ctx, other.workflowID, other.runID)
	if err != nil || otherOwner.GetWorkflowExecutionInfo().GetStatus() != enums.WORKFLOW_EXECUTION_STATUS_RUNNING {
		t.Fatalf("other tenant collector stopped: status=%v err=%v", otherOwner.GetWorkflowExecutionInfo().GetStatus(), err)
	}
	otherParent := otherOwner.WorkflowExecutionInfo.ParentExecution
	if otherParent == nil {
		t.Fatal("other tenant collector has no launcher")
	}
	if cancelErr := tc.CancelWorkflow(ctx, otherParent.WorkflowId, otherParent.RunId); cancelErr != nil {
		t.Fatal(cancelErr)
	}
}

func TestOnMachineStateRegisters(t *testing.T) {
	if !strings.Contains(onMachineStateDoc, "Example:") || !strings.Contains(onMachineStateDoc, "mqtt.on_machine_state") {
		t.Fatal("on_machine_state documentation is missing its Starlark usage example")
	}

	m := &Module{}
	modules := scriptrt.NewModules(
		scriptrt.WithBuiltin(workflows.NewModule(nil)),
		scriptrt.WithModule("mqtt", scriptrt.ModuleFunc(
			"mqtt module",
			func(s *scriptrt.Session, logger *slog.Logger) scriptrt.StarDict {
				return m.ToStarDict(s, logger)
			},
			m.StarTypes()...,
		)),
	)
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), modules)

	const workflow = `
def handle_machine(machine_id):
    """Handle a machine-state incident.

    Args:
        machine_id: string, the component machine ID.
    """
    pass

wf = register_workflow(handle_machine)
`
	for _, cause := range []string{" \t", " spdmattestationfailed", "spdmattestationfailed ", "SpdmAttestationFailed", "spdm_attestation_failed", "0failure"} {
		t.Run(fmt.Sprintf("reject %q", cause), func(t *testing.T) {
			script := workflow + fmt.Sprintf("mqtt.on_machine_state(\"invalid\", wf, failure_cause = %q)\n", cause)
			_, err := rt.LoadScript(&scriptrt.Script{Name: "invalid.star", Contents: script})
			if err == nil || !strings.Contains(err.Error(), "invalid failure_cause") {
				t.Fatalf("LoadScript() error = %v, want invalid failure_cause", err)
			}
		})
	}

	script := workflow + `
mqtt.on_machine_state("breakfix_machine_state", wf)
mqtt.on_machine_state("attestation_breakfix", wf, topic = "NICO/v1/machine/host-1/state", failure_cause = "spdmattestationfailed")
mqtt.on_machine_state("plain_cause", wf, failure_cause = "noerror")
`
	session, err := rt.LoadScript(&scriptrt.Script{Name: "test.star", Contents: script})
	if err != nil {
		t.Fatalf("LoadScript() error = %v", err)
	}

	entrypoint, err := session.GetEntrypoint(EntrypointTypeOnMachineState, "breakfix_machine_state")
	if err != nil {
		t.Fatalf("GetEntrypoint() error = %v", err)
	}
	topic, err := scriptrt.GetOptionalEntrypointOpt[string](entrypoint, machineStateTopicOptKey)
	if err != nil {
		t.Fatalf("GetOptionalEntrypointOpt() error = %v", err)
	}
	if topic == nil || *topic != NICOMachineStateTopic {
		t.Fatalf("topic = %v, want %q", topic, NICOMachineStateTopic)
	}

	filtered, err := session.GetEntrypoint(EntrypointTypeOnMachineState, "attestation_breakfix")
	if err != nil {
		t.Fatalf("GetEntrypoint() for filtered workflow: %v", err)
	}
	plain, err := session.GetEntrypoint(EntrypointTypeOnMachineState, "plain_cause")
	if err != nil {
		t.Fatalf("GetEntrypoint() for plain cause workflow: %v", err)
	}
	mqttClient := newMockMQTTClient()
	r := newTestRegistry(t, mqttClient, &mockTemporalClient{}, nil)
	var starts []string
	r.taskQueue = "task-queue"
	r.executeWorkflow = func(_ context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
		starts = append(starts, req.WorkflowID)
		return nil, nil
	}
	if err := refreshTestMachineStateEntrypoints(t, r, []*scriptrt.Entrypoint{entrypoint, filtered, plain}); err != nil {
		t.Fatalf("refreshMachineStateEntrypoints(): %v", err)
	}

	for _, tc := range []struct {
		name         string
		cause        string
		wantCallback string
	}{
		{name: "attestation failure", cause: `{"spdmattestationfailed":{"err":"verification failed"}}`, wantCallback: filtered.Name()},
		{name: "plain string cause", cause: `"noerror"`, wantCallback: plain.Name()},
		{name: "unrelated failure", cause: `{"discovery":{"err":"spdmattestationfailed"}}`},
		{name: "ambiguous cause", cause: `{"spdmattestationfailed":{},"discovery":{}}`},
		{name: "absent cause", cause: `null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			starts = nil
			payload := fmt.Sprintf(`{
				"machine_id":"host-1",
				"timestamp":"2026-09-18T10:00:05Z",
				"managed_host_state":{
					"state":"failed",
					"machine_id":"host-1",
					"details":{"failed_at":"2026-09-18T10:00:00Z","cause":%s}
				}
			}`, tc.cause)
			msg := mqttClient.simulateMessage("NICO/v1/machine/host-1/state", payload)
			const incident = "nico-machine-state/host-1/host-1/2026-09-18T10:00:00Z"
			want := []string{machineStateWorkflowID("test.star", entrypoint.Name(), incident)}
			if tc.wantCallback != "" {
				want = append(want, machineStateWorkflowID("test.star", tc.wantCallback, incident))
			}
			slices.Sort(starts)
			slices.Sort(want)
			if !slices.Equal(starts, want) {
				t.Errorf("workflow starts = %v, want %v", starts, want)
			}
			if !msg.isAcknowledged() {
				t.Error("expected dispatch or skip to be acknowledged")
			}
		})
	}
}
