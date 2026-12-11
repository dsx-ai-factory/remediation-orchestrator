// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/agent"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router/routertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/staticurl"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// prismRunsPage renders the PRISM Run Analysis list for one tenant and returns the
// body. query is appended verbatim, so filter round-trips can be exercised the
// same way a pasted URL would arrive.
func prismRunsPage(t *testing.T, m *Module, tenantUUID uuid.UUID, query string) string {
	t.Helper()
	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{
		SelectedTenants: []uuid.UUID{tenantUUID},
	})
	req := httptest.NewRequest(http.MethodGet, prismRunsBasePath+query, nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	m.handlePrismRuns(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s%s status = %d, want 200: %s", prismRunsBasePath, query, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// newPrismRunsModuleOn builds the page's module over an already-running database
// and hands back a fresh tenant. Every read is tenant-scoped, so subtests can
// share one database without seeing each other's rows. prismEnabled is the
// classification kill-switch; the page renderer reads it, so config cannot be nil.
func newPrismRunsModuleOn(t *testing.T, pool *pgxpool.Pool, prismEnabled bool) (*Module, uuid.UUID) {
	t.Helper()
	return &Module{
		logger:              slogt.New(t),
		pool:                pool,
		config:              &ModuleConfig{FailureClassificationEnabled: prismEnabled},
		runAnalysisStore:    NewRunAnalysisStore(pool),
		classificationStore: NewFailureClassificationStore(pool),
		agentIndexStore:     agent.NewAgentIndexStore(pool),
		// Set so templates behind {{if .Links.TemporalUIBasePath}} render
		// under test; the URL-less case builds its own bare Module.
		temporalUIBaseURL: "https://temporal.test.local",
	}, uuid.New()
}

// TestHandlePrismRuns_RouteRegistered pins the route so the nav item can never
// point at a 404.
func TestHandlePrismRuns_RouteRegistered(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	m := &Module{
		logger:           slogt.New(t),
		pool:             pool,
		config:           &ModuleConfig{FailureClassificationEnabled: true},
		runAnalysisStore: NewRunAnalysisStore(pool),
	}

	mux := http.NewServeMux()
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))
	h := routertest.WithContext("test-dc", "#000", staticurl.NoopProvider(), mux)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, prismRunsBasePath, nil)
	h.ServeHTTP(rec, req)

	if rec.Code == http.StatusNotFound {
		t.Fatalf("GET %s returned 404; route not registered", prismRunsBasePath)
	}
}

// TestHandlePrismRuns_RegisteredInNav proves the page is reachable from the
// Screen Tests group, and that the emphasized Launch New button stays last.
func TestHandlePrismRuns_RegisteredInNav(t *testing.T) {
	m := &Module{}
	ui := m.RegisterUI()

	var prismOrder, launchOrder int
	var found bool
	for _, group := range ui.NavItems {
		for _, child := range group.Children {
			switch child.ID {
			case "prism-runs":
				found = true
				prismOrder = child.Order
				if child.Label != "PRISM Run Analysis" {
					t.Errorf("nav label = %q, want %q", child.Label, "PRISM Run Analysis")
				}
				if child.Path != prismRunsBasePath {
					t.Errorf("nav path = %q, want %q", child.Path, prismRunsBasePath)
				}
			case "launch-new":
				launchOrder = child.Order
			}
		}
	}
	if !found {
		t.Fatal("prism-runs nav item not registered under the Screen Tests group")
	}
	if prismOrder >= launchOrder {
		t.Errorf("prism-runs Order = %d, want less than launch-new Order %d", prismOrder, launchOrder)
	}
}

