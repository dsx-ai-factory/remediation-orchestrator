// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	enumspb "go.temporal.io/api/enums/v1"
	querypb "go.temporal.io/api/query/v1"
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

func TestAgentDetailFinishedUsage(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewAgentIndexStore(pool)
	mod := &Module{indexStore: store, logger: slogt.New(t)}
	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenant.DefaultTenantUUID}})
	if err := store.InsertRun(ctx, AgentRunRow{WorkflowID: "usage", RunID: "run", AgentLabel: "usage", InitialPrompt: "test", Choices: []byte("{}"), Tools: []byte("[]"), Status: "COMPLETED", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, status                     string
		input, output                    *int64
		model                            *string
		wantInput, wantOutput, wantModel string
	}{
		{"legacy", "COMPLETED", nil, nil, nil, "Unavailable", "Unavailable", "Unavailable"},
		{"known", "COMPLETED", ptr(int64(1240)), ptr(int64(287)), ptr("test-model"), "1240", "287", "test-model"},
		{"zero", "ERROR", ptr(int64(0)), ptr(int64(0)), nil, "0", "0", "Unavailable"},
		{"escaped", "TERMINATED", nil, nil, ptr("<img src=x>"), "Unavailable", "Unavailable", "&lt;img src=x&gt;"},
		{"running", "RUNNING", ptr(int64(12)), ptr(int64(3)), ptr("test-model"), "", "", ""},
	} {
		if _, err := pool.Exec(ctx, "UPDATE agent_runs SET status=$1, model=$2, tokens_input=$3, tokens_output=$4 WHERE workflow_id='usage'", tc.status, tc.model, tc.input, tc.output); err != nil {
			t.Fatal(err)
		}
		for _, partial := range []bool{false, true} {
			req := httptest.NewRequest(http.MethodGet, "/system/agents/usage?run_id=run", nil).WithContext(ctx)
			req.SetPathValue("workflowID", "usage")
			if partial {
				req.Header.Set("HX-Request", "true")
			}
			w := httptest.NewRecorder()
			mod.getAgentDetailHandler(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("status=%d: %s", w.Code, w.Body.String())
			}
			if tc.status == "RUNNING" {
				if strings.Contains(w.Body.String(), "Last model") {
					t.Fatal("running run shows final usage")
				}
				continue
			}
			for label, value := range map[string]string{"Last model": tc.wantModel, "Input tokens": tc.wantInput, "Output tokens": tc.wantOutput} {
				pattern := `<dt[^>]*>` + regexp.QuoteMeta(label) + `</dt>\s*<dd[^>]*>` + regexp.QuoteMeta(value) + `</dd>`
				if !regexp.MustCompile(pattern).MatchString(w.Body.String()) {
					t.Errorf("%s partial=%v: missing %s=%s", tc.name, partial, label, value)
				}
			}
			if strings.Contains(w.Body.String(), "<img src=x>") {
				t.Fatal("unescaped model HTML")
			}
		}
	}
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
	signals             []recordedApprovalSignal
	queries             []*client.QueryWorkflowWithOptionsRequest
	state               string
	queryErr            error
	rejected            bool
	signalErr           error
	queryContext        context.Context
	waitForCancellation bool
}

type approvalQueryValue string

func (v approvalQueryValue) HasValue() bool              { return true }
func (v approvalQueryValue) Get(value interface{}) error { return json.Unmarshal([]byte(v), value) }

