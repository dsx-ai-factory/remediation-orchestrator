// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package truant

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
	"github.com/neilotoole/slogt"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newTestTruantActivities(t *testing.T, handler http.Handler) *truantActivities {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("failed to parse server URL: %v", err)
	}
	return &truantActivities{httpClient: server.Client(), url: *u}
}

func TestGetLatestFactCheckResults(t *testing.T) {
	completedAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	lastFailureAt := time.Date(2026, time.January, 2, 2, 3, 4, 0, time.UTC)
	since := time.Date(2026, time.January, 1, 22, 4, 5, 0, time.FixedZone("fixture", -5*60*60))
	want := &FactCheckRun{
		CompletedAt: completedAt,
		Results: []FactCheckResult{
			{
				Hostname:      "node-a",
				Action:        "drain",
				Suggestion:    "Inspect the node",
				DrainReason:   "Automated health check",
				Reservation:   "maintenance",
				LastFailureAt: lastFailureAt,
				Peer:          "node-b",
			},
			{
				Hostname:    "node-c",
				Action:      "observe",
				Suggestion:  "Continue monitoring",
				DrainReason: "Intermittent signal",
			},
		},
	}
	fixture := `{
  "completed_at": "2026-01-02T03:04:05Z",
  "results": [
    {
      "hostname": "node-a",
      "action": "drain",
      "suggestion": "Inspect the node",
      "drain_reason": "Automated health check",
      "reservation": "maintenance",
      "last_failure_at": "2026-01-02T02:03:04Z",
      "peer": "node-b"
    },
    {
      "hostname": "node-c",
      "action": "observe",
      "suggestion": "Continue monitoring",
      "drain_reason": "Intermittent signal"
    }
  ]
}`
	ta := newTestTruantActivities(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %q, want %q", r.Method, http.MethodGet)
		}
		if r.URL.Path != "/api/v0/fact-check/results/sample-cluster/latest" {
			t.Errorf("path = %q, want exact latest-results path", r.URL.Path)
		}
		if got := r.Header.Get("Accept"); got != "application/json" {
			t.Errorf("Accept = %q, want application/json", got)
		}
		if got := r.URL.Query().Get("since"); got != "2026-01-02T03:04:05Z" {
			t.Errorf("since = %q, want UTC RFC3339 timestamp", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fixture))
	}))

	got, err := ta.GetLatestFactCheckResults(context.Background(), getLatestFactCheckResultsArgs{
		ClusterID: "sample-cluster",
		Since:     since,
	})
	if err != nil {
		t.Fatalf("GetLatestFactCheckResults() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("GetLatestFactCheckResults() = %#v, want %#v", got, want)
	}
}

func TestGetLatestFactCheckResults_NotFound(t *testing.T) {
	ta := newTestTruantActivities(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	got, err := ta.GetLatestFactCheckResults(context.Background(), getLatestFactCheckResultsArgs{ClusterID: "sample-cluster"})
	if err != nil {
		t.Fatalf("GetLatestFactCheckResults() error = %v", err)
	}
	if got != nil {
		t.Errorf("GetLatestFactCheckResults() = %#v, want nil", got)
	}
}

func TestGetLatestFactCheckNodeResult(t *testing.T) {
	want := &FactCheckRun{
		CompletedAt: time.Date(2026, time.February, 3, 4, 5, 6, 0, time.UTC),
		Results: []FactCheckResult{{
			Hostname:      "node-a",
			Action:        "reserve",
			Suggestion:    "Run diagnostics",
			DrainReason:   "Health threshold exceeded",
			Reservation:   "diagnostics",
			LastFailureAt: time.Date(2026, time.February, 3, 3, 4, 5, 0, time.UTC),
			Peer:          "node-b",
		}},
	}
	fixture := `{
  "completed_at": "2026-02-03T04:05:06Z",
  "results": [{
    "hostname": "node-a",
    "action": "reserve",
    "suggestion": "Run diagnostics",
    "drain_reason": "Health threshold exceeded",
    "reservation": "diagnostics",
    "last_failure_at": "2026-02-03T03:04:05Z",
    "peer": "node-b"
  }]
}`
	ta := newTestTruantActivities(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %q, want %q", r.Method, http.MethodGet)
		}
		if r.URL.Path != "/api/v0/fact-check/results/sample-cluster/node-a/latest" {
			t.Errorf("path = %q, want exact latest-node path", r.URL.Path)
		}
		if got := r.Header.Get("Accept"); got != "application/json" {
			t.Errorf("Accept = %q, want application/json", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(fixture))
	}))

	got, err := ta.GetLatestFactCheckNodeResult(context.Background(), getLatestFactCheckNodeResultArgs{
		ClusterID: "sample-cluster",
		Hostname:  "node-a",
	})
	if err != nil {
		t.Fatalf("GetLatestFactCheckNodeResult() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("GetLatestFactCheckNodeResult() = %#v, want %#v", got, want)
	}
}