// testHandlePrismRuns_CSVExport pins the per-column values of the streamed
// export. The Choice and PRISM status cells derive from several fields of the
// row, so they go through prismChoiceExportValue/prismStatusExportValue rather
// than a plain field read.
func testHandlePrismRuns_CSVExport(t *testing.T, pool *pgxpool.Pool) {
	m, tenantUUID := newPrismRunsModuleOn(t, pool, true)

	runID := uuid.NewString()
	summaryID := seedPrismTraceRow(t, m.pool, tenantUUID, prismSeed{
		workflowID: "screen-test-csv", childRunID: runID,
		hostnames: []string{"@node-01"}, totalTests: 4, failedTest: 1,
		status: runAnalysisStatusCompleted, recommendation: RunRecommendationHold,
	})

	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}})
	req := httptest.NewRequest(http.MethodGet, prismRunsBasePath+"?format=csv", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	m.handlePrismRuns(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("CSV export status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// Parsed rather than substring-matched: a Contains check against the whole
	// body passes when a value lands in the wrong column, which is precisely the
	// failure being guarded against.
	records, err := csv.NewReader(rec.Body).ReadAll()
	if err != nil {
		t.Fatalf("CSV parse: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("got %d CSV records (header + rows), want 2", len(records))
	}
	header, row := records[0], records[1]
	cell := func(column string) string {
		t.Helper()
		for i, h := range header {
			if h == column {
				return row[i]
			}
		}
		t.Fatalf("no %q column in CSV header %v", column, header)
		return ""
	}

	// Every column must export something. The two that derive from several
	// fields go through prismStatusExportValue/prismChoiceExportValue, so a
	// blank here means the export lost a column the table still shows.
	for i, h := range header {
		if row[i] == "" {
			t.Errorf("column %q exported blank", h)
		}
	}

	if got := cell("Hostnames"); got != "'@node-01" {
		t.Errorf("Hostnames = %q, want %q", got, "'@node-01")
	}
	// The whole RunID: an export carrying a shortened value would be unusable
	// for looking the run up anywhere else.
	if got := cell("Run ID"); got != runID {
		t.Errorf("Run ID = %q, want the full %q", got, runID)
	}
	// The bare integer: the export feeds spreadsheets and SQL.
	if got := cell("Summary"); got != strconv.FormatInt(summaryID, 10) {
		t.Errorf("Summary = %q, want %d", got, summaryID)
	}
	if got := cell("Choice"); got != RunRecommendationHold {
		t.Errorf("Choice = %q, want %q", got, RunRecommendationHold)
	}
	// The label, not the stored "completed".
	if got := cell("PRISM status"); got != "Analyzed" {
		t.Errorf("PRISM status = %q, want Analyzed", got)
	}
}

// testHandlePrismRuns_EmptyState proves a cluster with no run summaries renders
// a single explanatory line and no table chrome. The gate has no analysis
// predicate, so the copy must name the missing run summaries, not classification.
func testHandlePrismRuns_EmptyState(t *testing.T, pool *pgxpool.Pool) {
	m, tenantUUID := newPrismRunsModuleOn(t, pool, true)

	body := prismRunsPage(t, m, tenantUUID, "")

	if !strings.Contains(body, "No screen test run summaries on this cluster yet") {
		t.Error("empty state line missing from body")
	}
	if !strings.Contains(body, `href="/screen-test"`) {
		t.Error("empty state should point at Search Runs, where workflows are listed")
	}
	// The gate counts run summaries, not analyses, so the line
	// must not tell the operator to wait for classification.
	if strings.Contains(body, "once screen test runs have been classified") {
		t.Error("empty state blames pending classification, but the gate counts run summaries")
	}
	if strings.Contains(body, "prism-runs-table") {
		t.Error("table chrome rendered on an empty cluster, want the explanatory line only")
	}
}

// testHandlePrismRuns_RendersRows covers the rendered cells: verdict chips, the
// explicit "no analysis" for LEFT-JOINed rows, and the em dash for an unknown
// hostname set.
func testHandlePrismRuns_RendersRows(t *testing.T, pool *pgxpool.Pool) {
	m, tenantUUID := newPrismRunsModuleOn(t, pool, true)

	alphaRunID := uuid.NewString()
	alphaSummaryID := seedPrismTraceRow(t, m.pool, tenantUUID, prismSeed{
		workflowID:     "screen-test-alpha-snst",
		childRunID:     alphaRunID,
		hostnames:      []string{"node-01", "node-02"},
		totalTests:     18,
		failedTest:     7,
		status:         runAnalysisStatusCompleted,
		recommendation: RunRecommendationHold,
	})
	seedPrismTraceRow(t, m.pool, tenantUUID, prismSeed{
		workflowID:     "screen-test-beta-snst",
		childRunID:     uuid.NewString(),
		hostnames:      nil, // unknown node set => em dash
		status:         runAnalysisStatusCompleted,
		recommendation: RunRecommendationRetest,
	})

	body := prismRunsPage(t, m, tenantUUID, "")

	// The legend reaches the page through the MapPage key, not the column's
	// HeaderHTML. Drop that key and the template renders "<no value>" — only a
	// real render catches it.
	// Anchored on the dropdown element, not the bare id: the header button carries
	// the same id in popovertarget, so the id alone is present either way.
	legendEl := `<nve-dropdown id="` + prismTimelineLegendID + `"`
	if !strings.Contains(body, legendEl) {
		t.Errorf("rendered page has no %s element; the Legend template key is missing, so the info button opens nothing", legendEl)
	}

	if !strings.Contains(body, "prism-runs-table") {
		t.Fatal("table did not render")
	}
	if !strings.Contains(body, "screen-test-alpha-snst") || !strings.Contains(body, "screen-test-beta-snst") {
		t.Error("expected both seeded workflows in the body")
	}
	// Choice is plain styled text via the agent workflows page's component,
	// not a badge.
	if !strings.Contains(body, `<maestro-agent-choice choice="HOLD_FOR_INVESTIGATION">`) {
		t.Error("expected the choice cell to use maestro-agent-choice with the full recommendation")
	}
	// Status badge is keyed on the status, not the recommendation: a completed
	// analysis reads "Analyzed" whatever verdict it reached.
	if !strings.Contains(body, `<nve-badge status="finished">Analyzed</nve-badge>`) {
		t.Error("expected the analysis status badge to mirror the Screen Test Runs mapping")
	}
	if !strings.Contains(body, "<time-renderer") {
		t.Error("expected timestamps to render via time-renderer")
	}
	if !strings.Contains(body, "7/18") {
		t.Error("expected the failed/total cell")
	}
	// Workflow cells link to the existing report page.
	if !strings.Contains(body, "/screen-test/report/screen-test-alpha-snst") {
		t.Error("expected the workflow cell to link to its screen test report")
	}
	if want := fmt.Sprintf(`href="%s/%d"`, prismRunsBasePath, alphaSummaryID); !strings.Contains(body, want) {
		t.Errorf("expected the summary cell to link to the detail route via %s", want)
	}
	if want := fmt.Sprintf("#%d", alphaSummaryID); !strings.Contains(body, want) {
		t.Errorf("expected the summary cell to display %s", want)
	}

	// Hostnames use the Screen Test Runs clamp stack, not a "+N" suffix.
	if !strings.Contains(body, "<maestro-clamp") {
		t.Error("expected hostnames to render inside maestro-clamp")
	}
	if strings.Contains(body, ">+1<") {
		t.Error(`hostname cell renders a "+N" overflow instead of every node`)
	}
	// Headers the table must not carry.
	if !strings.Contains(body, "Choice") {
		t.Error(`expected the verdict column header to read "Choice"`)
	}

	// The full id reaches the page: the framework truncates it in CSS and the
	// copy button carries the whole value, so a shortened one would be unusable.
	if !strings.Contains(body, alphaRunID) {
		t.Error("expected the full Run ID to reach the page")
	}
}

// An analysis that ran but reached no recommendation shows a muted dash, not
// "NOT ANALYZED" — the status badge still reports what happened.
func testHandlePrismRuns_AnalyzedWithoutRecommendation(t *testing.T, pool *pgxpool.Pool) {
	m, tenantUUID := newPrismRunsModuleOn(t, pool, true)

	seedPrismTraceRow(t, m.pool, tenantUUID, prismSeed{
		workflowID: "screen-test-failed-analysis",
		childRunID: uuid.NewString(),
		hostnames:  []string{"node-01"},
		status:     runAnalysisStatusFailed,
		// no recommendation — the analysis never reached one
	})

	body := prismRunsPage(t, m, tenantUUID, "")

	if !strings.Contains(body, "screen-test-failed-analysis") {
		t.Fatal("seeded row did not render")
	}
	// The whole point: this row has an analysis, so it is not the NOT ANALYZED
	// bucket. It is the only row on the page, so any occurrence is this cell.
	if strings.Contains(body, `choice="NOT ANALYZED"`) {
		t.Error(`a failed analysis rendered as NOT ANALYZED; only a summary with no analysis row may`)
	}
	if strings.Contains(body, "<maestro-agent-choice") {
		t.Error("expected no choice chip for an analysis that reached no recommendation")
	}
	// Count, not Contains: subRowMuted backs several formatters, so a bare
	// Contains would still pass if the choice cell regressed and some other
	// cell went empty. The seed fills every other column, so exactly one dash
	// is expected and it can only be this one.
	if n := strings.Count(body, `<span nve-text="body sm muted">—</span>`); n != 1 {
		t.Errorf("got %d muted em dashes, want exactly 1 (the choice cell)", n)
	}
	// The status column still says what happened, so the dash is never the only
	// thing the operator sees.
	if !strings.Contains(body, `<nve-badge status="failed">Failed</nve-badge>`) {
		t.Error("expected the status badge to report the failed analysis")
	}
}

// testHandlePrismRuns_Filters proves the query-param filters narrow the list,
// which is also the round-trip a pasted filtered URL performs.
func testHandlePrismRuns_Filters(t *testing.T, pool *pgxpool.Pool) {
	m, tenantUUID := newPrismRunsModuleOn(t, pool, true)

	seedPrismTraceRow(t, m.pool, tenantUUID, prismSeed{
		workflowID:     "screen-test-alpha-snst",
		childRunID:     uuid.NewString(),
		hostnames:      []string{"node-01"},
		status:         runAnalysisStatusCompleted,
		recommendation: RunRecommendationHold,
	})
	betaRunID := uuid.NewString()
	betaSummaryID := seedPrismTraceRow(t, m.pool, tenantUUID, prismSeed{
		workflowID:     "screen-test-beta-mnst",
		childRunID:     betaRunID,
		hostnames:      []string{"node-11"},
		testType:       results.TestTypeMNST,
		totalTests:     5,
		failedTest:     2,
		status:         runAnalysisStatusFailed,
		recommendation: RunRecommendationRetest,
	})
	betaSummary := strconv.FormatInt(betaSummaryID, 10)

	tests := []struct {
		name        string
		query       string
		wantPresent string
		wantAbsent  string
	}{
		{
			name:        "verdict filter narrows to one row",
			query:       "?filter_" + ColPrismVerdict + "=" + RunRecommendationHold,
			wantPresent: "screen-test-alpha-snst",
			wantAbsent:  "screen-test-beta-mnst",
		},
		{
			name:        "summary id filter narrows to one row",
			query:       "?filter_" + ColPrismSummary + "=%5E" + betaSummary + "%24",
			wantPresent: "screen-test-beta-mnst",
			wantAbsent:  "screen-test-alpha-snst",
		},
		{
			// A pasted "#" prefix must not match nothing.
			name:        "summary filter tolerates a pasted # prefix",
			query:       "?filter_" + ColPrismSummary + "=%23" + betaSummary,
			wantPresent: "screen-test-beta-mnst",
			wantAbsent:  "screen-test-alpha-snst",
		},
		{
			name:        "workflow regex narrows to one row",
			query:       "?filter_" + ColPrismWorkflow + "=beta",
			wantPresent: "screen-test-beta-mnst",
			wantAbsent:  "screen-test-alpha-snst",
		},
		{
			// Pasting a full RunID is the "I have this id, show me its run" path.
			name:        "run id regex narrows to one row",
			query:       "?filter_" + ColPrismRunID + "=" + betaRunID,
			wantPresent: "screen-test-beta-mnst",
			wantAbsent:  "screen-test-alpha-snst",
		},
		{
			name:        "hostname regex narrows to one row",
			query:       "?filter_" + ColPrismHostnames + "=node-11",
			wantPresent: "screen-test-beta-mnst",
			wantAbsent:  "screen-test-alpha-snst",
		},
		{
			name:        "status filter narrows to one row",
			query:       "?filter_" + ColPrismStatus + "=" + runAnalysisStatusFailed,
			wantPresent: "screen-test-beta-mnst",
			wantAbsent:  "screen-test-alpha-snst",
		},
		{
			name:        "test type filter narrows to one row",
			query:       "?filter_" + ColPrismTestType + "=" + results.TestTypeMNST,
			wantPresent: "screen-test-beta-mnst",
			wantAbsent:  "screen-test-alpha-snst",
		},
		{
			// Repeated params are how the multi-select submits; the framework
			// folds them to CSV before the provider sees them.
			name:        "both test types selected shows both rows",
			query:       "?filter_" + ColPrismTestType + "=" + results.TestTypeMNST + "&filter_" + ColPrismTestType + "=" + results.TestTypeSNST,
			wantPresent: "screen-test-beta-mnst",
			wantAbsent:  "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := prismRunsPage(t, m, tenantUUID, tt.query)
			if !strings.Contains(body, tt.wantPresent) {
				t.Errorf("filtered body missing %q", tt.wantPresent)
			}
			if tt.wantAbsent != "" && strings.Contains(body, tt.wantAbsent) {
				t.Errorf("filtered body still contains %q, filter did not narrow", tt.wantAbsent)
			}
		})
	}
}

// testHandlePrismRuns_TenantIsolation proves the page renders nothing of
// another tenant's data. Without the store's tenant predicate this test fails,
// which is the point.
func testHandlePrismRuns_TenantIsolation(t *testing.T, pool *pgxpool.Pool) {
	m, tenantA := newPrismRunsModuleOn(t, pool, true)
	tenantB := uuid.New()

	seedPrismTraceRow(t, m.pool, tenantA, prismSeed{
		workflowID:     "screen-test-tenant-a",
		childRunID:     uuid.NewString(),
		hostnames:      []string{"node-01"},
		status:         runAnalysisStatusCompleted,
		recommendation: RunRecommendationHold,
	})

	if body := prismRunsPage(t, m, tenantA, ""); !strings.Contains(body, "screen-test-tenant-a") {
		t.Fatal("owning tenant cannot see its own row")
	}

	body := prismRunsPage(t, m, tenantB, "")
	if strings.Contains(body, "screen-test-tenant-a") {
		t.Error("tenant B rendered tenant A's workflow")
	}
	if !strings.Contains(body, "No screen test run summaries on this cluster yet") {
		t.Error("tenant B should see the empty state")
	}
}

// testHandlePrismRuns_ExportSpansThePageCap drives both paths through the real
// handler. The other CSV test seeds one row, so it passes at any page bound and
// cannot catch an export that stops after the first page.
func testHandlePrismRuns_ExportSpansThePageCap(t *testing.T, pool *pgxpool.Pool) {
	m, tenantUUID := newPrismRunsModuleOn(t, pool, true)

	// Ordering is test_timestamp DESC, id DESC, so the first row seeded sorts
	// last and falls outside a 200-row page.
	const beyondCap = "wf-beyond-the-cap"
	seedPrismTraceRow(t, m.pool, tenantUUID, prismSeed{
		workflowID: beyondCap, childRunID: uuid.NewString(), hostnames: []string{"node-01"},
		status: "completed",
	})
	for i := 0; i < prismTraceMaxPageSize; i++ {
		seedPrismTraceRow(t, m.pool, tenantUUID, prismSeed{
			workflowID: "wf-filler", childRunID: uuid.NewString(), hostnames: []string{"node-01"},
			status: "completed",
		})
	}

	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}})

	t.Run("csv export clears the page cap", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, prismRunsBasePath+"?format=csv", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		m.handlePrismRuns(rec, req)

		records, err := csv.NewReader(rec.Body).ReadAll()
		if err != nil {
			t.Fatalf("CSV parse: %v", err)
		}
		if got := len(records) - 1; got != prismTraceMaxPageSize+1 {
			t.Errorf("CSV exported %d rows, want %d — the export is not paging past the store bound",
				got, prismTraceMaxPageSize+1)
		}
	})

	t.Run("a huge page_size on the HTML path does not", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, prismRunsBasePath+"?page_size=1000000", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		m.handlePrismRuns(rec, req)

		if strings.Contains(rec.Body.String(), beyondCap) {
			t.Error("page_size=1000000 rendered past the UI cap; nothing may clear that bound")
		}
	})
}

