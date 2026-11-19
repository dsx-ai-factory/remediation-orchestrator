// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"go.temporal.io/sdk/temporal"
	"k8s.io/apimachinery/pkg/fields"
)

func TestDiagnosticGetPod(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v1/namespaces/default/pods/worker-pod" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"worker-pod","uid":"instance-1"},"spec":{"initContainers":[{"name":"init","image":"example/init:v1"}],"containers":[{"name":"worker","image":"example/worker:v1"}]},"status":{"containerStatuses":[{"name":"worker","restartCount":2,"imageID":"example/worker@sha256:example"}],"futureField":"preserved"}}`)
	}))
	defer server.Close()
	a := &Activities{kubeConfigPath: writeTestKubeconfig(t, server.URL)}
	result, err := a.getPod(context.Background(), getPodArgs{ClusterName: "test", Namespace: "default", PodName: "worker-pod"})
	if err != nil {
		t.Fatal(err)
	}
	status := result.Object["status"].(map[string]any)
	if result.Object["metadata"].(map[string]any)["uid"] != "instance-1" || status["futureField"] != "preserved" || result.Object["spec"].(map[string]any)["initContainers"] == nil || status["containerStatuses"] == nil {
		t.Fatalf("full Pod fields missing: %#v", result)
	}
}

func TestDiagnosticSpecificResourceRoutes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, path, kind, label, selector string
		read                              func(*Activities) (*diagnosticPage, error)
	}{
		{"pods on node", "/api/v1/namespaces/default/pods", "PodList", "app=worker", "spec.nodeName=worker-1", func(a *Activities) (*diagnosticPage, error) {
			return a.listPodResources(context.Background(), listPodResourcesArgs{ClusterName: "test", Namespace: "default", NodeName: "worker-1", LabelSelector: "app=worker", Limit: 2})
		}},
		{"pods across namespaces", "/api/v1/pods", "PodList", "", "", func(a *Activities) (*diagnosticPage, error) {
			return a.listPodResources(context.Background(), listPodResourcesArgs{ClusterName: "test", Limit: 2})
		}},
		{"pod events", "/api/v1/namespaces/default/events", "EventList", "", "involvedObject.name=worker-pod,involvedObject.kind=Pod,involvedObject.uid=instance-1", func(a *Activities) (*diagnosticPage, error) {
			return a.listEvents(context.Background(), listEventsArgs{ClusterName: "test", Namespace: "default", ObjectName: "worker-pod", ObjectKind: "Pod", ObjectUID: "instance-1", Limit: 2})
		}},
		{"node events across namespaces", "/api/v1/events", "EventList", "", "involvedObject.name=worker-1,involvedObject.kind=Node", func(a *Activities) (*diagnosticPage, error) {
			return a.listEvents(context.Background(), listEventsArgs{ClusterName: "test", ObjectName: "worker-1", ObjectKind: "Node", Limit: 2})
		}},
		{"daemonsets", "/apis/apps/v1/namespaces/default/daemonsets", "DaemonSetList", "app=agent", "", func(a *Activities) (*diagnosticPage, error) {
			return a.listDaemonSets(context.Background(), listDaemonSetsArgs{ClusterName: "test", Namespace: "default", LabelSelector: "app=agent", Limit: 2})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != tc.path {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				q := r.URL.Query()
				gotSelector, parseErr := fields.ParseSelector(q.Get("fieldSelector"))
				wantSelector, wantErr := fields.ParseSelector(tc.selector)
				if parseErr != nil || wantErr != nil || gotSelector.String() != wantSelector.String() || q.Get("labelSelector") != tc.label || q.Get("limit") != "2" {
					t.Errorf("unexpected query %v", q)
				}
				w.Header().Set("Content-Type", "application/json")
				version := "v1"
				item := map[string]any{"metadata": map[string]any{"uid": "instance-1"}, "unknownField": "preserved"}
				switch tc.kind {
				case "PodList":
					item["spec"] = map[string]any{"nodeName": "worker-1", "containers": []any{map[string]any{"name": "worker", "image": "example/worker:v1"}}}
				case "EventList":
					item["involvedObject"] = map[string]any{"kind": "Pod", "name": "worker-pod", "uid": "instance-1"}
					item["message"] = "event details"
				case "DaemonSetList":
					version = "apps/v1"
					item["spec"] = map[string]any{"template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "agent", "image": "example/agent:v1"}}}}}
				}
				if encodeErr := json.NewEncoder(w).Encode(map[string]any{"apiVersion": version, "kind": tc.kind, "metadata": map[string]any{"resourceVersion": "42"}, "items": []any{item}}); encodeErr != nil {
					t.Error(encodeErr)
				}
			}))
			defer server.Close()
			result, err := tc.read(&Activities{kubeConfigPath: writeTestKubeconfig(t, server.URL)})
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Items) != 1 || result.Items[0]["unknownField"] != "preserved" || result.ResourceVersion != "42" {
				t.Fatalf("incomplete resource page: %#v", result)
			}
		})
	}
}