func (c *recordingApprovalClient) QueryWorkflowWithOptions(ctx context.Context, request *client.QueryWorkflowWithOptionsRequest) (*client.QueryWorkflowWithOptionsResponse, error) {
	c.queries = append(c.queries, request)
	c.queryContext = ctx
	if c.waitForCancellation {
		if _, ok := ctx.Deadline(); !ok && ctx.Err() == nil {
			return nil, errors.New("query has no deadline")
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if c.queryErr != nil {
		return nil, c.queryErr
	}
	if c.rejected {
		return &client.QueryWorkflowWithOptionsResponse{QueryRejected: &querypb.QueryRejected{Status: enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED}}, nil
	}
	return &client.QueryWorkflowWithOptionsResponse{QueryResult: approvalQueryValue(c.state)}, nil
}

func (c *recordingApprovalClient) SignalWorkflow(_ context.Context, workflowID, runID, signalName string, arg interface{}) error {
	c.signals = append(c.signals, recordedApprovalSignal{
		workflowID: workflowID,
		runID:      runID,
		signalName: signalName,
		arg:        arg,
	})
	return c.signalErr
}

func TestQueryAgentApprovalBoundsWait(t *testing.T) {
	for _, test := range []struct {
		name          string
		parentTimeout time.Duration
		cancelParent  bool
		wantWait      time.Duration
		wantErr       error
	}{
		{name: "unavailable worker", wantWait: 5 * time.Second, wantErr: context.DeadlineExceeded},
		{name: "earlier request deadline", parentTimeout: time.Second, wantWait: time.Second, wantErr: context.DeadlineExceeded},
		{name: "canceled request", cancelParent: true, wantErr: context.Canceled},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if test.parentTimeout != 0 {
					var deadlineCancel context.CancelFunc
					ctx, deadlineCancel = context.WithTimeout(ctx, test.parentTimeout)
					defer deadlineCancel()
				}
				if test.cancelParent {
					cancel()
				}
				c := &recordingApprovalClient{waitForCancellation: true}
				ctx = temporalutil.WithClient(ctx, c)
				start := time.Now()
				_, _, err := queryAgentApproval(ctx, "workflow", "run")
				if !errors.Is(err, test.wantErr) {
					t.Fatalf("error = %v, want %v", err, test.wantErr)
				}
				if elapsed := time.Since(start); elapsed != test.wantWait {
					t.Fatalf("query wait = %v, want %v", elapsed, test.wantWait)
				}
				if test.parentTimeout == 0 && !test.cancelParent && ctx.Err() != nil {
					t.Fatalf("query timeout canceled request: %v", ctx.Err())
				}
			})
		})
	}
}

