// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

type recordingAuthorizer struct {
	scopes []string
}

func TestUIServiceUnavailablePreservesAPIResponses(t *testing.T) {
	mux := http.NewServeMux()
	(&Module{}).RegisterAuthorizedRoutes(authz.NewAuthorizedMux(mux, authz.NewAllowAllAuthorizer()))
	for _, test := range []struct {
		name   string
		path   string
		header string
		value  string
		page   bool
	}{
		{name: "agent list", path: "/system/agents", page: true},
		{name: "agent detail", path: "/system/agents/example", page: true},
		{name: "dashboard", path: "/dashboards/agents", page: true},
		{name: "duration JSON API", path: "/dashboards/agents/duration_stats"},
		{name: "choice JSON API", path: "/dashboards/agents/choice_stats"},
		{name: "choice history JSON API", path: "/dashboards/agents/choice_over_time_stats"},
		{name: "HTMX", path: "/system/agents", header: "HX-Request", value: "true"},
		{name: "background fetch", path: "/system/agents", header: "Sec-Fetch-Dest", value: "empty"},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, test.path, nil)
			r.Header.Set("Accept", "text/html")
			r.Header.Set("Sec-Fetch-Dest", "document")
			if test.header != "" {
				r.Header.Set(test.header, test.value)
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503", w.Code)
			}
			if test.page {
				if w.Header().Get("Content-Type") != "text/html; charset=utf-8" || !strings.Contains(w.Body.String(), "Service unavailable.") || !strings.Contains(w.Body.String(), "Agent index store is not configured") {
					t.Fatalf("missing rendered 503 page with diagnostic: %s", w.Body.String())
				}
			} else if w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Body.String() != "Agent index store is not configured\n" {
				t.Fatalf("payload changed: headers=%v, body=%q", w.Header(), w.Body.String())
			}
		})
	}
}

func (a *recordingAuthorizer) Authorize(_ context.Context, scope string) error {
	a.scopes = append(a.scopes, scope)
	return &authz.ForbiddenError{Scope: scope}
}

func (a *recordingAuthorizer) IsEnforced() bool {
	return true
}

type recordedApprovalSignal struct {
	workflowID string
	runID      string
	signalName string
	arg        interface{}
}

type recordingApprovalClient struct {
	client.Client
	signals []recordedApprovalSignal
}

func (c *recordingApprovalClient) SignalWorkflow(_ context.Context, workflowID, runID, signalName string, arg interface{}) error {
	c.signals = append(c.signals, recordedApprovalSignal{
		workflowID: workflowID,
		runID:      runID,
		signalName: signalName,
		arg:        arg,
	})
	return nil
}

func TestModuleRegisterAuthorizedRoutes(t *testing.T) {
	tests := []struct {
		name      string
		method    string
		path      string
		wantScope string
	}{
		{name: "agent list", method: http.MethodGet, path: "/system/agents", wantScope: rbac.ScopeWorkflowView},
		{name: "dashboard", method: http.MethodGet, path: "/dashboards/agents", wantScope: rbac.ScopeWorkflowView},
		{name: "duration stats", method: http.MethodGet, path: "/dashboards/agents/duration_stats", wantScope: rbac.ScopeWorkflowView},
		{name: "choice stats", method: http.MethodGet, path: "/dashboards/agents/choice_stats", wantScope: rbac.ScopeWorkflowView},
		{name: "choice over time stats", method: http.MethodGet, path: "/dashboards/agents/choice_over_time_stats", wantScope: rbac.ScopeWorkflowView},
		{name: "agent detail", method: http.MethodGet, path: "/system/agents/workflow-id", wantScope: rbac.ScopeWorkflowView},
		{name: "approve agent", method: http.MethodPost, path: "/system/agents/workflow-id/approve", wantScope: rbac.ScopeWorkflowAdmin},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mux := http.NewServeMux()
			authorizer := &recordingAuthorizer{}
			authMux := authz.NewAuthorizedMux(router.WithRouteTags(mux), authorizer)
			(&Module{}).RegisterAuthorizedRoutes(authMux)

			response := httptest.NewRecorder()
			mux.ServeHTTP(response, httptest.NewRequest(test.method, test.path, nil))

			if response.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want %d", response.Code, http.StatusForbidden)
			}
			if len(authorizer.scopes) != 1 {
				t.Fatalf("Authorize calls = %d, want 1", len(authorizer.scopes))
			}
			if authorizer.scopes[0] != test.wantScope {
				t.Errorf("scope = %q, want %q", authorizer.scopes[0], test.wantScope)
			}
		})
	}
}

func TestAgentDetailApprovalControlsRequireWorkflowAdmin(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewAgentIndexStore(pool)
	mod := &Module{indexStore: store, logger: slogt.New(t)}
	tenantUUID := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	insertAgentRun(t, pool, tenantUUID, AgentRunRow{
		WorkflowID:         "approval-workflow",
		RunID:              "approval-run",
		AgentLabel:         "test-agent",
		InitialPrompt:      "test prompt",
		Choices:            []byte("{}"),
		Tools:              []byte("[]"),
		Status:             "RUNNING",
		WaitingForApproval: true,
		StartedAt:          time.Now().UTC(),
		IndexedByVersion:   AgentIndexerVersion,
		CreatedAt:          time.Now().UTC(),
	})

	for _, test := range []struct {
		name         string
		canAdmin     bool
		wantControls bool
	}{
		{name: "admin sees approval controls", canAdmin: true, wantControls: true},
		{name: "viewer does not see approval controls", canAdmin: false, wantControls: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}})
			ctx = rbac.ContextWithScopeChecker(ctx, func(_ context.Context, scope string) bool {
				return test.canAdmin && scope == rbac.ScopeWorkflowAdmin
			})
			req := httptest.NewRequest(http.MethodGet, "/system/agents/approval-workflow?run_id=approval-run", nil).WithContext(ctx)
			req.SetPathValue("workflowID", "approval-workflow")
			response := httptest.NewRecorder()

			mod.getAgentDetailHandler(response, req)

			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
			}
			hasControls := strings.Contains(response.Body.String(), "sendApproval('approve')")
			if hasControls != test.wantControls {
				t.Errorf("approval controls present = %t, want %t", hasControls, test.wantControls)
			}
		})
	}
}

