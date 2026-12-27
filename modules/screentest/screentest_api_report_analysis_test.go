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
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser/factory"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/httpresponse/httpresponsetest"
)

const reportReadDocument = `{
 "schema_version":"2.1.0","test_id":"10000000-0000-4000-8000-000000000001","test_type":"SNST",
 "timestamp":"2000-01-01T00:00:00.0009995Z",
 "result_summary":{"overall_status":"FAIL","should_retry":false,"hosts_passed":0,"hosts_failed":1,"hosts_excluded":0},
 "execution_summary":{"hosts_targeted":1,"hosts_tested":1},
 "environment":{"hosts":[{"hostname":"node-01"}]},
 "results":{"tests":[
  {"test_name":"same","status":"FAIL","metrics":[
   {"name":"rate","value":9,"unit":"count","pass_criteria":{"min":10}},
   {"name":"rate","value":11,"unit":"count","pass_criteria":{"min":10}},
   {"name":"informational","value":1,"unit":"count"}],
   "per_host_results":[{"hostname":"*","status":"FAIL","message":"host evidence","metrics":[
    {"name":"rate","value":3,"unit":"count","pass_criteria":{"min":2}}]},
    {"hostname":"node-02","status":"FAIL","message":"second host evidence"}],
   "subtests":[{"test_name":"same","status":"FAIL","message":"nested evidence"}]},
  {"test_name":"same","status":"PASS"}
 ]}
}`

type reportReadFixture struct {
	module    *Module
	mux       http.Handler
	logs      *httpresponsetest.Logs
	ctx       context.Context
	summaryID int64
	child     string
	updatedAt time.Time
}

func newReportReadFixture(t *testing.T, pool *pgxpool.Pool) reportReadFixture {
	t.Helper()
	ctx := ctxForTenant(t, uuid.New())
	child := uuid.NewString()
	parsed, err := factory.Parse(ctx, []byte(reportReadDocument), child)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Summary.ResultPath = "s3://report-fixtures/result.json"
	store := results.NewStore(pool, nil)
	id, err := store.StoreResult(ctx, parsed)
	if err != nil {
		t.Fatal(err)
	}
	updated := time.Date(2026, 3, 3, 12, 0, 0, 123450000, time.UTC)
	if _, err = pool.Exec(ctx, `UPDATE screentest_run_summaries SET updated_at = @updated WHERE id = @id`, pgx.NamedArgs{"updated": updated, "id": id}); err != nil {
		t.Fatal(err)
	}
	m := newCorrectionsTestModule(t, pool, true)
	m.pool, m.resultsStore, m.runAnalysisStore = pool, store, NewRunAnalysisStore(pool)
	logger, logs := httpresponsetest.NewLogger(t)
	m.logger = logger
	return reportReadFixture{m, newAPITestMux(m), logs, ctx, id, child, updated}
}

func (f reportReadFixture) read(t *testing.T, ctx context.Context, id, query, accept string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/summaries/"+id+"/report-data"+query, nil).WithContext(ctx)
	return httpresponsetest.Serve(t, f.mux, request, accept)
}

type failingReportStore struct {
	ResultsStoreProvider
	summaryErr, outcomesErr, executionErr error
}

func (s failingReportStore) GetSummaryByID(ctx context.Context, id int64) (*results.ScreentestRunSummary, error) {
	if s.summaryErr != nil {
		return nil, s.summaryErr
	}
	return s.ResultsStoreProvider.GetSummaryByID(ctx, id)
}

func (s failingReportStore) GetMetricOutcomes(ctx context.Context, id int64) (map[int64][]*bool, error) {
	if s.outcomesErr != nil {
		return nil, s.outcomesErr
	}
	return s.ResultsStoreProvider.GetMetricOutcomes(ctx, id)
}

func (s failingReportStore) GetSummariesForExecution(ctx context.Context, workflowID, runID string) ([]*results.ScreentestRunSummary, error) {
	if s.executionErr != nil {
		return nil, s.executionErr
	}
	return s.ResultsStoreProvider.GetSummariesForExecution(ctx, workflowID, runID)
}

