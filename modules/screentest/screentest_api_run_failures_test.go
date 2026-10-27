// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
)

// serveRunFailures goes through the module's own route table, so the pattern and
// the workflow ID extraction are the production ones.
func serveRunFailures(m *Module, target string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func TestAPIRunFailuresCarriesClassificationLifecycleAndEvidence(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	insertTestScreentestRun(t, pool, t.Context(), "failures-lifecycle")
	failureIDs := []int64{101, 102, 103}
	agentDescription := "packet loss between participating hosts"
	regexSource := results.ClassifierSourceRegex
	agentSource := results.ClassifierSourceAgent

	reason := "nccl allreduce timeout"
	category := "network"
	operatorCategory := "GPU"
	severity := "high"
	rootCause := "link flap on port 3"
	step := "dgemm"
	createdAt := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)

	var gotWorkflowID string
	var gotPage, gotPageSize int
	m := &Module{logger: slogt.New(t), pool: pool, resultsStore: &stubResultsStore{
		getFailuresForWorkflowFn: func(_ context.Context, workflowID string, page, pageSize int) (*results.GetFailuresForWorkflowPage, error) {
			gotWorkflowID, gotPage, gotPageSize = workflowID, page, pageSize
			return &results.GetFailuresForWorkflowPage{
				Rows: []*results.RunFailureRow{
					{
						FailureID:           failureIDs[0],
						SummaryID:           7,
						ResultID:            55,
						ChildRunID:          "run-a",
						TestName:            "single_node_nccl",
						TestStep:            &step,
						ErrorMessage:        "timeout after 600s",
						NormalizedReason:    &reason,
						FailureCategory:     &category,
						OperatorCategory:    &operatorCategory,
						FailureSeverity:     &severity,
						LikelyRootCause:     &rootCause,
						ClassificationState: results.ClassificationStateRegexMatched,
						ClassifierSource:    &regexSource,
						CreatedAt:           createdAt,
					},
					{
						FailureID:                 failureIDs[1],
						SummaryID:                 7,
						ResultID:                  56,
						ChildRunID:                "run-a",
						TestName:                  "multi_node_nccl",
						ErrorMessage:              "bandwidth below threshold",
						FailureCategory:           &category,
						ClassificationState:       results.ClassificationStateAgentClassified,
						ClassifierSource:          &agentSource,
						ClassificationDescription: &agentDescription,
						Overridden:                true,
					},
					{
						FailureID:           failureIDs[2],
						SummaryID:           7,
						ResultID:            57,
						ChildRunID:          "run-a",
						TestName:            "healthcheck",
						ErrorMessage:        "exit status 1",
						ClassificationState: results.ClassificationStatePending,
					},
				},
				TotalCount: 3,
			}, nil
		},
	}}

	rec := serveRunFailures(m, "/api/v1/screen-test/runs/wf-failures-lifecycle/failures")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	// Paging is handed to the store in failures, which is what bounds the response.
	if gotWorkflowID != "wf-failures-lifecycle" || gotPage != 1 || gotPageSize != apiScreenTestDefaultPageSize {
		t.Errorf("store called with %q page %d size %d, want the workflow ID and the 1/%d defaults",
			gotWorkflowID, gotPage, gotPageSize, apiScreenTestDefaultPageSize)
	}

	var resp runFailuresResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v (body %q)", err, rec.Body.String())
	}
	if len(resp.Data) != 3 {
		t.Fatalf("len(Data) = %d, want 3", len(resp.Data))
	}
	if resp.TotalCount != 3 {
		t.Errorf("TotalCount = %d, want 3", resp.TotalCount)
	}

	var raw struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decoding raw response: %v", err)
	}
	wantKeys := []string{
		"failure_id", "summary_id", "result_id", "child_run_id", "test_name",
		"test_step", "error_message", "normalized_reason", "failure_category",
		"failure_severity", "likely_root_cause", "classification_state",
		"classifier_source", "classification_description", "operator_category", "overridden", "created_at",
	}
	slices.Sort(wantKeys)
	if gotKeys := slices.Sorted(maps.Keys(raw.Data[0])); !slices.Equal(gotKeys, wantKeys) {
		t.Errorf("row keys = %v, want %v", gotKeys, wantKeys)
	}

	regexClassified := resp.Data[0]
	if regexClassified.ChildRunID != "run-a" {
		t.Errorf("ChildRunID = %q, want run-a", regexClassified.ChildRunID)
	}
	// The three identifiers are adjacent int64s; seeded distinct so a crossing shows.
	if regexClassified.FailureID != failureIDs[0] || regexClassified.SummaryID != 7 || regexClassified.ResultID != 55 {
		t.Errorf("failure_id/summary_id/result_id = %d/%d/%d, want %d/7/55",
			regexClassified.FailureID, regexClassified.SummaryID, regexClassified.ResultID, failureIDs[0])
	}
	if regexClassified.TestName != "single_node_nccl" {
		t.Errorf("test_name = %q, want single_node_nccl", regexClassified.TestName)
	}
	if regexClassified.TestStep == nil || *regexClassified.TestStep != step {
		t.Errorf("test_step = %v, want %q", regexClassified.TestStep, step)
	}
	if regexClassified.FailureSeverity == nil || *regexClassified.FailureSeverity != severity {
		t.Errorf("failure_severity = %v, want %q", regexClassified.FailureSeverity, severity)
	}
	if !regexClassified.CreatedAt.Equal(createdAt) {
		t.Errorf("created_at = %v, want %v", regexClassified.CreatedAt, createdAt)
	}
	if regexClassified.ClassificationState != results.ClassificationStateRegexMatched {
		t.Errorf("ClassificationState = %q, want %q", regexClassified.ClassificationState, results.ClassificationStateRegexMatched)
	}
	if regexClassified.ClassifierSource == nil || *regexClassified.ClassifierSource != results.ClassifierSourceRegex {
		t.Errorf("ClassifierSource = %v, want regex", regexClassified.ClassifierSource)
	}
	if regexClassified.NormalizedReason == nil || *regexClassified.NormalizedReason != reason {
		t.Errorf("NormalizedReason = %v, want %q", regexClassified.NormalizedReason, reason)
	}
	if regexClassified.FailureCategory == nil || *regexClassified.FailureCategory != category {
		t.Errorf("FailureCategory = %v, want %q", regexClassified.FailureCategory, category)
	}
	if regexClassified.LikelyRootCause == nil || *regexClassified.LikelyRootCause != rootCause {
		t.Errorf("LikelyRootCause = %v, want %q", regexClassified.LikelyRootCause, rootCause)
	}
	if regexClassified.ClassificationDescription != nil {
		t.Errorf("ClassificationDescription = %v, want nil for regex classification", regexClassified.ClassificationDescription)
	}
	if regexClassified.Overridden {
		t.Error("Overridden = true, want false")
	}
	if regexClassified.OperatorCategory == nil || *regexClassified.OperatorCategory != operatorCategory {
		t.Errorf("OperatorCategory = %v, want %q", regexClassified.OperatorCategory, operatorCategory)
	}

	agentClassified := resp.Data[1]
	if agentClassified.ClassificationState != results.ClassificationStateAgentClassified {
		t.Errorf("ClassificationState = %q, want %q", agentClassified.ClassificationState, results.ClassificationStateAgentClassified)
	}
	if agentClassified.ClassifierSource == nil || *agentClassified.ClassifierSource != results.ClassifierSourceAgent {
		t.Errorf("ClassifierSource = %v, want agent", agentClassified.ClassifierSource)
	}
	if agentClassified.ClassificationDescription == nil || *agentClassified.ClassificationDescription != agentDescription {
		t.Errorf("ClassificationDescription = %v, want %q", agentClassified.ClassificationDescription, agentDescription)
	}
	if !agentClassified.Overridden {
		t.Error("Overridden = false, want true")
	}
	if agentClassified.OperatorCategory != nil {
		t.Errorf("OperatorCategory = %v, want nil for an uncorrected failure", agentClassified.OperatorCategory)
	}

	pending := resp.Data[2]
	if pending.ErrorMessage != "exit status 1" {
		t.Errorf("ErrorMessage = %q, want %q", pending.ErrorMessage, "exit status 1")
	}
	if pending.ClassificationState != results.ClassificationStatePending {
		t.Errorf("ClassificationState = %q, want %q", pending.ClassificationState, results.ClassificationStatePending)
	}
	if pending.ClassifierSource != nil || pending.ClassificationDescription != nil {
		t.Errorf("pending classification should have nil source and description, got %v / %v",
			pending.ClassifierSource, pending.ClassificationDescription)
	}
	if pending.NormalizedReason != nil || pending.FailureCategory != nil {
		t.Errorf("pending failure should have nil reason and category, got %v / %v",
			pending.NormalizedReason, pending.FailureCategory)
	}
}