// testHandlePrismRuns_ExportAtExactPageMultiple seeds exactly one page. That is
// the boundary a short-page terminator gets wrong, so it is the one worth
// pinning; testHandlePrismRuns_ExportSpansThePageCap seeds 201 and steps over it.
//
// A regression here re-serves pages rather than failing an assertion, so the
// test bounds the damage two ways: the response writer refuses to grow past a
// few pages' worth of bytes, and the request deadline stops a loop that spins
// without writing. Either way the row count below is what actually fails.
func testHandlePrismRuns_ExportAtExactPageMultiple(t *testing.T, pool *pgxpool.Pool) {
	m, tenantUUID := newPrismRunsModuleOn(t, pool, true)

	for i := 0; i < prismTraceMaxPageSize; i++ {
		seedPrismTraceRow(t, m.pool, tenantUUID, prismSeed{
			workflowID: "wf-exact", childRunID: uuid.NewString(), hostnames: []string{"node-01"},
			status: "completed",
		})
	}

	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}})
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req := httptest.NewRequest(http.MethodGet, prismRunsBasePath+"?format=csv", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	capped := &cappedResponseWriter{ResponseWriter: rec, remaining: 1 << 20}
	m.handlePrismRuns(capped, req)

	records, err := csv.NewReader(rec.Body).ReadAll()
	if err != nil {
		t.Fatalf("CSV parse: %v", err)
	}
	if got := len(records) - 1; got != prismTraceMaxPageSize {
		t.Errorf("CSV exported %d rows, want exactly %d — fewer means the walk stopped early, more means it did not stop",
			got, prismTraceMaxPageSize)
	}
}

