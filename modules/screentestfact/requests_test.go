// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
	"context"
	"crypto/sha256"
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
	"go.temporal.io/sdk/mocks"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/orchestration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

func TestScreenTestRequestPollSchedule(t *testing.T) {
	w := workertest.NewRecordingWorker()
	m, err := NewModule(modules.NoopInfra(), w)
	if err != nil {
		t.Fatal(err)
	}
	schedules := m.ScheduleSpecs("test-queue")
	if len(schedules) != 1 {
		t.Fatalf("schedules = %d, want one fact poll schedule", len(schedules))
	}
	action := schedules[0].Action.(*client.ScheduleWorkflowAction)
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

func TestRecordRequestedScreenTest(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	graph := knowledge.New(pool)
	tenantID := uuid.New()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantID.String())
	ctx = identity.WithIdentity(ctx, identity.ForUser("operator@example.com", ""))
	const (
		scriptName   = "validation.star"
		workflowName = "validate"
		prefix       = "operator"
	)
	workflowArgs := map[string]any{"nodes": []any{"node-001"}, "mode": "full"}
	options := map[string]any{
		"script_name":   scriptName,
		"workflow_name": workflowName,
		"args":          workflowArgs,
		"requested_by":  "other@example.com",
	}
	wantOptions := screenTestLaunchOptions{
		ScriptName:   scriptName,
		WorkflowName: workflowName,
		Args:         workflowArgs,
		RequestedBy:  "operator@example.com",
	}
	for _, tc := range []struct {
		name      string
		graph     knowledge.Graph
		published bool
	}{
		{name: "publishes request", graph: graph, published: true},
		{name: "retains request after publication error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &Module{pool: pool, kg: tc.graph, logger: slogt.New(t)}
			id := uuid.NewString()
			result, err := m.recordRequestedScreenTest(ctx, requestScreenTestArgs{
				RequestID: id, Options: options, CustomWorkflowIDPrefix: prefix,
			})
			if tc.published {
				if err != nil || result == nil || result.RequestID != id {
					t.Fatalf("request = %+v, %v, want saved ID %s", result, err, id)
				}
			} else if err == nil {
				t.Fatal("request succeeded, want an error")
			}
			var request screenTestRequestOptions
			var published bool
			if scanErr := pool.QueryRow(ctx, `SELECT options, fact_published_at IS NOT NULL FROM screentestfact_requests
				WHERE tenant_uuid = $1 AND request_id = $2`, tenantID, id).Scan(&request, &published); scanErr != nil {
				t.Fatalf("load saved request: %v", scanErr)
			}
			if !reflect.DeepEqual(request.Options, wantOptions) || request.CustomWorkflowIDPrefix != prefix || published != tc.published {
				t.Fatalf("saved request = %+v, published = %v, want options %+v, prefix %q, published = %v", request, published, wantOptions, prefix, tc.published)
			}
			facts, _, err := graph.Query(ctx, &knowledge.Query{
				SystemKeys: []string{id},
				Properties: []knowledge.Property{{Type: "fact_type", Value: requestedFactName}},
			})
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for fact, err := range facts {
				if err != nil {
					t.Fatal(err)
				}
				if fact.System != "screentestfact" || fact.SystemKey != id {
					t.Fatalf("published fact = %+v, want screentestfact system and key %s", fact, id)
				}
				count++
			}
			wantCount := 0
			if tc.published {
				wantCount = 1
			}
			if count != wantCount {
				t.Fatalf("published facts = %d, want %d", count, wantCount)
			}
		})
	}
}

