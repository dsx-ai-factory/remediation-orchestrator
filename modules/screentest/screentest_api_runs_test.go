// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

// TestAPIRunsMapsRunFields runs against the real provider because the response
// mapping is what it guards. Every field is seeded to a distinct value: equal
// ones, or nils, would let a crossed field pass.
func TestAPIRunsMapsRunFields(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := t.Context()

	createdAt := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Millisecond)
	startedAt := createdAt.Add(time.Minute)
	completedAt := createdAt.Add(2 * time.Minute)
	run := &ScreenTestRun{
		WorkflowID:     "wf-runs-mapping",
		RunID:          "runs-mapping",
		ScriptName:     "script-under-test",
		EntrypointName: "entrypoint-under-test",
		RequestedBy:    "user-alice",
		Tags:           []string{"tag-under-test"},
		NodeSelection:  &NodeSelectionConfig{ExplicitNodes: []string{"node-x"}},
		CreatedAt:      createdAt,
		UpdatedAt:      createdAt.Add(time.Hour),
	}
	if err := Insert(ctx, pool, run); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	status := ScreenTestRunStatusCompleted
	phaseCount, nodeCount, passedNodeCount, failedNodeCount := 2, 9, 7, 3
	if err := UpdateScreentestRun(ctx, pool, UpdateScreentestRunArgs{
		RunID:           run.RunID,
		Status:          &status,
		StartedAt:       &startedAt,
		CompletedAt:     &completedAt,
		PhaseCount:      &phaseCount,
		NodeCount:       &nodeCount,
		PassedNodeCount: &passedNodeCount,
		FailedNodeCount: &failedNodeCount,
	}); err != nil {
		t.Fatalf("UpdateScreentestRun: %v", err)
	}

	m := &Module{logger: slogt.New(t), pool: pool}

	rec := httptest.NewRecorder()
	m.apiRuns(rec, httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/runs?run_id=runs-mapping", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	var resp runsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v (body %q)", err, rec.Body.String())
	}
	if len(resp.Data) != 1 {
		t.Fatalf("len(Data) = %d, want 1", len(resp.Data))
	}

	got := resp.Data[0]
	if got.WorkflowID != run.WorkflowID || got.RunID != run.RunID {
		t.Errorf("workflow_id/run_id = %q/%q, want %q/%q", got.WorkflowID, got.RunID, run.WorkflowID, run.RunID)
	}
	if got.ScriptName != run.ScriptName || got.EntrypointName != run.EntrypointName {
		t.Errorf("script_name/entrypoint_name = %q/%q, want %q/%q",
			got.ScriptName, got.EntrypointName, run.ScriptName, run.EntrypointName)
	}
	if got.Status != string(status) || got.RequestedBy != run.RequestedBy {
		t.Errorf("status/requested_by = %q/%q, want %q/%q", got.Status, got.RequestedBy, status, run.RequestedBy)
	}
	// Tags sits beside NodeHostnames, which is also a []string the provider
	// COALESCEs to an empty array; without a real tag the two are swappable.
	if len(got.Tags) != 1 || got.Tags[0] != run.Tags[0] {
		t.Errorf("tags = %v, want %v", got.Tags, run.Tags)
	}
	if !got.CreatedAt.Equal(createdAt) {
		t.Errorf("created_at = %v, want %v", got.CreatedAt, createdAt)
	}
	if got.StartedAt == nil || !got.StartedAt.Equal(startedAt) {
		t.Errorf("started_at = %v, want %v", got.StartedAt, startedAt)
	}
	if got.CompletedAt == nil || !got.CompletedAt.Equal(completedAt) {
		t.Errorf("completed_at = %v, want %v", got.CompletedAt, completedAt)
	}
	for _, tt := range []struct {
		field string
		got   *int
		want  int
	}{
		{"phase_count", got.PhaseCount, phaseCount},
		{"node_count", got.NodeCount, nodeCount},
		{"passed_node_count", got.PassedNodeCount, passedNodeCount},
		{"failed_node_count", got.FailedNodeCount, failedNodeCount},
	} {
		if tt.got == nil {
			t.Errorf("%s = nil, want %d", tt.field, tt.want)
		} else if *tt.got != tt.want {
			t.Errorf("%s = %d, want %d", tt.field, *tt.got, tt.want)
		}
	}

	if resp.TotalCount != 1 || resp.Page != 1 || resp.PageSize != apiScreenTestDefaultPageSize || resp.HasMore {
		t.Errorf("envelope = total %d page %d size %d has_more %v, want 1 / 1 / %d / false",
			resp.TotalCount, resp.Page, resp.PageSize, resp.HasMore, apiScreenTestDefaultPageSize)
	}

	// A filter that matches nothing must still encode data as [], not null.
	rec = httptest.NewRecorder()
	m.apiRuns(rec, httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/runs?run_id=no-such-run", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("empty case: status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("empty case: decoding response: %v", err)
	}
	if string(raw["data"]) != "[]" {
		t.Errorf("empty case: data = %s, want []", raw["data"])
	}
}