// testHandlePrismRuns_ExportHonoursRequest covers what the row-count export
// tests cannot: the CSV path parses its own filters and sort, so it can drift
// from the table framework without any existing test noticing.
func testHandlePrismRuns_ExportHonoursRequest(t *testing.T, pool *pgxpool.Pool) {
	m, tenantUUID := newPrismRunsModuleOn(t, pool, true)

	summaryIDs := map[string]int64{}
	for _, tt := range []string{results.TestTypeSNST, results.TestTypeMNST, results.TestTypeWLST} {
		summaryIDs[tt] = seedPrismTraceRow(t, m.pool, tenantUUID, prismSeed{
			workflowID: "wf-" + tt, childRunID: uuid.NewString(),
			hostnames: []string{"node-01"}, testType: tt,
			status: "completed",
		})
	}

	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}})
	export := func(t *testing.T, query string) ([][]string, int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, prismRunsBasePath+query, nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		m.handlePrismRuns(rec, req)
		if rec.Code != http.StatusOK {
			return nil, rec.Code
		}
		records, err := csv.NewReader(rec.Body).ReadAll()
		if err != nil {
			t.Fatalf("CSV parse: %v", err)
		}
		return records, rec.Code
	}

	// A multi-select control submits repeated params. Reading only the first
	// would export one type and look complete.
	t.Run("repeated multi-select params all apply", func(t *testing.T) {
		records, _ := export(t, "?format=csv&filter_"+ColPrismTestType+"="+results.TestTypeSNST+
			"&filter_"+ColPrismTestType+"="+results.TestTypeMNST)
		if got := len(records) - 1; got != 2 {
			t.Errorf("exported %d rows for two selected test types, want 2", got)
		}
	})

	t.Run("comma-joined form matches", func(t *testing.T) {
		records, _ := export(t, "?format=csv&filter_"+ColPrismTestType+"="+results.TestTypeSNST+"%2C"+results.TestTypeMNST)
		if got := len(records) - 1; got != 2 {
			t.Errorf("exported %d rows for a comma-joined filter, want 2", got)
		}
	})

	// The export parses its own filters, separately from the provider path.
	t.Run("summary filter applies to the export", func(t *testing.T) {
		id := strconv.FormatInt(summaryIDs[results.TestTypeMNST], 10)
		records, _ := export(t, "?format=csv&filter_"+ColPrismSummary+"=%5E"+id+"%24")
		if got := len(records) - 1; got != 1 {
			t.Fatalf("exported %d rows for one summary id, want 1", got)
		}
		if got := records[1][0]; got != id {
			t.Errorf("exported Summary = %q, want %q", got, id)
		}
	})

	// The provider's ValidateRegexFilters does not see this path, so the export
	// has to reject a bad pattern itself rather than letting Postgres fail after
	// a 200 is already committed.
	t.Run("invalid regex is a request error", func(t *testing.T) {
		_, code := export(t, "?format=csv&filter_"+ColPrismWorkflow+"=%5B")
		if code != http.StatusBadRequest {
			t.Errorf("invalid regex returned %d, want %d", code, http.StatusBadRequest)
		}
	})

	t.Run("sort direction is honoured", func(t *testing.T) {
		records, _ := export(t, "?format=csv&sort="+ColPrismWorkflow+"&dir=asc")
		if len(records) != 4 {
			t.Fatalf("got %d records, want header + 3", len(records))
		}
		if first := records[1][2]; first != "wf-"+results.TestTypeMNST {
			t.Errorf("first exported workflow = %q, want the alphabetically first", first)
		}
	})

	t.Run("passing summary with no analysis is excluded from the export", func(t *testing.T) {
		seedPrismTraceRow(t, m.pool, tenantUUID, prismSeed{
			workflowID: "wf-passing", childRunID: uuid.NewString(),
			hostnames: []string{"node-02"}, testType: results.TestTypeMRST,
		})
		records, _ := export(t, "?format=csv")
		if got := len(records) - 1; got != 3 {
			t.Fatalf("exported %d rows, want 3 — the unanalyzed passing row must not appear", got)
		}
	})
}

