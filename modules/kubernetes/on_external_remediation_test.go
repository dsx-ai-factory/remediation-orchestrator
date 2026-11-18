// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	temporalmocks "go.temporal.io/sdk/mocks"
	"go.temporal.io/sdk/testsuite"
	temporalworker "go.temporal.io/sdk/worker"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

func TestExternalRemediationPollingEligibility(t *testing.T) {
	tests := []struct {
		name           string
		ownership      string
		completion     string
		completionTime bool
		deleting       bool
		healthEvent    any
		wantReady      bool
	}{
		{name: "ready", ownership: "True", completion: "Unknown", wantReady: true},
		{name: "completion absent", ownership: "True", wantReady: true},
		{name: "ownership absent", completion: "Unknown"},
		{name: "ownership false", ownership: "False", completion: "Unknown"},
		{name: "ownership unknown", ownership: "Unknown", completion: "Unknown"},
		{name: "completed", ownership: "True", completion: "True"},
		{name: "failed", ownership: "True", completion: "False"},
		{name: "closed", ownership: "True", completion: "Unknown", completionTime: true},
		{name: "deleting", ownership: "True", completion: "Unknown", deleting: true},
		{name: "malformed event", ownership: "True", completion: "Unknown", healthEvent: "invalid"},
		{name: "missing node", ownership: "True", completion: "Unknown", healthEvent: map[string]any{"checkName": "maintenance"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidate := externalRemediationObject("candidate", "11111111-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "worker-1")
			conditions := []any{}
			if tt.ownership != "" {
				conditions = append(conditions, map[string]any{"type": "NVSentinelOwnershipReleased", "status": tt.ownership})
			}
			if tt.completion != "" {
				conditions = append(conditions, map[string]any{"type": "ExternalRemediationComplete", "status": tt.completion})
			}
			status := map[string]any{"conditions": conditions}
			if tt.completionTime {
				status["completionTime"] = "2026-10-02T03:00:00Z"
			}
			candidate["status"] = status
			if tt.deleting {
				candidate["metadata"].(map[string]any)["deletionTimestamp"] = "2026-10-02T03:00:00Z"
			}
			if tt.healthEvent != nil {
				candidate["spec"].(map[string]any)["healthEvent"] = tt.healthEvent
			}
			control := externalRemediationObject("control", "22222222-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "worker-2")
			a := externalRemediationTestActivities(t, DefaultExternalRemediationGVR(), map[string][]map[string]any{"alpha": {candidate, control}})
			a.store = &recordingEntrypointStore{entrypoints: []*scriptrt.Entrypoint{testExternalRemediationEntrypoint(t, false, DefaultExternalRemediationGVR(), false)}}
			var names []string
			a.executeWorkflow = func(_ context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
				names = append(names, req.Args["cr_name"].(string))
				return nil, nil
			}
			pending, err := a.getPendingExtRRs(t.Context(), "alpha")
			if err != nil {
				t.Fatal(err)
			}
			result := runExternalRemediationDispatch(t, a, "alpha", pending)
			want := []string{"control"}
			if tt.wantReady {
				want = []string{"candidate", "control"}
			}
			if !reflect.DeepEqual(names, want) {
				t.Errorf("dispatched requests = %v, want %v", names, want)
			}
			if result.NumWorkflowsLaunched != len(want) || len(result.Errors) != 0 {
				t.Errorf("dispatch result = %+v", result)
			}
		})
	}
}

func TestExternalRemediationRouting(t *testing.T) {
	wantDefault := schema.GroupVersionResource{Group: "nvsentinel.dgxc.nvidia.com", Version: "v1", Resource: "externalremediationrequests"}
	if got := DefaultExternalRemediationGVR().GroupVersionResource; got != wantDefault {
		t.Fatalf("default GVR = %v, want %v", got, wantDefault)
	}
	for _, allClusters := range []bool{false, true} {
		for _, tc := range []struct {
			cluster, name, uid, node, workflowID string
			gvr                                  *GVR
		}{
			{"alpha", "request-1", "11111111-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "worker-1", "on_external_remediation_remediate.star-handoff-alpha-request-1-11111111", DefaultExternalRemediationGVR()},
			{"beta", "request-2", "22222222-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "worker-2", "on_external_remediation_remediate.star-handoff-beta-request-2-22222222", DefaultExternalRemediationGVR()},
			{"alpha", "request-1", "11111111-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "worker-1", "on_external_remediation_remediate.star-handoff-alpha-request-1-11111111", &GVR{schema.GroupVersionResource{Group: "remediation.example.com", Version: "v2", Resource: "handoffs"}}},
		} {
			t.Run(fmt.Sprintf("all=%t/cluster=%s/resource=%s", allClusters, tc.cluster, tc.gvr.Resource), func(t *testing.T) {
				entrypoint := testExternalRemediationEntrypoint(t, allClusters, tc.gvr, false)
				store := &recordingEntrypointStore{entrypoints: []*scriptrt.Entrypoint{entrypoint}}
				items := map[string][]map[string]any{
					"alpha": {externalRemediationObject("request-1", "11111111-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "worker-1")},
					"beta":  {externalRemediationObject("request-2", "22222222-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "worker-2")},
				}
				for _, objects := range items {
					for _, object := range objects {
						object["apiVersion"] = tc.gvr.Group + "/" + tc.gvr.Version
					}
				}
				a := externalRemediationTestActivities(t, tc.gvr, items)
				a.store = store
				ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
				pending, err := a.getPendingExtRRs(ctx, tc.cluster)
				if err != nil {
					t.Fatal(err)
				}
				wantCount := 1
				if !allClusters && tc.cluster == "beta" {
					wantCount = 0
				}
				if len(pending) != wantCount {
					t.Fatalf("pending = %v, want %d", pending, wantCount)
				}
				if store.tenantUUID != "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa" {
					t.Fatalf("poll tenant = %s", store.tenantUUID)
				}
				// Inject a candidate even for an unmatched registration to check dispatch independently of polling.
				if len(pending) == 0 {
					pending = []*ExtRR{{Name: tc.name, NodeName: tc.node, UID: tc.uid, GVR: tc.gvr}}
				}
				var requests []core.WorkflowExecutionRequest
				a.executeWorkflow = func(ctx context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
					requests = append(requests, req)
					if tenantcontext.FromActivityContext(ctx) != "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa" || tenantcontext.TenantIDFromActivityContext(ctx) != "tenant-a" {
						t.Errorf("dispatch lost tenant context")
					}
					if req.TaskQueue == "" || req.TaskQueue != activity.GetInfo(ctx).TaskQueue {
						t.Errorf("task queue = %q", req.TaskQueue)
					}
					return nil, nil
				}
				result := runExternalRemediationDispatch(t, a, tc.cluster, pending)
				if result.NumWorkflowsLaunched != wantCount || len(requests) != wantCount || len(result.Errors) != 0 {
					t.Fatalf("dispatch result = %+v; requests = %d", result, len(requests))
				}
				if wantCount == 0 {
					return
				}
				req := requests[0]
				wantID := tc.workflowID
				if req.WorkflowID != wantID || result.WorkflowsLaunched[0] != wantID {
					t.Errorf("workflow IDs = %q, %v, want %q", req.WorkflowID, result.WorkflowsLaunched, wantID)
				}
				if req.ScriptName != "remediate.star" || req.WorkflowName != "callback" || req.Workflow != entrypoint.Workflow() {
					t.Errorf("wrong workflow definition: %+v", req)
				}
				wantArgs := map[string]any{"cr_name": tc.name, "node_name": tc.node, "cluster_name": tc.cluster, "gvr_group": tc.gvr.Group, "gvr_version": tc.gvr.Version, "gvr_resource": tc.gvr.Resource, "marker": "operator-value", "health_event": map[string]any{"nodeName": tc.node, "checkName": "maintenance"}}
				if !reflect.DeepEqual(req.Args, wantArgs) {
					t.Errorf("args = %#v, want %#v", req.Args, wantArgs)
				}
				var opts core.ExecuteWorkflowOptions
				for _, opt := range req.Options {
					opt(&opts)
				}
				if !opts.GlobalDedupe || opts.Hostname != tc.node {
					t.Errorf("options = %+v", opts)
				}
				if opts.WorkflowIDReusePolicy != enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE || opts.WorkflowIDConflictPolicy != enums.WORKFLOW_ID_CONFLICT_POLICY_FAIL {
					t.Errorf("duplicate policies = %v / %v, want REJECT_DUPLICATE / FAIL", opts.WorkflowIDReusePolicy, opts.WorkflowIDConflictPolicy)
				}
			})
		}
	}
}

func TestExternalRemediationDispatchThroughCore(t *testing.T) {
	const (
		logicalID = "on_external_remediation_remediate.star-handoff-alpha-request-1-11111111"
		tenantAID = "tenant-a:aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa:" + logicalID
		tenantBID = "tenant-b:bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb:" + logicalID
	)
	tc := temporalmocks.NewClient(t)
	tc.On("DescribeWorkflowExecution", mock.Anything, tenantAID, "").Return(nil, serviceerror.NewNotFound("workflow not found")).Once()
	tc.On("DescribeWorkflowExecution", mock.Anything, tenantAID, "").Return(&workflowservice.DescribeWorkflowExecutionResponse{
		WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{Status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED},
	}, nil).Once()
	tc.On("DescribeWorkflowExecution", mock.Anything, tenantBID, "").Return(nil, serviceerror.NewNotFound("workflow not found")).Once()
	var starts []client.StartWorkflowOptions
	tc.On("ExecuteWorkflow", mock.Anything, mock.Anything, core.ScriptWorkflowName, mock.Anything).
		Run(func(args mock.Arguments) { starts = append(starts, args.Get(1).(client.StartWorkflowOptions)) }).Return(nil, nil).Twice()

	ctx := temporalutil.WithTemporalRuntimeContext(t.Context(), temporalutil.TemporalRuntimeContext{Client: tc})
	m := core.NewMinimal(ctx, mockstore.NewMockStore(mockstore.MockStoreData{}),
		scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules()),
		worker.NewMockWorker(), workflowexec.NewTenantExecutor(workflowexec.ModeMulti))
	a := externalRemediationTestActivities(t, DefaultExternalRemediationGVR(), map[string][]map[string]any{
		"alpha": {externalRemediationObject("request-1", "11111111-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "worker-1")},
	})
	a.store = &recordingEntrypointStore{entrypoints: []*scriptrt.Entrypoint{testExternalRemediationEntrypoint(t, false, DefaultExternalRemediationGVR(), false)}}
	var taskQueue string
	a.executeWorkflow = func(ctx context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
		taskQueue = activity.GetInfo(ctx).TaskQueue
		return m.ExecuteWorkflow(ctx, req)
	}

	for _, poll := range []struct {
		name, tenantID, tenantUUID string
		wantLaunched, wantStarts   int
	}{
		{"first poll", "tenant-a", "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", 1, 1},
		{"repeated poll", "tenant-a", "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", 0, 1},
		{"independent tenant", "tenant-b", "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", 1, 2},
	} {
		t.Run(poll.name, func(t *testing.T) {
			activityCtx := tenantcontext.WithTenantUUIDInContext(ctx, poll.tenantUUID)
			activityCtx = tenantcontext.WithTenantIDInContext(activityCtx, poll.tenantID)
			pending, err := a.getPendingExtRRs(activityCtx, "alpha")
			if err != nil {
				t.Fatal(err)
			}
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestActivityEnvironment()
			env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: activityCtx})
			env.RegisterActivity(a.triggerOnExternalRemediationWorkflows)
			value, err := env.ExecuteActivity(a.triggerOnExternalRemediationWorkflows, triggerOnExternalRemediationArgs{ClusterName: "alpha", PendingExtRRs: pending})
			if err != nil {
				t.Fatal(err)
			}
			var result triggerOnExternalRemediationResult
			if err := value.Get(&result); err != nil {
				t.Fatal(err)
			}
			if result.NumWorkflowsLaunched != poll.wantLaunched || len(result.WorkflowsLaunched) != poll.wantLaunched || len(result.Errors) != 0 || len(starts) != poll.wantStarts {
				t.Fatalf("dispatch = %+v; Temporal starts = %d, want %d", result, len(starts), poll.wantStarts)
			}
			if poll.wantLaunched == 1 && result.WorkflowsLaunched[0] != logicalID {
				t.Errorf("launched ID = %q, want %q", result.WorkflowsLaunched[0], logicalID)
			}
		})
	}
	if len(starts) != 2 {
		t.Fatalf("Temporal starts = %d, want 2", len(starts))
	}
	for i, wantID := range []string{tenantAID, tenantBID} {
		opts := starts[i]
		if opts.ID != wantID || opts.TaskQueue == "" || opts.TaskQueue != taskQueue {
			t.Errorf("Temporal start = %+v, want ID %q and task queue %q", opts, wantID, taskQueue)
		}
		if opts.WorkflowIDReusePolicy != enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE || opts.WorkflowIDConflictPolicy != enums.WORKFLOW_ID_CONFLICT_POLICY_FAIL || !opts.WorkflowExecutionErrorWhenAlreadyStarted {
			t.Errorf("Temporal duplicate policies = %+v", opts)
		}
	}
}

func TestExternalRemediationDispatchThroughCoreContinuesAfterStartFailure(t *testing.T) {
	const (
		failedID     = "on_external_remediation_remediate.star-handoff-alpha-request-1-11111111"
		successID    = "on_external_remediation_remediate.star-handoff-alpha-request-2-22222222"
		tenantPrefix = "tenant-a:aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa:"
	)
	tc := temporalmocks.NewClient(t)
	startErr := serviceerror.NewUnavailable("Temporal start unavailable")
	var attempts []string
	for _, id := range []string{failedID, successID} {
		physicalID := tenantPrefix + id
		tc.On("DescribeWorkflowExecution", mock.Anything, physicalID, "").Return(nil, serviceerror.NewNotFound("workflow not found")).Once()
		var err error
		if id == failedID {
			err = startErr
		}
		tc.On("ExecuteWorkflow", mock.Anything, mock.MatchedBy(func(opts client.StartWorkflowOptions) bool { return opts.ID == physicalID }), core.ScriptWorkflowName, mock.Anything).
			Run(func(args mock.Arguments) { attempts = append(attempts, args.Get(1).(client.StartWorkflowOptions).ID) }).Return(nil, err).Once()
	}
	ctx := temporalutil.WithTemporalRuntimeContext(t.Context(), temporalutil.TemporalRuntimeContext{Client: tc})
	ctx = tenantcontext.WithTenantUUIDInContext(ctx, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	ctx = tenantcontext.WithTenantIDInContext(ctx, "tenant-a")
	m := core.NewMinimal(ctx, mockstore.NewMockStore(mockstore.MockStoreData{}),
		scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules()),
		worker.NewMockWorker(), workflowexec.NewTenantExecutor(workflowexec.ModeMulti))
	a := externalRemediationTestActivities(t, DefaultExternalRemediationGVR(), map[string][]map[string]any{
		"alpha": {
			externalRemediationObject("request-1", "11111111-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "worker-1"),
			externalRemediationObject("request-2", "22222222-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "worker-2"),
		},
	})
	a.store = &recordingEntrypointStore{entrypoints: []*scriptrt.Entrypoint{testExternalRemediationEntrypoint(t, false, DefaultExternalRemediationGVR(), false)}}
	a.executeWorkflow = m.ExecuteWorkflow
	pending, err := a.getPendingExtRRs(ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	result := runExternalRemediationDispatch(t, a, "alpha", pending)
	if !reflect.DeepEqual(attempts, []string{tenantPrefix + failedID, tenantPrefix + successID}) {
		t.Errorf("Temporal start attempts = %v, want failed request followed by independent request", attempts)
	}
	if result.NumWorkflowsLaunched != 1 || !reflect.DeepEqual(result.WorkflowsLaunched, []string{successID}) {
		t.Errorf("dispatch result = %+v, want only the independent request launched", result)
	}
	if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "request-1") || !strings.Contains(result.Errors[0], startErr.Error()) {
		t.Errorf("dispatch errors = %v, want failed request name and original Temporal error", result.Errors)
	}
}

func TestExternalRemediationGeneratedIDOverridesCustomID(t *testing.T) {
	const tenantPrefix = "tenant-a:aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa:"
	ids := []string{
		"on_external_remediation_remediate.star-handoff-alpha-request-1-11111111",
		"on_external_remediation_remediate.star-handoff-alpha-request-2-22222222",
	}
	tc := temporalmocks.NewClient(t)
	var started []string
	for _, id := range ids {
		physicalID := tenantPrefix + id
		tc.On("DescribeWorkflowExecution", mock.Anything, physicalID, "").Return(nil, serviceerror.NewNotFound("workflow not found")).Once()
		tc.On("DescribeWorkflowExecution", mock.Anything, physicalID, "").Return(&workflowservice.DescribeWorkflowExecutionResponse{
			WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{Status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED},
		}, nil).Once()
		tc.On("ExecuteWorkflow", mock.Anything, mock.MatchedBy(func(opts client.StartWorkflowOptions) bool { return opts.ID == physicalID }), core.ScriptWorkflowName, mock.Anything).
			Run(func(args mock.Arguments) { started = append(started, args.Get(1).(client.StartWorkflowOptions).ID) }).Return(nil, nil).Once()
	}
	ctx := temporalutil.WithTemporalRuntimeContext(t.Context(), temporalutil.TemporalRuntimeContext{Client: tc})
	ctx = tenantcontext.WithTenantUUIDInContext(ctx, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	ctx = tenantcontext.WithTenantIDInContext(ctx, "tenant-a")
	m := core.NewMinimal(ctx, mockstore.NewMockStore(mockstore.MockStoreData{}),
		scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules()),
		worker.NewMockWorker(), workflowexec.NewTenantExecutor(workflowexec.ModeMulti))
	entrypoint := testExternalRemediationEntrypoint(t, false, DefaultExternalRemediationGVR(), true)
	original := *entrypoint.Workflow()
	if original.IDFn == nil {
		t.Fatal("custom workflow ID was not registered")
	}
	a := externalRemediationTestActivities(t, DefaultExternalRemediationGVR(), map[string][]map[string]any{
		"alpha": {
			externalRemediationObject("request-1", "11111111-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "same-worker"),
			externalRemediationObject("request-2", "22222222-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "same-worker"),
		},
	})
	a.store = &recordingEntrypointStore{entrypoints: []*scriptrt.Entrypoint{entrypoint}}
	a.executeWorkflow = m.ExecuteWorkflow
	for attempt := range 2 {
		pending, err := a.getPendingExtRRs(ctx, "alpha")
		if err != nil {
			t.Fatal(err)
		}
		result := runExternalRemediationDispatch(t, a, "alpha", pending)
		wantLaunched := ids
		if attempt == 1 {
			wantLaunched = []string{}
		}
		if result.NumWorkflowsLaunched != len(wantLaunched) || !reflect.DeepEqual(result.WorkflowsLaunched, wantLaunched) || len(result.Errors) != 0 {
			t.Fatalf("dispatch attempt %d = %+v, want launches %v without errors", attempt, result, wantLaunched)
		}
	}
	if !reflect.DeepEqual(started, []string{tenantPrefix + ids[0], tenantPrefix + ids[1]}) {
		t.Errorf("started IDs = %v, want independent generated IDs", started)
	}
	if !reflect.DeepEqual(*entrypoint.Workflow(), original) {
		t.Error("ExtRR dispatch changed the shared workflow definition")
	}
}

func TestExternalRemediationDispatchIndependentRequests(t *testing.T) {
	entrypoint := testExternalRemediationEntrypoint(t, false, DefaultExternalRemediationGVR(), false)
	a := &Activities{store: &recordingEntrypointStore{entrypoints: []*scriptrt.Entrypoint{entrypoint}}}
	requests := []*ExtRR{
		{Name: "request-1", NodeName: "worker-1", UID: "11111111-original", GVR: DefaultExternalRemediationGVR(), HealthEvent: map[string]any{"nodeName": "worker-1"}},
		{Name: "request-2", NodeName: "worker-2", UID: "22222222-original", GVR: DefaultExternalRemediationGVR()},
		{Name: "request-1", NodeName: "worker-1", UID: "33333333-recreated", GVR: DefaultExternalRemediationGVR()},
		{Name: "no-gvr", NodeName: "worker-3"},
	}
	for _, gvr := range []schema.GroupVersionResource{
		{Group: "other.example", Version: "v1", Resource: "externalremediationrequests"},
		{Group: "nvsentinel.dgxc.nvidia.com", Version: "v2", Resource: "externalremediationrequests"},
		{Group: "nvsentinel.dgxc.nvidia.com", Version: "v1", Resource: "otherrequests"},
	} {
		requests = append(requests, &ExtRR{Name: "mismatch", GVR: &GVR{GroupVersionResource: gvr}})
	}
	var calls []core.WorkflowExecutionRequest
	a.executeWorkflow = func(_ context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
		calls = append(calls, req)
		return nil, nil
	}
	first := runExternalRemediationDispatch(t, a, "alpha", requests)
	second := runExternalRemediationDispatch(t, a, "alpha", requests)
	wantIDs := []string{"on_external_remediation_remediate.star-handoff-alpha-request-1-11111111", "on_external_remediation_remediate.star-handoff-alpha-request-2-22222222", "on_external_remediation_remediate.star-handoff-alpha-request-1-33333333"}
	if !reflect.DeepEqual(first.WorkflowsLaunched, wantIDs) || !reflect.DeepEqual(second.WorkflowsLaunched, wantIDs) || len(calls) != 6 {
		t.Fatalf("unstable or colliding identities: first=%+v second=%+v calls=%d", first, second, len(calls))
	}
	if calls[0].Args["cr_name"] != "request-1" || calls[0].Args["node_name"] != "worker-1" || calls[1].Args["cr_name"] != "request-2" || calls[1].Args["node_name"] != "worker-2" {
		t.Fatalf("request arguments leaked: %#v / %#v", calls[0].Args, calls[1].Args)
	}
	if _, ok := calls[1].Args["health_event"]; ok {
		t.Fatal("health event leaked to another request")
	}
	if !reflect.DeepEqual(entrypoint.Args(), map[string]any{"marker": "operator-value"}) {
		t.Fatalf("base args changed: %#v", entrypoint.Args())
	}
}

func TestExternalRemediationDispatchErrors(t *testing.T) {
	for _, launchErr := range []error{core.ErrWorkflowAlreadyExists, core.ErrEntrypointDisabled, core.ErrCircuitBreakerOpen, fmt.Errorf("execution unavailable")} {
		t.Run(launchErr.Error(), func(t *testing.T) {
			a := &Activities{store: &recordingEntrypointStore{entrypoints: []*scriptrt.Entrypoint{testExternalRemediationEntrypoint(t, false, DefaultExternalRemediationGVR(), false)}}}
			calls := 0
			a.executeWorkflow = func(_ context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
				calls++
				if req.Args["cr_name"] == "rejected" {
					return nil, fmt.Errorf("launch: %w", launchErr)
				}
				return nil, nil
			}
			result := runExternalRemediationDispatch(t, a, "alpha", []*ExtRR{
				{Name: "rejected", NodeName: "worker-1", UID: "11111111", GVR: DefaultExternalRemediationGVR()},
				{Name: "independent", NodeName: "worker-2", UID: "22222222", GVR: DefaultExternalRemediationGVR()},
			})
			if calls != 2 || result.NumWorkflowsLaunched != 1 || !reflect.DeepEqual(result.WorkflowsLaunched, []string{"on_external_remediation_remediate.star-handoff-alpha-independent-22222222"}) {
				t.Fatalf("result=%+v calls=%d", result, calls)
			}
			if launchErr == core.ErrWorkflowAlreadyExists {
				if len(result.Errors) != 0 {
					t.Errorf("duplicate reported as error: %v", result.Errors)
				}
				return
			}
			if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "rejected") || !strings.Contains(result.Errors[0], launchErr.Error()) {
				t.Errorf("lost launch error: %v", result.Errors)
			}
		})
	}
}

func runExternalRemediationDispatch(t *testing.T, a *Activities, cluster string, requests []*ExtRR) triggerOnExternalRemediationResult {
	t.Helper()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	ctx = tenantcontext.WithTenantIDInContext(ctx, "tenant-a")
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: ctx})
	env.RegisterActivity(a.triggerOnExternalRemediationWorkflows)
	value, err := env.ExecuteActivity(a.triggerOnExternalRemediationWorkflows, triggerOnExternalRemediationArgs{ClusterName: cluster, PendingExtRRs: requests})
	if err != nil {
		t.Fatal(err)
	}
	var result triggerOnExternalRemediationResult
	if err := value.Get(&result); err != nil {
		t.Fatal(err)
	}
	return result
}

func externalRemediationObject(name, uid, node string) map[string]any {
	return map[string]any{
		"apiVersion": "nvsentinel.dgxc.nvidia.com/v1", "kind": "ExternalRemediationRequest",
		"metadata": map[string]any{"name": name, "uid": uid},
		"spec":     map[string]any{"healthEvent": map[string]any{"nodeName": node, "checkName": "maintenance"}},
		"status":   map[string]any{"conditions": []any{map[string]any{"type": "NVSentinelOwnershipReleased", "status": "True"}, map[string]any{"type": "ExternalRemediationComplete", "status": "Unknown"}}},
	}
}

func externalRemediationTestActivities(t *testing.T, gvr *GVR, itemsByCluster map[string][]map[string]any) *Activities {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cluster, resourcePath, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		items, ok := itemsByCluster[cluster]
		if !ok || r.Method != http.MethodGet || resourcePath != fmt.Sprintf("apis/%s/%s/%s", gvr.Group, gvr.Version, gvr.Resource) {
			t.Errorf("unexpected Kubernetes request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"apiVersion": gvr.Group + "/" + gvr.Version, "kind": "ExternalRemediationRequestList", "metadata": map[string]any{}, "items": items}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	config := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: alpha
  cluster:
    server: %s/alpha
- name: beta
  cluster:
    server: %s/beta
contexts:
- name: alpha
  context:
    cluster: alpha
    user: test
- name: beta
  context:
    cluster: beta
    user: test
users:
- name: test
  user: {}
`, server.URL, server.URL)
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	a := NewActivities(path)
	a.SetClusterNames([]string{"alpha", "beta"})
	return a
}

func testExternalRemediationEntrypoint(t *testing.T, allClusters bool, gvr *GVR, customWorkflowID bool) *scriptrt.Entrypoint {
	t.Helper()
	registration := `kubernetes.on_external_remediation("handoff", wf, "alpha", kubernetes.external_remediation_gvr, args={"marker": "operator-value"})`
	if allClusters {
		registration = `kubernetes.on_external_remediation_all_configured_clusters("handoff", wf, kubernetes.external_remediation_gvr, args={"marker": "operator-value"})`
	}
	if *gvr != *DefaultExternalRemediationGVR() {
		registration = strings.ReplaceAll(registration, "kubernetes.external_remediation_gvr", fmt.Sprintf("kubernetes.gvr(%q, %q, %q)", gvr.Group, gvr.Version, gvr.Resource))
	}
	workflowRegistration := "wf = register_workflow(callback)"
	if customWorkflowID {
		workflowRegistration = "wf = register_workflow(callback, workflow_id=callback_id)"
	}
	km := &Module{}
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(
		scriptrt.WithBuiltin(workflows.NewModule(nil)),
		scriptrt.WithModule(ModuleName, scriptrt.ModuleFunc("kubernetes module", func(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict { return km.ToStarDict(s, l) }, km.StarTypes()...)),
	))
	session, err := rt.LoadScript(&scriptrt.Script{ID: uuid.New(), Name: "remediate.star", Contents: `
def callback(cr_name, node_name, cluster_name, gvr_group, gvr_version, gvr_resource, health_event=None, marker=""):
    """Handle an external remediation request.

    Args:
        cr_name: string, request name.
        node_name: string, node name.
        cluster_name: string, Kubernetes context.
        gvr_group: string, API group.
        gvr_version: string, API version.
        gvr_resource: string, resource name.
    Kwargs:
        health_event: dict[string:any], health event payload.
        marker: string, operator argument.
    """
    return None

def callback_id(cr_name, node_name, cluster_name, gvr_group, gvr_version, gvr_resource, health_event=None, marker=""):
    return node_name
` + workflowRegistration + "\n" + registration})
	if err != nil {
		t.Fatal(err)
	}
	entrypoints, err := session.GetEntrypoints()
	if err != nil {
		t.Fatal(err)
	}
	for _, entrypoint := range entrypoints {
		if entrypoint.Type() == scriptrt.EntrypointTypeOnExternalRemediation && entrypoint.Name() == "handoff" {
			return entrypoint
		}
	}
	t.Fatal("external remediation entrypoint not found")
	return nil
}
