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

func TestDiagnosticEventRoutes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, path, selector string
		args                 listEventsArgs
	}{
		{"pod events", "/api/v1/namespaces/default/events", "involvedObject.name=worker-pod,involvedObject.kind=Pod,involvedObject.uid=instance-1", listEventsArgs{ClusterName: "test", Namespace: "default", ObjectName: "worker-pod", ObjectKind: "Pod", ObjectUID: "instance-1", Limit: 2}},
		{"node events across namespaces", "/api/v1/events", "involvedObject.name=worker-1,involvedObject.kind=Node", listEventsArgs{ClusterName: "test", ObjectName: "worker-1", ObjectKind: "Node", Limit: 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != tc.path {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				q := r.URL.Query()
				gotSelector, parseErr := fields.ParseSelector(q.Get("fieldSelector"))
				wantSelector, wantErr := fields.ParseSelector(tc.selector)
				if parseErr != nil || wantErr != nil || gotSelector.String() != wantSelector.String() || q.Get("labelSelector") != "" || q.Get("limit") != "2" {
					t.Errorf("unexpected query %v", q)
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"apiVersion":"v1","kind":"EventList","metadata":{"resourceVersion":"42"},"items":[{"message":"event details","unknownField":"preserved"}]}`)
			}))
			defer server.Close()
			a := &Activities{kubeConfigPath: writeTestKubeconfig(t, server.URL)}
			result, err := a.listEvents(context.Background(), tc.args)
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Items) != 1 || result.Items[0]["unknownField"] != "preserved" || result.Items[0]["message"] != "event details" || result.ResourceVersion != "42" {
				t.Fatalf("incomplete event page: %#v", result)
			}
		})
	}
}

func TestDiagnosticEventPagination(t *testing.T) {
	t.Parallel()
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		if r.Method != "GET" || r.URL.Path != "/api/v1/namespaces/default/events" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		q := r.URL.Query()
		if q.Get("limit") != "2" || q.Get("labelSelector") != "" || q.Get("fieldSelector") != "involvedObject.name=worker-1" {
			t.Errorf("query %v", q)
		}
		w.Header().Set("Content-Type", "application/json")
		if q.Get("continue") == "" {
			fmt.Fprint(w, `{"apiVersion":"v1","kind":"EventList","metadata":{"continue":"opaque+/=","resourceVersion":"42"},"items":[{"metadata":{"uid":"event-1"},"message":"event details"}]}`)
		} else {
			if q.Get("continue") != "opaque+/=" {
				t.Errorf("bad token %q", q.Get("continue"))
			}
			fmt.Fprint(w, `{"apiVersion":"v1","kind":"EventList","metadata":{"resourceVersion":"42"},"items":[]}`)
		}
	}))
	defer server.Close()
	a := &Activities{kubeConfigPath: writeTestKubeconfig(t, server.URL)}
	args := listEventsArgs{ClusterName: "test", Namespace: "default", ObjectName: "worker-1", Limit: 2}
	first, err := a.listEvents(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Items) != 1 || first.ResourceVersion != "42" || first.ContinueToken != "opaque+/=" || count.Load() != 1 {
		t.Fatalf("first page %#v", first)
	}
	args.ContinueToken = first.ContinueToken
	last, err := a.listEvents(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	if last.Items == nil || len(last.Items) != 0 || last.ContinueToken != "" || count.Load() != 2 {
		t.Fatalf("last page %#v", last)
	}
}

func TestDiagnosticEventValidationAndIsolation(t *testing.T) {
	t.Parallel()
	a := &Activities{kubeConfigPath: "missing-test-config", allowedClusterNames: newAllowedClusterNames([]string{"allowed"})}
	for _, tc := range []struct {
		name string
		args listEventsArgs
	}{
		{"zero limit", listEventsArgs{}},
		{"large limit", listEventsArgs{Limit: 201}},
		{"namespace", listEventsArgs{Namespace: "../default", Limit: 1}},
		{"isolation", listEventsArgs{ClusterName: "other", Limit: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := a.listEvents(context.Background(), tc.args)
			var app *temporal.ApplicationError
			if !errors.As(err, &app) || !app.NonRetryable() || app.Type() != nonRetryableErrorTypeInvalidArgs {
				t.Fatalf("expected permanent invalid-argument error before API access: %v", err)
			}
		})
	}
}

func TestDiagnosticEventHTTPFailures(t *testing.T) {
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

func TestDiagnosticEventBounds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		items []map[string]any
	}{
		{"server ignores limit", []map[string]any{{"metadata": map[string]any{"name": "one"}}, {"metadata": map[string]any{"name": "two"}}}},
		{"oversized object", []map[string]any{{"message": strings.Repeat("x", maxDiagnosticResultBytes)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(map[string]any{"apiVersion": "v1", "kind": "EventList", "items": tc.items}); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			a := &Activities{kubeConfigPath: writeTestKubeconfig(t, server.URL)}
			_, err := a.listEvents(context.Background(), listEventsArgs{ClusterName: "test", Limit: 1})
			var app *temporal.ApplicationError
			if !errors.As(err, &app) || !app.NonRetryable() {
				t.Fatalf("expected bounded result failure: %v", err)
			}
		})
	}
}
