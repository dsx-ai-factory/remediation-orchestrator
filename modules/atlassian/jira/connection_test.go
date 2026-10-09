// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jira

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestEnsureWorkItemReadsBareKeyDirectly(t *testing.T) {
	tests := []struct {
		deploymentType string
		issuePath      string
	}{
		{deploymentType: "Cloud", issuePath: "/rest/api/3/issue/DEMO-1"},
		{deploymentType: "Server", issuePath: "/rest/api/2/issue/DEMO-1"},
	}
	for _, test := range tests {
		t.Run(test.deploymentType, func(t *testing.T) {
			server, requests := newWorkItemServer(t, test.deploymentType, http.StatusOK)
			defer server.Close()
			env := newEnsureWorkItemEnv(t, server.URL)

			key, err := executeEnsureWorkItem(env, "DEMO-1")
			if err != nil {
				t.Fatalf("EnsureWorkItem failed: %v", err)
			}
			if key != "DEMO-1" {
				t.Fatalf("EnsureWorkItem key = %q, want DEMO-1", key)
			}
			if got := requests(); !slices.Equal(got, []string{test.issuePath}) {
				t.Fatalf("requests = %v, want [%s]", got, test.issuePath)
			}
		})
	}
}

func TestEnsureWorkItemMissingBareKeyIsNotFound(t *testing.T) {
	server, _ := newWorkItemServer(t, "Cloud", http.StatusNotFound)
	defer server.Close()
	env := newEnsureWorkItemEnv(t, server.URL)

	if _, err := executeEnsureWorkItem(env, "DEMO-1"); !isNotFoundErr(err) {
		t.Fatalf("EnsureWorkItem error = %v, want not found", err)
	}
}

func TestEnsureWorkItemSearchesBareKeyBeforeVersion(t *testing.T) {
	server, requests := newWorkItemServer(t, "Cloud", http.StatusOK)
	defer server.Close()
	env := newEnsureWorkItemEnv(t, server.URL)
	env.OnGetVersion(ensureWorkItemByKeyVersion, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)

	if _, err := executeEnsureWorkItem(env, "DEMO-1"); !isNotFoundErr(err) {
		t.Fatalf("EnsureWorkItem error = %v, want not found from search", err)
	}
	if got := requests(); !slices.Equal(got, []string{"/rest/api/3/search/jql"}) {
		t.Fatalf("requests = %v, want [/rest/api/3/search/jql]", got)
	}
}

// newWorkItemServer fakes a Jira whose search index has no issues and whose
// issue endpoint answers DEMO-1 with issueStatus. It returns the paths of the
// requests made after version detection.
func newWorkItemServer(t *testing.T, deploymentType string, issueStatus int) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/rest/api/2/serverInfo" {
			_, _ = fmt.Fprintf(w, `{"deploymentType":%q}`, deploymentType)
			return
		}
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch {
		case strings.Contains(r.URL.Path, "/search"):
			_, _ = io.WriteString(w, `{"issues":[]}`)
		case strings.HasSuffix(r.URL.Path, "/issue/DEMO-1"):
			if got := r.URL.Query().Get("fields"); got != "project,issuetype" {
				t.Errorf("issue fields = %q, want project,issuetype", got)
			}
			if issueStatus != http.StatusOK {
				w.WriteHeader(issueStatus)
				_, _ = io.WriteString(w, `{"errorMessages":["Issue does not exist"]}`)
				return
			}
			_, _ = io.WriteString(w, `{"id":"10001","key":"DEMO-1","fields":{"project":{"key":"DEMO","projectTypeKey":"service_desk"}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	return server, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(paths)
	}
}

func newEnsureWorkItemEnv(t *testing.T, url string) *testsuite.TestWorkflowEnvironment {
	t.Helper()
	worker := &recordingWorker{activities: map[string]any{}}
	registerConnectionActivities(worker, newJiraClientProvider(map[string]*ConnectionConfig{"test": basicJiraConnection(url)}))
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	for _, name := range []string{ActivitySearch, ActivityGetWorkItem} {
		env.RegisterActivityWithOptions(worker.activities[ModuleName+"/"+name], activity.RegisterOptions{Name: ModuleName + "/" + name})
	}
	return env
}

func executeEnsureWorkItem(env *testsuite.TestWorkflowEnvironment, query string) (string, error) {
	env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
		wi, err := (&Connection{Name: "test"}).EnsureWorkItem(ctx, query, nil)
		if err != nil {
			return "", err
		}
		return wi.Key, nil
	})
	if err := env.GetWorkflowError(); err != nil {
		return "", err
	}
	var key string
	if err := env.GetWorkflowResult(&key); err != nil {
		return "", err
	}
	return key, nil
}
