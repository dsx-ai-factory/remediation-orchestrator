// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/mocks"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/orchestration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

func TestScreenTestRequestPollSchedule(t *testing.T) {
	m := &Module{config: &ModuleConfig{}}
	w := workertest.NewRecordingWorker()
	controller, err := orchestration.NewController(ModuleName, m, w, orchestration.ControllerConfig{})
	if err != nil {
		t.Fatal(err)
	}
	m.Controller = controller
	offSchedules := m.ScheduleSpecs("test-queue")
	m.config.FactDrivenEnabled = true
	schedules := m.ScheduleSpecs("test-queue")
	if len(schedules) != len(offSchedules)+1 {
		t.Fatalf("added schedules = %d, want one fact poll schedule", len(schedules)-len(offSchedules))
	}
	action := schedules[len(schedules)-1].Action.(*client.ScheduleWorkflowAction)
	name := action.Workflow.(string)
	if _, registered := w.Workflows[name]; !registered || action.TaskQueue != "test-queue" {
		t.Fatalf("schedule targets unregistered workflow or wrong queue: %+v", action)
	}
}

func TestPrepareFactLaunchPassesFactToCallback(t *testing.T) {
	m := &Module{}
	rt := scriptrt.NewRuntime(slogt.New(t))
	thread := &starlark.Thread{}
	callbacks, err := starlark.ExecFileOptions(&syntax.FileOptions{}, thread, "callback.star", `
def callback(fact):
    """Read the fact's tags.

    Args:
      fact: dict[string:any], Matched fact and its properties.
    """
    return fact["properties"]["tag"]
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	callback := callbacks["callback"].(*starlark.Function)
	observedAt := time.Date(2026, 11, 23, 10, 30, 0, 123456789, time.FixedZone("EST", -5*60*60))
	for _, tc := range []struct {
		source string
		name   string
		key    string
	}{
		{source: ModuleName, name: requestedFactName, key: uuid.NewString()},
		{source: "inventory", name: "node_changed", key: "node-001"},
	} {
		t.Run(tc.source, func(t *testing.T) {
			trigger := orchestration.Trigger{Source: tc.source, FactName: tc.name}
			fact := &knowledge.Fact{
				System:    tc.source,
				SystemKey: tc.key,
				ValidFrom: observedAt,
				Properties: []knowledge.Property{
					{Type: "tag", Value: "gpu"},
					{Type: "hostname", Value: "node-001"},
					{Type: "tag", Value: "local"},
					{Type: "tag", Value: "gpu"},
				},
			}
			want := map[string]any{"fact": map[string]any{
				"source":      tc.source,
				"name":        tc.name,
				"system_key":  tc.key,
				"observed_at": "2026-11-23T15:30:00.123456789Z",
				"properties": map[string][]string{
					"hostname": {"node-001"},
					"tag":      {"gpu", "local", "gpu"},
				},
			}}
			prepared, err := m.PrepareFactLaunch(t.Context(), nil, trigger, fact, "")
			if err != nil || prepared == nil || !reflect.DeepEqual(prepared.Args, want) {
				t.Fatalf("prepare callback = %+v, %v, want arguments %v", prepared, err, want)
			}
			args, err := scriptrt.NewArgsFromMap(rt, callback, prepared.Args)
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
			var received scriptrt.Args
			if err = json.Unmarshal(encoded, &received); err != nil {
				t.Fatal(err)
			}
			positional, keyword, err := received.ToStarlarkTuple(rt)
			if err != nil {
				t.Fatal(err)
			}
			got, err := starlark.Call(thread, callback, positional, keyword)
			if wantTags := `["gpu", "local", "gpu"]`; err != nil || got.String() != wantTags {
				t.Fatalf("callback returned %v, %v, want %s", got, err, wantTags)
			}
		})
	}
}

func TestStartScreenTestRequestReusesSavedOptionsAndWorkflowID(t *testing.T) {
	const (
		tenantID   = "test-tenant"
		callbackID = "request-callback"
		runID      = "screen-test-run"
	)
	prefix := strings.Repeat("operator", 40)
	tenantUUID := uuid.NewString()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID)
	ctx = tenantcontext.WithTenantIDInContext(ctx, tenantID)
	pool := dbtest.NewMaestroTestDB(t)
	m := &Module{
		pool:                   pool,
		kg:                     knowledge.New(pool),
		logger:                 slogt.New(t),
		tenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti),
	}
	requestID := uuid.New()
	nodes := make([]string, 1024)
	for i := range nodes {
		nodes[i] = fmt.Sprintf("node-%04d", i)
	}
	options := ScreenTestOptions{
		ScriptName:        "validation.star",
		EntrypointName:    "validate",
		ScriptID:          ptr(uuid.New()),
		NodeSelection:     &NodeSelectionConfig{ExplicitNodes: nodes},
		MaxParallelTests:  17,
		FixedPhaseConfigs: []FixedPhaseConfig{{PhaseName: "Checks", PhaseType: "single"}},
		SieveConfig:       &SieveConfig{SieveEnabled: true, MinimumGroupSize: 4, MaxNodeAttempts: 2},
		LaunchArgs:        map[string]any{"mode": "full"},
		NodeLockMode:      NodeLockBestEffort,
		Tags:              []string{"test"},
		RequestedBy:       "operator@example.com",
	}
	if err := m.recordScreenTestRequest(ctx, requestID, options, prefix); err != nil {
		t.Fatalf("record screen test request: %v", err)
	}
	trigger := orchestration.Trigger{Source: ModuleName, FactName: requestedFactName}
	facts, _, queryErr := m.kg.Query(ctx, &knowledge.Query{
		System:     ModuleName,
		Properties: []knowledge.Property{{Type: "request_id", Value: requestID.String()}},
	})
	if queryErr != nil {
		t.Fatalf("query request fact: %v", queryErr)
	}
	var fact *knowledge.Fact
	for candidate, err := range facts {
		if err != nil {
			t.Fatalf("read request fact: %v", err)
		}
		fact = candidate
		break
	}
	if fact == nil {
		t.Fatal("request fact was not published")
	}
	prepared, prepareErr := m.PrepareFactLaunch(ctx, nil, trigger, fact, callbackID)
	if prepareErr != nil || prepared == nil {
		t.Fatalf("prepare request launch = %+v, %v, want prepared callback", prepared, prepareErr)
	}

	sta := &screentestActivities{module: m}
	for _, tc := range []struct {
		name      string
		ctx       context.Context
		requestID uuid.UUID
	}{
		{name: "missing request", ctx: ctx, requestID: uuid.New()},
		{name: "request in another tenant", ctx: tenantcontext.WithTenantUUIDInContext(ctx, uuid.NewString()), requestID: requestID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := sta.startScreenTestRequest(tc.ctx, startScreenTestRequestArgs{RequestID: tc.requestID.String()})
			var appErr *temporal.ApplicationError
			if result != nil || !errors.As(err, &appErr) || appErr.Type() != "InvalidScreenTestRequest" || !appErr.NonRetryable() {
				t.Fatalf("start request = %+v, %v, want nonretryable InvalidScreenTestRequest", result, err)
			}
		})
	}

	store := orchestration.NewRunStore(pool)
	if _, _, err := store.Insert(ctx, orchestration.Run{
		OrchestrationType: ModuleName,
		ScriptID:          uuid.New(),
		ScriptName:        "request_callback.star",
		CallbackName:      "start_request",
		WorkflowName:      "start_request",
		Source:            fact.System,
		Fact:              trigger.FactName,
		SystemKey:         fact.SystemKey,
		FactObservedAt:    fact.ValidFrom,
		WorkflowID:        callbackID,
		IngestionDeadline: time.Now().Add(time.Minute),
	}); err != nil {
		t.Fatalf("insert callback run: %v", err)
	}

	wantWorkflowID := ClampWorkflowID(tenantID+":"+tenantUUID+":screen-test-"+prefix+"-validate-"+strings.ReplaceAll(requestID.String(), "-", ""), MaxWorkflowIDLength)
	var starts []client.StartWorkflowOptions
	run := mocks.NewWorkflowRun(t)
	run.On("GetID").Return(wantWorkflowID)
	run.On("GetRunID").Return(runID)
	mc := &mockTemporalClient{
		Client: mocks.NewClient(t),
		ExecuteWorkflowFunc: func(_ context.Context, start client.StartWorkflowOptions, workflowType any, args ...any) (client.WorkflowRun, error) {
			if workflowType != ScreenTestOrchestrationWorkflowName || len(args) != 1 || !reflect.DeepEqual(args[0], options) {
				return nil, fmt.Errorf("screen test start did not receive the saved launch options")
			}
			starts = append(starts, start)
			return run, nil
		},
	}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: callbackID})
	env.SetContextPropagators([]workflow.ContextPropagator{tenantcontext.NewPropagator()})
	env.SetWorkerOptions(worker.Options{Interceptors: []interceptor.WorkerInterceptor{temporaltest.ActivityClient(mc)}})
	env.RegisterActivityWithOptions(sta.startScreenTestRequest, activity.RegisterOptions{Name: "start_screen_test_request"})
	env.ExecuteWorkflow(func(ctx workflow.Context, fact map[string]any) error {
		requestKey, ok := fact["system_key"].(string)
		if !ok || requestKey != requestID.String() {
			return fmt.Errorf("callback fact has system key %q, want request ID %q", requestKey, requestID)
		}
		ctx = tenantcontext.WithTenantUUID(ctx, tenantUUID)
		ctx = tenantcontext.WithTenantID(ctx, tenantID)
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: time.Minute,
			RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 1},
		})
		args := startScreenTestRequestArgs{RequestID: requestKey}
		for range 2 {
			var result executeScreenTestWorkflowResult
			if err := workflow.ExecuteActivity(ctx, "start_screen_test_request", args).Get(ctx, &result); err != nil {
				return err
			}
			if result.WorkflowID != wantWorkflowID || result.RunID != runID {
				return fmt.Errorf("start result = %+v, want workflow %q and run %q", result, wantWorkflowID, runID)
			}
		}
		return nil
	}, prepared.Args["fact"])
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("run screen test callback: %v", err)
	}
	if len(starts) != 2 {
		t.Fatalf("workflow start attempts = %d, want 2", len(starts))
	}
	for _, start := range starts {
		if start.ID != wantWorkflowID || start.WorkflowIDReusePolicy != enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE {
			t.Errorf("start workflow ID = %q and reuse policy = %v, want %q and REJECT_DUPLICATE", start.ID, start.WorkflowIDReusePolicy, wantWorkflowID)
		}
	}
	admitted, err := store.Get(ctx, ModuleName, callbackID)
	if err != nil {
		t.Fatalf("get callback run: %v", err)
	}
	if admitted.IngestionState != orchestration.Accepted {
		t.Errorf("callback run ingestion state = %q, want accepted", admitted.IngestionState)
	}
}
