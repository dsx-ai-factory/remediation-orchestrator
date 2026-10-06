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
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"time"

	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/indexer"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflowexec"
)

//go:embed templates/*
var templateFS embed.FS

// Server provides the HTTP layer for the temporal indexer dashboard and APIs.
// This is modeled after scriptindexer/server.go -- if you change shared patterns
// (bulk reindex, analysis status, pagination) consider updating both.
type Server struct {
	store                  *ServerStore
	temporalClient         client.Client
	taskQueue              string
	workflowLogsBaseURL    string
	tenantWorkflowExecutor *workflowexec.TenantExecutor
}

func NewServer(store *ServerStore, temporalClient client.Client, taskQueue string, workflowLogsBaseURL string, tenantWorkflowExecutor *workflowexec.TenantExecutor) *Server {
	return &Server{
		store:                  store,
		temporalClient:         temporalClient,
		taskQueue:              taskQueue,
		workflowLogsBaseURL:    workflowLogsBaseURL,
		tenantWorkflowExecutor: workflowexec.MustTenantExecutor(tenantWorkflowExecutor),
	}
}

func (s *Server) RegisterRoutes(sm *authz.AuthorizedMux) {
	sm.HandlePublic("GET /temporal-indexer", http.RedirectHandler("/temporal-indexer/workflow_runs", http.StatusTemporaryRedirect))
	sm.HandleFunc("GET /temporal-indexer/workflow_runs", rbac.ScopeIndexerRead, s.getWorkflowRuns)

	getClient := func(context.Context) client.Client { return s.temporalClient }
	sm.HandleFunc("GET /api/v1/temporal-indexer/workflows", rbac.ScopeIndexerRead, s.getWorkflowsAPI)
	sm.HandleFunc("POST /api/v1/temporal-indexer/bulk_reindex", rbac.ScopeIndexerWrite, s.startBulkReindexWorkflow)
	sm.HandleFunc("GET /api/v1/temporal-indexer/bulk_reindex/{workflow_id}", rbac.ScopeIndexerWrite,
		indexer.QueryBulkReindexHandler(getClient))
}

// startBulkReindexWorkflow requires exactly one selected tenant, injects it
// into the request context so the propagator forwards it to the bulk reindex
// activity, then delegates to the shared start handler.
func (s *Server) startBulkReindexWorkflow(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tc := tenant.FromContext(ctx)
	// Keep the explicit count check: PrimaryTenantUUID would silently choose the first tenant from a multi-tenant selection.
	if tc == nil || len(tc.SelectedTenants) != 1 {
		http.Error(w, "Bulk reindex requires exactly one selected tenant", http.StatusBadRequest)
		return
	}
	ctx = tenantcontext.WithTenantUUIDInContext(ctx, tc.PrimaryTenantUUID().String())
	getClient := func(context.Context) client.Client { return s.temporalClient }
	handler := indexer.StartBulkReindexHandler(s.tenantWorkflowExecutor, getClient, s.taskQueue, "temporal-bulk-reindex-", TemporalBulkReindexWorkflowName)
	handler(w, r.WithContext(ctx))
}

// WorkflowsResponse represents the JSON API response format.
type WorkflowsResponse struct {
	Workflows []WorkflowSummary `json:"workflows"`
	Page      int               `json:"page"`
	PageSize  int               `json:"page_size"`
	Total     int               `json:"total"`
}

// WorkflowSummary represents a temporal workflow run in the API response.
type WorkflowSummary struct {
	WorkflowID       string     `json:"workflow_id"`
	RunID            string     `json:"run_id"`
	WorkflowType     string     `json:"workflow_type"`
	Status           string     `json:"status"`
	StartedAt        time.Time  `json:"started_at"`
	CompletedAt      *time.Time `json:"completed_at,omitempty"`
	AnalysisStatus   string     `json:"analysis_status"`
	LastAnalyzedAt   *time.Time `json:"last_analyzed_at,omitempty"`
	IndexedByVersion int        `json:"indexed_by_version"`
	WillReindex      bool       `json:"will_reindex"`
	IndexingError    *string    `json:"indexing_error,omitempty"`
	IndexingRetries  int        `json:"indexing_retries"`
}

