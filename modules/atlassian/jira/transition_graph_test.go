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
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

// The workflow is Open -> In Progress -> Done, plus a global transition to
// Canceled and a self-transition on In Progress that the graph drops. The
// global transition carries a link, which must not limit it to that status,
// and a transition with no target must not add an empty status.
const transitionGraphWorkflows = `{
	"statuses":[
		{"id":"1","name":"Open","statusReference":"1"},
		{"id":"2","name":"In Progress","statusReference":"2"},
		{"id":"3","name":"Done","statusReference":"3"},
		{"id":"4","name":"Canceled","statusReference":"4"}],
	"workflows":[{
		"statuses":[{"statusReference":"1"},{"statusReference":"2"},{"statusReference":"3"},{"statusReference":"4"}],
		"transitions":[
			{"type":"INITIAL","toStatusReference":"1","links":[]},
			{"type":"DIRECTED","toStatusReference":"2","links":[{"fromStatusReference":"1"},{"fromStatusReference":"2"}]},
			{"type":"DIRECTED","toStatusReference":"3","links":[{"fromStatusReference":"2"}]},
			{"type":"DIRECTED","toStatusReference":"","links":[{"fromStatusReference":"1"}]},
			{"type":"GLOBAL","toStatusReference":"4","links":[{"fromStatusReference":"1"}]}]}]}`

const transitionGraphProjectStatuses = `[
	{"id":"999","statuses":[{"id":"9","name":"Other"}]},
	{"id":"200","statuses":[
		{"id":"1","name":"Open"},
		{"id":"2","name":"In Progress"},
		{"id":"3","name":"Done"},
		{"id":"4","name":"Canceled"}]}]`

// The probe finds DEMO-1 in Open and DEMO-2 in In Progress. The search index
// still lists DEMO-3 under Done although it has moved back to In Progress, so
// Done must be skipped. No work item sits in Canceled.
var transitionGraphIssues = map[string]string{
	"10": `{"id":"10","fields":{"status":{"id":"1"}},"transitions":[
		{"id":"21","name":"Start","to":{"id":"2","name":"In Progress"}},
		{"id":"22","name":"Cancel","to":{"id":"4","name":"Canceled"}}]}`,
	"11": `{"id":"11","fields":{"status":{"id":"2"}},"transitions":[
		{"id":"23","name":"Finish","to":{"id":"3","name":"Done"}},
		{"id":"24","name":"Restart","to":{"id":"2","name":"In Progress"}}]}`,
	"12": `{"id":"12","fields":{"status":{"id":"2"}},"transitions":[
		{"id":"23","name":"Finish","to":{"id":"3","name":"Done"}}]}`,
}

type transitionGraphServer struct {
	t             *testing.T
	apiVersion    int
	workflowsCode int
	workflowsBody string
	mu            sync.Mutex
	paths         []string
}

func (s *transitionGraphServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.paths = append(s.paths, r.URL.Path)
	s.mu.Unlock()

	api := fmt.Sprintf("/rest/api/%d", s.apiVersion)
	searchPath := api + "/search/jql"
	if s.apiVersion == 2 {
		searchPath = api + "/search"
	}

	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/rest/api/2/serverInfo":
		if s.apiVersion == 2 {
			_, _ = io.WriteString(w, `{"deploymentType":"Server"}`)
		} else {
			_, _ = io.WriteString(w, `{"deploymentType":"Cloud"}`)
		}
	case r.URL.Path == api+"/project/DEMO":
		_, _ = io.WriteString(w, `{"id":"100","key":"DEMO"}`)
	case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/workflows":
		if got := r.URL.Query().Get("useTransitionLinksFormat"); got != "true" {
			s.t.Errorf("useTransitionLinksFormat = %q, want true", got)
		}
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"projectId":"100"`) || !strings.Contains(string(body), `"issueTypeId":"200"`) {
			s.t.Errorf("workflow search body = %s, want project 100 and issue type 200", body)
		}
		w.WriteHeader(s.workflowsCode)
		if s.workflowsCode == http.StatusOK {
			_, _ = io.WriteString(w, s.workflowsBody)
		} else {
			_, _ = io.WriteString(w, `{"errorMessages":["denied"]}`)
		}
	case r.URL.Path == api+"/project/100/statuses":
		_, _ = io.WriteString(w, transitionGraphProjectStatuses)
	case r.Method == http.MethodPost && r.URL.Path == searchPath:
		var payload struct {
			JQL string `json:"jql"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			s.t.Errorf("decoding search body: %v", err)
		}
		switch {
		case strings.Contains(payload.JQL, "status = 1 "):
			_, _ = io.WriteString(w, `{"issues":[{"id":"10","key":"DEMO-1"}]}`)
		case strings.Contains(payload.JQL, "status = 2 "):
			_, _ = io.WriteString(w, `{"issues":[{"id":"11","key":"DEMO-2"}]}`)
		case strings.Contains(payload.JQL, "status = 3 "):
			_, _ = io.WriteString(w, `{"issues":[{"id":"12","key":"DEMO-3"}]}`)
		default:
			_, _ = io.WriteString(w, `{"issues":[]}`)
		}
	case strings.HasPrefix(r.URL.Path, api+"/issue/"):
		if got := r.URL.Query().Get("expand"); got != "transitions" {
			s.t.Errorf("expand = %q, want transitions", got)
		}
		body, ok := transitionGraphIssues[strings.TrimPrefix(r.URL.Path, api+"/issue/")]
		if !ok {
			s.t.Errorf("unexpected work item %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, body)
	default:
		s.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}
}