// cappedResponseWriter stops accepting bytes past a limit, so a test that
// provokes a runaway writer fails on its assertions rather than on memory.
type cappedResponseWriter struct {
	http.ResponseWriter
	remaining int
}

func (w *cappedResponseWriter) Write(b []byte) (int, error) {
	if len(b) > w.remaining {
		w.remaining = 0
		return 0, errors.New("response exceeded the test write cap")
	}
	w.remaining -= len(b)
	return w.ResponseWriter.Write(b)
}

// testHandlePrismRuns_NoAnalysisBanner covers the state between "no data" and "a
// working page": runs exist but nothing is classified, so every PRISM column
// reads "Not analyzed". The empty state cannot cover it — that gate counts run
// summaries, which are present — so without the banner the page looks broken.
// Which sentence appears depends on whether the kill-switch explains it.
func testHandlePrismRuns_NoAnalysisBanner(t *testing.T, pool *pgxpool.Pool) {
	const (
		offCopy  = "Failure classification is turned off"
		idleCopy = "No run has been classified yet"
	)

	for _, tt := range []struct {
		name         string
		prismEnabled bool
		analyzed     bool
		wantCopy     string
	}{
		{name: "kill-switch off names the switch", prismEnabled: false, wantCopy: offCopy},
		{name: "enabled but idle says classification is catching up", prismEnabled: true, wantCopy: idleCopy},
		{name: "an analyzed run says nothing", prismEnabled: true, analyzed: true},
		// A cluster that ran PRISM and then turned it off keeps its old verdicts,
		// so HasAnalyses stays true forever. Gating on that alone would leave
		// every new run reading NOT ANALYZED with nothing to explain it.
		{name: "kill-switch off still explains, even with old verdicts", prismEnabled: false, analyzed: true, wantCopy: offCopy},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, tenantUUID := newPrismRunsModuleOn(t, pool, tt.prismEnabled)
			seed := prismSeed{
				workflowID: "wf-banner", childRunID: uuid.NewString(), hostnames: []string{"node-01"},
			}
			if tt.analyzed {
				seed.status = runAnalysisStatusCompleted
				seed.recommendation = RunRecommendationHold
			}
			seedPrismTraceRow(t, m.pool, tenantUUID, seed)

			// Collapsed before matching: the HTML formatter rewraps this block on
			// width, so any phrase long enough to be distinctive is also long
			// enough to be split across a line.
			body := prismRunsPage(t, m, tenantUUID, "")
			flat := strings.Join(strings.Fields(body), " ")
			for _, bannerCopy := range []string{offCopy, idleCopy} {
				want := bannerCopy == tt.wantCopy
				if got := strings.Contains(flat, bannerCopy); got != want {
					t.Errorf("copy %q present = %v, want %v", bannerCopy, got, want)
				}
			}
			// An unanalyzed run has no row to show; the banner is the only signal.
			// An analyzed run's row still renders beside it.
			if got, want := strings.Contains(flat, "wf-banner"), tt.analyzed; got != want {
				t.Errorf("run row present = %v, want %v", got, want)
			}
		})
	}
}

// testHandlePrismRuns_EscapesRowValues pins that database-sourced ids reach the
// page escaped. The Run ID and Workflow columns carry no Formatter, so they lean
// entirely on the framework's default string handling — a column that later
// grows a Formatter returning template.HTML would silently lose this.
func testHandlePrismRuns_EscapesRowValues(t *testing.T, pool *pgxpool.Pool) {
	m, tenantUUID := newPrismRunsModuleOn(t, pool, true)

	const hostile = "<script>alert(1)</script>"
	seedPrismTraceRow(t, m.pool, tenantUUID, prismSeed{
		workflowID: hostile,
		childRunID: uuid.NewString(),
		hostnames:  []string{"node-01"},
		status:     "completed",
	})

	body := prismRunsPage(t, m, tenantUUID, "")
	if strings.Contains(body, hostile) {
		t.Error("workflow id rendered unescaped into the page")
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("expected the workflow id to render HTML-escaped")
	}
}

// TestHandlePrismRuns drives every handler case against one database. Each case
// gets its own tenant, so the tenant predicate that the page depends on is also
// what isolates the cases from each other.
func TestHandlePrismRuns(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)

	t.Run("csv export", func(t *testing.T) { testHandlePrismRuns_CSVExport(t, pool) })
	t.Run("empty state", func(t *testing.T) { testHandlePrismRuns_EmptyState(t, pool) })
	t.Run("renders rows", func(t *testing.T) { testHandlePrismRuns_RendersRows(t, pool) })
	t.Run("analyzed without recommendation", func(t *testing.T) { testHandlePrismRuns_AnalyzedWithoutRecommendation(t, pool) })
	t.Run("filters", func(t *testing.T) { testHandlePrismRuns_Filters(t, pool) })
	t.Run("tenant isolation", func(t *testing.T) { testHandlePrismRuns_TenantIsolation(t, pool) })
	t.Run("export spans the page cap", func(t *testing.T) { testHandlePrismRuns_ExportSpansThePageCap(t, pool) })
	t.Run("export at exact page multiple", func(t *testing.T) { testHandlePrismRuns_ExportAtExactPageMultiple(t, pool) })
	t.Run("export honours request", func(t *testing.T) { testHandlePrismRuns_ExportHonoursRequest(t, pool) })
	t.Run("no analysis banner", func(t *testing.T) { testHandlePrismRuns_NoAnalysisBanner(t, pool) })
	t.Run("escapes row values", func(t *testing.T) { testHandlePrismRuns_EscapesRowValues(t, pool) })
	t.Run("absurd page", func(t *testing.T) { testHandlePrismRuns_AbsurdPage(t, pool) })
}

// TestHandlePrismRuns_ExportFailureBodyIsNotCSV pins the boundary between the two
// ways the export reports failure. csv.Writer buffers, so when the very first
// page fails nothing has reached the client and the status is still ours to
// choose — but only if the buffered header is discarded rather than flushed on
// the way out. Flushing it appends a CSV header row to the plaintext 500.
//
// This test owns its pool because it closes it to provoke the failure.
func TestHandlePrismRuns_ExportFailureBodyIsNotCSV(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	m, tenantUUID := newPrismRunsModuleOn(t, pool, true)
	seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID: "wf-broken", childRunID: uuid.NewString(), hostnames: []string{"node-01"},
	})
	pool.Close()

	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}})
	req := httptest.NewRequest(http.MethodGet, prismRunsBasePath+"?format=csv", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	m.handlePrismRuns(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), prismRunsCSVHeaders[0]) {
		t.Errorf("500 body carries the CSV header, so a browser saves the error as a spreadsheet:\n%s", rec.Body.String())
	}
}

