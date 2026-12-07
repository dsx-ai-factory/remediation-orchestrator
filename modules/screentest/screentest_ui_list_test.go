// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/mocks"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestScreenTestRunActionsKeepTheTenant(t *testing.T) {
	tests := []struct {
		name                      string
		workflowID, runID, tenant string
		want                      []string
	}{
		{
			name: "tenant set", workflowID: "wf-1", runID: "run-1", tenant: "tenant-a",
			want: []string{
				`<form action="/screen-test/cancel/wf-1/run-1?tenant=tenant-a" method="POST"`,
				`<a href="/screen-test/new/clone/wf-1?includeNodes=true&amp;tenant=tenant-a">`,
				`<a href="/screen-test/new/clone/wf-1?includeNodes=false&amp;tenant=tenant-a">`,
			},
		},
		{
			name: "no tenant", workflowID: "wf-1", runID: "run-1",
			want: []string{
				`<form action="/screen-test/cancel/wf-1/run-1" method="POST"`,
				`<a href="/screen-test/new/clone/wf-1?includeNodes=true">`,
				`<a href="/screen-test/new/clone/wf-1?includeNodes=false">`,
			},
		},
		{
			name: "tenant escaped", workflowID: "wf-1", runID: "run-1", tenant: "tenant&one",
			want: []string{
				`<form action="/screen-test/cancel/wf-1/run-1?tenant=tenant%26one" method="POST"`,
				`<a href="/screen-test/new/clone/wf-1?includeNodes=true&amp;tenant=tenant%26one">`,
			},
		},
		{
			name: "ids escaped", workflowID: "wf/1?x", runID: "run#1", tenant: "tenant-a",
			want: []string{
				`<form action="/screen-test/cancel/wf%2F1%3Fx/run%231?tenant=tenant-a" method="POST"`,
				`<a href="/screen-test/new/clone/wf%2F1%3Fx?includeNodes=true&amp;tenant=tenant-a">`,
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := string(screenTestRunActions(tc.tenant, "", "")(map[string]any{
				"workflow_id":     tc.workflowID,
				"run_id":          tc.runID,
				"workflow_status": ScreenTestRunStatusRunning,
			}))
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("actions cell has no %s\n%s", want, out)
				}
			}
		})
	}
}

func TestScreenTestCancelConfirmKeepsWorkflowIDAsJSString(t *testing.T) {
	workflowID := `wf');alert(1);('`
	out := string(screenTestRunActions("", "", "")(map[string]any{
		"workflow_id":     workflowID,
		"run_id":          "run-1",
		"workflow_status": ScreenTestRunStatusRunning,
	}))
	match := regexp.MustCompile(`onsubmit="([^"]*)"`).FindStringSubmatch(out)
	if match == nil {
		t.Fatalf("actions cell has no onsubmit handler\n%s", out)
	}
	want := `return confirm("Are you sure you want to cancel this workflow (wf');alert(1);(')?")`
	if got := html.UnescapeString(match[1]); got != want {
		t.Errorf("onsubmit = %s, want %s", got, want)
	}
}

func TestCancelScreenTestRedirectsToTheTenantList(t *testing.T) {
	tenantUUID := uuid.MustParse("123e4567-e89b-12d3-a456-426614174000")
	tests := []struct {
		name   string
		tenant *tenant.TenantContext
		want   string
	}{
		{name: "tenant set", tenant: &tenant.TenantContext{TenantID: "tenant-a"}, want: "/screen-test?tenant=tenant-a"},
		{name: "tenant by uuid only", tenant: &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}}, want: "/screen-test?tenant=" + tenantUUID.String()},
		{name: "no tenant", want: "/screen-test"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := mocks.NewClient(t)
			client.On("CancelWorkflow", mock.Anything, "wf-1", "run-1").Return(nil)
			client.On("DescribeWorkflowExecution", mock.Anything, "wf-1", "run-1").Return(&workflowservice.DescribeWorkflowExecutionResponse{
				WorkflowExecutionInfo: &workflow.WorkflowExecutionInfo{Status: enums.WORKFLOW_EXECUTION_STATUS_CANCELED},
			}, nil)

			ctx := temporalutil.WithClient(t.Context(), client)
			if tc.tenant != nil {
				ctx = tenant.NewContext(ctx, tc.tenant)
			}
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/screen-test/cancel/wf-1/run-1", nil)
			req.SetPathValue("workflowID", "wf-1")
			req.SetPathValue("runID", "run-1")
			rec := httptest.NewRecorder()
			(&Module{logger: slogt.New(t)}).handleCancelScreenTest(rec, req)

			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusSeeOther, rec.Body.String())
			}
			if got := rec.Header().Get("Location"); got != tc.want {
				t.Errorf("Location = %q, want %q", got, tc.want)
			}
		})
	}
}