func TestQueryAgentApprovalReleasesContextAfterSuccess(t *testing.T) {
	c := &recordingApprovalClient{state: `{"protocol_version":1}`}
	ctx := temporalutil.WithClient(t.Context(), c)
	if _, _, err := queryAgentApproval(ctx, "workflow", "run"); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(c.queryContext.Err(), context.Canceled) {
		t.Fatalf("query context error = %v, want cancellation", c.queryContext.Err())
	}
	if ctx.Err() != nil {
		t.Fatalf("successful query canceled request: %v", ctx.Err())
	}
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
		WaitingForApproval: false,
		StartedAt:          time.Now().UTC(),
		IndexedByVersion:   AgentIndexerVersion,
		CreatedAt:          time.Now().UTC(),
	})

	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}})
	if err := store.InsertMessage(ctx, "approval-workflow", "approval-run", 1, 1, "assistant", "stale_indexed_code()"); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name         string
		canAdmin     bool
		wantControls bool
		state        string
		queryErr     error
		rejected     bool
	}{
		{name: "admin sees live proposal", canAdmin: true, wantControls: true, state: `{"protocol_version":1,"pending":{"call_id":"live-call-token","tool_name":"bash","code":"live_exact_code()","iteration":2}}`},
		{name: "legacy admin sees live proposal", canAdmin: true, wantControls: true, state: `{"protocol_version":0,"pending":{"tool_name":"bash","code":"live_exact_code()","iteration":2}}`},
		{name: "query unavailable preserves history", canAdmin: true, queryErr: errors.New("query unavailable")},
		{name: "query timeout preserves history", canAdmin: true, queryErr: context.DeadlineExceeded},
		{name: "closed run hides controls", canAdmin: true, rejected: true},
		{name: "no pending proposal hides controls", canAdmin: true, state: `{"protocol_version":1}`},
		{name: "unknown protocol hides controls", canAdmin: true, state: `{"protocol_version":2,"pending":{"call_id":"live-call-token","code":"live_exact_code()"}}`},
		{name: "viewer does not see approval controls", state: `{"protocol_version":1,"pending":{"call_id":"live-call-token","code":"live_exact_code()"}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}})
			ctx = temporalutil.WithClient(ctx, &recordingApprovalClient{state: test.state, queryErr: test.queryErr, rejected: test.rejected})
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
			body := response.Body.String()
			if test.queryErr != nil && !strings.Contains(body, "Approval is temporarily unavailable") {
				t.Error("approval unavailable message missing")
			}
			if !strings.Contains(body, "stale_indexed_code()") {
				t.Error("indexed conversation history missing")
			}
			if test.wantControls && !strings.Contains(body, "live_exact_code()") {
				t.Error("live proposal code missing")
			}
			if test.wantControls && strings.Contains(test.state, `"protocol_version":1`) && !strings.Contains(body, `data-approval-call-id="live-call-token"`) {
				t.Error("live proposal token missing")
			}
			if !strings.Contains(body, "call_id") {
				t.Error("approval submission omits call_id")
			}
		})
	}
}

func TestSendApprovalHandlerScopesSignalsToTenantOwnedRun(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewAgentIndexStore(pool)
	mod := &Module{indexStore: store, logger: slogt.New(t)}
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

	sendRequest := func(t *testing.T, workflowID string, values url.Values, overrides ...*recordingApprovalClient) (*httptest.ResponseRecorder, *recordingApprovalClient) {
		t.Helper()
		temporalClient := &recordingApprovalClient{state: `{"protocol_version":1,"pending":{"call_id":"pending-call","tool_name":"bash","code":"run()"}}`}
		if len(overrides) != 0 {
			temporalClient = overrides[0]
		}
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
			"call_id":  {"pending-call"},
		})
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
		}
		if len(temporalClient.signals) != 1 {
			t.Fatalf("SignalWorkflow calls = %d, want 1", len(temporalClient.signals))
		}
		got := temporalClient.signals[0]
		if got.workflowID != "shared-workflow" || got.runID != "tenant-a-run" || got.signalName != "approve-deny-call" {
			t.Fatalf("SignalWorkflow call = %+v, want exact tenant-owned run approval", got)
		}
		payload, err := json.Marshal(got.arg)
		if err != nil {
			t.Fatal(err)
		}
		var decision map[string]string
		if err := json.Unmarshal(payload, &decision); err != nil {
			t.Fatal(err)
		}
		if decision["call_id"] != "pending-call" || decision["decision"] != "approve" {
			t.Fatalf("signal payload = %s", payload)
		}
		if len(temporalClient.queries) != 1 {
			t.Fatalf("query count = %d", len(temporalClient.queries))
		}
		query := temporalClient.queries[0]
		if query.WorkflowID != "shared-workflow" || query.RunID != "tenant-a-run" || query.QueryType != "agent-approval-state" || query.QueryRejectCondition != enumspb.QUERY_REJECT_CONDITION_NOT_OPEN {
			t.Fatalf("query = %+v", query)
		}
	})

	for _, test := range []struct {
		name       string
		state      string
		callID     string
		decision   string
		queryErr   error
		signalErr  error
		rejected   bool
		wantStatus int
		legacy     bool
	}{
		{name: "legacy approval explicitly queried", state: `{"protocol_version":0,"pending":{"code":"run()"}}`, decision: "deny", wantStatus: 200, legacy: true},
		{name: "missing call ID", state: `{"protocol_version":1,"pending":{"call_id":"pending-call"}}`, decision: "approve", wantStatus: 400},
		{name: "stale call ID", state: `{"protocol_version":1,"pending":{"call_id":"pending-call"}}`, callID: "old-call", decision: "approve", wantStatus: 409},
		{name: "not pending", state: `{"protocol_version":1}`, callID: "pending-call", decision: "approve", wantStatus: 409},
		{name: "closed with pending state", state: `{"protocol_version":1,"pending":{"call_id":"pending-call"}}`, callID: "pending-call", decision: "approve", rejected: true, wantStatus: 409},
		{name: "query unavailable", queryErr: errors.New("query unavailable"), callID: "pending-call", decision: "approve", wantStatus: 503},
		{name: "query timeout sends no signal", queryErr: context.DeadlineExceeded, callID: "pending-call", decision: "approve", wantStatus: 503},
		{name: "missing query during mixed rollout", queryErr: errors.New("unknown query type"), decision: "approve", wantStatus: 503},
		{name: "malformed query result", state: `not json`, callID: "pending-call", decision: "approve", wantStatus: 503},
		{name: "unrecognized protocol", state: `{"protocol_version":2,"pending":{"call_id":"pending-call"}}`, callID: "pending-call", decision: "approve", wantStatus: 503},
		{name: "missing protocol must not infer legacy", state: `{"pending":{"code":"run()"}}`, decision: "approve", wantStatus: 503},
		{name: "bound proposal missing call ID", state: `{"protocol_version":1,"pending":{"code":"run()"}}`, callID: "pending-call", decision: "approve", wantStatus: 503},
		{name: "legacy without pending", state: `{"protocol_version":0}`, decision: "approve", wantStatus: 409},
		{name: "invalid decision", decision: "accept", wantStatus: 400},
		{name: "signal backend unavailable", state: `{"protocol_version":1,"pending":{"call_id":"pending-call"}}`, callID: "pending-call", decision: "approve", signalErr: errors.New("backend unavailable"), wantStatus: 503},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := &recordingApprovalClient{state: test.state, queryErr: test.queryErr, rejected: test.rejected, signalErr: test.signalErr}
			response, _ := sendRequest(t, "shared-workflow", url.Values{"decision": {test.decision}, "run_id": {"tenant-a-run"}, "call_id": {test.callID}}, c)
			if response.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d: %s", response.Code, test.wantStatus, response.Body.String())
			}
			if test.legacy {
				if len(c.signals) != 1 || c.signals[0].signalName != approveOrDenySignalName || c.signals[0].arg != "deny" {
					t.Fatalf("legacy signals = %+v", c.signals)
				}
			} else if test.signalErr == nil && len(c.signals) != 0 {
				t.Fatalf("unexpected signals: %+v", c.signals)
			}
		})
	}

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
			if len(temporalClient.queries) != 0 {
				t.Fatalf("queries for inaccessible run = %d, want 0", len(temporalClient.queries))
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

func TestDashboardStatsRejectMalformedTimestamps(t *testing.T) {
	mod := &Module{indexStore: NewAgentIndexStore(nil)}
	for name, handler := range map[string]http.HandlerFunc{
		"duration":          mod.getDurationStatsHandler,
		"choices":           mod.getChoiceStatsHandler,
		"choices over time": mod.getChoiceOverTimeStatsHandler,
	} {
		for _, tc := range []struct{ query, field string }{
			{"interval=hour&start=invalid", "start"},
			{"interval=hour&end=invalid", "end"},
			{"start=2024-01-01T00:00:00Z&end=invalid", "end"},
			{"start=2024-01-01", "start"},
		} {
			w := httptest.NewRecorder()
			handler(w, httptest.NewRequest(http.MethodGet, "/stats?"+tc.query, nil))
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid "+tc.field) {
				t.Errorf("%s %s: got %d %q, want 400 identifying %s", name, tc.query, w.Code, w.Body.String(), tc.field)
			}
		}
	}
}

func TestTimeSeriesStatsBoundBuckets(t *testing.T) {
	// Hour-only requests use the longest preset, including the next-day end.
	synctest.Test(t, func(t *testing.T) {
		const zero = "0001-01-01T00:00:00Z"
		now := time.Now().UTC()
		tomorrow := now.Add(24 * time.Hour)
		for _, tc := range []struct {
			query, interval string
			start, end      time.Time
		}{
			{"interval=hour", "hour", now.AddDate(0, 0, -180), tomorrow},
			{"interval=hour&start=" + zero + "&end=" + zero, "hour", now.AddDate(0, 0, -180), tomorrow},
			{"start=" + zero + "&end=2024-01-01T00:00:00Z", "day", time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)},
			{"start=" + now.Format(time.RFC3339) + "&end=" + zero, "day", now, tomorrow},
		} {
			start, end, interval, err := parseTimeSeriesParams(httptest.NewRequest(http.MethodGet, "/stats?"+tc.query, nil))
			if err != nil || interval != tc.interval || !start.Equal(tc.start) || !end.Equal(tc.end) {
				t.Errorf("%s: got %s..%s %s %v, want %s..%s %s", tc.query, start, end, interval, err, tc.start, tc.end, tc.interval)
			}
		}
	})
	mod := &Module{indexStore: NewAgentIndexStore(dbtest.NewMaestroTestDB(t))}
	// Any storage access on a rejected request produces a 500 instead of a 400.
	noDB := &Module{indexStore: NewAgentIndexStore(nil)}
	check := func(query string, status int) {
		t.Helper()
		m := mod
		if status == http.StatusBadRequest {
			m = noDB
		}
		for name, handler := range map[string]http.HandlerFunc{
			"duration": m.getDurationStatsHandler,
			"choices":  m.getChoiceOverTimeStatsHandler,
		} {
			w := httptest.NewRecorder()
			handler(w, httptest.NewRequest(http.MethodGet, "/stats?"+query, nil))
			if w.Code != status {
				t.Errorf("%s %s: got %d, want %d: %s", name, query, w.Code, status, w.Body.String())
			}
		}
	}
	for _, query := range []string{
		"period=7d", "period=30d", "period=90d", "period=180d",
		"period=7d&start=invalid", "period=7d&start=0001-01-02T00:00:00Z", "period=180d&interval=hour", "interval=hour",
		"start=0001-01-01T00:00:00Z&end=2024-01-01T00:00:00Z",
		"start=" + time.Now().UTC().Format(time.RFC3339) + "&end=0001-01-01T00:00:00Z",
		"interval=hour&start=" + time.Now().UTC().AddDate(0, 0, -100).Format(time.RFC3339),
	} {
		check(query, http.StatusOK)
	}
	for _, query := range []string{
		"interval=hour&end=2026-01-01T00:00:00Z",
		"interval=hour&start=2024-01-01T10:30:00Z&end=2024-01-01T10:10:00Z",
		"start=0001-01-02T00:00:00Z&end=2024-01-01T00:00:00Z",
		"interval=month&start=0001-01-02T00:00:00Z&end=9999-12-31T23:59:59Z",
	} {
		check(query, http.StatusBadRequest)
	}
	// Starts sit mid-bucket so the limit counts from the aligned bucket, crossing leap days and month ends.
	for _, b := range []struct {
		interval     string
		start, limit time.Time
	}{
		{"hour", time.Date(2024, 1, 1, 0, 30, 0, 0, time.UTC), time.Date(2024, 1, 1, maxTimeSeriesBuckets, 0, 0, 0, time.UTC)},
		{"day", time.Date(2024, 2, 29, 23, 0, 0, 0, time.UTC), time.Date(2024, 2, 29+maxTimeSeriesBuckets, 0, 0, 0, 0, time.UTC)},
		{"week", time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC), time.Date(2024, 1, 1+7*maxTimeSeriesBuckets, 0, 0, 0, 0, time.UTC)},
		{"month", time.Date(2024, 1, 31, 12, 0, 0, 0, time.UTC), time.Date(2024, 1+maxTimeSeriesBuckets, 1, 0, 0, 0, 0, time.UTC)},
	} {
		query := "interval=" + b.interval + "&start=" + b.start.Format(time.RFC3339) + "&end="
		end := b.limit.Add(-time.Second)
		check(query+end.Format(time.RFC3339), http.StatusOK)
		if got := len(generateTimeBuckets(b.start, end, b.interval)); got != maxTimeSeriesBuckets {
			t.Errorf("%s: generated %d buckets, want %d", b.interval, got, maxTimeSeriesBuckets)
		}
		check(query+b.limit.Format(time.RFC3339), http.StatusBadRequest)
	}
	// The aggregate-only choice endpoint keeps its unbounded contract.
	w := httptest.NewRecorder()
	mod.getChoiceStatsHandler(w, httptest.NewRequest(http.MethodGet, "/stats?start=0001-01-02T00:00:00Z&end=9999-12-31T00:00:00Z", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("choice stats status = %d: %s", w.Code, w.Body.String())
	}
}

func TestTimeSeriesStatsZeroFillGaps(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	mod := &Module{indexStore: NewAgentIndexStore(pool), logger: slogt.New(t)}
	startedAt := time.Date(2024, 1, 2, 5, 0, 0, 0, time.UTC)
	completedAt := startedAt.Add(10 * time.Minute)
	choice := "DONE"
	insertAgentRun(t, pool, tenant.DefaultTenantUUID, AgentRunRow{
		WorkflowID: "series", RunID: "run", AgentLabel: "series", InitialPrompt: "prompt",
		Choices: []byte(`{"DONE":"done"}`), Tools: []byte("[]"), Status: "COMPLETED",
		StartedAt: startedAt, CompletedAt: &completedAt, FinalChoice: &choice,
		IndexedByVersion: AgentIndexerVersion, CreatedAt: startedAt,
	})
	for _, view := range []string{"agent_run_duration_stats_hourly", "agent_choice_stats_hourly"} {
		if _, err := pool.Exec(t.Context(), "REFRESH MATERIALIZED VIEW "+view); err != nil {
			t.Fatalf("refresh %s: %v", view, err)
		}
	}
	path := "/stats?start=2024-01-02T03:15:00Z&end=2024-01-02T07:30:00Z&interval=hour"
	var buckets []time.Time
	for h := 3; h <= 7; h++ {
		buckets = append(buckets, time.Date(2024, 1, 2, h, 0, 0, 0, time.UTC))
	}
	wantCounts := []int{0, 0, 1, 0, 0}

	w := httptest.NewRecorder()
	mod.getDurationStatsHandler(w, httptest.NewRequest(http.MethodGet, path, nil))
	var duration DurationStatsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &duration); err != nil || w.Code != http.StatusOK {
		t.Fatalf("duration status = %d, err = %v: %s", w.Code, err, w.Body.String())
	}
	if len(duration.Timestamps) != len(buckets) || len(duration.RunCounts) != len(buckets) ||
		len(duration.MeanMinutes) != len(buckets) || len(duration.P95Minutes) != len(buckets) || duration.TotalRuns != 1 {
		t.Fatalf("duration response = %+v, want %d buckets and one run", duration, len(buckets))
	}
	for i, bucket := range buckets {
		if !duration.Timestamps[i].Equal(bucket) || duration.RunCounts[i] != wantCounts[i] || duration.MeanMinutes[i] != float64(10*wantCounts[i]) {
			t.Fatalf("duration bucket %d = %s/%d/%.0f, want %s/%d", i, duration.Timestamps[i], duration.RunCounts[i], duration.MeanMinutes[i], bucket, wantCounts[i])
		}
	}

	w = httptest.NewRecorder()
	mod.getChoiceOverTimeStatsHandler(w, httptest.NewRequest(http.MethodGet, path, nil))
	var choices ChoiceOverTimeStatsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &choices); err != nil || w.Code != http.StatusOK {
		t.Fatalf("choice status = %d, err = %v: %s", w.Code, err, w.Body.String())
	}
	if len(choices.Datasets) != 1 || choices.Datasets[0].Label != choice || len(choices.Datasets[0].Data) != len(buckets) {
		t.Fatalf("choice response = %+v, want one %s dataset with %d buckets", choices, choice, len(buckets))
	}
	for i, point := range choices.Datasets[0].Data {
		if !point.X.Equal(buckets[i]) || point.Y != wantCounts[i] {
			t.Fatalf("choice bucket %d = %+v, want %s/%d", i, point, buckets[i], wantCounts[i])
		}
	}
}