// testHandlePrismRuns_AbsurdPage covers an unbounded page number. The page
// becomes (page-1)*pageSize as the OFFSET and nothing upstream bounds it, so
// without a ceiling a large enough value overflows int64 and Postgres rejects
// the negative result — a silly URL answered with a 500 rather than an empty
// table.
func testHandlePrismRuns_AbsurdPage(t *testing.T, pool *pgxpool.Pool) {
	m, tenantUUID := newPrismRunsModuleOn(t, pool, true)
	seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID: "wf-absurd", childRunID: uuid.NewString(), hostnames: []string{"node-01"},
	})

	// prismRunsPage fails the test on any non-200.
	// Chosen so (page-1)*defaultPageSize exceeds MaxInt64 and wraps negative;
	// MaxInt64 itself does not, so it would pass with or without the ceiling.
	body := prismRunsPage(t, m, tenantUUID, "?page=368934881474191034")
	if strings.Contains(body, "wf-absurd") {
		t.Error("a page past the end rendered a row")
	}
}

// TestPrismRunsPageSizesFitTheStoreCap pins the two numbers together. The table
// framework derives TotalPages from the size the user PICKED, not the size the
// store served, so offering a size above the cap makes the trimmed rows
// unreachable and hides the pagination control that would reveal it.
func TestPrismRunsPageSizesFitTheStoreCap(t *testing.T) {
	for _, size := range prismRunsPageSizes {
		if size > prismTraceMaxPageSize {
			t.Errorf("footer offers page size %d above the store cap %d; rows past the cap would silently vanish",
				size, prismTraceMaxPageSize)
		}
	}
}

type prismTimelineDotCase struct {
	name         string
	row          PrismTraceRow
	wantStatuses [5]string
	wantTitles   []string // substrings, one per dot; empty entry skips the check
}

