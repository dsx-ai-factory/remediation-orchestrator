// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"go.temporal.io/sdk/temporal"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func TestGetPendingNativeRequests(t *testing.T) {
	tests := []struct {
		name, group, version, resource, spec string
		want                                 []string
		wantErr                              bool
	}{
		{name: "maintenance", group: "nvsentinel.dgxc.nvidia.com", version: "v1", resource: "maintenancerequests", spec: `{"healthEvent":{"nodeName":"worker-1"},"nodeName":"wrong"}`, want: []string{"worker-1"}},
		{name: "validation single", group: "nvsentinel.nvidia.com", version: "v1alpha1", resource: "validationrequests", spec: `{"nodes":[{"name":"worker-1"}]}`, want: []string{"worker-1"}},
		{name: "validation multiple", group: "nvsentinel.nvidia.com", version: "v1alpha1", resource: "validationrequests", spec: `{"nodes":[{"name":"worker-1"},{"name":"worker-2"}]}`, want: []string{"worker-1", "worker-2"}},
		{name: "validation malformed", group: "nvsentinel.nvidia.com", version: "v1alpha1", resource: "validationrequests", spec: `{"nodes":[{"name":"worker-1"},{}]}`, wantErr: true},
		{name: "validation empty", group: "nvsentinel.nvidia.com", version: "v1alpha1", resource: "validationrequests", spec: `{"nodes":[]}`},
		{name: "drain", group: "nvsentinel.nvidia.com", version: "v1alpha1", resource: "drainrequests", spec: `{"nodeName":"worker-1"}`, want: []string{"worker-1"}},
		{name: "existing custom resource", group: "example.com", version: "v1", resource: "requests", spec: `{"nodeName":"worker-1"}`, want: []string{"worker-1"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/apis/"+tc.group+"/"+tc.version+"/"+tc.resource {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"apiVersion":%q,"kind":"List","items":[{"metadata":{"name":"pending","namespace":"team-a","uid":"request-uid"},"spec":%s},{"metadata":{"name":"complete"},"spec":%s,"status":{"completionTime":"2026-01-01T00:00:00Z"}}]}`, tc.group+"/"+tc.version, tc.spec, tc.spec)
			}))
			defer server.Close()
			_, _, entrypoint := crCallbackScript(t, tc.group, tc.version, tc.resource, false)
			a := NewActivities(writeTestKubeconfig(t, server.URL))
			a.store = &recordingEntrypointStore{entrypoints: []*scriptrt.Entrypoint{entrypoint}}
			got, err := a.getPendingCRs(t.Context(), "test")
			if (err != nil) != tc.wantErr {
				t.Fatalf("getPendingCRs error = %v", err)
			}
			if tc.wantErr {
				return
			}
			if len(tc.want) == 0 {
				if len(got) != 0 {
					t.Fatalf("pending = %+v", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("pending = %+v", got)
			}
			cr := got[0]
			if !reflect.DeepEqual(cr.NodeNames, tc.want) || cr.Namespace != "team-a" || cr.UID != "request-uid" {
				t.Fatalf("pending = %+v", cr)
			}
			wantName := ""
			if len(tc.want) == 1 {
				wantName = tc.want[0]
			}
			if cr.NodeName != wantName {
				t.Fatalf("node_name = %q, want %q", cr.NodeName, wantName)
			}
		})
	}
}