func (s *transitionGraphServer) requested(path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.paths {
		if p == path {
			return true
		}
	}
	return false
}

func runTransitionGraphActivity(t *testing.T, handler *transitionGraphServer) (*transitionGraphResult, error) {
	t.Helper()
	handler.t = t
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	worker := &recordingWorker{activities: map[string]any{}}
	registerTransitionGraphActivity(worker, newJiraClientProvider(map[string]*ConnectionConfig{
		"test": basicJiraConnection(server.URL),
	}))
	fn, ok := worker.activities[ModuleName+"/"+ActivityTransitionGraph].(func(context.Context, transitionGraphArgs) (*transitionGraphResult, error))
	if !ok {
		t.Fatal("transition graph activity was not registered with expected type")
	}
	return fn(context.Background(), transitionGraphArgs{
		Connection:  &Connection{Name: "test"},
		ProjectKey:  "DEMO",
		IssueTypeID: "200",
	})
}

// probedGraph is what the probe recovers from transitionGraphIssues.
var probedGraph = map[string][]string{
	"Open":        {"Canceled", "In Progress"},
	"In Progress": {"Done"},
}

func TestTransitionGraphReadsWorkflowDefinition(t *testing.T) {
	server := &transitionGraphServer{apiVersion: 3, workflowsCode: http.StatusOK, workflowsBody: transitionGraphWorkflows}
	result, err := runTransitionGraphActivity(t, server)
	if err != nil {
		t.Fatalf("activity failed: %v", err)
	}
	want := map[string][]string{
		"Open":        {"Canceled", "In Progress"},
		"In Progress": {"Canceled", "Done"},
		"Done":        {"Canceled"},
		"Canceled":    {},
	}
	if !reflect.DeepEqual(result.Graph, want) {
		t.Fatalf("graph = %v, want %v", result.Graph, want)
	}
	if server.requested("/rest/api/3/project/100/statuses") {
		t.Fatal("probed statuses even though the workflow definition was readable")
	}
}

func TestTransitionGraphProbesWhenWorkflowsForbidden(t *testing.T) {
	server := &transitionGraphServer{apiVersion: 3, workflowsCode: http.StatusForbidden}
	result, err := runTransitionGraphActivity(t, server)
	if err != nil {
		t.Fatalf("activity failed: %v", err)
	}
	if !reflect.DeepEqual(result.Graph, probedGraph) {
		t.Fatalf("graph = %v, want %v", result.Graph, probedGraph)
	}
	if !server.requested("/rest/api/3/workflows") {
		t.Fatal("did not try the workflow definition first")
	}
}

func TestTransitionGraphProbesWhenNoWorkflowReturned(t *testing.T) {
	server := &transitionGraphServer{apiVersion: 3, workflowsCode: http.StatusOK, workflowsBody: `{"statuses":[],"workflows":[]}`}
	result, err := runTransitionGraphActivity(t, server)
	if err != nil {
		t.Fatalf("activity failed: %v", err)
	}
	if !reflect.DeepEqual(result.Graph, probedGraph) {
		t.Fatalf("graph = %v, want %v", result.Graph, probedGraph)
	}
}