// Shared so the legend test exercises the same branches this one asserts on.
func prismTimelineDotCases() []prismTimelineDotCase {
	str := func(s string) *string { return &s }

	return []prismTimelineDotCase{
		{
			name: "clean agent-decided run",
			row: PrismTraceRow{
				FailureCount: 8, RegexCount: 5, AgentCount: 3, AgentErrorCount: 0,
				AnalysisStatus: str(runAnalysisStatusCompleted), Recommendation: str(RunRecommendationHold),
				AgentDecided: true,
			},
			wantStatuses: [5]string{"finished", "finished", "finished", "finished", "finished"},
			wantTitles:   []string{"8 failures", "5 of 8 matched", "3 classified", "clean", "agent-decided"},
		},
		{
			name: "zero-failure short-circuit decided by rule",
			row: PrismTraceRow{
				AnalysisStatus: str(runAnalysisStatusCompleted), Recommendation: str(RunRecommendationRetest),
				AgentDecided: false,
			},
			wantStatuses: [5]string{"ignored", "ignored", "ignored", "ignored", "finished"},
			wantTitles:   []string{"no failures", "nothing to match", "nothing to classify", "skipped", "rule"},
		},
		{
			name: "agent fan-out partially errored",
			row: PrismTraceRow{
				FailureCount: 4, RegexCount: 1, AgentCount: 2, AgentErrorCount: 1,
				AnalysisStatus: str(runAnalysisStatusCompleted), Recommendation: str(RunRecommendationHold),
				AgentDecided: true,
			},
			wantStatuses: [5]string{"finished", "finished", "failed", "finished", "finished"},
			wantTitles:   []string{"", "", "1 errored", "clean", ""},
		},
		{
			name: "agent fan-out errored on every failure",
			row: PrismTraceRow{
				FailureCount: 5, RegexCount: 0, AgentCount: 0, AgentErrorCount: 5,
				AnalysisStatus: str(runAnalysisStatusCompleted), Recommendation: str(RunRecommendationHold),
				AgentDecided: true,
			},
			wantStatuses: [5]string{"finished", "finished", "failed", "finished", "finished"},
			wantTitles:   []string{"5 failures", "0 of 5 matched", "5 errored", "clean", "agent-decided"},
		},
		{
			// The fan-out classifies some failures then runs out of budget, so both
			// counts are non-zero. Amber, and the tooltip carries both numbers:
			// reporting only the classified count would hide that two failures
			// were never looked at.
			name: "agent fan-out classified some before the budget ran out",
			row: PrismTraceRow{
				FailureCount: 5, RegexCount: 1, AgentCount: 2, BudgetExhaustedCount: 2,
				AnalysisStatus: str(runAnalysisStatusCompleted), Recommendation: str(RunRecommendationHold),
				AgentDecided: true,
			},
			wantStatuses: [5]string{"finished", "finished", "warning", "finished", "finished"},
			wantTitles:   []string{"", "", "2 classified, 2 skipped on budget", "", "agent-decided"},
		},
		{
			name: "agent fan-out skipped for budget",
			row: PrismTraceRow{
				FailureCount: 4, RegexCount: 1, AgentCount: 0, BudgetExhaustedCount: 3,
				AnalysisStatus: str(runAnalysisStatusCompleted), Recommendation: str(RunRecommendationRetest),
			},
			wantStatuses: [5]string{"finished", "finished", "ignored", "finished", "finished"},
			wantTitles:   []string{"", "", "3 skipped on budget", "", "rule"},
		},
		{
			name: "regex claimed every failure so no fan-out was needed",
			row: PrismTraceRow{
				FailureCount: 3, RegexCount: 3, AgentCount: 0,
				AnalysisStatus: str(runAnalysisStatusCompleted), Recommendation: str(RunRecommendationRetest),
			},
			wantStatuses: [5]string{"finished", "finished", "ignored", "finished", "finished"},
			wantTitles:   []string{"", "3 of 3 matched", "not needed", "", ""},
		},
		{
			name: "analysis itself failed",
			row: PrismTraceRow{
				FailureCount: 2, RegexCount: 0, AgentCount: 0, AgentErrorCount: 0,
				AnalysisStatus: str(runAnalysisStatusFailed),
			},
			wantStatuses: [5]string{"finished", "finished", "ignored", "failed", "ignored"},
			wantTitles:   []string{"", "0 of 2 matched", "not classified", "analysis failed", "no verdict"},
		},
		{
			name: "agent fan-out returned unclassifiable",
			row: PrismTraceRow{
				FailureCount: 5, RegexCount: 0, AgentCount: 0, UnclassifiableCount: 5,
				AnalysisStatus: str(runAnalysisStatusCompleted), Recommendation: str(RunRecommendationRetest),
			},
			wantStatuses: [5]string{"finished", "finished", "warning", "finished", "finished"},
			wantTitles:   []string{"", "0 of 5 matched", "5 unclassifiable", "", "by rule"},
		},
		{
			name: "agent fan-out partially unclassifiable",
			row: PrismTraceRow{
				FailureCount: 5, RegexCount: 0, AgentCount: 3, UnclassifiableCount: 2,
				AnalysisStatus: str(runAnalysisStatusCompleted), Recommendation: str(RunRecommendationHold),
				AgentDecided: true,
			},
			wantStatuses: [5]string{"finished", "finished", "warning", "finished", "finished"},
			wantTitles:   []string{"", "", "3 classified, 2 unclassifiable", "", "agent-decided"},
		},
		{
			name: "no analysis row at all",
			row: PrismTraceRow{
				FailureCount: 3, RegexCount: 3, AgentCount: 0, AgentErrorCount: 0,
			},
			wantStatuses: [5]string{"finished", "finished", "ignored", "ignored", "ignored"},
			wantTitles:   []string{"", "", "", "no analysis", "no verdict"},
		},
		{
			name: "fan-out errored with no analysis row",
			row: PrismTraceRow{
				FailureCount: 3, RegexCount: 0, AgentCount: 0, AgentErrorCount: 3,
			},
			wantStatuses: [5]string{"finished", "finished", "failed", "ignored", "ignored"},
			wantTitles:   []string{"", "", "3 errored", "no analysis", ""},
		},
		{
			name: "analysis still running",
			row: PrismTraceRow{
				FailureCount: 3, RegexCount: 1, AgentCount: 1, AgentErrorCount: 0,
				AnalysisStatus: str(runAnalysisStatusRunning),
			},
			wantStatuses: [5]string{"finished", "finished", "finished", "running", "ignored"},
		},
		{
			name: "classified beside rows without a settled category",
			row: PrismTraceRow{
				FailureCount: 3, AgentCount: 2, UnsettledCount: 1,
				AnalysisStatus: str(runAnalysisStatusCompleted),
				Recommendation: str(RunRecommendationHold),
			},
			wantStatuses: [5]string{"finished", "finished", "warning", "finished", "finished"},
			wantTitles:   []string{"", "", "2 classified, 1 without a category", "", ""},
		},
		{
			name: "budget skips beside rows without a settled category",
			row: PrismTraceRow{
				FailureCount: 2, BudgetExhaustedCount: 1, UnsettledCount: 1,
				AnalysisStatus: str(runAnalysisStatusCompleted),
				Recommendation: str(RunRecommendationHold),
			},
			wantStatuses: [5]string{"finished", "finished", "warning", "finished", "finished"},
			wantTitles:   []string{"", "", "1 skipped on budget, 1 without a category", "", ""},
		},
		{
			name: "fan-out rows without a settled category",
			row: PrismTraceRow{
				FailureCount: 3, RegexCount: 1, UnsettledCount: 2,
			},
			wantStatuses: [5]string{"finished", "finished", "ignored", "ignored", "ignored"},
			wantTitles:   []string{"", "", "not classified, 2 without a category", "no analysis", "no verdict"},
		},
		{
			name: "analysis queued",
			row: PrismTraceRow{
				FailureCount: 3, RegexCount: 1, AgentCount: 2,
				AnalysisStatus: str(runAnalysisStatusPending),
			},
			wantStatuses: [5]string{"finished", "finished", "finished", "running", "ignored"},
			wantTitles:   []string{"", "", "", "queued", "no verdict"},
		},
		{
			// Unreachable from the DB (schema/161 stores empties as NULL);
			// pinned so the dot can never disagree with the pill's guard.
			name: "empty-string recommendation reads as no verdict",
			row: PrismTraceRow{
				FailureCount: 1, RegexCount: 1,
				AnalysisStatus: str(runAnalysisStatusCompleted),
				Recommendation: str(""),
			},
			wantStatuses: [5]string{"finished", "finished", "ignored", "finished", "ignored"},
			wantTitles:   []string{"", "", "", "", "no verdict"},
		},
		{
			name: "running with fan-out errors",
			row: PrismTraceRow{
				FailureCount: 3, RegexCount: 1, AgentCount: 1, AgentErrorCount: 1,
				AnalysisStatus: str(runAnalysisStatusRunning),
			},
			wantStatuses: [5]string{"finished", "finished", "failed", "running", "ignored"},
			wantTitles:   []string{"", "", "1 errored", "in progress", ""},
		},
	}
}

func TestPrismTimelineDots(t *testing.T) {
	for _, tt := range prismTimelineDotCases() {
		t.Run(tt.name, func(t *testing.T) {
			dots := prismTimelineDots(&tt.row)
			for i, want := range tt.wantStatuses {
				if dots[i].Status != want {
					t.Errorf("dot %d status = %q, want %q", i, dots[i].Status, want)
				}
			}
			for i, want := range tt.wantTitles {
				if want == "" {
					continue
				}
				if !strings.Contains(dots[i].Title, want) {
					t.Errorf("dot %d title = %q, want it to contain %q", i, dots[i].Title, want)
				}
			}
		})
	}
}

// The legend is the only place a reader learns what a colour means, so a status
// the strip can render but the legend omits is an unreadable dot. Asserts the
// mapping rather than the prose, so rewording a meaning stays free.
func TestPrismTimelineLegendCoversEveryRenderedStatus(t *testing.T) {
	documented := make(map[string]string, len(prismTimelineLegend))
	for _, item := range prismTimelineLegend {
		if item.Meaning == "" {
			t.Errorf("legend entry for %q has no meaning text", item.Status)
		}
		if prior, dup := documented[item.Status]; dup {
			t.Errorf("legend lists %q twice (%q, then %q)", item.Status, prior, item.Meaning)
		}
		documented[item.Status] = item.Meaning
	}

	// Drive the real dot logic across every branch rather than listing the
	// constants, so a new case that invents a status is caught too.
	rendered := make(map[string]string)
	for _, tt := range prismTimelineDotCases() {
		for i, dot := range prismTimelineDots(&tt.row) {
			if _, ok := rendered[dot.Status]; !ok {
				rendered[dot.Status] = fmt.Sprintf("%q (dot %d of case %q)", dot.Title, i, tt.name)
			}
		}
	}

	for status, example := range rendered {
		if _, ok := documented[status]; !ok {
			t.Errorf("timeline renders status %q but the legend does not explain it; first seen as %s",
				status, example)
		}
	}
	for status := range documented {
		if _, ok := rendered[status]; !ok {
			t.Errorf("legend explains status %q that no timeline branch produces; drop it or add the case",
				status)
		}
	}
}

