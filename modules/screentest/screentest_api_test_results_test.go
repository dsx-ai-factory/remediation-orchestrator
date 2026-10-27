// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
)

// TestAPITestResultsRejectsInvalidQuery covers the parameters this endpoint refuses.
// Every case here is one the underlying store would have accepted and silently
// coerced, so the point is that the API boundary rejects instead.
func TestAPITestResultsRejectsInvalidQuery(t *testing.T) {
	tests := []struct {
		name      string
		query     string
		wantInErr string
	}{
		{
			name:      "page size above the store ceiling",
			query:     "?page_size=201",
			wantInErr: "exceeds the maximum of 200",
		},
		{
			name:      "page size of zero",
			query:     "?page_size=0",
			wantInErr: "must be at least 1",
		},
		{
			name:      "non-numeric page size",
			query:     "?page_size=all",
			wantInErr: "invalid page_size: must be an integer between 1 and 200",
		},
		{
			name:      "page above the store ceiling",
			query:     "?page=10001",
			wantInErr: "exceeds the maximum of 10000",
		},
		{
			name:      "unsortable column",
			query:     "?sort=result_path",
			wantInErr: "not a sortable column",
		},
		{
			name:      "unknown sort direction",
			query:     "?sort_dir=sideways",
			wantInErr: "must be asc or desc",
		},
		{
			name:      "non-RFC3339 from",
			query:     "?from=2026-07-31",
			wantInErr: "must be RFC3339",
		},
		{
			name:      "from after to",
			query:     "?from=2025-01-02T03:04:06Z&to=2025-01-02T03:04:05Z",
			wantInErr: "from must not be after to",
		},
		{
			// The store rejects this too, but mid-query, which would reach the
			// caller as a 500 indistinguishable from the database being down.
			name:      "host status outside the enum",
			query:     "?host_status=failed",
			wantInErr: "invalid status filter value",
		},
		{
			name:      "filter renamed out from under the caller",
			query:     "?run_id=synthetic-run",
			wantInErr: "unknown query parameter(s): run_id",
		},
		{
			name:      "filter supplied blank",
			query:     "?child_run_id=",
			wantInErr: "empty query parameter(s): child_run_id",
		},
		{
			name:      "blank filter masked by a repeat",
			query:     "?child_run_id=&child_run_id=abc",
			wantInErr: "empty query parameter(s): child_run_id",
		},
		{
			name:      "csv filter with no entries",
			query:     "?host_status=,,",
			wantInErr: "invalid host_status: no values",
		},
		{
			name:      "tags with no entries",
			query:     "?tags=+,+",
			wantInErr: "invalid tags: no values",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &Module{logger: slogt.New(t), resultsStore: &stubResultsStore{
				getTestResultsFn: func(context.Context, results.GetTestResultsOptions) (*results.GetTestResultsPage, error) {
					t.Fatal("store must not be reached when the query is invalid")
					return nil, nil
				},
			}}

			rec := httptest.NewRecorder()
			m.apiTestResults(rec, httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/test-results"+tt.query, nil))

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusBadRequest, rec.Body.String())
			}
			if got := rec.Body.String(); !strings.Contains(got, tt.wantInErr) {
				t.Errorf("body = %q, want it to mention %q", got, tt.wantInErr)
			}
		})
	}
}

