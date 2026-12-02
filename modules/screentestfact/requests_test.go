// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/orchestration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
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
			var hasRun bool
			if scanErr := pool.QueryRow(ctx, `SELECT options, fact_published_at IS NOT NULL,
				EXISTS (SELECT 1 FROM screentestfact_runs WHERE tenant_uuid = $1 AND request_id = $2)
				FROM screentestfact_requests WHERE tenant_uuid = $1 AND request_id = $2`, tenantID, id).Scan(
				&request, &published, &hasRun); scanErr != nil {
				t.Fatalf("load saved request: %v", scanErr)
			}
			if hasRun {
				t.Fatal("request submission created a run before callback admission")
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
