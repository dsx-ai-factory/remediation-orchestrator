// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/mocks"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/orchestration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

func TestScreenTestAdmissionBindings(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	w := workertest.NewRecordingWorker()
	infra := modules.NoopInfra()
	infra.Pool = pool
	infra.Store = mockstore.NewMockStore(mockstore.MockStoreData{})
	infra.TenantWorkflowExecutor = workflowexec.NewTenantExecutor(workflowexec.ModeMulti)
	m, err := NewModule(infra, w)
	if err != nil {
		t.Fatal(err)
	}
	store := orchestration.NewRunStore(pool)
	for _, tc := range []struct {
		name, body, wantError string
		tenantID, prefix      string
		requestedBy           string
		actor                 identity.Identity
		decision              orchestration.IngestionState
		wantStarts            int
		withRequest           bool
		wrongTenant           bool
		wrongExecution        bool
		defaultLaunchArgs     bool
		retryStart            bool
		differentTest         bool
	}{
		{
			name: "one callback can start two tests with identical settings", decision: orchestration.Accepted, wantStarts: 2,
			body: `    accept(context=fact, reason="selected")
    accept(context=fact, reason="selected")
    first = start_screen_test(context=fact, **settings)
    second = start_screen_test(context=fact, **settings)
    if first == second:
        fail("separate launches reused a workflow ID")
    return second`,
		},
		{
			name: "launch activity retry reuses the same test", decision: orchestration.Accepted, wantStarts: 2, retryStart: true,
			body: `    accept(context=fact, reason="selected")
    return start_screen_test(context=fact, **settings)`,
		},
		{
			name: "default launch arguments and positional shared fields", decision: orchestration.Accepted, wantStarts: 1, defaultLaunchArgs: true,
			body: `    accept(context=fact, reason="selected")
    return start_screen_test("validation.star", "validate", fact)`,
		},
		{
			name: "user attribution comes from execution identity", decision: orchestration.Accepted, wantStarts: 1,
			requestedBy: "operator@example.com",
			actor:       identity.ForUser("operator@example.com", ""),
			body: `    accept(context=fact, reason="selected")
    return start_screen_test(context=fact, **settings)`,
		},
		{
			name: "workflow attribution comes from execution identity", decision: orchestration.Accepted, wantStarts: 1,
			actor: identity.ForWorkflow("callback.star/on_node_ready"), requestedBy: "callback.star/on_node_ready",
			body: `    accept(context=fact, reason="selected")
    return start_screen_test(context=fact, **settings)`,
		},
		{
			name: "invalid identity does not supply attribution", decision: orchestration.Accepted, wantStarts: 1,
			actor: identity.Identity{Type: "invalid", ActorID: "untrusted@example.com"},
			body: `    accept(context=fact, reason="selected")
    return start_screen_test(context=fact, **settings)`,
		},
		{
			name: "one callback can start different tests", decision: orchestration.Accepted, wantStarts: 2, differentTest: true,
			body: `    accept(context=fact, reason="selected")
    first = start_screen_test(context=fact, **settings)
    settings["workflow_name"] = "validate_again"
    settings["launch_args"]["mode"] = "changed"
    second = start_screen_test(context=fact, **settings)
    if first == second:
        fail("different tests reused a workflow ID")
    return second`,
		},
		{
			name: "script revision cannot be supplied by a script", decision: orchestration.Accepted,
			body: `    accept(context=fact, reason="selected")
    return start_screen_test(context=fact, script_id="cc4312c6-843c-4d3f-9d26-a16b6b254660", **settings)`,
			wantError: "unknown kwarg",
		},
		{
			name: "request ID is not a launch argument", decision: orchestration.Accepted,
			body: `    accept(context=fact, reason="selected")
    return start_screen_test(context=fact, request_id=None, **settings)`,
			wantError: "unknown kwarg",
		},
		{
			name: "requested by cannot be supplied by a script", decision: orchestration.Accepted,
			actor: identity.ForUser("operator@example.com", ""),
			body: `    accept(context=fact, reason="selected")
    return start_screen_test(context=fact, requested_by="other@example.com", **settings)`,
			wantError: "unknown kwarg",
		},
		{
			name: "settings wrapper is not a launch argument", decision: orchestration.Accepted,
			body: `    accept(context=fact, reason="selected")
    return start_screen_test(script_name="validation.star", workflow_name="validate", context=fact, settings=settings)`,
			wantError: "unknown kwarg",
		},
		{
			name: "long workflow ID keeps tenant scope and launch identity", decision: orchestration.Accepted, wantStarts: 1,
			tenantID: strings.Repeat("a", 160), prefix: strings.Repeat("測試", 100),
			body: `    accept(context=fact, reason="selected")
    return start_screen_test(context=fact, **settings)`,
		},
		{
			name: "launch with selected settings and a saved request", decision: orchestration.Accepted, wantStarts: 1, withRequest: true,
			body: `    request = get_request(fact["system_key"])
    request["settings"]["launch_args"]["mode"] = "selected"
    accept(context=fact, reason="selected")
    return start_screen_test(context=fact, **request["settings"])`,
		},
		{
			name: "launch requires explicit acceptance", decision: orchestration.Ingesting,
			body:      `    return start_screen_test(context=fact, **settings)`,
			wantError: "accept this fact before starting a screen test",
		},
		{
			name: "skip is repeatable and prevents a launch", decision: orchestration.Skipped,
			body: `    skip(context=fact, reason="selected")
    skip(context=fact, reason="selected")
    return start_screen_test(context=fact, **settings)`,
			wantError: "accept this fact before starting a screen test",
		},
		{
			name: "conflicting decisions are rejected", decision: orchestration.Accepted,
			body: `    accept(context=fact, reason="selected")
    skip(context=fact, reason="changed decision")`,
			wantError: "different decision",
		},
		{
			name: "admission uses the current callback instead of dictionary identity", decision: orchestration.Accepted, wantStarts: 1,
			body: `    fact["observed_at"] = "2026-01-01T00:00:00Z"
    fact["system_key"] = "another-provider-record"
    accept(context=fact, reason="selected")
    return start_screen_test(context=fact, **settings)`,
		},
		{
			name: "empty context cannot be accepted", decision: orchestration.Ingesting,
			body: `    accept(context={}, reason="selected")`, wantError: "provider observation",
		},
		{
			name: "another tenant cannot accept the observation", decision: orchestration.Ingesting, wrongTenant: true,
			body: `    accept(context=fact, reason="selected")`, wantError: "orchestration run not found",
		},
		{
			name: "another workflow execution cannot accept the observation", decision: orchestration.Ingesting, wrongExecution: true,
			body: `    accept(context=fact, reason="selected")`, wantError: "workflow execution conflicts with admission",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tenantUUID := uuid.New()
			ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
			observedAt := time.Now().UTC().Truncate(time.Microsecond)
			callbackID := uuid.NewString()
			requestID := uuid.New()
			options := screenTestLaunchOptions{
				ScriptName: "validation.star", WorkflowName: "validate", LaunchArgs: map[string]any{"mode": "original"},
			}
			if tc.defaultLaunchArgs {
				options.LaunchArgs = map[string]any{}
			}
			const prefix = "test-prefix"
			source, name, key := "inventory", "node_ready", "node-001"
			if tc.withRequest {
				options.RequestedBy = "original-requester@example.com"
				if err := m.saveRequestAndPublishFact(ctx, requestID, options, prefix); err != nil {
					t.Fatal(err)
				}
				source, name, key = ModuleName, requestedFactName, requestID.String()
			}
			if _, _, err := store.Insert(ctx, orchestration.Run{
				OrchestrationType: ModuleName, ScriptID: uuid.New(), ScriptName: "callback.star",
				CallbackName: "callback", WorkflowName: "callback", Source: source, Fact: name,
				SystemKey: key, FactObservedAt: observedAt, WorkflowID: callbackID,
				IngestionDeadline: observedAt.Add(time.Minute),
			}); err != nil {
				t.Fatal(err)
			}
			if tc.wrongExecution {
				if _, err := store.SetTemporalRunID(ctx, ModuleName, callbackID, "other-run"); err != nil {
					t.Fatal(err)
				}
			}
			logger := slogt.New(t)
			rt := scriptrt.NewRuntime(logger)
			bindings := m.ToStarDict(nil, logger)
			globals := starlark.StringDict{}
			for _, name := range []string{"accept", "skip", "start_screen_test", "get_request"} {
				binding, err := bindings[name].ToStarValue(rt, ModuleName+"."+name)
				if err != nil {
					t.Fatal(err)
				}
				globals[name] = binding
			}
			callbacks, err := starlark.ExecFileOptions(&syntax.FileOptions{}, &starlark.Thread{}, "callback.star",
				"def callback(fact, settings):\n"+tc.body+"\n", globals)
			if err != nil {
				t.Fatal(err)
			}
			fact, err := scriptrt.MakeStarValue("", map[string]any{
				"source": source, "name": name, "system_key": key, "observed_at": observedAt.Format(time.RFC3339Nano),
			}).ToStarValue(rt, "fact")
			if err != nil {
				t.Fatal(err)
			}
			launchSettings := map[string]any{
				"script_name": options.ScriptName, "workflow_name": options.WorkflowName, "launch_args": options.LaunchArgs,
			}
			if tc.prefix != "" {
				launchSettings["custom_workflow_id_prefix"] = tc.prefix
			}
			settings, err := scriptrt.MakeStarValue("", launchSettings).ToStarValue(rt, "settings")
			if err != nil {
				t.Fatal(err)
			}
			mockClient := mocks.NewClient(t)
			var launches []screenTestRunLaunch
			var launchActivityIDs []string
			for i := range tc.wantStarts {
				var startErr error
				if tc.retryStart {
					if i == 0 {
						startErr = serviceerror.NewUnavailable("workflow start response lost")
					} else {
						startErr = serviceerror.NewWorkflowExecutionAlreadyStarted("already started", "", "wrapper-run")
					}
				}
				mockClient.On("ExecuteWorkflow", mock.Anything, mock.MatchedBy(func(options client.StartWorkflowOptions) bool {
					return options.TaskQueue == core.ScriptWorkflowName &&
						options.WorkflowIDReusePolicy == enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE &&
						options.WorkflowIDConflictPolicy == enums.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING
				}), RunWorkflowName, mock.AnythingOfType("screentestfact.runScreenTestArgs")).
					Run(func(args mock.Arguments) {
						id, _ := uuid.Parse(args.Get(3).(runScreenTestArgs).ID)
						launches = append(launches, screenTestRunLaunch{ID: id, WorkflowID: args.Get(1).(client.StartWorkflowOptions).ID})
						launchActivityIDs = append(launchActivityIDs, activity.GetInfo(args.Get(0).(context.Context)).ActivityID)
					}).Return(nil, startErr).Once()
			}
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: callbackID})
			env.SetContextPropagators([]workflow.ContextPropagator{tenantcontext.NewPropagator(), identity.NewPropagator()})
			env.SetWorkerOptions(worker.Options{Interceptors: []interceptor.WorkerInterceptor{temporaltest.ActivityClient(mockClient)}})
			for _, name := range []string{"get_request", "transition_ingestion", "start_screen_test"} {
				activityName := ModuleName + "/" + name
				env.RegisterActivityWithOptions(w.Activities[activityName], activity.RegisterOptions{Name: activityName})
			}
			workflowTenant := tenantUUID.String()
			if tc.wrongTenant {
				workflowTenant = uuid.NewString()
			}
			tenantID := tc.tenantID
			if tenantID == "" {
				tenantID = "test-tenant"
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
				thread := &starlark.Thread{}
				ctx = tenantcontext.WithTenantID(tenantcontext.WithTenantUUID(ctx, workflowTenant), tenantID)
				ctx = identity.WithIdentityInWorkflow(ctx, tc.actor)
				thread.SetLocal("temporal-context", ctx)
				value, callErr := starlark.Call(thread, callbacks["callback"], starlark.Tuple{fact, settings}, nil)
				if callErr != nil {
					return "", callErr
				}
				workflowID, ok := starlark.AsString(value)
				if !ok {
					return "", fmt.Errorf("callback returned %v, want a workflow ID", value)
				}
				return workflowID, nil
			})
			workflowErr := env.GetWorkflowError()
			if tc.wantError == "" && workflowErr != nil || tc.wantError != "" && (workflowErr == nil || !strings.Contains(workflowErr.Error(), tc.wantError)) {
				t.Fatalf("callback error = %v, want %q", workflowErr, tc.wantError)
			}
			callback, err := store.Get(ctx, ModuleName, callbackID)
			if err != nil || callback.IngestionState != tc.decision {
				t.Fatalf("callback = %+v, %v, want %s", callback, err, tc.decision)
			}
			if callback.Source != source || callback.Fact != name || callback.SystemKey != key || !callback.FactObservedAt.Equal(observedAt) {
				t.Fatalf("callback observation changed: %+v", callback)
			}
			if tc.decision != orchestration.Ingesting && callback.IngestionReason != "selected" {
				t.Fatalf("decision reason = %q, want selected", callback.IngestionReason)
			}
			var requestCount, runCount int
			if err := pool.QueryRow(ctx, `SELECT
				(SELECT count(*) FROM screentestfact_requests WHERE tenant_uuid = $1),
				(SELECT count(*) FROM screentestfact_runs WHERE tenant_uuid = $1 AND callback_workflow_id = $2)`,
				tenantUUID, callbackID).Scan(&requestCount, &runCount); err != nil {
				t.Fatal(err)
			}
			if (requestCount == 1) != tc.withRequest || requestCount > 1 || len(launches) != tc.wantStarts {
				t.Fatalf("stored requests = %d, starts = %d, want saved request = %t and %d starts", requestCount, len(launches), tc.withRequest, tc.wantStarts)
			}
			if tc.wantStarts == 0 {
				if runCount != 0 {
					t.Fatalf("stored runs = %d, want none", runCount)
				}
				return
			}
			wantRuns := tc.wantStarts
			if tc.retryStart {
				wantRuns = 1
				if launches[0] != launches[1] || launchActivityIDs[0] != launchActivityIDs[1] {
					t.Fatalf("retry changed launch: runs = %+v, activity IDs = %v", launches, launchActivityIDs)
				}
			}
			if runCount != wantRuns {
				t.Fatalf("stored runs = %d, want %d", runCount, wantRuns)
			}
			if tc.wantError == "" {
				var result string
				lastWorkflowID := launches[len(launches)-1].WorkflowID
				if resultErr := env.GetWorkflowResult(&result); resultErr != nil || lastWorkflowID != result {
					t.Fatalf("workflow result = %q, %v, want workflow ID %q", result, resultErr, lastWorkflowID)
				}
			}
			want := options
			want.RequestedBy = tc.requestedBy
			want.CustomWorkflowIDPrefix = tc.prefix
			if tc.withRequest {
				var original screenTestLaunchOptions
				loadErr := pool.QueryRow(ctx, `SELECT options FROM screentestfact_requests
					WHERE tenant_uuid = $1 AND request_id = $2`, tenantUUID, requestID).Scan(&original)
				wantOriginal := options
				wantOriginal.CustomWorkflowIDPrefix = prefix
				if loadErr != nil || !reflect.DeepEqual(original, wantOriginal) {
					t.Fatalf("original request = %+v, %v, want unchanged options %+v", original, loadErr, wantOriginal)
				}
				want.CustomWorkflowIDPrefix = prefix
				want.LaunchArgs = map[string]any{"mode": "selected"}
			}
			for i, launched := range launches {
				var run screenTestRunLaunch
				var snapshot screenTestLaunchOptions
				if err := pool.QueryRow(ctx, `SELECT id, workflow_id, options FROM screentestfact_runs
					WHERE tenant_uuid = $1 AND id = $2 AND callback_workflow_id = $3`, tenantUUID, launched.ID, callbackID).
					Scan(&run.ID, &run.WorkflowID, &snapshot); err != nil {
					t.Fatal(err)
				}
				if launched != run {
					t.Fatalf("Temporal start = %+v, want saved run %+v", launched, run)
				}
				if !tc.retryStart && i > 0 && (launched.ID == launches[0].ID ||
					launched.WorkflowID == launches[0].WorkflowID || launchActivityIDs[i] == launchActivityIDs[0]) {
					t.Fatalf("separate calls reused a launch: runs = %+v, activity IDs = %v", launches, launchActivityIDs)
				}
				if tc.prefix != "" {
					namespace := tenantID + ":" + tenantUUID.String() + ":"
					suffix := strings.ReplaceAll(launched.ID.String(), "-", "")
					if id := launched.WorkflowID; !strings.HasPrefix(id, namespace) || !strings.HasSuffix(id, suffix) ||
						len(id+"-test") > MaxWorkflowIDLength || !utf8.ValidString(id) {
						t.Fatalf("Temporal workflow ID %q must preserve namespace %q and suffix %q, leave room for -test and be valid UTF-8", id, namespace, suffix)
					}
				}
				expectedOptions := want
				if tc.differentTest && i > 0 {
					expectedOptions.WorkflowName = "validate_again"
					expectedOptions.LaunchArgs = map[string]any{"mode": "changed"}
				}
				if !reflect.DeepEqual(snapshot, expectedOptions) {
					t.Fatalf("run snapshot = %+v, want %+v", snapshot, expectedOptions)
				}
			}
		})
	}
}
