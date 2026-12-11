// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/restapi"
)

// Unpaged reads span a whole summary, so a request needs a deadline.
const reportAnalysisTimeout = 30 * time.Second

type reportAnalysisResponse struct {
	SummaryID      int64                         `json:"summary_id"`
	UpdatedAt      time.Time                     `json:"updated_at"`
	Results        []*reportResultResponse       `json:"results"`
	Recommendation *reportRecommendationResponse `json:"recommendation" extensions:"x-nullable"`
	TraceURL       *string                       `json:"trace_url" extensions:"x-nullable"`
}

type reportResultResponse struct {
	ResultID       int64                   `json:"result_id"`
	TestName       string                  `json:"test_name"`
	MetricOutcomes []*bool                 `json:"metric_outcomes"`
	StoredStatus   string                  `json:"stored_status"`
	Overridden     bool                    `json:"overridden"`
	Findings       []reportFindingResponse `json:"findings"`
}

type reportFindingResponse struct {
	failureAnalysisResponse
	TestStep     *string `json:"test_step" extensions:"x-nullable"`
	ErrorMessage string  `json:"error_message"`
}

type reportRecommendationResponse struct {
	Status         string  `json:"status"`
	Recommendation *string `json:"recommendation" extensions:"x-nullable"`
	SummaryText    *string `json:"summary_text" extensions:"x-nullable"`
	StatusReason   *string `json:"status_reason" extensions:"x-nullable"`
}

// @Summary Read stored screen-test analysis
// @Description Results and metric outcomes follow ingestion order. A null metric outcome means not assessed.
// @Description Errors use ErrorBody JSON when Accept includes application/json and plain text otherwise.
// @Tags screen-test
// @Produce json
// @Param summaryID path int true "Summary ID"
// @Success 200 {object} reportAnalysisResponse
// @Failure 400 {object} restapi.Body "Bad Request"
// @Failure 404 {object} restapi.Body "Not Found"
// @Failure 500 {object} restapi.Body "Internal Server Error"
// @Failure 503 {object} restapi.Body "Service Unavailable"
// @Router /api/v1/screen-test/summaries/{summaryID}/report-data [get]
func (m *Module) apiReportAnalysis(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Cache-Control", "private, no-store")
	if err := validateQueryParams(r.URL.Query()); err != nil {
		return &restapi.Error{Status: http.StatusBadRequest, Message: "invalid query parameters", Cause: err, LogMessage: "invalid report query parameters", LogLevel: slog.LevelInfo}
	}
	summaryID, err := strconv.ParseInt(r.PathValue("summaryID"), 10, 64)
	if err != nil || summaryID <= 0 {
		return &restapi.Error{Status: http.StatusBadRequest, Message: "summaryID must be a positive integer"}
	}
	if m.resultsStore == nil {
		return &restapi.Error{
			Status:     http.StatusServiceUnavailable,
			Message:    "report dependencies not configured",
			Cause:      errResultsStoreNotConfigured,
			LogMessage: "screentest report data unavailable",
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), reportAnalysisTimeout)
	defer cancel()
	summary, err := m.resultsStore.GetSummaryByID(ctx, summaryID)
	if errors.Is(err, results.ErrSummaryNotFound) {
		return &restapi.Error{Status: http.StatusNotFound, Message: "summary not found"}
	}
	if err != nil {
		return &restapi.Error{
			Status:     http.StatusInternalServerError,
			Message:    "failed to read report summary",
			Cause:      err,
			LogMessage: "failed to read report summary",
			LogAttrs:   []any{"summary_id", summaryID},
		}
	}
	data, err := m.buildReportAnalysis(ctx, summary)
	if err != nil {
		return &restapi.Error{
			Status:     http.StatusInternalServerError,
			Message:    "failed to read report data",
			Cause:      err,
			LogMessage: "failed to read report data",
			LogAttrs:   []any{"summary_id", summaryID},
		}
	}
	return restapi.WriteJSON(w, http.StatusOK, data)
}

func (m *Module) buildReportAnalysis(ctx context.Context, summary *results.ScreentestRunSummary) (*reportAnalysisResponse, error) {
	bySummary, err := m.resultsStore.GetResults(ctx, []int64{summary.ID})
	if err != nil {
		return nil, fmt.Errorf("reading stored results: %w", err)
	}
	failures, err := m.classificationStore.GetFailuresWithClassificationsForSummary(ctx, summary.ID)
	if err != nil {
		return nil, fmt.Errorf("reading stored failures: %w", err)
	}
	outcomes, err := m.resultsStore.GetMetricOutcomes(ctx, summary.ID)
	if err != nil {
		return nil, fmt.Errorf("reading stored metric outcomes: %w", err)
	}
	rows := bySummary[summary.ID]
	data := &reportAnalysisResponse{
		SummaryID: summary.ID,
		UpdatedAt: summary.UpdatedAt.UTC(),
		Results:   make([]*reportResultResponse, 0, len(rows)),
	}
	byResult := make(map[int64]*reportResultResponse, len(rows))
	for _, row := range rows {
		metricOutcomes := outcomes[row.ID]
		if metricOutcomes == nil {
			metricOutcomes = []*bool{}
		}
		result := &reportResultResponse{
			ResultID:       row.ID,
			TestName:       row.TestName,
			MetricOutcomes: metricOutcomes,
			StoredStatus:   row.Status,
			Overridden:     row.Overridden,
			Findings:       []reportFindingResponse{},
		}
		byResult[row.ID] = result
		data.Results = append(data.Results, result)
	}

	correctionsAllowed := m.config.CorrectionCaptureEnabled && rbac.Allowed(ctx, ScopeScreentestManage)
	for _, record := range failures {
		f := record.Failure
		result, ok := byResult[f.ResultID]
		if !ok {
			return nil, fmt.Errorf("failure %d references an absent result %d", f.ID, f.ResultID)
		}
		var operator *string
		if record.Correction != nil {
			operator = record.Correction.OperatorCategory
		}
		result.Findings = append(result.Findings, reportFindingResponse{
			failureAnalysisResponse: newTestFailureAnalysis(f, record.Classification, ptrToString(operator), m.classifierFlagsFromConfig(), correctionsAllowed),
			TestStep:                f.TestStep,
			ErrorMessage:            f.ErrorMessage,
		})
	}
	analyses, err := m.runAnalysisStore.GetRunAnalysesForNonPassingSummaries(ctx, []int64{summary.ID})
	if err != nil {
		return nil, fmt.Errorf("reading run recommendation: %w", err)
	}
	if a := analyses[summary.ID]; a != nil {
		data.Recommendation = &reportRecommendationResponse{
			Status:         a.Status,
			Recommendation: a.Recommendation,
			SummaryText:    a.SummaryText,
			StatusReason:   a.StatusReason,
		}
	}
	detail, err := m.runAnalysisStore.GetPrismTraceDetail(ctx, summary.ID)
	if err != nil {
		return nil, fmt.Errorf("reading PRISM trace: %w", err)
	}
	if detail != nil {
		traceURL := prismRunsBasePath + "/" + strconv.FormatInt(summary.ID, 10)
		data.TraceURL = &traceURL
	}
	return data, nil
}