// TestAPITestResultsPassesFiltersToStore pins the query-to-options mapping, including
// the tag splitting and the defaults applied when parameters are omitted.
func TestAPITestResultsPassesFiltersToStore(t *testing.T) {
	var got results.GetTestResultsOptions
	m := &Module{logger: slogt.New(t), resultsStore: &stubResultsStore{
		getTestResultsFn: func(_ context.Context, opts results.GetTestResultsOptions) (*results.GetTestResultsPage, error) {
			got = opts
			return &results.GetTestResultsPage{}, nil
		},
	}}

	rec := httptest.NewRecorder()
	m.apiTestResults(rec, httptest.NewRequest(http.MethodGet,
		"/api/v1/screen-test/test-results?host_status=FAILED,+ERRORED,,&datacenter_node_id=synthetic-node-id-001&workflow_id=synthetic-workflow-001&child_run_id=synthetic-run&tags=snst,+synthetic-tag+,,&from=2025-01-02T03:04:05Z&sort=hostname&sort_dir=asc&page=2&page_size=25",
		nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	if got.StatusFilter != "FAILED,ERRORED" {
		t.Errorf("StatusFilter = %q, want %q", got.StatusFilter, "FAILED,ERRORED")
	}
	if got.DatacenterNodeIDFilter != "synthetic-node-id-001" {
		t.Errorf("DatacenterNodeIDFilter = %q, want %q", got.DatacenterNodeIDFilter, "synthetic-node-id-001")
	}
	if got.WorkflowIDFilter != "synthetic-workflow-001" {
		t.Errorf("WorkflowIDFilter = %q, want %q", got.WorkflowIDFilter, "synthetic-workflow-001")
	}
	if got.ChildRunIDFilter != "synthetic-run" {
		t.Errorf("ChildRunIDFilter = %q, want %q", got.ChildRunIDFilter, "synthetic-run")
	}
	// Blank entries are dropped and surrounding whitespace trimmed, so a
	// trailing comma cannot become an empty tag that matches nothing.
	if len(got.TagsFilter) != 2 || got.TagsFilter[0] != "snst" || got.TagsFilter[1] != "synthetic-tag" {
		t.Errorf("TagsFilter = %#v, want [snst synthetic-tag]", got.TagsFilter)
	}
	if !got.FromTime.Equal(time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Errorf("FromTime = %v, want 2025-01-02T03:04:05Z", got.FromTime)
	}
	if !got.ToTime.IsZero() {
		t.Errorf("ToTime = %v, want zero when omitted", got.ToTime)
	}
	if got.SortColumn != results.ColHostname || got.SortDir != "asc" {
		t.Errorf("sort = %q %q, want hostname asc", got.SortColumn, got.SortDir)
	}
	if got.Page != 2 || got.PageSize != 25 {
		t.Errorf("page/pageSize = %d/%d, want 2/25", got.Page, got.PageSize)
	}
}

// The store compares child_run_id with equality, so metacharacters must reach it
// unchanged rather than being escaped.
func TestAPITestResultsPassesChildRunIDVerbatim(t *testing.T) {
	for _, childRunID := range []string{"[", `run.*(prod)|backup+$`, "019fba07-8127-74a1-a67d-98bf845de39d"} {
		t.Run(childRunID, func(t *testing.T) {
			var got results.GetTestResultsOptions
			m := &Module{logger: slogt.New(t), resultsStore: &stubResultsStore{
				getTestResultsFn: func(_ context.Context, opts results.GetTestResultsOptions) (*results.GetTestResultsPage, error) {
					got = opts
					return &results.GetTestResultsPage{}, nil
				},
			}}

			rec := httptest.NewRecorder()
			requestURL := "/api/v1/screen-test/test-results?" + url.Values{"child_run_id": {childRunID}}.Encode()
			m.apiTestResults(rec, httptest.NewRequest(http.MethodGet, requestURL, nil))

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
			}
			if got.ChildRunIDFilter != childRunID {
				t.Errorf("ChildRunIDFilter = %q, want %q", got.ChildRunIDFilter, childRunID)
			}
		})
	}
}

// TestAPITestResultsResponseCarriesIdentifiers guards the two fields the CSV export
// withholds. Without them a caller cannot target an override or correlate a
// test back to its parent orchestration.
func TestAPITestResultsResponseCarriesIdentifiers(t *testing.T) {
	workflowID := "synthetic-workflow-001"
	m := &Module{logger: slogt.New(t), resultsStore: &stubResultsStore{
		getTestResultsFn: func(context.Context, results.GetTestResultsOptions) (*results.GetTestResultsPage, error) {
			return &results.GetTestResultsPage{
				Rows: []*results.TestResultRow{{
					ResultID:      4242,
					ChildRunID:    "synthetic-run-001",
					WorkflowID:    &workflowID,
					Hostname:      "synthetic-node-001",
					PhaseName:     "SNST",
					TestName:      "single_node_nccl",
					ResultStatus:  "FAILED",
					TestTimestamp: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
				}},
				TotalCount: 973,
			}, nil
		},
	}}

	rec := httptest.NewRecorder()
	m.apiTestResults(rec, httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/test-results", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	var resp testResultsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v (body %q)", err, rec.Body.String())
	}
	if len(resp.Data) != 1 {
		t.Fatalf("len(Data) = %d, want 1", len(resp.Data))
	}
	if resp.Data[0].ResultID != 4242 {
		t.Errorf("ResultID = %d, want 4242", resp.Data[0].ResultID)
	}
	if resp.Data[0].WorkflowID == nil || *resp.Data[0].WorkflowID != workflowID {
		t.Errorf("WorkflowID = %v, want %q", resp.Data[0].WorkflowID, workflowID)
	}
	// TotalCount is the unpaginated count, which is what makes a short page
	// distinguishable from the last page.
	if resp.TotalCount != 973 {
		t.Errorf("TotalCount = %d, want 973", resp.TotalCount)
	}
}

// TestAPITestResultsEmptyResultEncodesAsArray keeps the empty case from marshalling
// as null, which would force every caller to nil-check before ranging.
func TestAPITestResultsEmptyResultEncodesAsArray(t *testing.T) {
	m := &Module{logger: slogt.New(t), resultsStore: &stubResultsStore{
		getTestResultsFn: func(context.Context, results.GetTestResultsOptions) (*results.GetTestResultsPage, error) {
			return &results.GetTestResultsPage{}, nil
		},
	}}

	rec := httptest.NewRecorder()
	m.apiTestResults(rec, httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/test-results", nil))

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if string(raw["data"]) != "[]" {
		t.Errorf("data = %s, want []", raw["data"])
	}
}
