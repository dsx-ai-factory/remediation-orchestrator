// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fakeOrchestrator answers the three script API routes the tools use. A run reports RUNNING for
// runningPolls status calls, then COMPLETED.
type fakeOrchestrator struct {
	mu           sync.Mutex
	runningPolls int
	statusCalls  int
	started      []map[string]any
	startPaths   []string
	tokens       []string
	tenants      []string
	startStatus  int
}

func (f *fakeOrchestrator) handler(t *testing.T) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.tokens = append(f.tokens, r.Header.Get("Authorization"))
		f.tenants = append(f.tenants, r.URL.Query().Get("tenant"))
		switch {
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/script/"):
			if f.startStatus != 0 {
				http.Error(w, "caller lacks workflow:operate", f.startStatus)
				return
			}
			body, _ := io.ReadAll(r.Body)
			var arguments map[string]any
			if err := json.Unmarshal(body, &arguments); err != nil {
				t.Errorf("start body is not JSON: %s", body)
			}
			f.started = append(f.started, arguments)
			f.startPaths = append(f.startPaths, r.URL.Path)
			_, _ = w.Write([]byte(`{"workflow_id":"http/run-1"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/workflow/status"):
			if got := r.URL.Query().Get("workflow_id"); got != "http/run-1" {
				t.Errorf("status asked for run %q, want http/run-1", got)
			}
			f.statusCalls++
			state := "WORKFLOW_EXECUTION_STATUS_COMPLETED"
			if f.statusCalls <= f.runningPolls {
				state = "WORKFLOW_EXECUTION_STATUS_RUNNING"
			}
			_, _ = w.Write([]byte(`{"workflow_id":"http/run-1","status":"` + state + `"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/workflow/query"):
			_, _ = w.Write([]byte(`{"queryResult":{"verdict":"OUT_FAULT","answer":"GPU 0 reports an error."}}`))
		default:
			http.NotFound(w, r)
		}
	})
}

func connectTestClient(t *testing.T, orchestrator *fakeOrchestrator, token, tenant string) *mcp.ClientSession {
	t.Helper()
	backend := httptest.NewServer(orchestrator.handler(t))
	t.Cleanup(backend.Close)
	api, err := newFlowsClient(backend.URL, token, tenant, backend.Client())
	if err != nil {
		t.Fatalf("newFlowsClient() error = %v", err)
	}
	api.poll = 5 * time.Millisecond
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := newServer(api).Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatalf("server Connect() error = %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatalf("client Connect() error = %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// callTool returns the tool's answer, or the error text when the call was refused.
func callTool(t *testing.T, session *mcp.ClientSession, name string, arguments map[string]any) (*flowAnswer, string) {
	t.Helper()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		return nil, err.Error()
	}
	text := ""
	for _, content := range result.Content {
		if textContent, ok := content.(*mcp.TextContent); ok {
			text += textContent.Text
		}
	}
	if result.IsError {
		return nil, text
	}
	var answer flowAnswer
	if err = json.Unmarshal([]byte(text), &answer); err != nil {
		t.Fatalf("%s returned text that is not an answer: %s", name, text)
	}
	return &answer, ""
}

func TestServerListsItsThreeTools(t *testing.T) {
	session := connectTestClient(t, &fakeOrchestrator{}, "", "")
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("ListTools() error = %v", err)
	}
	var names []string
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	if got := strings.Join(names, ","); got != "nro_flow_result,nro_node_lookup,nro_node_watch" {
		t.Fatalf("tools = %s, want the result tool, the lookup and the watch", got)
	}
}

func TestNodeLookupReturnsTheAnswerWhenTheRunEndsInTime(t *testing.T) {
	orchestrator := &fakeOrchestrator{runningPolls: 2}
	session := connectTestClient(t, orchestrator, "secret-token", "team-a")
	answer, refused := callTool(t, session, "nro_node_lookup", map[string]any{"node": " gpu-node-02 ", "question": "Why is it drained?"})
	if refused != "" {
		t.Fatalf("nro_node_lookup refused: %s", refused)
	}
	if answer.Flow != "node_lookup" || answer.RunID != "http/run-1" || answer.Status != "COMPLETED" || answer.Next != "" {
		t.Fatalf("answer = %+v, want the completed lookup run", answer)
	}
	if !strings.Contains(string(answer.Result), `"verdict":"OUT_FAULT"`) {
		t.Fatalf("result = %s, want what the program returned", answer.Result)
	}
	if len(orchestrator.started) != 1 || orchestrator.startPaths[0] != "/api/v1/script/node_lookup.star/node_lookup" {
		t.Fatalf("starts = %v at %v, want one start of the lookup program", orchestrator.started, orchestrator.startPaths)
	}
	if got := orchestrator.started[0]; got["node"] != "gpu-node-02" || got["question"] != "Why is it drained?" {
		t.Fatalf("start arguments = %v, want the trimmed node and the question", got)
	}
	for i, token := range orchestrator.tokens {
		if token != "Bearer secret-token" || orchestrator.tenants[i] != "team-a" {
			t.Fatalf("call %d carried token %q and tenant %q, want the caller's token and tenant on every call", i, token, orchestrator.tenants[i])
		}
	}
}