// Server and Data Center have no bulk workflows endpoint, so they always probe.
func TestTransitionGraphProbesOnServer(t *testing.T) {
	server := &transitionGraphServer{apiVersion: 2}
	result, err := runTransitionGraphActivity(t, server)
	if err != nil {
		t.Fatalf("activity failed: %v", err)
	}
	if !reflect.DeepEqual(result.Graph, probedGraph) {
		t.Fatalf("graph = %v, want %v", result.Graph, probedGraph)
	}
	if server.requested("/rest/api/3/workflows") {
		t.Fatal("called the v3 workflows endpoint on a v2 server")
	}
}

func TestTransitionGraphReturnsOtherWorkflowErrors(t *testing.T) {
	server := &transitionGraphServer{apiVersion: 3, workflowsCode: http.StatusUnauthorized}
	_, err := runTransitionGraphActivity(t, server)
	if err == nil {
		t.Fatal("activity succeeded, want the 401 error")
	}
	if server.requested("/rest/api/3/project/100/statuses") {
		t.Fatal("fell back to probing on an error other than 403")
	}
}

// The jira.sm.legacy connection pins a service desk and request type, which
// resolve to the project key and issue type the activity is called with.
func TestLegacyServiceManagementConnectionTransitionGraph(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(func(_ context.Context, args smGetServiceDeskArgs) (*smGetServiceDeskResult, error) {
		return &smGetServiceDeskResult{ServiceDeskID: args.KeyOrID, ProjectKey: "DEMO"}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/" + ActivitySMGetServiceDesk})
	env.RegisterActivityWithOptions(func(_ context.Context, args smGetRequestTypeArgs) (*smGetRequestTypeResult, error) {
		if args.ServiceDeskID != "35" || args.RequestTypeID != "69" {
			t.Errorf("request type lookup = %s/%s, want 35/69", args.ServiceDeskID, args.RequestTypeID)
		}
		return &smGetRequestTypeResult{ID: args.RequestTypeID, Name: "Incident", IssueTypeID: "200"}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/" + ActivitySMGetRequestType})
	env.RegisterActivityWithOptions(func(_ context.Context, args transitionGraphArgs) (*transitionGraphResult, error) {
		if args.ProjectKey != "DEMO" || args.IssueTypeID != "200" {
			t.Errorf("transition graph scope = %s/%s, want DEMO/200", args.ProjectKey, args.IssueTypeID)
		}
		return &transitionGraphResult{Graph: map[string][]string{"Open": {"Done"}}}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityTransitionGraph})

	lc := &ServiceManagementLegacyConnection{conn: &Connection{Name: "test"}, serviceDeskID: 35, requestTypeID: 69}
	env.ExecuteWorkflow(func(ctx workflow.Context) (map[string][]string, error) {
		return lc.transitionGraph(ctx)
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}
	var got map[string][]string
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatalf("reading result: %v", err)
	}
	if want := map[string][]string{"Open": {"Done"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("graph = %v, want %v", got, want)
	}
}

// The jira.legacy connection pins a project key and issue type name; the name
// resolves to the issue type id through the project.
func TestLegacyConnectionTransitionGraph(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(func(_ context.Context, args getSpaceArgs) (*getSpaceResult, error) {
		return &getSpaceResult{Space: &models.ProjectScheme{Key: args.SpaceKeyOrID, IssueTypes: []*models.IssueTypeScheme{
			{ID: "100", Name: "Task"},
			{ID: "200", Name: "Incident"},
		}}}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityGetSpace})
	env.RegisterActivityWithOptions(func(_ context.Context, args transitionGraphArgs) (*transitionGraphResult, error) {
		if args.ProjectKey != "DEMO" || args.IssueTypeID != "200" {
			t.Errorf("transition graph scope = %s/%s, want DEMO/200", args.ProjectKey, args.IssueTypeID)
		}
		return &transitionGraphResult{Graph: map[string][]string{"Open": {"Done"}}}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityTransitionGraph})

	lc := &ServiceManagementLegacyConnection{
		conn:                &Connection{Name: "test"},
		defaultCreateFields: map[string]any{"project": "DEMO", "issuetype": "Incident"},
	}
	env.ExecuteWorkflow(func(ctx workflow.Context) (map[string][]string, error) {
		return lc.transitionGraph(ctx)
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}
	var got map[string][]string
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatalf("reading result: %v", err)
	}
	if want := map[string][]string{"Open": {"Done"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("graph = %v, want %v", got, want)
	}
}