// The column config is asserted directly because the table keeps its options
// private: Summary leads and links to the detail route, Run ID stays visible
// and copyable but links nowhere.
func TestPrismRunsIdentityColumns(t *testing.T) {
	cols := prismRunsColumns()
	if cols[0].ID != ColPrismSummary {
		t.Errorf("first column = %q, want the Summary identity column to lead", cols[0].ID)
	}

	var summaryFound, runIDFound bool
	for _, c := range cols {
		switch c.ID {
		case ColPrismSummary:
			summaryFound = true
			if c.HiddenByDefault {
				t.Error("Summary column is hidden by default, want it visible — it is the row's identity")
			}
			if !c.ShowCopyButtonWithFullContentTooltip {
				t.Error("Summary column has no copy button")
			}
			if c.CopyValue == nil {
				t.Fatal("Summary column has no CopyValue; the cell value is an int64, so the framework would copy nothing")
			}
			if got := c.CopyValue(int64(42)); got != "42" {
				t.Errorf("Summary CopyValue(42) = %q, want the bare integer", got)
			}
			if got := c.CopyValue("not an id"); got != "" {
				t.Errorf("Summary CopyValue on a non-int = %q, want empty", got)
			}
			if c.Href == nil {
				t.Fatal("Summary column has no Href; it must link to the detail route")
			}
			if got, want := c.Href(map[string]any{ColPrismSummary: int64(42)}), prismRunsBasePath+"/42"; got != want {
				t.Errorf("Summary Href = %q, want %q", got, want)
			}
			if got := c.Href(map[string]any{ColPrismSummary: int64(0)}); got != "" {
				t.Errorf("Summary Href for a zero id = %q, want empty", got)
			}
			if got := c.Href("not a row map"); got != "" {
				t.Errorf("Summary Href for a non-map row = %q, want empty", got)
			}
		case ColPrismRunID:
			runIDFound = true
			if c.HiddenByDefault {
				t.Error("Run ID column is hidden by default, want it visible alongside Summary")
			}
			if !c.ShowCopyButtonWithFullContentTooltip {
				t.Error("Run ID column lost its copy button; the UUID's remaining use is manual DB lookup")
			}
			if c.Href != nil {
				t.Error("Run ID column has an Href; the detail route is keyed by summary id, not run id")
			}
		}
	}
	if !summaryFound {
		t.Fatalf("Summary column %q missing from prismRunsColumns()", ColPrismSummary)
	}
	if !runIDFound {
		t.Fatalf("Run ID column %q missing from prismRunsColumns()", ColPrismRunID)
	}
}

func TestPrismTimelineColumnIsDisplayOnly(t *testing.T) {
	// The column config itself, not just the store allowlist: a Sortable or
	// Filterable Timeline renders a control the store then ignores, because
	// prismTraceSortColumns has no entry for it — a dead affordance.
	var found bool
	for _, c := range prismRunsColumns() {
		if c.ID != ColPrismTimeline {
			continue
		}
		found = true
		if c.Sortable {
			t.Error("Timeline column is Sortable; the store's allowlist ignores it, so the header would offer a sort that does nothing")
		}
		if c.Filterable {
			t.Error("Timeline column is Filterable; the provider passes no timeline filter, so the chip would do nothing")
		}
		if c.CopyValue != nil {
			t.Error("Timeline column sets CopyValue, which would put it into the CSV export")
		}
	}
	if !found {
		t.Fatalf("Timeline column %q missing from prismRunsColumns()", ColPrismTimeline)
	}

	if _, ok := prismTraceSortColumns[ColPrismTimeline]; ok {
		t.Error("Timeline column is in the store's sort allowlist, want display-only")
	}
	for _, h := range prismRunsCSVHeaders {
		if h == "Timeline" {
			t.Error("Timeline column appears in CSV headers, want display-only")
		}
	}
}

// A static <nve-tooltip> is not enough: useSharedTooltip installs the
// pointerenter delegation, and it returns early when the id already exists, so
// declaring one by hand leaves every dot silent on hover.
func TestPrismTimelineTooltipIsRegistered(t *testing.T) {
	page, err := templateFS.ReadFile("templates/screen_test_prism_runs.html")
	if err != nil {
		t.Fatalf("read page template: %v", err)
	}
	tpl := string(page)

	registration := "useSharedTooltip({ id: '" + prismTimelineTooltipID + "' })"
	if !strings.Contains(tpl, registration) {
		// Fatal, not Error: the showOnlyWhenTruncated check below slices from
		// strings.Index, which returns -1 when the call is absent and would panic
		// the whole package rather than report this message.
		t.Fatalf("template does not call %s; the stage dots have no hover handler", registration)
	}
	if strings.Contains(tpl, `<nve-tooltip id="`+prismTimelineTooltipID+`"`) {
		t.Error("template declares the shared tooltip statically, which makes useSharedTooltip bail out and kills every dot tooltip")
	}
	// showOnlyWhenTruncated compares scrollWidth to clientWidth, which never
	// differ for a dot, so the tooltip would never open. Checked across the whole
	// registration call rather than a fixed key order.
	call := tpl[strings.Index(tpl, "useSharedTooltip("):]
	if end := strings.Index(call, ")"); end >= 0 {
		if strings.Contains(call[:end], "showOnlyWhenTruncated") {
			t.Error("timeline tooltip registered with showOnlyWhenTruncated; a dot is never truncated so it would never show")
		}
	}

	// The table renders DisplayHeader() into the hide-columns menu as well as the
	// header row, so a legend built into HeaderHTML would ship duplicate ids.
	if !strings.Contains(tpl, "{{.Legend}}") {
		t.Error("page template does not render {{.Legend}}; the legend must not live in HeaderHTML")
	}

	// The CSS keys on the column class, not the column id, because "timeline" is
	// also a column id on other tables.
	if !strings.Contains(tpl, "."+prismTimelineColClass+" > div") {
		t.Errorf("template does not target .%s; CSS anchored on a non-unique column id leaks across tables", prismTimelineColClass)
	}
}
