// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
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
		decision              orchestration.IngestionState
		wantStarts            int
		withRequest           bool
		wrongTenant           bool
		wrongExecution        bool
	}{
		{
			name: "accept and restart the same provider observation", decision: orchestration.Accepted, wantStarts: 2,
			body: `    accept(context=fact, reason="selected")
    accept(context=fact, reason="selected")
    first = start_test(context=fact, settings=settings)
    second = start_test(context=fact, settings=settings, request_id=None)
    if first != second:
        fail("launch retry changed workflow ID")
    return second`,
		},
		{
			name: "long workflow ID keeps tenant scope and callback identity", decision: orchestration.Accepted, wantStarts: 1,
			tenantID: strings.Repeat("a", 160), prefix: strings.Repeat("測試", 100),
			body: `    accept(context=fact, reason="selected")
    return start_test(context=fact, settings=settings)`,
		},
		{
			name: "launch with selected settings and a saved request", decision: orchestration.Accepted, wantStarts: 1, withRequest: true,
			body: `    request = get_request(fact["system_key"])
    request["settings"]["args"]["mode"] = "selected"
    accept(context=fact, reason="selected")
    return start_test(context=fact, settings=request["settings"], request_id=request["request_id"])`,
		},
		{
			name: "skip is repeatable and prevents a launch", decision: orchestration.Skipped,
			body: `    skip(context=fact, reason="selected")
    skip(context=fact, reason="selected")
    return start_test(context=fact, settings=settings)`,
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
    return start_test(context=fact, settings=settings)`,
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
				ScriptName: "validation.star", WorkflowName: "validate", Args: map[string]any{"mode": "original"},
			}
			const prefix = "test-prefix"
			source, name, key := "inventory", "node_ready", "node-001"
			if tc.withRequest {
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
			for _, name := range []string{"accept", "skip", "start_test", "get_request"} {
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
				"script_name": options.ScriptName, "workflow_name": options.WorkflowName, "args": options.Args,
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
			for i := range tc.wantStarts {
				var startErr error
				if i > 0 {
					startErr = serviceerror.NewWorkflowExecutionAlreadyStarted("already started", "", "wrapper-run")
				}
				mockClient.On("ExecuteWorkflow", mock.Anything, mock.MatchedBy(func(options client.StartWorkflowOptions) bool {
					return options.TaskQueue == core.ScriptWorkflowName &&
						options.WorkflowIDReusePolicy == enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE &&
						options.WorkflowIDConflictPolicy == enums.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING
				}), RunWorkflowName, mock.AnythingOfType("screentestfact.runScreenTestArgs")).
					Run(func(args mock.Arguments) {
						id, _ := uuid.Parse(args.Get(3).(runScreenTestArgs).ID)
						launches = append(launches, screenTestRunLaunch{ID: id, WorkflowID: args.Get(1).(client.StartWorkflowOptions).ID})
					}).Return(nil, startErr).Once()
			}
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: callbackID})
			env.SetContextPropagators([]workflow.ContextPropagator{tenantcontext.NewPropagator()})
			env.SetWorkerOptions(worker.Options{Interceptors: []interceptor.WorkerInterceptor{temporaltest.ActivityClient(mockClient)}})
			for _, name := range []string{"get_request", "transition_ingestion", "start_test"} {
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
			var run screenTestRunLaunch
			var linkedRequest *uuid.UUID
			var snapshot screenTestRequestOptions
			if err := pool.QueryRow(ctx, `SELECT id, workflow_id, request_id, options FROM screentestfact_runs
				WHERE tenant_uuid = $1 AND callback_workflow_id = $2`, tenantUUID, callbackID).
				Scan(&run.ID, &run.WorkflowID, &linkedRequest, &snapshot); err != nil {
				t.Fatal(err)
			}
			var result string
			if err := env.GetWorkflowResult(&result); err != nil || runCount != 1 || run.WorkflowID != result {
				t.Fatalf("stored runs = %d, workflow result = %q, %v, want one run with ID %q", runCount, result, err, run.WorkflowID)
			}
			for _, launched := range launches {
				if launched != run {
					t.Fatalf("Temporal start = %+v, want saved run %+v", launched, run)
				}
				if tc.prefix != "" {
					namespace := tenantID + ":" + tenantUUID.String() + ":"
					suffix := strings.ReplaceAll(callback.ID.String(), "-", "")
					if id := launched.WorkflowID; !strings.HasPrefix(id, namespace) || !strings.HasSuffix(id, suffix) ||
						len(id+"-test") > MaxWorkflowIDLength || !utf8.ValidString(id) {
						t.Fatalf("Temporal workflow ID %q must preserve namespace %q and suffix %q, leave room for -test and be valid UTF-8", id, namespace, suffix)
					}
				}
			}
			want := screenTestRequestOptions{Options: options, CustomWorkflowIDPrefix: tc.prefix}
			var wantRequest *uuid.UUID
			if tc.withRequest {
				original, err := m.loadScreenTestRequest(ctx, tenantUUID, requestID)
				if err != nil || !reflect.DeepEqual(original.Options, options) {
					t.Fatalf("original request = %+v, %v, want unchanged options %+v", original, err, options)
				}
				wantRequest = &requestID
				want.CustomWorkflowIDPrefix = prefix
				want.Options.Args = map[string]any{"mode": "selected"}
			}
			if !reflect.DeepEqual(linkedRequest, wantRequest) || !reflect.DeepEqual(snapshot, want) {
				t.Fatalf("run request = %v and snapshot = %+v, want %v and %+v", linkedRequest, snapshot, wantRequest, want)
			}
		})
	}
}