func TestGetLatestFactCheckNodeResult_NotFound(t *testing.T) {
	ta := newTestTruantActivities(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	got, err := ta.GetLatestFactCheckNodeResult(context.Background(), getLatestFactCheckNodeResultArgs{
		ClusterID: "sample-cluster",
		Hostname:  "missing-node",
	})
	if err != nil {
		t.Fatalf("GetLatestFactCheckNodeResult() error = %v", err)
	}
	if got != nil {
		t.Errorf("GetLatestFactCheckNodeResult() = %#v, want nil", got)
	}
}

func TestLatestFactCheckEndpoints_Errors(t *testing.T) {
	endpoints := []struct {
		name      string
		path      string
		operation string
		invoke    func(*truantActivities) error
	}{
		{
			name:      "latest results",
			path:      "/api/v0/fact-check/results/sample-cluster/latest",
			operation: "latest fact check results",
			invoke: func(ta *truantActivities) error {
				_, err := ta.GetLatestFactCheckResults(context.Background(), getLatestFactCheckResultsArgs{ClusterID: "sample-cluster"})
				return err
			},
		},
		{
			name:      "latest node result",
			path:      "/api/v0/fact-check/results/sample-cluster/node-a/latest",
			operation: "latest fact check node result",
			invoke: func(ta *truantActivities) error {
				_, err := ta.GetLatestFactCheckNodeResult(context.Background(), getLatestFactCheckNodeResultArgs{
					ClusterID: "sample-cluster",
					Hostname:  "node-a",
				})
				return err
			},
		},
	}

	for _, endpoint := range endpoints {
		t.Run(endpoint.name+" malformed JSON", func(t *testing.T) {
			ta := newTestTruantActivities(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != endpoint.path {
					t.Errorf("path = %q, want %q", r.URL.Path, endpoint.path)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"results":`))
			}))
			err := endpoint.invoke(ta)
			if err == nil || !strings.Contains(err.Error(), "failed to decode response body") {
				t.Errorf("error = %v, want malformed JSON decode error", err)
			}
		})

		t.Run(endpoint.name+" non-200 response", func(t *testing.T) {
			ta := newTestTruantActivities(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "service unavailable", http.StatusServiceUnavailable)
			}))
			err := endpoint.invoke(ta)
			for _, want := range []string{"failed to get " + endpoint.operation, "503 Service Unavailable", "service unavailable"} {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("error = %v, want substring %q", err, want)
				}
			}
		})

		t.Run(endpoint.name+" transport failure", func(t *testing.T) {
			u, err := url.Parse("https://service.example")
			if err != nil {
				t.Fatal(err)
			}
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != endpoint.path {
					t.Errorf("path = %q, want %q", req.URL.Path, endpoint.path)
				}
				if got := req.Header.Get("Accept"); got != "application/json" {
					t.Errorf("Accept = %q, want application/json", got)
				}
				return nil, errors.New("fixture transport failure")
			})}
			err = endpoint.invoke(&truantActivities{httpClient: client, url: *u})
			for _, want := range []string{"failed to get " + endpoint.operation, "fixture transport failure"} {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("error = %v, want substring %q", err, want)
				}
			}
		})
	}
}

func TestOnFactCheckDrainNode_Registers(t *testing.T) {
	m := &Module{}
	modules := scriptrt.NewModules(
		scriptrt.WithBuiltin(workflows.NewModule(nil)),
		scriptrt.WithModule("truant", scriptrt.ModuleFunc(
			"truant module",
			func(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict {
				return m.ToStarDict(s, l)
			},
			m.StarTypes()...,
		)),
	)
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), modules)

	script := `
def handle_node(node, drain_reason):
    """Handle a flagged node.

    Args:
        node: string, the node hostname.
        drain_reason: string, the drain reason.
    """
    pass

wf = register_workflow(handle_node)
truant.on_fact_check_drain_node("break_fix_fact_check_node", wf)
`
	session, err := rt.LoadScript(&scriptrt.Script{Name: "test.star", Contents: script})
	if err != nil {
		t.Fatalf("failed to load script: %v", err)
	}

	ep, err := session.GetEntrypoint(scriptrt.EntrypointTypeOnFactCheckDrainNode, "break_fix_fact_check_node")
	if err != nil {
		t.Fatalf("entrypoint not registered: %v", err)
	}
	if ep.Type() != scriptrt.EntrypointTypeOnFactCheckDrainNode {
		t.Errorf("expected entrypoint type %v, got %v", scriptrt.EntrypointTypeOnFactCheckDrainNode, ep.Type())
	}
}

func TestOnFactCheckDrainDomain_Registers(t *testing.T) {
	m := &Module{}
	modules := scriptrt.NewModules(
		scriptrt.WithBuiltin(workflows.NewModule(nil)),
		scriptrt.WithModule("truant", scriptrt.ModuleFunc(
			"truant module",
			func(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict {
				return m.ToStarDict(s, l)
			},
			m.StarTypes()...,
		)),
	)
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), modules)

	script := `
def handle_domain(cluster_id, node_pattern, drain_reason):
    """Handle a flagged block (domain).

    Args:
        cluster_id: string, the cluster ID.
        node_pattern: string, the slurm node list pattern for the block.
        drain_reason: string, the drain reason.
    """
    pass

wf = register_workflow(handle_domain)
truant.on_fact_check_drain_domain("break_fix_fact_check_domain", wf)
`
	session, err := rt.LoadScript(&scriptrt.Script{Name: "test.star", Contents: script})
	if err != nil {
		t.Fatalf("failed to load script: %v", err)
	}

	ep, err := session.GetEntrypoint(scriptrt.EntrypointTypeOnFactCheckDrainDomain, "break_fix_fact_check_domain")
	if err != nil {
		t.Fatalf("entrypoint not registered: %v", err)
	}
	if ep.Type() != scriptrt.EntrypointTypeOnFactCheckDrainDomain {
		t.Errorf("expected entrypoint type %v, got %v", scriptrt.EntrypointTypeOnFactCheckDrainDomain, ep.Type())
	}
}

func TestNewModule_FactCheckTopologyValidation(t *testing.T) {
	validFactCheckConfig := &FactCheckActionHandlerConfig{
		Enabled:            true,
		ScheduleSpec:       "*/10 * * * *",
		FactCheckClusterID: "fact-cluster",
		ClusterID:          "slurm-cluster",
	}

	tests := []struct {
		name         string
		factCheck    *FactCheckActionHandlerConfig
		nodeProvider NodeProvider
		wantErr      string
	}{
		{
			name:         "fact check enabled with topology disabled",
			factCheck:    validFactCheckConfig,
			nodeProvider: &TestNodeProvider{topologyEnabled: false},
			wantErr:      "slurm topology must be enabled when fact check is enabled",
		},
		{
			name:         "fact check enabled with topology enabled",
			factCheck:    validFactCheckConfig,
			nodeProvider: &TestNodeProvider{topologyEnabled: true},
		},
		{
			name:         "fact check disabled with topology disabled",
			factCheck:    &FactCheckActionHandlerConfig{Enabled: false},
			nodeProvider: &TestNodeProvider{topologyEnabled: false},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := &ModuleConfig{
				URL:                          "http://truant.test",
				FactCheckActionHandlerConfig: tt.factCheck,
			}
			mockWorker := worker.NewMockWorker()

			_, err := NewModule(config, mockWorker, nil, "test-task-queue", nil, tt.nodeProvider, nil, "test-dc")

			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("expected error containing %q, got %q", tt.wantErr, err.Error())
				}
			} else {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			}
		})
	}
}

func TestScheduleSpecs_SetsWorkflowExecutionTimeout(t *testing.T) {
	m := &Module{
		config: &ModuleConfig{
			FactCheckActionHandlerConfig: &FactCheckActionHandlerConfig{
				Enabled:      true,
				ScheduleSpec: "*/10 * * * *",
			},
		},
	}

	specs := m.ScheduleSpecs("test-queue")
	if len(specs) != 1 {
		t.Fatalf("expected 1 schedule, got %d", len(specs))
	}

	action, ok := specs[0].Action.(*client.ScheduleWorkflowAction)
	if !ok {
		t.Fatalf("expected *client.ScheduleWorkflowAction, got %T", specs[0].Action)
	}
	if action.WorkflowExecutionTimeout != factCheckWorkflowTimeout {
		t.Errorf("WorkflowExecutionTimeout: expected %v, got %v", factCheckWorkflowTimeout, action.WorkflowExecutionTimeout)
	}
}

func TestFactCheckActionHandlerConfig_Validate_MaxResultAge(t *testing.T) {
	base := FactCheckActionHandlerConfig{
		ScheduleSpec:       "*/10 * * * *",
		FactCheckClusterID: "fc-cluster",
		ClusterID:          "slurm-cluster",
	}
	tests := []struct {
		name         string
		maxResultAge time.Duration
		wantErr      string
	}{
		{
			name:         "negative rejected",
			maxResultAge: -1 * time.Second,
			wantErr:      "Max result age must be greater than or equal to 0",
		},
		{
			name:         "zero accepted",
			maxResultAge: 0,
		},
		{
			name:         "positive accepted",
			maxResultAge: 30 * time.Minute,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := base
			cfg.MaxResultAge = tt.maxResultAge
			err := cfg.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tt.wantErr, err.Error())
			}
		})
	}
}

func TestModuleConfig_hydrateDefaults_MaxResultAge(t *testing.T) {
	tests := []struct {
		name       string
		factCheck  *FactCheckActionHandlerConfig
		wantMaxAge time.Duration
	}{
		{
			name:       "enabled with zero defaults to 1h",
			factCheck:  &FactCheckActionHandlerConfig{Enabled: true},
			wantMaxAge: 1 * time.Hour,
		},
		{
			name:       "enabled with explicit value is preserved",
			factCheck:  &FactCheckActionHandlerConfig{Enabled: true, MaxResultAge: 30 * time.Minute},
			wantMaxAge: 30 * time.Minute,
		},
		{
			name:       "disabled leaves MaxResultAge untouched",
			factCheck:  &FactCheckActionHandlerConfig{Enabled: false},
			wantMaxAge: 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &ModuleConfig{FactCheckActionHandlerConfig: tt.factCheck}
			cfg.hydrateDefaults()
			if got := cfg.FactCheckActionHandlerConfig.MaxResultAge; got != tt.wantMaxAge {
				t.Errorf("MaxResultAge: expected %v, got %v", tt.wantMaxAge, got)
			}
		})
	}
}

func TestGetLatestFactCheckResults_OmitsZeroSinceQueryParam(t *testing.T) {
	ta := newTestTruantActivities(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.URL.Query()["since"]; ok {
			t.Errorf("query = %q, want no since parameter", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results": []}`))
	}))
	if _, err := ta.GetLatestFactCheckResults(context.Background(), getLatestFactCheckResultsArgs{ClusterID: "sample-cluster"}); err != nil {
		t.Fatalf("GetLatestFactCheckResults() error = %v", err)
	}
}

func TestHandleFactCheckResultsWorkflow_PassesSinceAndHandlesNilRun(t *testing.T) {
	var capturedArgs getLatestFactCheckResultsArgs
	var activityCalled bool
	stubActivity := func(ctx context.Context, args getLatestFactCheckResultsArgs) (*FactCheckRun, error) {
		capturedArgs = args
		activityCalled = true
		return nil, nil
	}

	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(stubActivity, activity.RegisterOptions{
		Name: "truant/get_latest_fact_check_results",
	})

	cfg := &ModuleConfig{
		URL: "http://truant.test",
		FactCheckActionHandlerConfig: &FactCheckActionHandlerConfig{
			Enabled:            true,
			ScheduleSpec:       "*/10 * * * *",
			FactCheckClusterID: "fc-cluster",
			ClusterID:          "slurm-cluster",
			MaxResultAge:       1 * time.Hour,
		},
	}
	mod, err := NewModule(cfg, worker.NewMockWorker(), nil, "test-queue", nil, &TestNodeProvider{topologyEnabled: true}, nil, "test-dc")
	if err != nil {
		t.Fatalf("failed to create module: %v", err)
	}

	env.ExecuteWorkflow(mod.handleFactCheckResultsWorkflow)

	if !env.IsWorkflowCompleted() {
		t.Fatalf("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow returned error: %v", err)
	}
	if !activityCalled {
		t.Fatal("expected activity to be called, but it was not")
	}
	if capturedArgs.ClusterID != "fc-cluster" {
		t.Errorf("ClusterID: expected %q, got %q", "fc-cluster", capturedArgs.ClusterID)
	}
	if capturedArgs.Since.IsZero() {
		t.Fatal("expected Since to be set, got zero value")
	}
	diff := env.Now().Sub(capturedArgs.Since)
	tolerance := 5 * time.Second
	if diff < 1*time.Hour-tolerance || diff > 1*time.Hour+tolerance {
		t.Errorf("Since: expected env.Now - 1h (within %v), but env.Now - Since = %v", tolerance, diff)
	}
}