func TestCRNamespaceReadAndGuardedConditionWrite(t *testing.T) {
	for _, tc := range []struct {
		name, namespace, expectedUID, change string
		wantErr                              bool
	}{
		{name: "namespace a", namespace: "team-a", expectedUID: "uid-team-a"},
		{name: "namespace b", namespace: "team-b", expectedUID: "uid-team-b"},
		{name: "cluster scoped guarded", expectedUID: "uid-"},
		{name: "cluster scoped legacy"},
		{name: "stale UID before read", namespace: "team-a", expectedUID: "old-uid", wantErr: true},
		{name: "replacement after read", namespace: "team-a", expectedUID: "uid-team-a", change: "uid", wantErr: true},
		{name: "version changed after read", namespace: "team-a", expectedUID: "uid-team-a", change: "resourceVersion", wantErr: true},
		{name: "namespace requires UID", namespace: "team-a", wantErr: true},
		{name: "missing resource version", namespace: "team-a", expectedUID: "uid-team-a", change: "missing-version", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			objects := map[string]map[string]any{}
			for _, ns := range []string{"team-a", "team-b", ""} {
				objects[ns] = map[string]any{"apiVersion": "nvsentinel.nvidia.com/v1alpha1", "kind": "DrainRequest", "metadata": map[string]any{"name": "same-name", "namespace": ns, "uid": "uid-" + ns, "resourceVersion": "7"}, "status": map[string]any{"phase": "Pending", "conditions": []any{map[string]any{"type": "Other", "status": "True"}, map[string]any{"type": "DrainComplete", "status": "True", "lastTransitionTime": "2026-01-01T00:00:00Z"}}}}
			}
			if tc.change == "missing-version" {
				delete(objects[tc.namespace]["metadata"].(map[string]any), "resourceVersion")
			}
			writes := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				ns := ""
				base := "/apis/nvsentinel.nvidia.com/v1alpha1/"
				path := strings.TrimPrefix(r.URL.Path, base)
				if strings.HasPrefix(path, "namespaces/") {
					parts := strings.Split(path, "/")
					ns = parts[1]
					path = strings.Join(parts[2:], "/")
				}
				if !strings.HasPrefix(r.URL.Path, base) || (path != "drainrequests/same-name" && path != "drainrequests/same-name/status") {
					t.Errorf("unexpected path: %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				obj := objects[ns]
				if r.Method == "GET" {
					json.NewEncoder(w).Encode(obj)
					return
				}
				writes++
				if !strings.HasSuffix(path, "/status") {
					t.Error("write did not use status subresource")
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				if tc.expectedUID == "" {
					if r.Method != "PUT" {
						t.Errorf("legacy method = %s", r.Method)
					}
					if err := json.Unmarshal(body, &obj); err != nil {
						t.Error(err)
						return
					}
				} else {
					if r.Method != "PATCH" || r.Header.Get("Content-Type") != "application/json-patch+json" {
						t.Errorf("guarded request = %s %s", r.Method, r.Header.Get("Content-Type"))
					}
					metadata := obj["metadata"].(map[string]any)
					if tc.change == "uid" {
						metadata["uid"] = "replacement-uid"
						metadata["resourceVersion"] = "7"
					}
					if tc.change == "resourceVersion" {
						metadata["resourceVersion"] = "8"
					}
					var patch []struct {
						Op    string `json:"op"`
						Path  string `json:"path"`
						Value any    `json:"value"`
					}
					if err := json.Unmarshal(body, &patch); err != nil {
						t.Error(err)
						return
					}
					if len(patch) != 3 || patch[0].Op != "test" || patch[0].Path != "/metadata/uid" || patch[1].Op != "test" || patch[1].Path != "/metadata/resourceVersion" || patch[2].Op != "add" || patch[2].Path != "/status" {
						t.Errorf("unguarded patch: %s", body)
						http.Error(w, "invalid patch", http.StatusBadRequest)
						return
					}
					if patch[0].Value != metadata["uid"] || patch[1].Value != metadata["resourceVersion"] {
						w.WriteHeader(http.StatusConflict)
						fmt.Fprint(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","reason":"Conflict","code":409}`)
						return
					}
					obj["status"] = patch[2].Value
				}
				objects[ns] = obj
				json.NewEncoder(w).Encode(obj)
			}))
			defer server.Close()
			a := NewActivities(writeTestKubeconfig(t, server.URL))
			gvr := &GVR{GroupVersionResource: schema.GroupVersionResource{Group: "nvsentinel.nvidia.com", Version: "v1alpha1", Resource: "drainrequests"}}
			read, readErr := a.getCR(t.Context(), getCRArgs{ClusterName: "test", CRName: "same-name", GVR: gvr, Namespace: tc.namespace, ExpectedUID: tc.expectedUID})
			if tc.name == "stale UID before read" {
				if readErr == nil || !temporal.IsApplicationError(readErr) {
					t.Fatalf("stale read error = %v", readErr)
				}
			} else if readErr != nil {
				t.Fatal(readErr)
			} else if read.Object["metadata"].(map[string]any)["namespace"] != tc.namespace {
				t.Fatalf("read = %+v", read)
			}
			_, err := a.setCRStatusCondition(t.Context(), setCRStatusConditionArgs{ClusterName: "test", CRName: "same-name", GVR: gvr, Namespace: tc.namespace, ExpectedUID: tc.expectedUID, Condition: metav1.Condition{Type: "DrainComplete", Status: metav1.ConditionTrue, Reason: "Complete", Message: "drain completed"}})
			if (err != nil) != tc.wantErr {
				t.Fatalf("condition write error = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr {
				if (tc.change == "uid" || tc.change == "resourceVersion") && writes != 1 {
					t.Fatalf("writes = %d, want guarded attempt", writes)
				}
				if tc.change != "uid" && tc.change != "resourceVersion" && writes != 0 {
					t.Fatalf("writes = %d, want none", writes)
				}
				return
			}
			if writes != 1 {
				t.Fatalf("writes = %d", writes)
			}
			for ns, obj := range objects {
				status := obj["status"].(map[string]any)
				conditions := status["conditions"].([]any)
				condition := conditions[1].(map[string]any)
				if len(conditions) != 2 || status["phase"] != "Pending" || condition["lastTransitionTime"] != "2026-01-01T00:00:00Z" {
					t.Fatalf("status = %+v", status)
				}
				_, changed := condition["reason"]
				if changed != (ns == tc.namespace) {
					t.Fatalf("namespace %q changed = %v", ns, changed)
				}
			}
		})
	}
}
