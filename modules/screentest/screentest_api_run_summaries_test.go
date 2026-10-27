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
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
)

// serveRunSummaries goes through the module's own route table, so the pattern and
// the workflow ID extraction are the production ones.
func serveRunSummaries(m *Module, target string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

// TestAPIRunSummariesExtensionsPassthrough is the point of this endpoint. The
// extensions payload is producer-defined and the parser never interprets it, so
// it has to survive the API unreshaped.
func TestAPIRunSummariesExtensionsPassthrough(t *testing.T) {
	extensions := `{"inventory":{"bmc":"1.2.3","gpus":[{"slot":0,"sn":"GPU-abc"}]},"vendor.example/tag":"x"}`

	pool := dbtest.NewMaestroTestDB(t)
	insertTestScreentestRun(t, pool, t.Context(), "summaries-passthrough")

	m := &Module{logger: slogt.New(t), pool: pool, resultsStore: &stubResultsStore{
		getSummariesFn: func(_ context.Context, _ string, _, _ int) ([]*results.ScreentestRunSummary, int, error) {
			return []*results.ScreentestRunSummary{
				{
					ID: 11,
					ParsedSummary: parser.ParsedSummary{
						RunID:      "019fba07-8127-74a1-a67d-98bf845de39d",
						TestType:   "SNST",
						Extensions: json.RawMessage(extensions),
					},
				},
				{
					ID: 12,
					ParsedSummary: parser.ParsedSummary{
						RunID:    "019fba04-8260-777d-b578-215ae6014e67",
						TestType: "SNST",
					},
				},
			}, 2, nil
		},
	}}

	rec := serveRunSummaries(m, "/api/v1/screen-test/runs/wf-summaries-passthrough/summaries")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	var resp struct {
		Data []struct {
			SummaryID  int64           `json:"summary_id"`
			Extensions json.RawMessage `json:"extensions"`
		} `json:"data"`
		TotalCount int `json:"total_count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v (body %q)", err, rec.Body.String())
	}
	if len(resp.Data) != 2 {
		t.Fatalf("len(Data) = %d, want 2", len(resp.Data))
	}

	// Compact both sides before comparing: the assertion is that no key, value
	// or nesting was lost, not that whitespace happens to match.
	if !jsonEqual(t, resp.Data[0].Extensions, json.RawMessage(extensions)) {
		t.Errorf("Extensions = %s, want %s", resp.Data[0].Extensions, extensions)
	}

	// A 1.0.x result carries no extensions at all. It must serialise as null,
	// not as an empty object, so a caller can tell "no payload" from "empty
	// payload".
	if string(resp.Data[1].Extensions) != "null" {
		t.Errorf("Extensions for a summary without a payload = %s, want null", resp.Data[1].Extensions)
	}
}

// TestAPIRunSummariesMapsSummaryFields pins the response mapping.
func TestAPIRunSummariesMapsSummaryFields(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	insertTestScreentestRun(t, pool, t.Context(), "summaries-mapping")

	testTimestamp := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	createdAt := testTimestamp.Add(time.Hour)
	updatedAt := testTimestamp.Add(2 * time.Hour)
	summary := &results.ScreentestRunSummary{
		ID:         4242,
		Overridden: false,
		CreatedAt:  createdAt,
		UpdatedAt:  updatedAt,
		ParsedSummary: parser.ParsedSummary{
			RunID:         "run-under-test",
			TestType:      "SNST",
			SchemaVersion: "2.1.0",
			OverallPassed: true,
			TotalTests:    10,
			PassedTests:   6,
			FailedTests:   3,
			SkippedTests:  1,
			TestTimestamp: testTimestamp,
		},
	}

	m := &Module{logger: slogt.New(t), pool: pool, resultsStore: &stubResultsStore{
		getSummariesFn: func(context.Context, string, int, int) ([]*results.ScreentestRunSummary, int, error) {
			return []*results.ScreentestRunSummary{summary}, 1, nil
		},
	}}

	rec := serveRunSummaries(m, "/api/v1/screen-test/runs/wf-summaries-mapping/summaries")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	var resp runSummariesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v (body %q)", err, rec.Body.String())
	}
	if len(resp.Data) != 1 {
		t.Fatalf("len(Data) = %d, want 1", len(resp.Data))
	}

	var raw struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decoding raw response: %v", err)
	}
	wantKeys := []string{
		"summary_id", "child_run_id", "test_type", "schema_version",
		"overall_passed", "overridden", "total_tests", "passed_tests",
		"failed_tests", "skipped_tests", "test_timestamp", "created_at", "updated_at", "extensions",
	}
	slices.Sort(wantKeys)
	if gotKeys := slices.Sorted(maps.Keys(raw.Data[0])); !slices.Equal(gotKeys, wantKeys) {
		t.Errorf("row keys = %v, want %v", gotKeys, wantKeys)
	}

	got := resp.Data[0]
	if got.SummaryID != summary.ID || got.ChildRunID != summary.RunID {
		t.Errorf("summary_id/child_run_id = %d/%q, want %d/%q",
			got.SummaryID, got.ChildRunID, summary.ID, summary.RunID)
	}
	if got.TestType != summary.TestType || got.SchemaVersion != summary.SchemaVersion {
		t.Errorf("test_type/schema_version = %q/%q, want %q/%q",
			got.TestType, got.SchemaVersion, summary.TestType, summary.SchemaVersion)
	}
	if got.OverallPassed != summary.OverallPassed || got.Overridden != summary.Overridden {
		t.Errorf("overall_passed/overridden = %v/%v, want %v/%v",
			got.OverallPassed, got.Overridden, summary.OverallPassed, summary.Overridden)
	}
	for _, tt := range []struct {
		field     string
		got, want int
	}{
		{"total_tests", got.TotalTests, summary.TotalTests},
		{"passed_tests", got.PassedTests, summary.PassedTests},
		{"failed_tests", got.FailedTests, summary.FailedTests},
		{"skipped_tests", got.SkippedTests, summary.SkippedTests},
	} {
		if tt.got != tt.want {
			t.Errorf("%s = %d, want %d", tt.field, tt.got, tt.want)
		}
	}
	if !got.TestTimestamp.Equal(testTimestamp) {
		t.Errorf("test_timestamp = %v, want %v", got.TestTimestamp, testTimestamp)
	}
	if !got.CreatedAt.Equal(createdAt) {
		t.Errorf("created_at = %v, want %v", got.CreatedAt, createdAt)
	}
	if !got.UpdatedAt.Equal(updatedAt) {
		t.Errorf("updated_at = %v, want %v", got.UpdatedAt, updatedAt)
	}

	if resp.TotalCount != 1 || resp.Page != 1 || resp.PageSize != apiScreenTestDefaultPageSize || resp.HasMore {
		t.Errorf("envelope = total %d page %d size %d has_more %v, want 1 / 1 / %d / false",
			resp.TotalCount, resp.Page, resp.PageSize, resp.HasMore, apiScreenTestDefaultPageSize)
	}
}

// TestAPIRunSummariesReportsMorePages covers the envelope a caller pages on: a
// short page out of a longer result set must say so.
func TestAPIRunSummariesReportsMorePages(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	insertTestScreentestRun(t, pool, t.Context(), "summaries-paging")

	m := &Module{logger: slogt.New(t), pool: pool, resultsStore: &stubResultsStore{
		getSummariesFn: func(_ context.Context, _ string, page, pageSize int) ([]*results.ScreentestRunSummary, int, error) {
			if page != 2 || pageSize != 25 {
				t.Errorf("page/pageSize = %d/%d, want 2/25", page, pageSize)
			}
			return []*results.ScreentestRunSummary{{ID: 7, Overridden: true}}, 250, nil
		},
	}}

	rec := serveRunSummaries(m, "/api/v1/screen-test/runs/wf-summaries-paging/summaries?page=2&page_size=25")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	var resp runSummariesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if resp.TotalCount != 250 || resp.Page != 2 || resp.PageSize != 25 {
		t.Errorf("envelope = total %d page %d size %d, want 250 / 2 / 25", resp.TotalCount, resp.Page, resp.PageSize)
	}
	if !resp.HasMore {
		t.Error("has_more = false, want true with 1 of 250 summaries on page 2")
	}
	if !resp.Data[0].Overridden {
		t.Error("overridden = false, want true")
	}
}

func TestAPIRunSummariesRejectsInvalidQuery(t *testing.T) {
	tests := []struct {
		name       string
		workflowID string
		query      string
		wantInErr  string
	}{
		{
			name:       "blank workflow id",
			workflowID: "%20%20%20",
			wantInErr:  "workflowID path segment is required",
		},
		{
			name:       "page size above the store ceiling",
			workflowID: "screen-test-snst-1785532481",
			query:      "?page_size=500",
			wantInErr:  "exceeds the maximum of 200",
		},
		{
			// Valid on the sibling endpoints, but this one's order is fixed by the
			// store, so accepting it would imply a control the caller does not have.
			name:       "sort direction this endpoint does not honour",
			workflowID: "screen-test-snst-1785532481",
			query:      "?sort_dir=asc",
			wantInErr:  "unknown query parameter(s): sort_dir",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &Module{logger: slogt.New(t), resultsStore: &stubResultsStore{
				getSummariesFn: func(context.Context, string, int, int) ([]*results.ScreentestRunSummary, int, error) {
					t.Fatal("store must not be reached when the request is invalid")
					return nil, 0, nil
				},
			}}

			rec := serveRunSummaries(m, "/api/v1/screen-test/runs/"+tt.workflowID+"/summaries"+tt.query)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %q)", rec.Code, rec.Body.String())
			}
			if got := rec.Body.String(); !strings.Contains(got, tt.wantInErr) {
				t.Errorf("body = %q, want it to mention %q", got, tt.wantInErr)
			}
		})
	}
}

// TestAPIRunSummariesUnknownWorkflowIs404 keeps a mistyped orchestration ID
// distinguishable from one that has produced nothing yet, so a script with a
// typo fails instead of reporting "no results".
func TestAPIRunSummariesUnknownWorkflowIs404(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	insertTestScreentestRun(t, pool, t.Context(), "summaries-404")

	m := &Module{logger: slogt.New(t), pool: pool, resultsStore: &stubResultsStore{
		getSummariesFn: func(context.Context, string, int, int) ([]*results.ScreentestRunSummary, int, error) {
			t.Fatal("store must not be reached for an orchestration that does not exist")
			return nil, 0, nil
		},
	}}

	rec := serveRunSummaries(m, "/api/v1/screen-test/runs/wf-summaries-404-typo/summaries")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body %q)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "no such orchestration workflow") {
		t.Errorf("body = %q, want it to say the orchestration is unknown", rec.Body.String())
	}
}

func jsonEqual(t *testing.T, got, want json.RawMessage) bool {
	t.Helper()
	var gotVal, wantVal any
	if err := json.Unmarshal(got, &gotVal); err != nil {
		t.Fatalf("got is not valid JSON: %v", err)
	}
	if err := json.Unmarshal(want, &wantVal); err != nil {
		t.Fatalf("want is not valid JSON: %v", err)
	}
	gotBytes, _ := json.Marshal(gotVal)
	wantBytes, _ := json.Marshal(wantVal)
	return string(gotBytes) == string(wantBytes)
}