func TestRequestScreenTestFromWorkflow(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	w := workertest.NewRecordingWorker()
	m, err := NewModule(modules.NoopInfra(), w)
	if err != nil {
		t.Fatal(err)
	}
	m.pool = pool
	m.kg = knowledge.New(pool)
	tenantUUID := uuid.NewString()

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetContextPropagators([]workflow.ContextPropagator{tenantcontext.NewPropagator()})
	const activityName = ModuleName + "/request_screen_test"
	env.RegisterActivityWithOptions(w.Activities[activityName], activity.RegisterOptions{Name: activityName})
	env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
		thread := &starlark.Thread{}
		thread.SetLocal("temporal-context", tenantcontext.WithTenantUUID(ctx, tenantUUID))
		return m.requestScreenTest(thread, map[string]any{
			"script_name":   "validation.star",
			"workflow_name": "validate",
			"args":          map[string]any{"nodes": []string{"node-001"}, "mode": "full"},
		}, "")
	})
	if workflowErr := env.GetWorkflowError(); workflowErr != nil {
		t.Fatal(workflowErr)
	}
	var id string
	if resultErr := env.GetWorkflowResult(&id); resultErr != nil {
		t.Fatal(resultErr)
	}
	if _, parseErr := uuid.Parse(id); parseErr != nil {
		t.Fatalf("request ID %q is not a UUID: %v", id, parseErr)
	}
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID)
	var saved int
	if scanErr := pool.QueryRow(ctx, `SELECT count(*) FROM screentestfact_requests
		WHERE tenant_uuid = $1 AND request_id = $2 AND fact_published_at IS NOT NULL`, tenantUUID, id).Scan(&saved); scanErr != nil || saved != 1 {
		t.Fatalf("saved requests = %d, %v, want one published request %s", saved, scanErr, id)
	}
	facts, _, queryErr := m.kg.Query(ctx, &knowledge.Query{
		System:     ModuleName,
		SystemKeys: []string{id},
		Properties: []knowledge.Property{{Type: "workflow_name", Value: "validate"}},
	})
	if queryErr != nil {
		t.Fatal(queryErr)
	}
	count := 0
	for _, factErr := range facts {
		if factErr != nil {
			t.Fatal(factErr)
		}
		count++
	}
	if count != 1 {
		t.Fatalf("published facts = %d, want one for request %s", count, id)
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
	nodes := make([]any, 1024)
	for i := range nodes {
		nodes[i] = fmt.Sprintf("node-%04d", i)
	}
	scriptID := uuid.New()
	options := screenTestLaunchOptions{
		ScriptName:   "validation.star",
		ScriptID:     &scriptID,
		WorkflowName: "validate",
		Args:         map[string]any{"nodes": nodes, "mode": "full"},
		RequestedBy:  "operator@example.com",
	}
	if err := m.recordScreenTestRequest(ctx, requestID, options, prefix); err != nil {
		t.Fatalf("record screen test request: %v", err)
	}
	trigger := orchestration.Trigger{Source: ModuleName, FactName: requestedFactName}
	facts, _, queryErr := m.kg.Query(ctx, &knowledge.Query{
		System:     ModuleName,
		SystemKeys: []string{requestID.String()},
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

	for _, tc := range []struct {
		name      string
		ctx       context.Context
		requestID uuid.UUID
	}{
		{name: "missing request", ctx: ctx, requestID: uuid.New()},
		{name: "request in another tenant", ctx: tenantcontext.WithTenantUUIDInContext(ctx, uuid.NewString()), requestID: requestID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := m.startScreenTestRequest(tc.ctx, startScreenTestRequestArgs{RequestID: tc.requestID.String()})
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

	fullWorkflowID := tenantID + ":" + tenantUUID + ":screentestfact-" + prefix + "-validate-" + strings.ReplaceAll(requestID.String(), "-", "")
	hashSuffix := fmt.Sprintf("-%x", sha256.Sum256([]byte(fullWorkflowID)))
	wantWorkflowID := fullWorkflowID[:255-len(hashSuffix)] + hashSuffix
	var starts []core.WorkflowExecutionRequest
	run := mocks.NewWorkflowRun(t)
	run.On("GetID").Return(wantWorkflowID)
	run.On("GetRunID").Return(runID)
	m.executeWorkflow = func(startCtx context.Context, start core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
		if got := tenantcontext.TenantIdentityFromContext(startCtx); got.TenantID != tenantID || got.TenantUUID != tenantUUID {
			return nil, fmt.Errorf("workflow start tenant = %+v, want %s (%s)", got, tenantID, tenantUUID)
		}
		starts = append(starts, start)
		return run, nil
	}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: callbackID})
	env.SetContextPropagators([]workflow.ContextPropagator{tenantcontext.NewPropagator()})
	env.RegisterActivityWithOptions(m.startScreenTestRequest, activity.RegisterOptions{Name: "start_screen_test_request"})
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
			var result startScreenTestRequestResult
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
		if start.ScriptName != options.ScriptName || start.ScriptID == nil || *start.ScriptID != scriptID || start.WorkflowName != options.WorkflowName {
			t.Errorf("start script = %q (%v), workflow = %q, want %q (%v), workflow %q", start.ScriptName, start.ScriptID, start.WorkflowName, options.ScriptName, scriptID, options.WorkflowName)
		}
		if !reflect.DeepEqual(start.Args, options.Args) {
			t.Error("start arguments differ from the saved workflow arguments")
		}
		if start.WorkflowID != wantWorkflowID || start.TaskQueue != core.ScriptWorkflowName {
			t.Errorf("start workflow ID = %q and queue = %q, want %q and %q", start.WorkflowID, start.TaskQueue, wantWorkflowID, core.ScriptWorkflowName)
		}
		var opts core.ExecuteWorkflowOptions
		for _, opt := range start.Options {
			opt(&opts)
		}
		if !opts.AuthoritativeWorkflowID || opts.WorkflowIDReusePolicy != enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE || opts.WorkflowIDConflictPolicy != enums.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING {
			t.Errorf("start options = %+v, want authoritative workflow ID, REJECT_DUPLICATE and USE_EXISTING", opts)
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
