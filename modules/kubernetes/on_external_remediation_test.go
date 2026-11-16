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
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	temporalworker "go.temporal.io/sdk/worker"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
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
			a := externalRemediationTestActivities(t, []map[string]any{candidate, control})
			a.store = &recordingEntrypointStore{entrypoints: []*scriptrt.Entrypoint{testExternalRemediationEntrypoint(t, false)}}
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
	for _, allClusters := range []bool{false, true} {
		for _, cluster := range []string{"alpha", "beta"} {
			t.Run(fmt.Sprintf("all=%t/cluster=%s", allClusters, cluster), func(t *testing.T) {
				entrypoint := testExternalRemediationEntrypoint(t, allClusters)
				store := &recordingEntrypointStore{entrypoints: []*scriptrt.Entrypoint{entrypoint}}
				a := externalRemediationTestActivities(t, []map[string]any{externalRemediationObject("request-1", "11111111-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "worker-1")})
				a.store = store
				ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
				pending, err := a.getPendingExtRRs(ctx, cluster)
				if err != nil {
					t.Fatal(err)
				}
				wantCount := 1
				if !allClusters && cluster == "beta" {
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
					pending = []*ExtRR{{Name: "request-1", NodeName: "worker-1", UID: "11111111-aaaa-aaaa-aaaa-aaaaaaaaaaaa", GVR: DefaultExternalRemediationGVR()}}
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
				result := runExternalRemediationDispatch(t, a, cluster, pending)
				if result.NumWorkflowsLaunched != wantCount || len(requests) != wantCount || len(result.Errors) != 0 {
					t.Fatalf("dispatch result = %+v; requests = %d", result, len(requests))
				}
				if wantCount == 0 {
					return
				}
				req := requests[0]
				wantID := "on_external_remediation_remediate.star-handoff-" + cluster + "-request-1-11111111"
				if req.WorkflowID != wantID || result.WorkflowsLaunched[0] != wantID {
					t.Errorf("workflow IDs = %q, %v, want %q", req.WorkflowID, result.WorkflowsLaunched, wantID)
				}
				if req.ScriptName != "remediate.star" || req.WorkflowName != "callback" || req.Workflow != entrypoint.Workflow() {
					t.Errorf("wrong workflow definition: %+v", req)
				}
				wantArgs := map[string]any{"cr_name": "request-1", "node_name": "worker-1", "cluster_name": cluster, "gvr_group": "nvsentinel.dgxc.nvidia.com", "gvr_version": "v1", "gvr_resource": "externalremediationrequests", "marker": "operator-value", "health_event": map[string]any{"nodeName": "worker-1", "checkName": "maintenance"}}
				if !reflect.DeepEqual(req.Args, wantArgs) {
					t.Errorf("args = %#v, want %#v", req.Args, wantArgs)
				}
				var opts core.ExecuteWorkflowOptions
				for _, opt := range req.Options {
					opt(&opts)
				}
				if !opts.GlobalDedupe || opts.Hostname != "worker-1" {
					t.Errorf("options = %+v", opts)
				}
				if opts.WorkflowIDReusePolicy != enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE || opts.WorkflowIDConflictPolicy != enums.WORKFLOW_ID_CONFLICT_POLICY_FAIL {
					t.Errorf("duplicate policies = %v / %v, want REJECT_DUPLICATE / FAIL", opts.WorkflowIDReusePolicy, opts.WorkflowIDConflictPolicy)
				}
			})
		}
	}
}

func TestExternalRemediationDispatchIndependentRequests(t *testing.T) {
	entrypoint := testExternalRemediationEntrypoint(t, false)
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
			a := &Activities{store: &recordingEntrypointStore{entrypoints: []*scriptrt.Entrypoint{testExternalRemediationEntrypoint(t, false)}}}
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

func externalRemediationTestActivities(t *testing.T, items []map[string]any) *Activities {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/apis/nvsentinel.dgxc.nvidia.com/v1/externalremediationrequests" {
			t.Errorf("unexpected Kubernetes request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"apiVersion": "nvsentinel.dgxc.nvidia.com/v1", "kind": "ExternalRemediationRequestList", "metadata": map[string]any{}, "items": items}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	config := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: test
  cluster:
    server: %s
contexts:
- name: alpha
  context:
    cluster: test
    user: test
- name: beta
  context:
    cluster: test
    user: test
users:
- name: test
  user: {}
`, server.URL)
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	a := NewActivities(path)
	a.SetClusterNames([]string{"alpha", "beta"})
	return a
}

func testExternalRemediationEntrypoint(t *testing.T, allClusters bool) *scriptrt.Entrypoint {
	t.Helper()
	registration := `kubernetes.on_external_remediation("handoff", wf, "alpha", kubernetes.external_remediation_gvr, args={"marker": "operator-value"})`
	if allClusters {
		registration = `kubernetes.on_external_remediation_all_configured_clusters("handoff", wf, kubernetes.external_remediation_gvr, args={"marker": "operator-value"})`
	}
	km := &Module{}
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(
		scriptrt.WithBuiltin(workflows.NewModule(nil)),
		scriptrt.WithModule(ModuleName, scriptrt.ModuleFunc("kubernetes module", func(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict { return km.ToStarDict(s, l) }, km.StarTypes()...)),
	))
	session, err := rt.LoadScript(&scriptrt.Script{ID: uuid.New(), Name: "remediate.star", Contents: `
def callback(cr_name, node_name, cluster_name, gvr_group, gvr_version, gvr_resource, health_event=None, marker=""):
    return None

wf = register_workflow(callback)
` + registration})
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
