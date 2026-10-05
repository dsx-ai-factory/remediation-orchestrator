// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalindexer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflowexec"
)

type mockBulkReindexClient struct {
	client.Client
	executeCalls   int
	executedTenant string
	executedWfName interface{}
}

func (m *mockBulkReindexClient) ExecuteWorkflow(ctx context.Context, options client.StartWorkflowOptions, workflow interface{}, args ...interface{}) (client.WorkflowRun, error) {
	m.executeCalls++
	m.executedTenant = tenantcontext.FromActivityContext(ctx)
	m.executedWfName = workflow
	return &mockBulkReindexWorkflowRun{id: options.ID, runID: "test-run-id"}, nil
}

type mockBulkReindexWorkflowRun struct {
	client.WorkflowRun
	id    string
	runID string
}

func (m *mockBulkReindexWorkflowRun) GetID() string    { return m.id }
func (m *mockBulkReindexWorkflowRun) GetRunID() string { return m.runID }

func TestTemporalWorkflowHref(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		wfID    string
		runID   string
		want    string
	}{
		{
			name:    "valid destination",
			baseURL: "https://temporal.example/namespaces/default/",
			wfID:    "workflow/id",
			runID:   "run/id",
			want:    "https://temporal.example/namespaces/default/workflows/workflow%2Fid/run%2Fid/history",
		},
		{name: "missing base URL", wfID: "workflow", runID: "run"},
		{name: "missing workflow ID", baseURL: "https://temporal.example/", runID: "run"},
		{name: "missing run ID", baseURL: "https://temporal.example/", wfID: "workflow"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := temporalWorkflowHref(test.baseURL, test.wfID, test.runID); got != test.want {
				t.Errorf("temporalWorkflowHref() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestServer_StartBulkReindexWorkflow_TenantScope(t *testing.T) {
	body := `{"workflows":[{"workflow_id":"wf-1","run_id":"run-1"}]}`

	t.Run("selected tenant is injected into workflow context", func(t *testing.T) {
		tenantUUID := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
		mockCli := &mockBulkReindexClient{}
		server := NewServer(nil, mockCli, "test-queue", "", workflowexec.NewTenantExecutor(workflowexec.ModeMulti))

		req := httptest.NewRequest(http.MethodPost, "/api/v1/temporal-indexer/bulk_reindex", strings.NewReader(body))
		req = req.WithContext(tenant.NewContext(req.Context(), &tenant.TenantContext{
			SelectedTenants: []uuid.UUID{tenantUUID},
			TenantID:        "tenant-a",
		}))
		w := httptest.NewRecorder()

		server.startBulkReindexWorkflow(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("StatusCode = %d, want 200, body=%s", w.Code, w.Body.String())
		}
		if mockCli.executeCalls != 1 {
			t.Fatalf("ExecuteWorkflow calls = %d, want 1", mockCli.executeCalls)
		}
		if mockCli.executedTenant != tenantUUID.String() {
			t.Fatalf("executed tenant = %q, want %q", mockCli.executedTenant, tenantUUID.String())
		}
		if mockCli.executedWfName != TemporalBulkReindexWorkflowName {
			t.Fatalf("workflow = %v, want %q", mockCli.executedWfName, TemporalBulkReindexWorkflowName)
		}
	})

	t.Run("missing tenant returns bad request", func(t *testing.T) {
		mockCli := &mockBulkReindexClient{}
		server := NewServer(nil, mockCli, "test-queue", "", workflowexec.NewTenantExecutor(workflowexec.ModeMulti))

		req := httptest.NewRequest(http.MethodPost, "/api/v1/temporal-indexer/bulk_reindex", strings.NewReader(body))
		w := httptest.NewRecorder()

		server.startBulkReindexWorkflow(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("StatusCode = %d, want 400, body=%s", w.Code, w.Body.String())
		}
		if mockCli.executeCalls != 0 {
			t.Fatalf("ExecuteWorkflow calls = %d, want 0", mockCli.executeCalls)
		}
		if !strings.Contains(w.Body.String(), "exactly one selected tenant") {
			t.Fatalf("expected missing-tenant error, got %q", w.Body.String())
		}
	})

	t.Run("multiple tenants returns bad request", func(t *testing.T) {
		tenantA := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
		tenantB := uuid.MustParse("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
		mockCli := &mockBulkReindexClient{}
		server := NewServer(nil, mockCli, "test-queue", "", workflowexec.NewTenantExecutor(workflowexec.ModeMulti))

		req := httptest.NewRequest(http.MethodPost, "/api/v1/temporal-indexer/bulk_reindex", strings.NewReader(body))
		req = req.WithContext(tenant.NewContext(req.Context(), &tenant.TenantContext{
			SelectedTenants: []uuid.UUID{tenantA, tenantB},
		}))
		w := httptest.NewRecorder()

		server.startBulkReindexWorkflow(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("StatusCode = %d, want 400, body=%s", w.Code, w.Body.String())
		}
		if mockCli.executeCalls != 0 {
			t.Fatalf("ExecuteWorkflow calls = %d, want 0", mockCli.executeCalls)
		}
		if !strings.Contains(w.Body.String(), "exactly one selected tenant") {
			t.Fatalf("expected multi-tenant error, got %q", w.Body.String())
		}
	})
}
