// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestHandleGetOutliers_ValidatesLookback(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	m := &Module{
		logger:       slogt.New(t),
		resultsStore: results.NewStore(pool, nil),
	}

	cases := []struct {
		name   string
		query  string
		status int
	}{
		{"missing_defaults_to_90", "", http.StatusOK},
		{"zero_rejected", "lookback_days=0", http.StatusBadRequest},
		{"negative_rejected", "lookback_days=-7", http.StatusBadRequest},
		{"malformed_rejected", "lookback_days=abc", http.StatusBadRequest},
		{"clamped_high_passes", "lookback_days=999999", http.StatusOK},
		{"explicit_valid", "lookback_days=30", http.StatusOK},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet,
				"/api/v1/screen-test/thresholds/outliers?"+tc.query, nil)
			rec := httptest.NewRecorder()
			m.handleGetOutliers(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status: got %d, want %d (body=%q)",
					rec.Code, tc.status, rec.Body.String())
			}
			if tc.status != http.StatusOK {
				return
			}

			// Empty result must serialize as [] not null so the dashboard
			// can iterate without a nil guard. Lock this with a raw body
			// substring check — `json.Unmarshal` would happily fold null
			// back into a nil slice and hide the regression.
			if strings.Contains(rec.Body.String(), `"outliers":null`) {
				t.Fatalf("empty outliers serialized as null, want []: %s", rec.Body.String())
			}

			var resp outlierResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decode response: %v (body=%q)", err, rec.Body.String())
			}
			if resp.Outliers == nil {
				t.Errorf("outliers field decoded to nil slice; want empty non-nil slice")
			}
			if resp.Truncated {
				t.Errorf("Truncated unexpectedly true with empty DB")
			}
		})
	}
}

