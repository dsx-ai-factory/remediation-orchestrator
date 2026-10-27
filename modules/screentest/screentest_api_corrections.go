// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
)

const (
	// maxCorrectionRequestBytes caps the POST body so the JSON decode can't read an
	// unbounded payload before the batch-size check runs.
	maxCorrectionRequestBytes        = 64 << 10 // 64KB
	correctionErrCodeCaptureDisabled = "capture_disabled"
	correctionErrCodeStaleConflict   = "stale_correction"
)

// writeCorrectionConflict emits a machine-readable code so the client can
// distinguish disabled capture from an already-labeled correction target.
func writeCorrectionConflict(w http.ResponseWriter, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

// classificationCorrectionRequest is the JSON body for
// POST /api/v1/screen-test/classification-corrections.
//
// This records the operator's ground-truth PRISM category, decoupled from the
// node-disposition override flow: a correction never changes a test's PASS/FAIL
// status and does not require the FAILED status the override path enforces. The
// same OperatorCategory applies to every failure_id in the batch — the UI sends
// the current category for a "Confirm" action and the chosen category for an
// "Edit" action, so agreement is simply operator_category equal to the
// classifier's original category, computed downstream.
type classificationCorrectionRequest struct {
	FailureIDs       []int64 `json:"failure_ids"`
	OperatorCategory string  `json:"operator_category"`
	// ExpectOperatorCategory is Confirm's precondition. An empty string means the
	// caller observed an uncorrected target. Omission or null leaves Edit's
	// overwrite unconditional; any other string is invalid.
	ExpectOperatorCategory *string `json:"expect_operator_category"`
}

// handleCreateClassificationCorrections handles
// POST /api/v1/screen-test/classification-corrections.
//
// Gated behind CorrectionCaptureEnabled: a written correction feeds the
// classifier's few-shot input the moment it lands, so the correction loop is a
// deliberately sequenced launch step. When the flag is off this returns 409 so
// the UI surfaces the state rather than silently swallowing the action.
func (m *Module) handleCreateClassificationCorrections(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	if !m.config.CorrectionCaptureEnabled {
		writeCorrectionConflict(w, correctionErrCodeCaptureDisabled)
		return
	}

	// The placeholder is not an identity; record the label with an unknown
	// (NULL) author rather than inventing one or refusing the write.
	performedBy := router.UserFromRequest(r)
	if performedBy == store.DefaultUser {
		performedBy = ""
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxCorrectionRequestBytes)

	var req classificationCorrectionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if len(req.FailureIDs) == 0 {
		http.Error(w, "failure_ids is required", http.StatusBadRequest)
		return
	}
	// Deduplicate before the size check so a repeated UI selection isn't charged
	// against the cap, and so the store never sees a batch it would reject.
	failureIDs := make([]int64, 0, len(req.FailureIDs))
	seen := make(map[int64]struct{}, len(req.FailureIDs))
	for _, id := range req.FailureIDs {
		if id <= 0 {
			http.Error(w, "failure_ids must be positive", http.StatusBadRequest)
			return
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		failureIDs = append(failureIDs, id)
	}
	if len(failureIDs) > results.MaxBatchSize {
		http.Error(w, fmt.Sprintf("failure_ids cannot exceed %d", results.MaxBatchSize), http.StatusBadRequest)
		return
	}
	// Required and never coerced: advancing a node without labeling it lives on
	// the override flow, so an empty value here is a client error.
	if !IsValidClassificationCategory(req.OperatorCategory) {
		http.Error(w, "invalid operator_category", http.StatusBadRequest)
		return
	}
	if req.ExpectOperatorCategory != nil && *req.ExpectOperatorCategory != "" {
		http.Error(w, "expect_operator_category must be empty when present", http.StatusBadRequest)
		return
	}

	originals, err := m.classificationStore.GetCanonicalCategoriesForFailures(ctx, failureIDs)
	if err != nil {
		m.metrics.recordCorrectionWriteError(correctionErrorLookup, correctionSourceDirect)
		m.logger.ErrorContext(ctx, "classification correction: canonical category lookup failed", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	argsList := make([]UpsertCorrectionArgs, 0, len(failureIDs))
	for _, failureID := range failureIDs {
		original, ok := originals[failureID]
		if !ok {
			// Unknown to this tenant: a bad ID from the client, not a server fault.
			http.Error(w, fmt.Sprintf("failure_id %d not found", failureID), http.StatusBadRequest)
			return
		}
		var originalPtr *string
		if original != "" {
			originalPtr = &original
		}
		argsList = append(argsList, UpsertCorrectionArgs{
			FailureID:        failureID,
			OperatorCategory: req.OperatorCategory,
			OriginalCategory: originalPtr,
			CorrectedBy:      performedBy,
			Source:           correctionSourceDirect,
		})
	}

	start := time.Now()
	upsert := m.classificationStore.UpsertCorrections
	if req.ExpectOperatorCategory != nil {
		upsert = m.classificationStore.UpsertCorrectionsIfUncorrected
	}
	if err := upsert(ctx, argsList); err != nil {
		if errors.Is(err, ErrCorrectionConflict) {
			m.logger.InfoContext(ctx, "classification correction: stale write rejected", "failure_ids", failureIDs)
			writeCorrectionConflict(w, correctionErrCodeStaleConflict)
			return
		}
		m.metrics.recordCorrectionWriteError(correctionErrorUpsert, correctionSourceDirect)
		m.logger.ErrorContext(ctx, "classification correction: batch upsert failed", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	// No override is behind this path, so the mapped label stays empty.
	m.metrics.recordCorrectionWritten(req.OperatorCategory, "", len(argsList), time.Since(start).Seconds())
	m.logger.InfoContext(ctx, "classification corrections recorded",
		"rows", len(argsList), "operator_category", req.OperatorCategory, "corrected_by", performedBy)

	w.WriteHeader(http.StatusNoContent)
}