func TestAPIRunFailuresDistinguishesTerminalNonClassifiedStates(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	insertTestScreentestRun(t, pool, t.Context(), "failures-terminal")
	wantStates := []string{
		results.ClassificationStateAgentErrored,
		results.ClassificationStateAgentCapped,
		results.ClassificationStateUnclassifiable,
	}
	failureIDs := []int64{201, 202, 203}
	agentSource := results.ClassifierSourceAgent

	failures := make([]*results.RunFailureRow, 0, len(failureIDs))
	for i, failureID := range failureIDs {
		failure := &results.RunFailureRow{
			FailureID:           failureID,
			SummaryID:           7,
			ResultID:            int64(100 + i),
			ChildRunID:          "run-a",
			TestName:            "test",
			ErrorMessage:        "failed",
			ClassificationState: wantStates[i],
		}
		if wantStates[i] != results.ClassificationStateUnclassifiable {
			failure.ClassifierSource = &agentSource
		}
		failures = append(failures, failure)
	}

	m := &Module{logger: slogt.New(t), pool: pool, resultsStore: &stubResultsStore{
		getFailuresForWorkflowFn: func(context.Context, string, int, int) (*results.GetFailuresForWorkflowPage, error) {
			return &results.GetFailuresForWorkflowPage{Rows: failures, TotalCount: len(failures)}, nil
		},
	}}

	rec := serveRunFailures(m, "/api/v1/screen-test/runs/wf-failures-terminal/failures")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	var resp runFailuresResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v (body %q)", err, rec.Body.String())
	}
	if len(resp.Data) != len(wantStates) {
		t.Fatalf("len(Data) = %d, want %d", len(resp.Data), len(wantStates))
	}
	for i, wantState := range wantStates {
		got := resp.Data[i]
		if got.ClassificationState != wantState {
			t.Errorf("Data[%d].ClassificationState = %q, want %q", i, got.ClassificationState, wantState)
		}
		if got.FailureCategory != nil {
			t.Errorf("Data[%d].FailureCategory = %v, want nil", i, got.FailureCategory)
		}
		if wantState == results.ClassificationStateUnclassifiable {
			if got.ClassifierSource != nil {
				t.Errorf("Data[%d].ClassifierSource = %v, want nil", i, got.ClassifierSource)
			}
		} else if got.ClassifierSource == nil || *got.ClassifierSource != results.ClassifierSourceAgent {
			t.Errorf("Data[%d].ClassifierSource = %v, want agent", i, got.ClassifierSource)
		}
	}
}