func TestHandleGetThreshold(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := results.NewStore(pool, nil)
	m := &Module{
		logger:       slogt.New(t),
		resultsStore: store,
	}

	get := func(t *testing.T, query string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet,
			"/api/v1/screen-test/thresholds?"+query, nil)
		rec := httptest.NewRecorder()
		m.handleGetThreshold(rec, req)
		return rec
	}

	t.Run("MissingParamsRejected", func(t *testing.T) {
		for _, q := range []string{"", "test_name=nccl", "metric_name=busbw"} {
			if rec := get(t, q); rec.Code != http.StatusBadRequest {
				t.Errorf("query %q: got %d, want 400", q, rec.Code)
			}
		}
	})

	t.Run("NoThresholdReturnsEmptyObject", func(t *testing.T) {
		rec := get(t, "test_name=nccl&metric_name=busbw")
		if rec.Code != http.StatusOK {
			t.Errorf("got %d, want 200", rec.Code)
		}
		if body := strings.TrimSpace(rec.Body.String()); body != "{}" {
			t.Errorf("got body %q, want {}", body)
		}
	})

	t.Run("SeededLookupMapsJSON", func(t *testing.T) {
		min, max := 100.0, 200.0
		pcMin, pcMax := 150.0, 250.0
		seed := []*results.DynamicThreshold{
			{
				TestName: "nccl_allreduce", MetricName: "busbw",
				ThresholdMin: &min, ThresholdMax: &max,
				CreatedBy: "test", GeneratedAt: time.Date(2026, 6, 30, 2, 0, 0, 0, time.UTC),
			},
			{
				TestName: "nccl_allreduce", MetricName: "busbw",
				HardwareConfig: ptr("gb200"), SoftwareConfig: ptr("cuda-13.0"),
				ThresholdMin: &pcMin, ThresholdMax: &pcMax,
				CreatedBy: "test", GeneratedAt: time.Date(2026, 6, 30, 2, 0, 0, 0, time.UTC),
			},
		}
		if err := store.SetActiveThresholds(t.Context(), seed); err != nil {
			t.Fatalf("seed thresholds: %v", err)
		}

		// Which threshold wins (global vs per-config, fallbacks) is store
		// behavior covered by TestStore/Lookup; this asserts the handler's own
		// contract — status, param passthrough, and JSON field mapping.
		rec := get(t, "test_name=nccl_allreduce&metric_name=busbw&hw_config=gb200&sw_config=cuda-13.0")
		if rec.Code != http.StatusOK {
			t.Fatalf("got %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}
		var resp thresholdResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.TestName != "nccl_allreduce" || resp.MetricName != "busbw" {
			t.Errorf("identity: got (%q, %q), want (nccl_allreduce, busbw)", resp.TestName, resp.MetricName)
		}
		if resp.HardwareConfig == nil || *resp.HardwareConfig != "gb200" {
			t.Errorf("hardware_config: got %v, want gb200", resp.HardwareConfig)
		}
		if resp.ThresholdMin == nil || *resp.ThresholdMin != pcMin {
			t.Errorf("threshold_min: got %v, want %v", resp.ThresholdMin, pcMin)
		}
		if resp.ThresholdMax == nil || *resp.ThresholdMax != pcMax {
			t.Errorf("threshold_max: got %v, want %v", resp.ThresholdMax, pcMax)
		}
		if resp.IsGlobal {
			t.Errorf("is_global: got true, want false for a per-config row")
		}
		if resp.GeneratedAt.IsZero() {
			t.Errorf("generated_at: got zero time")
		}
	})
}

func TestHandleGetAvailableConfigs(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := results.NewStore(pool, nil)
	m := &Module{logger: slogt.New(t), resultsStore: store}

	// No tenant middleware on the httptest request, so the handler's r.Context()
	// resolves to the default tenant — seed the config tags under that same UUID.
	seedConfigTags := func(runID, hw, sw string) {
		ctx := context.Background()
		if _, err := pool.Exec(ctx, `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
			VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "workflow_id": "wf-" + runID, "run_id": runID}); err != nil {
			t.Fatalf("seed run: %v", err)
		}
		for _, value := range []string{"hw_config:" + hw, "sw_config:" + sw} {
			var tagID int64
			if err := pool.QueryRow(ctx, `
				INSERT INTO screentest_tags (tenant_uuid, value) VALUES (@tenant_uuid, @value) RETURNING id`,
				pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "value": value}).Scan(&tagID); err != nil {
				t.Fatalf("seed tag %q: %v", value, err)
			}
			if _, err := pool.Exec(ctx, `
				INSERT INTO screentest_run_tag (tenant_uuid, run_id, tag_id) VALUES (@tenant_uuid, @run_id, @tag_id)`,
				pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": runID, "tag_id": tagID}); err != nil {
				t.Fatalf("seed run_tag: %v", err)
			}
		}
	}
	seedConfigTags("cfg-run-1", "gb200", "cuda-12.4")
	seedConfigTags("cfg-run-2", "gb300", "cuda-12.6")

	req := httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/metrics/available-configs", nil)
	rec := httptest.NewRecorder()
	m.handleGetAvailableConfigs(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var got []results.ConfigPair
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("pairs = %d, want 2: %+v", len(got), got)
	}
}

type metricTrendStore struct {
	ResultsStoreProvider
	opts   results.MetricTrendOptions
	result *results.MetricTrendResult
	err    error
}

func (s *metricTrendStore) GetMetricTrend(_ context.Context, opts results.MetricTrendOptions) (*results.MetricTrendResult, error) {
	s.opts = opts
	return s.result, s.err
}

func TestAPIMetricExplorerData(t *testing.T) {
	const window = "test_name=nccl&metric_name=busbw&from=2026-08-18T00:00:00Z&to=2026-08-19T00:00:00Z"
	tests := []struct {
		name       string
		query      string
		storeErr   error
		wantStatus int
		wantBody   string
		wantHosts  []string
	}{
		{name: "missing test_name", query: "metric_name=busbw", wantStatus: http.StatusBadRequest, wantBody: "test_name is required"},
		{name: "missing metric_name", query: "test_name=nccl", wantStatus: http.StatusBadRequest, wantBody: "metric_name is required"},
		{name: "bad from", query: "test_name=nccl&metric_name=busbw&from=yesterday", wantStatus: http.StatusBadRequest, wantBody: "invalid or missing 'from' parameter"},
		{name: "bad to", query: "test_name=nccl&metric_name=busbw&from=2026-08-18T00:00:00Z&to=tomorrow", wantStatus: http.StatusBadRequest, wantBody: "invalid or missing 'to' parameter"},
		{name: "bad slurm node list", query: window + "&node_filter=node[1-2", wantStatus: http.StatusBadRequest, wantBody: "invalid node filter: "},
		{name: "slurm node list too large", query: window + fmt.Sprintf("&node_filter=node[0-%d]", MaxNodeFilterHosts), wantStatus: http.StatusBadRequest, wantBody: fmt.Sprintf("node filter expands to more than %d nodes", MaxNodeFilterHosts)},
		{name: "slurm node list without hostnames", query: window + "&node_filter=node[]", wantStatus: http.StatusBadRequest, wantBody: "node filter matched no hostnames"},
		{name: "node regex too long", query: window + "&node_filter=" + strings.Repeat("a", MaxNodeFilterRegexLen+1), wantStatus: http.StatusBadRequest, wantBody: fmt.Sprintf("node filter regex must be %d characters or fewer", MaxNodeFilterRegexLen)},
		{name: "bad node regex", query: window + "&node_filter=(", wantStatus: http.StatusBadRequest, wantBody: "invalid node filter regex: "},
		{name: "invalid store input", query: window, storeErr: results.ErrInvalidInput, wantStatus: http.StatusBadRequest, wantBody: "invalid input"},
		{name: "store failure", query: window, storeErr: errors.New("connection refused"), wantStatus: http.StatusInternalServerError, wantBody: "failed to query metric data"},
		{name: "slurm node list", query: window + "&node_filter=node[1-2]", wantStatus: http.StatusOK, wantBody: `{"unit":"GB/s"`, wantHosts: []string{"node1", "node2"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &metricTrendStore{result: &results.MetricTrendResult{Unit: "GB/s"}, err: tt.storeErr}
			m := &Module{logger: slogt.New(t), resultsStore: store}
			rec := httptest.NewRecorder()
			m.apiMetricExplorerData(rec, httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/metrics/data?"+tt.query, nil))
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tt.wantStatus, rec.Body.String())
			}
			if !strings.HasPrefix(rec.Body.String(), tt.wantBody) {
				t.Errorf("body = %q, want prefix %q", rec.Body.String(), tt.wantBody)
			}
			if !slices.Equal(store.opts.ResolvedHostnames, tt.wantHosts) {
				t.Errorf("hostnames = %v, want %v", store.opts.ResolvedHostnames, tt.wantHosts)
			}
		})
	}
}