// TestAPIRunsFiltersReachTheProvider guards the wiring: a filter mapped to the
// wrong provider field returns the wrong rows, and no other test would notice.
func TestAPIRunsFiltersReachTheProvider(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := t.Context()

	// Every field differs between the two runs, so a crossed mapping matches the
	// decoy instead of the target.
	for _, r := range []*ScreenTestRun{
		{
			WorkflowID: "wf-target", RunID: "run-target",
			ScriptName: "script-target", EntrypointName: "entrypoint-target",
			RequestedBy: "user-target", Tags: []string{"tag-target"},
		},
		{
			WorkflowID: "wf-decoy", RunID: "run-decoy",
			ScriptName: "script-decoy", EntrypointName: "entrypoint-decoy",
			RequestedBy: "user-decoy", Tags: []string{"tag-decoy"},
		},
	} {
		r.NodeSelection = &NodeSelectionConfig{ExplicitNodes: []string{"node-x"}}
		r.CreatedAt = time.Now().Add(-time.Hour)
		r.UpdatedAt = r.CreatedAt
		if err := Insert(ctx, pool, r); err != nil {
			t.Fatalf("Insert %s: %v", r.RunID, err)
		}
	}

	m := &Module{logger: slogt.New(t), pool: pool}

	for _, tt := range []struct {
		name  string
		query string
	}{
		{name: "workflow_id", query: "?workflow_id=wf-target"},
		{name: "script_name", query: "?script_name=script-target"},
		{name: "entrypoint_name", query: "?entrypoint_name=entrypoint-target"},
		{name: "requested_by", query: "?requested_by=user-target"},
		{name: "tags", query: "?tags=tag-target"},
		{name: "all at once", query: "?workflow_id=wf-target&script_name=script-target" +
			"&entrypoint_name=entrypoint-target&requested_by=user-target&tags=tag-target"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			m.apiRuns(rec, httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/runs"+tt.query, nil))

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
			}
			var resp runsResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decoding response: %v", err)
			}
			if len(resp.Data) != 1 {
				t.Fatalf("len(Data) = %d, want 1 (the decoy must not match)", len(resp.Data))
			}
			if resp.Data[0].RunID != "run-target" {
				t.Errorf("run_id = %q, want run-target", resp.Data[0].RunID)
			}
		})
	}
}

func TestAPIRunsRejectsInvalidQuery(t *testing.T) {
	tests := []struct {
		name      string
		query     string
		wantInErr string
	}{
		{
			name:      "page size above the provider ceiling",
			query:     "?page_size=251",
			wantInErr: "exceeds the maximum of 250",
		},
		{
			name:      "page above the provider ceiling",
			query:     "?page=10001",
			wantInErr: "exceeds the maximum of 10000",
		},
		{
			name:      "unknown sort direction",
			query:     "?sort_dir=newest",
			wantInErr: "must be asc or desc",
		},
		{
			// run_id is valid here - it is the orchestration's own run. status is
			// not, though the endpoint returns one, so a caller will try it.
			name:      "filter this endpoint does not expose",
			query:     "?run_id=orch-run-1&status=RUNNING",
			wantInErr: "unknown query parameter(s): status",
		},
		{
			name:      "csv filter with no entries",
			query:     "?tags=,,",
			wantInErr: "invalid tags: no values",
		},
		{
			name:      "csv filter of whitespace",
			query:     "?script_name=+,+",
			wantInErr: "invalid script_name: no values",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &Module{logger: slogt.New(t)}

			rec := httptest.NewRecorder()
			m.apiRuns(rec, httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/runs"+tt.query, nil))

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %q)", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tt.wantInErr) {
				t.Errorf("body = %q, want it to mention %q", rec.Body.String(), tt.wantInErr)
			}
		})
	}
}