func readReportAnalysis(t *testing.T, f reportReadFixture, ctx context.Context) reportAnalysisResponse {
	t.Helper()
	response := f.read(t, ctx, strconv.FormatInt(f.summaryID, 10), "", "")
	if response.Code != http.StatusOK {
		t.Fatalf("read=%d %s", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("missing no-store")
	}
	var data reportAnalysisResponse
	if err := json.Unmarshal(response.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	return data
}

func TestAPIReportReads(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	t.Run("analysis", func(t *testing.T) { testAPIReportAnalysis(t, pool) })
	t.Run("overview", func(t *testing.T) { testAPIReportOverview(t, pool) })
}

func testAPIReportAnalysis(t *testing.T, pool *pgxpool.Pool) {
	// Cases exercise successive states of one report. Keep them sequential.
	f := newReportReadFixture(t, pool)
	t.Run("duplicate nested results retain their own evidence", func(t *testing.T) {
		data := readReportAnalysis(t, f, f.ctx)
		if data.SummaryID != f.summaryID || !data.UpdatedAt.Equal(f.updatedAt) {
			t.Fatalf("identity=%+v", data)
		}
		if len(data.Results) != 3 {
			t.Fatalf("results=%+v", data.Results)
		}
		first, nested, last := data.Results[0], data.Results[1], data.Results[2]
		for _, result := range data.Results {
			if result.ResultID <= 0 || result.TestName != "same" {
				t.Fatalf("stored identity=%+v", result)
			}
		}
		if first.ResultID == nested.ResultID || nested.ResultID == last.ResultID || first.ResultID == last.ResultID {
			t.Fatal("result identity collapsed")
		}
		if first.StoredStatus != "FAILED" || nested.StoredStatus != "FAILED" || last.StoredStatus != "PASSED" ||
			len(first.Findings) != 2 || len(nested.Findings) != 1 || len(last.Findings) != 0 {
			t.Fatalf("result states=%+v", data.Results)
		}
		hostFinding, secondHostFinding, nestedFinding := first.Findings[0], first.Findings[1], nested.Findings[0]
		if hostFinding.ErrorMessage != "host evidence" || !reflect.DeepEqual(hostFinding.TestStep, ptr("host_*")) ||
			secondHostFinding.ErrorMessage != "second host evidence" || !reflect.DeepEqual(secondHostFinding.TestStep, ptr("host_node-02")) ||
			nestedFinding.ErrorMessage != "nested evidence" || nestedFinding.TestStep != nil {
			t.Fatalf("misattributed evidence=%+v", data.Results)
		}
		if hostFinding.FailureID <= 0 || secondHostFinding.FailureID <= hostFinding.FailureID ||
			nestedFinding.FailureID <= 0 || hostFinding.FailureID == nestedFinding.FailureID {
			t.Fatal("failure identity collapsed")
		}
		wantFalse, wantTrue := false, true
		if !reflect.DeepEqual(first.MetricOutcomes, []*bool{&wantFalse, &wantTrue, nil, &wantTrue}) ||
			nested.MetricOutcomes == nil || len(nested.MetricOutcomes) != 0 ||
			last.MetricOutcomes == nil || len(last.MetricOutcomes) != 0 {
			t.Fatalf("stored assessments=%+v", data.Results)
		}
	})
	t.Run("recommendation without structured trace", func(t *testing.T) {
		if err := f.module.runAnalysisStore.UpsertRunAnalysis(f.ctx, UpsertRunAnalysisArgs{
			SummaryID:      f.summaryID,
			Status:         "completed",
			Recommendation: RunRecommendationHold,
			SummaryText:    "Inspect recorded errors",
			StatusReason:   "Recorded evidence",
		}); err != nil {
			t.Fatal(err)
		}
		data := readReportAnalysis(t, f, f.ctx)
		want := &reportRecommendationResponse{
			Status:         "completed",
			Recommendation: ptr("HOLD_FOR_INVESTIGATION"),
			SummaryText:    ptr("Inspect recorded errors"),
			StatusReason:   ptr("Recorded evidence"),
		}
		if !reflect.DeepEqual(data.Recommendation, want) || data.TraceURL != nil {
			t.Fatalf("recommendation=%+v trace=%v", data.Recommendation, data.TraceURL)
		}
	})
	t.Run("correction permissions and recorded category", func(t *testing.T) {
		data := readReportAnalysis(t, f, f.ctx)
		failureID := data.Results[0].Findings[0].FailureID
		if err := f.module.classificationStore.WriteRegexClassification(f.ctx, WriteRegexClassificationArgs{
			FailureID:        failureID,
			Category:         ClassificationCategoryGPU,
			NormalizedReason: "Recorded GPU issue",
		}); err != nil {
			t.Fatal(err)
		}
		f.module.config.FailureClassificationRegexEnabled = true
		for _, tc := range []struct {
			name                  string
			capture, manage, want bool
		}{
			{"manager", true, true, true}, {"viewer", true, false, false}, {"capture disabled", false, true, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f.module.config.CorrectionCaptureEnabled = tc.capture
				scopes := []string{ScopeScreentestView}
				if tc.manage {
					scopes = append(scopes, ScopeScreentestManage)
				}
				ctx := withScopes(f.ctx, scopes...)
				got := readReportAnalysis(t, f, ctx).Results[0].Findings[0]
				if got.CanConfirm != tc.want || got.CanEdit != tc.want || got.Category != "GPU" {
					t.Fatalf("actions/category=%+v", got)
				}
			})
		}
		f.module.config.CorrectionCaptureEnabled = true
		rec := postCorrection(t, f.module, f.ctx, fmt.Sprintf(`{"failure_ids":[%d],"operator_category":"NETWORK"}`, failureID))
		if rec.Code != http.StatusNoContent {
			t.Fatalf("correction=%d %s", rec.Code, rec.Body.String())
		}
		manager := withScopes(f.ctx, ScopeScreentestView, ScopeScreentestManage)
		got := readReportAnalysis(t, f, manager).Results[0].Findings[0]
		if got.Category != "NETWORK" || got.PrismCategory != "GPU" ||
			!reflect.DeepEqual(got.OperatorCategory, ptr("NETWORK")) ||
			!reflect.DeepEqual(got.ClassifierSource, ptr("regex")) ||
			!reflect.DeepEqual(got.ClassificationState, ptr("regex_matched")) ||
			!reflect.DeepEqual(got.NormalizedReason, ptr("Recorded GPU issue")) ||
			got.CanConfirm || !got.CanEdit {
			t.Fatalf("recorded correction=%+v", got)
		}
	})
	t.Run("false positive override retains evidence", func(t *testing.T) {
		data := readReportAnalysis(t, f, f.ctx)
		body := fmt.Sprintf(`{"result_ids":[%d],"override_category":"threshold_error","override_reason":"Recorded false positive"}`, data.Results[1].ResultID)
		request := httptest.NewRequest(http.MethodPost, "/api/v1/screen-test/overrides", strings.NewReader(body)).WithContext(f.ctx)
		rec := httptest.NewRecorder()
		f.module.handleCreateOverrides(rec, request)
		if rec.Code != http.StatusCreated {
			t.Fatalf("override=%d %s", rec.Code, rec.Body.String())
		}
		updated := readReportAnalysis(t, f, f.ctx)
		result := updated.Results[1]
		if !result.Overridden || result.StoredStatus != "PASSED" || len(result.Findings) != 1 || result.Findings[0].ErrorMessage != "nested evidence" {
			t.Fatalf("override=%+v", updated)
		}
	})
	t.Run("trace link targets the PRISM run page", func(t *testing.T) {
		now := time.Date(2026, 3, 3, 12, 0, 0, 0, time.UTC)
		if err := Insert(f.ctx, pool, &ScreenTestRun{
			WorkflowID:       "report-workflow",
			RunID:            "report-run",
			ScriptName:       "test.star",
			EntrypointName:   "main",
			MaxParallelTests: 1,
			NodeSelection:    &NodeSelectionConfig{ExplicitNodes: []string{"node-01"}},
			CreatedAt:        now,
			UpdatedAt:        now,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := InsertPhaseRun(f.ctx, pool, InsertPhaseRunArgs{
			ScreenTestRunID: "report-run",
			WorkflowID:      "report-phase",
			RunID:           "report-phase-run",
			PhaseNumber:     1,
			PhaseName:       "Recorded phase",
			StartedAt:       now,
			Input:           []byte(`{}`),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := InsertNodeGroupRunsBatch(f.ctx, pool, InsertNodeGroupRunsBatchArgs{
			PhaseRunID: "report-phase",
			Rows: []NodeGroupRunRow{{
				WorkflowID:    "report-child",
				RunID:         f.child,
				GroupID:       "group-1",
				GroupType:     "single",
				NodeHostnames: []string{"node-01"},
				Status:        ScreenTestRunStatusCompleted,
				TestStatus:    HostStatusFailed,
			}},
		}); err != nil {
			t.Fatal(err)
		}
		data := readReportAnalysis(t, f, f.ctx)
		expected := "/screen-test/prism-runs/" + strconv.FormatInt(f.summaryID, 10)
		if !reflect.DeepEqual(data.TraceURL, &expected) {
			t.Fatalf("trace=%v, want %s", data.TraceURL, expected)
		}
	})
	t.Run("pending classification withholds edit", func(t *testing.T) {
		data := readReportAnalysis(t, f, f.ctx)
		failureID := data.Results[1].Findings[0].FailureID
		if err := f.module.classificationStore.MarkRegexUnmatched(f.ctx, failureID); err != nil {
			t.Fatal(err)
		}
		f.module.config.FailureClassificationEnabled = true
		f.module.config.FailureClassificationAgentEnabled = true
		f.module.config.CorrectionCaptureEnabled = true
		manager := withScopes(f.ctx, ScopeScreentestView, ScopeScreentestManage)
		finding := readReportAnalysis(t, f, manager).Results[1].Findings[0]
		if !finding.AnalysisPending || finding.CanConfirm || finding.CanEdit {
			t.Fatalf("pending actions=%+v", finding)
		}
	})
	for _, tc := range []struct {
		name, id, query, message, marker string
		status                           int
		otherTenant, noStore             bool
		summaryErr, outcomesErr          error
	}{
		{name: "zero", id: "0", status: 400, message: "summaryID must be a positive integer"},
		{name: "negative", id: "-1", status: 400, message: "summaryID must be a positive integer"},
		{name: "text", id: "abc", status: 400, message: "summaryID must be a positive integer"},
		{name: "unknown query", query: "?workflow_id=ignored", status: 400, message: `unsupported query parameter "workflow_id"`, marker: "unknown query parameter(s): workflow_id; this endpoint accepts tenant"},
		{name: "tenant query", query: "?tenant=demo", status: 200},
		{name: "missing summary", id: "9223372036854775807", status: 404, message: "summary not found"},
		{name: "foreign tenant", status: 404, otherTenant: true, message: "summary not found"},
		{name: "results store absent", status: 503, message: "report dependencies not configured", noStore: true, marker: errResultsStoreNotConfigured.Error()},
		{name: "summary read fails", status: 500, message: "failed to read report summary", marker: "private summary failure", summaryErr: errors.New("private summary failure")},
		{name: "metric read fails", status: 500, message: "failed to read report data", marker: "private metric failure", outcomesErr: errors.New("private metric failure")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := f.ctx
			if tc.otherTenant {
				ctx = ctxForTenant(t, uuid.New())
			}
			id := tc.id
			if id == "" {
				id = strconv.FormatInt(f.summaryID, 10)
			}
			store := f.module.resultsStore
			f.module.resultsStore = failingReportStore{ResultsStoreProvider: store, summaryErr: tc.summaryErr, outcomesErr: tc.outcomesErr}
			if tc.noStore {
				f.module.resultsStore = nil
			}
			t.Cleanup(func() { f.module.resultsStore = store })
			mark := f.logs.Mark()
			rec := f.read(t, ctx, id, tc.query, "application/json")
			if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
				t.Errorf("Cache-Control = %q", got)
			}
			if tc.status == http.StatusOK {
				if rec.Code != http.StatusOK {
					t.Errorf("read=%d %s", rec.Code, rec.Body.String())
				}
				return
			}
			httpresponsetest.AssertError(t, rec, tc.status, tc.message, "", true)
			if tc.marker != "" {
				httpresponsetest.AssertPrivate(t, f.logs, mark, tc.marker, rec.Body.String())
			}
		})
	}
}

func withScopes(ctx context.Context, scopes ...string) context.Context {
	return rbac.ContextWithScopeChecker(ctx, func(_ context.Context, scope string) bool {
		return slices.Contains(scopes, scope)
	})
}