// TestAPIRunFailuresEmptyEncodesAsArray keeps a clean run from returning null,
// which would read as an error rather than as "nothing failed".
func TestAPIRunFailuresEmptyEncodesAsArray(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	insertTestScreentestRun(t, pool, t.Context(), "failures-empty")

	m := &Module{logger: slogt.New(t), pool: pool, resultsStore: &stubResultsStore{}}

	rec := serveRunFailures(m, "/api/v1/screen-test/runs/wf-failures-empty/failures")

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if string(raw["data"]) != "[]" {
		t.Errorf("data = %s, want []", raw["data"])
	}
	if string(raw["total_count"]) != "0" {
		t.Errorf("total_count = %s, want 0", raw["total_count"])
	}
}

// TestAPIRunFailuresBoundsPageByFailures pins the paging contract: page_size caps
// the rows returned, and has_more describes those same rows.
func TestAPIRunFailuresBoundsPageByFailures(t *testing.T) {
	const pageSize = 5
	// No classifications are seeded, so every row comes back pending; this test
	// is about how the page is bounded, not about classification.
	pool := dbtest.NewMaestroTestDB(t)
	insertTestScreentestRun(t, pool, t.Context(), "failures-paging")
	classificationStore := NewFailureClassificationStore(pool)
	m := &Module{logger: slogt.New(t), pool: pool, classificationStore: classificationStore, resultsStore: &stubResultsStore{
		getFailuresForWorkflowFn: func(_ context.Context, _ string, page, size int) (*results.GetFailuresForWorkflowPage, error) {
			if page != 1 || size != pageSize {
				t.Errorf("page/pageSize = %d/%d, want 1/%d", page, size, pageSize)
			}
			rows := make([]*results.RunFailureRow, size)
			for i := range rows {
				rows[i] = &results.RunFailureRow{
					FailureID:           int64(i + 1),
					ChildRunID:          "run-a",
					ClassificationState: results.ClassificationStatePending,
				}
			}
			return &results.GetFailuresForWorkflowPage{Rows: rows, TotalCount: 250}, nil
		},
	}}

	rec := serveRunFailures(m, "/api/v1/screen-test/runs/wf-failures-paging/failures?page_size=5")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	var resp runFailuresResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v (body %q)", err, rec.Body.String())
	}
	if len(resp.Data) != pageSize {
		t.Errorf("len(Data) = %d, want %d", len(resp.Data), pageSize)
	}
	if resp.TotalCount != 250 {
		t.Errorf("TotalCount = %d, want 250", resp.TotalCount)
	}
	if !resp.HasMore {
		t.Error("HasMore = false, want true with 5 of 250 failures returned")
	}
	if resp.Page != 1 || resp.PageSize != pageSize {
		t.Errorf("page/page_size = %d/%d, want 1/%d echoed back", resp.Page, resp.PageSize, pageSize)
	}
}