func TestNodeWatchReturnsTheRunWhileItWaitsAndTheResultLater(t *testing.T) {
	orchestrator := &fakeOrchestrator{runningPolls: 1}
	session := connectTestClient(t, orchestrator, "", "")
	conditions := "Tell me when gpu-node-07 is drained and has no jobs left."
	answer, refused := callTool(t, session, "nro_node_watch", map[string]any{"conditions": conditions, "wait_seconds": 0})
	if refused != "" {
		t.Fatalf("nro_node_watch refused: %s", refused)
	}
	if answer.Status != "RUNNING" || len(answer.Result) != 0 || !strings.Contains(answer.Next, "nro_flow_result") {
		t.Fatalf("answer = %+v, want a running watch that points at nro_flow_result", answer)
	}
	if orchestrator.startPaths[0] != "/api/v1/script/node_watch.star/node_watch" || orchestrator.started[0]["conditions"] != conditions {
		t.Fatalf("start = %v at %v, want the watch program with the text word for word", orchestrator.started, orchestrator.startPaths)
	}
	if orchestrator.tokens[0] != "" || orchestrator.tenants[0] != "" {
		t.Fatalf("a client without token and tenant sent %q and %q", orchestrator.tokens[0], orchestrator.tenants[0])
	}
	later, refused := callTool(t, session, "nro_flow_result", map[string]any{"flow": "node_watch", "run_id": answer.RunID})
	if refused != "" {
		t.Fatalf("nro_flow_result refused: %s", refused)
	}
	if later.Status != "COMPLETED" || len(later.Result) == 0 {
		t.Fatalf("later answer = %+v, want the completed run with its result", later)
	}
	if len(orchestrator.started) != 1 {
		t.Fatalf("starts = %d, want the result call to start nothing", len(orchestrator.started))
	}
}

func TestToolsRefuseBadRequestsWithoutCallingTheOrchestrator(t *testing.T) {
	orchestrator := &fakeOrchestrator{}
	session := connectTestClient(t, orchestrator, "", "")
	for _, tc := range []struct {
		tool      string
		arguments map[string]any
		want      string
	}{
		{tool: "nro_node_lookup", arguments: map[string]any{"node": "  "}, want: "node is required"},
		{tool: "nro_node_lookup", arguments: map[string]any{"node": "gpu-node-02", "wait_seconds": 600}, want: "wait_seconds must be between 0 and 120"},
		{tool: "nro_node_watch", arguments: map[string]any{"conditions": ""}, want: "conditions is required"},
		{tool: "nro_flow_result", arguments: map[string]any{"flow": "node_drain", "run_id": "http/run-1"}, want: "unknown flow"},
		{tool: "nro_flow_result", arguments: map[string]any{"flow": "node_watch", "run_id": ""}, want: "run_id is required"},
	} {
		if _, refused := callTool(t, session, tc.tool, tc.arguments); !strings.Contains(refused, tc.want) {
			t.Errorf("%s(%v) refused with %q, want %q", tc.tool, tc.arguments, refused, tc.want)
		}
	}
	if len(orchestrator.tokens) != 0 {
		t.Fatalf("the orchestrator got %d calls for requests that should stop in the tool", len(orchestrator.tokens))
	}
}

func TestStartRefusedByTheOrchestratorIsReported(t *testing.T) {
	orchestrator := &fakeOrchestrator{startStatus: http.StatusForbidden}
	session := connectTestClient(t, orchestrator, "", "")
	_, refused := callTool(t, session, "nro_node_lookup", map[string]any{"node": "gpu-node-02"})
	if !strings.Contains(refused, "the orchestrator answered 403") || !strings.Contains(refused, "workflow:operate") {
		t.Fatalf("refusal = %q, want the orchestrator's answer passed on", refused)
	}
}

func TestNewFlowsClientRejectsABadBaseURL(t *testing.T) {
	for _, bad := range []string{"", "nro.example.com", "ftp://nro.example.com"} {
		if _, err := newFlowsClient(bad, "", "", nil); err == nil {
			t.Errorf("newFlowsClient(%q) accepted a URL that is not http or https", bad)
		}
	}
}