func TestSendApprovalHandlerScopesSignalsToTenantOwnedRun(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewAgentIndexStore(pool)
	mod := &Module{indexStore: store}
	tenantA := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	tenantB := uuid.MustParse("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
	startedAt := time.Now().UTC()

	for _, run := range []struct {
		tenantUUID uuid.UUID
		workflowID string
		runID      string
	}{
		{tenantUUID: tenantA, workflowID: "shared-workflow", runID: "tenant-a-run"},
		{tenantUUID: tenantA, workflowID: "other-workflow", runID: "tenant-a-other-workflow"},
		{tenantUUID: tenantB, workflowID: "shared-workflow", runID: "tenant-b-run"},
	} {
		insertAgentRun(t, pool, run.tenantUUID, AgentRunRow{
			WorkflowID:         run.workflowID,
			RunID:              run.runID,
			AgentLabel:         "test-agent",
			InitialPrompt:      "test prompt",
			Choices:            []byte("{}"),
			Tools:              []byte("[]"),
			Status:             "RUNNING",
			WaitingForApproval: true,
			StartedAt:          startedAt,
			IndexedByVersion:   AgentIndexerVersion,
			CreatedAt:          startedAt,
		})
	}

	sendRequest := func(t *testing.T, workflowID string, values url.Values) (*httptest.ResponseRecorder, *recordingApprovalClient) {
		t.Helper()
		temporalClient := &recordingApprovalClient{}
		ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantA}})
		ctx = temporalutil.WithClient(ctx, temporalClient)
		req := httptest.NewRequest(http.MethodPost, "/system/agents/"+workflowID+"/approve", strings.NewReader(values.Encode())).WithContext(ctx)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("workflowID", workflowID)
		response := httptest.NewRecorder()
		mod.sendApprovalHandler(response, req)
		return response, temporalClient
	}

	t.Run("signals the exact tenant-owned run", func(t *testing.T) {
		response, temporalClient := sendRequest(t, "shared-workflow", url.Values{
			"decision": {"approve"},
			"run_id":   {"tenant-a-run"},
		})
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
		}
		if len(temporalClient.signals) != 1 {
			t.Fatalf("SignalWorkflow calls = %d, want 1", len(temporalClient.signals))
		}
		got := temporalClient.signals[0]
		if got.workflowID != "shared-workflow" || got.runID != "tenant-a-run" || got.signalName != approveOrDenySignalName || got.arg != "approve" {
			t.Fatalf("SignalWorkflow call = %+v, want exact tenant-owned run approval", got)
		}
	})

	for _, test := range []struct {
		name       string
		workflowID string
		runID      string
		wantStatus int
	}{
		{name: "rejects another tenant's run", workflowID: "shared-workflow", runID: "tenant-b-run", wantStatus: http.StatusNotFound},
		{name: "rejects a workflow and run mismatch", workflowID: "other-workflow", runID: "tenant-a-run", wantStatus: http.StatusNotFound},
		{name: "rejects a nonexistent run", workflowID: "shared-workflow", runID: "missing-run", wantStatus: http.StatusNotFound},
		{name: "requires a run ID", workflowID: "shared-workflow", runID: "", wantStatus: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, temporalClient := sendRequest(t, test.workflowID, url.Values{
				"decision": {"approve"},
				"run_id":   {test.runID},
			})
			if response.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d: %s", response.Code, test.wantStatus, response.Body.String())
			}
			if len(temporalClient.signals) != 0 {
				t.Fatalf("SignalWorkflow calls = %d, want 0", len(temporalClient.signals))
			}
		})
	}
}

func TestRenderAgentMessageUsesSafeMarkdown(t *testing.T) {
	for _, input := range []string{`<img src=x onerror=alert(1)>`, `[click](javascript:alert%281%29)`, `<script>alert(1)</script>`} {
		rendered, err := renderAgentMessage(input)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{`<img`, `<script`, `href="javascript:`} {
			if strings.Contains(string(rendered), forbidden) {
				t.Errorf("active content %q in %s", forbidden, rendered)
			}
		}
	}
	rendered, err := renderAgentMessage("**agent response**")
	if err != nil || !strings.Contains(string(rendered), "<strong>agent response</strong>") {
		t.Fatalf("normal message = %s, error = %v", rendered, err)
	}
}

func TestIterationsTimelineEscapesEventType(t *testing.T) {
	rendered := string(iterationsTimelineFormatter(TimelineData{
		Iterations:  []IterationSummary{{ToolName: "choose"}},
		FinalChoice: `"><img src=x onerror=alert(1)>`,
	}))
	if !strings.Contains(rendered, "<timeline-event") {
		t.Fatalf("no timeline event in %s", rendered)
	}
	if strings.Contains(rendered, "<img") {
		t.Errorf("choice injected markup into %s", rendered)
	}
	if !strings.Contains(rendered, `event-type="&#34;&gt;&lt;img src=x onerror=alert(1)&gt;"`) {
		t.Errorf("timeline event does not carry the escaped choice: %s", rendered)
	}
}