func TestDiagnosticResourcePagination(t *testing.T) {
	t.Parallel()
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if r.Method != "GET" || r.URL.Path != "/api/v1/namespaces/default/pods" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		q := r.URL.Query()
		if q.Get("limit") != "2" || q.Get("labelSelector") != "app=worker" || q.Get("fieldSelector") != "spec.nodeName=worker-1" {
			t.Errorf("query %v", q)
		}
		w.Header().Set("Content-Type", "application/json")
		if q.Get("continue") == "" {
			fmt.Fprint(w, `{"apiVersion":"v1","kind":"PodList","metadata":{"continue":"opaque+/=","resourceVersion":"42"},"items":[{"metadata":{"uid":"pod-1"},"spec":{"nodeName":"worker-1"}}]}`)
		} else {
			if q.Get("continue") != "opaque+/=" {
				t.Errorf("bad token %q", q.Get("continue"))
			}
			fmt.Fprint(w, `{"apiVersion":"v1","kind":"PodList","metadata":{"resourceVersion":"42"},"items":[]}`)
		}
	}))
	defer server.Close()
	a := &Activities{kubeConfigPath: writeTestKubeconfig(t, server.URL)}
	args := listPodResourcesArgs{ClusterName: "test", Namespace: "default", NodeName: "worker-1", LabelSelector: "app=worker", Limit: 2}
	first, err := a.listPodResources(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Items) != 1 || first.ResourceVersion != "42" || first.ContinueToken != "opaque+/=" || count.Load() != 1 {
		t.Fatalf("first page %#v", first)
	}
	args.ContinueToken = first.ContinueToken
	last, err := a.listPodResources(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if last.Items == nil || len(last.Items) != 0 || last.ContinueToken != "" || count.Load() != 2 {
		t.Fatalf("last page %#v", last)
	}
}

func TestDiagnosticReadValidationAndIsolation(t *testing.T) {
	t.Parallel()
	a := &Activities{kubeConfigPath: "missing-test-config", allowedClusterNames: newAllowedClusterNames([]string{"allowed"})}
	for _, tc := range []struct {
		name string
		read func() error
	}{
		{"pod namespace required", func() error { _, err := a.getPod(context.Background(), getPodArgs{PodName: "worker"}); return err }},
		{"pod name required", func() error { _, err := a.getPod(context.Background(), getPodArgs{Namespace: "default"}); return err }},
		{"pod path", func() error {
			_, err := a.getPod(context.Background(), getPodArgs{Namespace: "default", PodName: "../worker"})
			return err
		}},
		{"zero limit", func() error { _, err := a.listPodResources(context.Background(), listPodResourcesArgs{}); return err }},
		{"large limit", func() error { _, err := a.listEvents(context.Background(), listEventsArgs{Limit: 201}); return err }},
		{"namespace", func() error {
			_, err := a.listPodResources(context.Background(), listPodResourcesArgs{Namespace: "../default", Limit: 1})
			return err
		}},
		{"node", func() error {
			_, err := a.listPodResources(context.Background(), listPodResourcesArgs{NodeName: "../worker", Limit: 1})
			return err
		}},
		{"labels", func() error {
			_, err := a.listDaemonSets(context.Background(), listDaemonSetsArgs{Namespace: "default", LabelSelector: "x in (", Limit: 1})
			return err
		}},
		{"daemonset namespace", func() error {
			_, err := a.listDaemonSets(context.Background(), listDaemonSetsArgs{Limit: 1})
			return err
		}},
		{"isolation", func() error {
			_, err := a.listPodResources(context.Background(), listPodResourcesArgs{ClusterName: "other", Limit: 1})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.read()
			var app *temporal.ApplicationError
			if !errors.As(err, &app) || !app.NonRetryable() || app.Type() != nonRetryableErrorTypeInvalidArgs {
				t.Fatalf("expected permanent invalid-argument error before API access: %v", err)
			}
		})
	}
}

func TestDiagnosticReadHTTPFailures(t *testing.T) {
	t.Parallel()
	for _, code := range []int{400, 401, 403, 404, 410, 500} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(code)
				fmt.Fprintf(w, `{"apiVersion":"v1","kind":"Status","status":"Failure","message":"test failure","code":%d}`, code)
			}))
			defer server.Close()
			a := &Activities{kubeConfigPath: writeTestKubeconfig(t, server.URL)}
			_, err := a.listEvents(context.Background(), listEventsArgs{ClusterName: "test", Limit: 1})
			var app *temporal.ApplicationError
			permanent := errors.As(err, &app) && app.NonRetryable()
			if err == nil || permanent != (code < 500) {
				t.Fatalf("code %d error %v nonretryable %v", code, err, permanent)
			}
		})
	}
}

func TestDiagnosticResourceBounds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		items []map[string]any
	}{
		{"server ignores limit", []map[string]any{{"metadata": map[string]any{"name": "one"}}, {"metadata": map[string]any{"name": "two"}}}},
		{"oversized object", []map[string]any{{"spec": map[string]any{"data": strings.Repeat("x", maxDiagnosticResultBytes)}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "PodList", "items": tc.items}); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			a := &Activities{kubeConfigPath: writeTestKubeconfig(t, server.URL)}
			_, err := a.listPodResources(context.Background(), listPodResourcesArgs{ClusterName: "test", Limit: 1})
			var app *temporal.ApplicationError
			if !errors.As(err, &app) || !app.NonRetryable() {
				t.Fatalf("expected bounded result failure: %v", err)
			}
		})
	}
}

func TestDiagnosticGetPodPayloadBound(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "Pod", "status": map[string]any{"message": strings.Repeat("x", maxDiagnosticResultBytes)}}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	a := &Activities{kubeConfigPath: writeTestKubeconfig(t, server.URL)}
	result, err := a.getPod(context.Background(), getPodArgs{ClusterName: "test", Namespace: "default", PodName: "worker-pod"})
	var app *temporal.ApplicationError
	if result != nil || !errors.As(err, &app) || !app.NonRetryable() {
		t.Fatalf("oversized Pod must fail without partial output: %#v %v", result, err)
	}
}