func (s *Server) getWorkflowsAPI(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	query := r.URL.Query()

	page, pageSize := indexer.ParsePagination(r, indexer.DefaultPageSize)

	params := WorkflowQueryParams{
		WorkflowType:   query.Get("workflow_type"),
		Status:         query.Get("status"),
		WorkflowID:     query.Get("workflow_id"),
		AnalysisStatus: query.Get("analysis_status"),
		SortBy:         query.Get("sort_by"),
		SortOrder:      query.Get("sort_order"),
		Page:           page,
		PageSize:       pageSize,
	}

	validSortColumns := map[string]bool{
		"workflow_id":      true,
		"workflow_type":    true,
		"status":           true,
		"started_at":       true,
		"completed_at":     true,
		"last_analyzed_at": true,
	}

	if params.SortBy == "" || !validSortColumns[params.SortBy] {
		params.SortBy = "started_at"
	}
	if params.SortOrder != "asc" && params.SortOrder != "desc" {
		params.SortOrder = "desc"
	}

	workflows, total, err := s.queryWorkflows(ctx, params)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to query workflows: %v", err), http.StatusInternalServerError)
		return
	}

	summaries := make([]WorkflowSummary, len(workflows))
	for i, wf := range workflows {
		summaries[i] = WorkflowSummary{
			WorkflowID:       wf.WorkflowID,
			RunID:            wf.RunID,
			WorkflowType:     wf.WorkflowType,
			Status:           wf.Status,
			StartedAt:        wf.StartedAt,
			CompletedAt:      wf.CompletedAt,
			AnalysisStatus:   indexer.GetAnalysisStatus(wf),
			LastAnalyzedAt:   wf.LastAnalyzedAt,
			IndexedByVersion: wf.IndexedByVersion,
			WillReindex:      indexer.ShouldReindex(wf),
			IndexingError:    wf.IndexingError,
			IndexingRetries:  wf.IndexingRetries,
		}
	}

	response := WorkflowsResponse{
		Workflows: summaries,
		Page:      params.Page,
		PageSize:  params.PageSize,
		Total:     total,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// WorkflowQueryParams represents query parameters for filtering temporal workflows.
type WorkflowQueryParams struct {
	WorkflowType   string
	Status         string
	WorkflowID     string
	AnalysisStatus string
	SortBy         string
	SortOrder      string
	Page           int
	PageSize       int
}

func (s *Server) queryWorkflows(ctx context.Context, params WorkflowQueryParams) ([]*TemporalWorkflowRun, int, error) {
	opts := WorkflowRunsOptions{
		WorkflowType:   params.WorkflowType,
		WorkflowID:     params.WorkflowID,
		WorkflowStatus: params.Status,
		AnalysisStatus: params.AnalysisStatus,
		Page:           params.Page,
		PageSize:       params.PageSize,
		SortColumn:     params.SortBy,
		SortDir:        params.SortOrder,
	}

	result, err := s.store.GetWorkflowRuns(ctx, opts)
	if err != nil {
		return nil, 0, err
	}

	return result.Workflows, result.TotalCount, nil
}

func (s *Server) getWorkflowRuns(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	temporalUIBaseURL := htmlutil.AuthorizedTemporalUIBaseURL(ctx)

	table, err := s.createWorkflowRunsTable(ctx, temporalUIBaseURL, s.workflowLogsBaseURL)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to create table: %v", err), http.StatusInternalServerError)
		return
	}

	handler := table.CreateHandler(func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		data := htmlutil.MapPage{
			"Title":     "Temporal Workflow Runs",
			"TableHTML": tableHTML,
		}
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/workflow-runs.html", data)
	})

	handler(w, r)
}

func (s *Server) createWorkflowRunsTable(ctx context.Context, temporalUIBaseURL string, workflowLogsBaseURL string) (*htmlutil.Table, error) {
	canIndexerWrite := rbac.Allowed(ctx, rbac.ScopeIndexerWrite)
	opts := htmlutil.TableOptions{
		ID:              "temporal-workflow-runs-table",
		BasePath:        "/temporal-indexer/workflow_runs",
		Columns:         createWorkflowRunsTableColumns(temporalUIBaseURL),
		PageSizes:       []int{25, 50, 100, 200},
		DefaultSort:     &htmlutil.SortOption{Column: "started_at", Direction: htmlutil.SortDesc},
		FieldFormatters: createWorkflowRunsTableFormatters(temporalUIBaseURL),
		RowActions:      createWorkflowRunsRowActions(temporalUIBaseURL, workflowLogsBaseURL),
		MultiSelect: &htmlutil.MultiSelectConfig{
			Enabled:        canIndexerWrite,
			IDField:        "workflow_id",
			SecondaryField: "run_id",
			BulkActions: []htmlutil.BulkAction{
				{
					ID:      "reindex",
					Label:   "Reindex Workflow",
					Hidden:  !canIndexerWrite,
					OnClick: template.JS(`showBulkOperationModal('reindex', selectedRows, 'Reindex Workflows', 'Are you sure you want to reindex? This will re-process and update the indexed data for selected workflows.')`),
				},
			},
		},
	}

	dataProvider := htmlutil.FuncDataProvider(func(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
		return s.getWorkflowRunsTableData(ctx, req)
	})

	return htmlutil.NewTable(opts, dataProvider)
}

func (s *Server) getWorkflowRunsTableData(ctx context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
	opts := WorkflowRunsOptions{
		WorkflowID:          req.Filters["workflow_id"],
		WorkflowType:        req.Filters["workflow_type"],
		WorkflowStatus:      req.Filters["status"],
		IndexingErrorFilter: req.Filters["indexing_error"],
		Page:                req.Page,
		PageSize:            req.PageSize,
		SortColumn:          req.SortColumn,
		SortDir:             string(req.SortDir),
	}

	result, err := s.store.GetWorkflowRuns(ctx, opts)
	if err != nil {
		return htmlutil.TableData{}, fmt.Errorf("failed to get temporal workflow runs: %w", err)
	}

	tableRows := make([]any, len(result.Workflows))
	for i, wf := range result.Workflows {
		row := map[string]any{
			"workflow_id":   wf.WorkflowID,
			"run_id":        wf.RunID,
			"workflow_type": wf.WorkflowType,
			"status":        wf.Status,
			"indexing_error": map[string]any{
				"error":       wf.IndexingError,
				"retries":     wf.IndexingRetries,
				"workflow_id": wf.WorkflowID,
			},
			"started_at":         wf.StartedAt,
			"runtime":            wf.RuntimeDisplay(),
			"completed_at":       wf.CompletedAt,
			"last_analyzed_at":   wf.LastAnalyzedAt,
			"indexed_by_version": wf.IndexedByVersion,
			"indexing_retries":   wf.IndexingRetries,
			"parent_workflow_id": wf.ParentWorkflowID,
			"parent_run_id":      wf.ParentRunID,
			"previous_run_id":    wf.PreviousRunID,
		}
		tableRows[i] = row
	}

	return htmlutil.TableData{
		Rows:       tableRows,
		TotalItems: result.TotalCount,
	}, nil
}
