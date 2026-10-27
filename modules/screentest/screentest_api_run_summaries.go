// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
)

// runSummaryResponse is one per-run summary of an orchestration. ResultPath is
// omitted deliberately: it is an internal object-store location.
type runSummaryResponse struct {
	SummaryID     int64           `json:"summary_id"`
	ChildRunID    string          `json:"child_run_id"`
	TestType      string          `json:"test_type"`
	SchemaVersion string          `json:"schema_version"`
	OverallPassed bool            `json:"overall_passed"`
	Overridden    bool            `json:"overridden"`
	TotalTests    int             `json:"total_tests"`
	PassedTests   int             `json:"passed_tests"`
	FailedTests   int             `json:"failed_tests"`
	SkippedTests  int             `json:"skipped_tests"`
	TestTimestamp time.Time       `json:"test_timestamp"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
	Extensions    json.RawMessage `json:"extensions" swaggertype:"object" extensions:"x-nullable"`
}

type runSummariesResponse = pageResponse[runSummaryResponse]

// @Summary List summaries for a screen test orchestration
// @Description Returns the per-run summaries belonging to one orchestration workflow, including each run's opaque extensions payload. child_run_id identifies the child/group Temporal execution that produced the summary, not the orchestration run ID returned by /runs. Extensions is null for 1.0.x results, which have no extensions concept. Rows are ordered oldest run first; the order is fixed and not caller-selectable.
// @Tags screen-test
// @Produce json
// @Param workflowID path string true "Orchestration workflow ID"
// @Param page query int false "1-based page number" default(1)
// @Param page_size query int false "Rows per page (1-200)" default(100)
// @Success 200 {object} runSummariesResponse
// @Failure 400 {string} string "Bad Request"
// @Failure 404 {string} string "Not Found"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/screen-test/runs/{workflowID}/summaries [get]
func (m *Module) apiRunSummaries(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	workflowID := strings.TrimSpace(r.PathValue("workflowID"))
	if workflowID == "" {
		http.Error(w, "workflowID path segment is required", http.StatusBadRequest)
		return
	}

	query := r.URL.Query()

	if err := validateQueryParams(query, "page", "page_size"); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	page, err := parsePositiveIntParam(query, "page", 1, results.MaxPage)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	pageSize, err := parsePositiveIntParam(query, "page_size", apiScreenTestDefaultPageSize, results.MaxPageSize)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if !m.ensureOrchestrationExists(w, r, workflowID) {
		return
	}

	summaries, totalCount, err := m.resultsStore.GetSummariesForWorkflow(ctx, workflowID, page, pageSize)
	if err != nil {
		m.logger.Error("failed to query screen test run summaries", "error", err, "workflow_id", workflowID)
		http.Error(w, "failed to query screen test run summaries", http.StatusInternalServerError)
		return
	}

	rows := make([]runSummaryResponse, 0, len(summaries))
	for _, s := range summaries {
		rows = append(rows, runSummaryResponse{
			SummaryID:     s.ID,
			ChildRunID:    s.RunID,
			TestType:      s.TestType,
			SchemaVersion: s.SchemaVersion,
			OverallPassed: s.OverallPassed,
			Overridden:    s.Overridden,
			TotalTests:    s.TotalTests,
			PassedTests:   s.PassedTests,
			FailedTests:   s.FailedTests,
			SkippedTests:  s.SkippedTests,
			TestTimestamp: s.TestTimestamp,
			CreatedAt:     s.CreatedAt,
			UpdatedAt:     s.UpdatedAt,
			Extensions:    s.Extensions,
		})
	}

	m.writeJSON(w, r, runSummariesResponse{
		Data:       rows,
		TotalCount: totalCount,
		Page:       page,
		PageSize:   pageSize,
		HasMore:    hasMorePages(page, pageSize, len(rows), totalCount, results.MaxPage),
	})
}
