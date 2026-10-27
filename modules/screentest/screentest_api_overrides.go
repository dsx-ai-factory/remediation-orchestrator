// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
)

// classifyRequest is the JSON body for POST /api/v1/screen-test/overrides.
//
// OverrideCategory is the node-disposition reason that drives the node's
// advance/hold status. OperatorCategory is the separate, optional PRISM
// classification judgment ("what the failure actually was") in the canonical
// 7-value taxonomy. They are decoupled on purpose: advancing a node must not
// force the operator to author a classification label, and correcting a label
// must not be inferred from a disposition. Empty OperatorCategory means the
// operator moved the node without correcting PRISM's category.
type classifyRequest struct {
	ResultIDs        []int64 `json:"result_ids"`
	OverrideCategory string  `json:"override_category"`
	OverrideReason   string  `json:"override_reason"`
	OperatorCategory string  `json:"operator_category"`
}

type classifyResponse struct {
	Overrides []*classifyOverrideResult `json:"overrides"`
	NewStatus string                    `json:"new_status"`
}

type classifyOverrideResult struct {
	ID        int64  `json:"id"`
	ResultID  int64  `json:"result_id"`
	CreatedAt string `json:"created_at"`
}

// handleCreateOverrides handles POST /api/v1/screen-test/overrides.
// Classifies test results as transient failures or false positives.
// The new status is derived from the category — not user-selected.
func (m *Module) handleCreateOverrides(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	performedBy := router.UserFromRequest(r)

	const maxReasonLength = 2000

	var req classifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if len(req.ResultIDs) == 0 {
		http.Error(w, "result_ids is required", http.StatusBadRequest)
		return
	}
	if len(req.ResultIDs) > results.MaxBatchSize {
		http.Error(w, fmt.Sprintf("result_ids cannot exceed %d", results.MaxBatchSize), http.StatusBadRequest)
		return
	}
	for _, id := range req.ResultIDs {
		if id <= 0 {
			http.Error(w, "result_ids must be positive", http.StatusBadRequest)
			return
		}
	}
	req.OverrideReason = strings.TrimSpace(req.OverrideReason)
	if req.OverrideReason == "" {
		http.Error(w, "override_reason is required", http.StatusBadRequest)
		return
	}
	if len(req.OverrideReason) > maxReasonLength {
		http.Error(w, fmt.Sprintf("override_reason cannot exceed %d characters", maxReasonLength), http.StatusBadRequest)
		return
	}
	if !results.IsValidOverrideCategory(req.OverrideCategory) {
		http.Error(w, "invalid override_category", http.StatusBadRequest)
		return
	}
	if req.OperatorCategory != "" && !IsValidClassificationCategory(req.OperatorCategory) {
		http.Error(w, "invalid operator_category", http.StatusBadRequest)
		return
	}

	overrides, err := m.resultsStore.ClassifyTestResults(ctx, req.ResultIDs, req.OverrideCategory, req.OverrideReason, performedBy)
	if err != nil {
		if errors.Is(err, results.ErrInvalidInput) {
			slog.ErrorContext(ctx, "classification validation error", "error", err)
			http.Error(w, "invalid input", http.StatusBadRequest)
			return
		}
		if errors.Is(err, results.ErrResultNotFailed) {
			http.Error(w, "one or more results are not in FAILED status", http.StatusConflict)
			return
		}
		slog.ErrorContext(ctx, "failed to classify test results", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	m.captureCorrectionsAfterOverride(ctx, overrides, req.OverrideCategory, req.OperatorCategory, performedBy)

	resp := classifyResponse{
		NewStatus: results.ResolveStatus(req.OverrideCategory),
	}
	for _, o := range overrides {
		if o.ResultID == nil {
			continue
		}
		resp.Overrides = append(resp.Overrides, &classifyOverrideResult{
			ID:        o.ID,
			ResultID:  *o.ResultID,
			CreatedAt: o.CreatedAt.UTC().Format(time.RFC3339),
		})
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(resp) //nolint:errcheck
}

// handleGetOverrides handles GET /api/v1/screen-test/overrides?result_ids=1,2,3.
// Returns override history for the specified result IDs.
func (m *Module) handleGetOverrides(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	idsParam := r.URL.Query().Get("result_ids")
	if idsParam == "" {
		http.Error(w, "result_ids query parameter is required", http.StatusBadRequest)
		return
	}

	parts := strings.Split(idsParam, ",")
	if len(parts) > results.MaxBatchSize {
		http.Error(w, fmt.Sprintf("result_ids cannot exceed %d", results.MaxBatchSize), http.StatusBadRequest)
		return
	}

	var resultIDs []int64
	for _, p := range parts {
		id, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
		if err != nil {
			http.Error(w, fmt.Sprintf("invalid result_id: %s", p), http.StatusBadRequest)
			return
		}
		if id <= 0 {
			http.Error(w, "result_ids must be positive", http.StatusBadRequest)
			return
		}
		resultIDs = append(resultIDs, id)
	}

	overrides, err := m.resultsStore.GetOverrides(ctx, resultIDs)
	if err != nil {
		slog.ErrorContext(ctx, "failed to get overrides", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(overrides) //nolint:errcheck
}