// TestAPIRunFailuresUnknownWorkflowIs404 keeps a mistyped orchestration ID
// distinguishable from one whose runs all passed.
func TestAPIRunFailuresUnknownWorkflowIs404(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	insertTestScreentestRun(t, pool, t.Context(), "failures-404")

	m := &Module{logger: slogt.New(t), pool: pool, resultsStore: &stubResultsStore{
		getFailuresForWorkflowFn: func(context.Context, string, int, int) (*results.GetFailuresForWorkflowPage, error) {
			t.Fatal("store must not be reached for an orchestration that does not exist")
			return nil, nil
		},
	}}

	rec := serveRunFailures(m, "/api/v1/screen-test/runs/wf-failures-404-typo/failures")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body %q)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "no such orchestration workflow") {
		t.Errorf("body = %q, want it to say the orchestration is unknown", rec.Body.String())
	}
}

func TestAPIRunFailuresRejectsUnknownQueryParam(t *testing.T) {
	m := &Module{logger: slogt.New(t), resultsStore: &stubResultsStore{
		getFailuresForWorkflowFn: func(context.Context, string, int, int) (*results.GetFailuresForWorkflowPage, error) {
			t.Fatal("store must not be reached when the query is invalid")
			return nil, nil
		},
	}}

	rec := serveRunFailures(m, "/api/v1/screen-test/runs/wf-1/failures?failure_category=network")

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %q)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "unknown query parameter(s): failure_category") {
		t.Errorf("body = %q, want it to name the unknown parameter", rec.Body.String())
	}
}

func TestAPIRunFailuresRejectsBlankWorkflowID(t *testing.T) {
	m := &Module{logger: slogt.New(t), resultsStore: &stubResultsStore{
		getFailuresForWorkflowFn: func(context.Context, string, int, int) (*results.GetFailuresForWorkflowPage, error) {
			t.Fatal("store must not be reached without a workflow ID")
			return nil, nil
		},
	}}

	rec := serveRunFailures(m, "/api/v1/screen-test/runs/%20%20/failures")

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "workflowID path segment is required") {
		t.Errorf("body = %q, want it to mention the missing workflowID", rec.Body.String())
	}
}
