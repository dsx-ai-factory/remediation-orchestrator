// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

func detailWith(status, recommendation, summaryText, statusReason *string, failedTests int32) *PrismTraceDetail {
	d := &PrismTraceDetail{SummaryText: summaryText, StatusReason: statusReason}
	d.AnalysisStatus = status
	d.Recommendation = recommendation
	d.FailedTests = failedTests
	return d
}

func TestPrismStatedBasis(t *testing.T) {
	suppressedPassing := detailWith(nil, nil, nil, nil, 0)
	suppressedPassing.OverallPassed = true
	overriddenPassing := detailWith(nil, nil, nil, nil, 0)
	overriddenPassing.OverallPassed = true
	overriddenPassing.Overridden = true

	cases := []struct {
		name       string
		detail     *PrismTraceDetail
		wantLabel  string
		wantText   string
		wantMuted  bool
		wantQuoted bool
	}{
		{
			"agent basis", detailWith(ptr(runAnalysisStatusCompleted), ptr(RunRecommendationRetest), ptr("only infra failures, retest"), nil, 2),
			"stated basis", "only infra failures, retest", false, true,
		},
		{
			"failed analysis", detailWith(ptr(runAnalysisStatusFailed), nil, nil, ptr("dispatch recommendation script failed: row not found"), 1),
			"failure reason", "dispatch recommendation script failed: row not found", true, false,
		},
		{
			"rule-decided", detailWith(ptr(runAnalysisStatusCompleted), ptr(RunRecommendationRetest), nil, nil, 0),
			"stated basis", "— none: written by rule (no failures to analyze), not by the agent", true, false,
		},
		{
			"no analysis row", detailWith(nil, nil, nil, nil, 1),
			"stated basis", "— no analysis row", true, false,
		},
		{
			"suppressed passing run", suppressedPassing,
			"stated basis", "— no analysis: the run passed", true, false,
		},
		{
			"reason with a verdict yields to the verdict note", detailWith(ptr(runAnalysisStatusCompleted), ptr(RunRecommendationHold), nil, ptr("regex disabled — no failures classified"), 3),
			"stated basis", "—", true, false,
		},
		{
			"completed without a verdict keeps the reason", detailWith(ptr(runAnalysisStatusCompleted), nil, nil, ptr("nothing to analyze — no failure details were recorded for the non-passing tests"), 2),
			"reason", "nothing to analyze — no failure details were recorded for the non-passing tests", true, false,
		},
		{
			"overridden passing run without analysis", overriddenPassing,
			"stated basis", "— no analysis row", true, false,
		},
		{
			"iteration cap keeps the agent basis", detailWith(ptr(runAnalysisStatusCompleted), ptr(RunRecommendationHold), ptr("partial classification, holding"), ptr("agent reached max iterations without a confident recommendation"), 2),
			"stated basis", "partial classification, holding", false, true,
		},
		{
			"completed without recommendation", detailWith(ptr(runAnalysisStatusCompleted), nil, nil, nil, 0),
			"stated basis", "—", true, false,
		},
		{
			"failed analysis never quotes leftover prose", detailWith(ptr(runAnalysisStatusFailed), nil, ptr("partial classification, holding"), nil, 2),
			"stated basis", "—", true, false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := prismStatedBasis(tc.detail)
			if got.Label != tc.wantLabel || got.Text != tc.wantText || got.Muted != tc.wantMuted || got.Quoted != tc.wantQuoted {
				t.Errorf("prismStatedBasis() = %+v, want {%s %s muted:%v quoted:%v}", got, tc.wantLabel, tc.wantText, tc.wantMuted, tc.wantQuoted)
			}
		})
	}
}

func TestPrismDetailPill(t *testing.T) {
	cases := []struct {
		name   string
		detail *PrismTraceDetail
		want   string // substring of the rendered component
	}{
		{"recommendation", detailWith(ptr(runAnalysisStatusCompleted), ptr(RunRecommendationEscalateHardware), nil, nil, 1), RunRecommendationEscalateHardware},
		{"not analyzed", detailWith(nil, nil, nil, nil, 1), prismNotAnalyzed},
		{"no verdict", detailWith(ptr(runAnalysisStatusFailed), nil, nil, ptr("boom"), 1), "NO VERDICT"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(prismDetailPill(tc.detail)); !strings.Contains(got, tc.want) {
				t.Errorf("prismDetailPill() = %s, want it to contain %q", got, tc.want)
			}
		})
	}
}

func TestPrismVerdictNote(t *testing.T) {
	suppressedPassing := detailWith(nil, nil, nil, nil, 0)
	suppressedPassing.OverallPassed = true
	overriddenPassing := detailWith(nil, nil, nil, nil, 0)
	overriddenPassing.OverallPassed = true
	overriddenPassing.Overridden = true

	cases := []struct {
		name   string
		detail *PrismTraceDetail
		want   string
	}{
		{"agent-decided", detailWith(ptr(runAnalysisStatusCompleted), ptr(RunRecommendationRetest), ptr("basis"), nil, 2), ""},
		{"suppressed passing run", suppressedPassing, "runs that pass are not analyzed"},
		{"overridden passing run without analysis", overriddenPassing, "no verdict recorded"},
		{
			"verdict-owning reason without an agent basis",
			detailWith(ptr(runAnalysisStatusCompleted), ptr(RunRecommendationHold), nil, ptr("regex disabled — no failures classified"), 3),
			"regex disabled — no failures classified",
		},
		{
			"iteration cap fallback",
			detailWith(ptr(runAnalysisStatusCompleted), ptr(RunRecommendationHold), ptr("partial classification, holding"), ptr("agent reached max iterations without a confident recommendation"), 2),
			"agent reached max iterations without a confident recommendation",
		},
		{"rule-decided", detailWith(ptr(runAnalysisStatusCompleted), ptr(RunRecommendationRetest), nil, nil, 0), "written by rule, no agent"},
		{"failed", detailWith(ptr(runAnalysisStatusFailed), nil, nil, ptr("boom"), 1), "no verdict recorded — analysis failed"},
		{"not analyzed", detailWith(nil, nil, nil, nil, 1), "no verdict recorded"},
		{"pending", detailWith(ptr(runAnalysisStatusPending), nil, nil, nil, 1), "no verdict yet — the analysis is still running"},
		{"running", detailWith(ptr(runAnalysisStatusRunning), nil, nil, nil, 1), "no verdict yet — the analysis is still running"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := prismVerdictNote(tc.detail); got != tc.want {
				t.Errorf("prismVerdictNote() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHandlePrismRunDetail(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	m, tenantUUID := newPrismRunsModuleOn(t, pool, true)

	summaryID := seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID: "wf-detail-page", childRunID: "child-detail-page",
		hostnames: []string{"host-a", "host-b"}, testType: results.TestTypeWLST,
		totalTests: 3, failedTest: 2,
		status: runAnalysisStatusCompleted, recommendation: RunRecommendationRetest,
		summaryText:          "only infra failures, retest",
		classificationStates: []string{results.ClassificationStateRegexMatched, "", results.ClassificationStateAgentClassified},
	})

	// A node row and a correction let the cards render the node fact and badge.
	var resultID, firstFailureID int64
	if err := pool.QueryRow(t.Context(), `
		SELECT f.result_id, MIN(f.id) FROM screentest_test_failures f
		JOIN screentest_run_results r ON r.id = f.result_id
		WHERE r.summary_id = $1 GROUP BY f.result_id`, summaryID).Scan(&resultID, &firstFailureID); err != nil {
		t.Fatalf("look up seeded failures: %v", err)
	}
	linkResultNode(t, pool, tenantUUID, resultID, "node-01")
	seedCorrectionForTenant(t, pool, tenantUUID, firstFailureID, "NETWORK")
	// Fill the fields the seed helpers leave NULL so the quoted and unquoted
	// evidence template branches both render under test: the corrected regex
	// card gets a machine reason and an original category (unquoted fork), the
	// agent card gets a description (quoted collapsed line).
	for _, q := range []string{
		`UPDATE screentest_test_failures SET normalized_reason = 'segfault in harness'
		   WHERE id = ` + fmt.Sprint(firstFailureID),
		`UPDATE screentest_classification_corrections SET original_category = 'SOFTWARE'
		   WHERE failure_id = ` + fmt.Sprint(firstFailureID),
		`UPDATE screentest_failure_classifications SET description = 'The driver crashed during initialization.'
		   WHERE state = 'agent_classified'
		     AND failure_id IN (SELECT id FROM screentest_test_failures WHERE result_id = ` + fmt.Sprint(resultID) + `)`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatalf("backfill evidence fields: %v", err)
		}
	}
	// A peer that passed took part in the result but not in the failure; the
	// page must scope "each failure affects" to the failing node alone.
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO screentest_run_results_nodes (tenant_uuid, result_id, hostname, host_status)
		VALUES ($1, $2, 'node-99', 'PASSED')`, tenantUUID, resultID); err != nil {
		t.Fatalf("seed passed peer: %v", err)
	}

	t.Run("renders header and verdict", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/screen-test/prism-runs/%d", summaryID), nil)
		req = req.WithContext(ctxForTenant(t, tenantUUID))
		req.SetPathValue("summaryID", fmt.Sprint(summaryID))
		rec := httptest.NewRecorder()
		m.handlePrismRunDetail(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{
			"PRISM recommendation", "wf-detail-page", "parent-child-detail-page",
			"test.star", "only infra failures, retest", "WLST (workload)", "Analyzed",
			"Started", "Completed",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("body missing %q", want)
			}
		}
		if !strings.Contains(body, `href="/screen-test/report/wf-detail-page"`) {
			t.Error("workflow id does not link to the report page")
		}
		// Round-trip the seeded bounds through the same pool so the assertion
		// matches whatever timezone representation the driver scanned.
		var startedAt, completedAt time.Time
		if err := pool.QueryRow(t.Context(), `
			SELECT started_at, completed_at FROM screentest_runs
			WHERE run_id = 'parent-child-detail-page' AND tenant_uuid = $1`, tenantUUID).Scan(&startedAt, &completedAt); err != nil {
			t.Fatalf("read back workflow bounds: %v", err)
		}
		for _, want := range []string{string(htmlutil.RenderTime(startedAt)), string(htmlutil.RenderTime(completedAt))} {
			if !strings.Contains(body, want) {
				t.Errorf("body missing workflow bound %q", want)
			}
		}
	})

	t.Run("temporal button rendered with a base URL", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/screen-test/prism-runs/%d", summaryID), nil)
		ctx := rbac.ContextWithScopeChecker(ctxForTenant(t, tenantUUID), func(_ context.Context, scope string) bool {
			return scope == rbac.ScopeSiteAdmin
		})
		req = req.WithContext(ctx)
		req.SetPathValue("summaryID", fmt.Sprint(summaryID))
		rec := httptest.NewRecorder()
		m.handlePrismRunDetail(rec, req)
		if !strings.Contains(rec.Body.String(), "<temporal-button") {
			t.Error("temporal-button missing though the module has a Temporal base URL")
		}
		// Without these the component's Grafana link falls back to a 7-day window.
		for _, want := range []string{`start-time="`, `end-time="`} {
			if !strings.Contains(rec.Body.String(), want) {
				t.Errorf("temporal-button missing %s despite seeded workflow bounds", want)
			}
		}
	})

	t.Run("temporal button hidden without a base URL", func(t *testing.T) {
		bare, _ := newPrismRunsModuleOn(t, pool, true)
		bare.temporalUIBaseURL = ""
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/screen-test/prism-runs/%d", summaryID), nil)
		ctx := rbac.ContextWithScopeChecker(ctxForTenant(t, tenantUUID), func(_ context.Context, scope string) bool {
			return scope == rbac.ScopeSiteAdmin
		})
		req = req.WithContext(ctx)
		req.SetPathValue("summaryID", fmt.Sprint(summaryID))
		rec := httptest.NewRecorder()
		bare.handlePrismRunDetail(rec, req)
		if strings.Contains(rec.Body.String(), "<temporal-button") {
			t.Error("temporal-button rendered though no Temporal base URL is configured")
		}
	})

	t.Run("renders rail and failure cards", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/screen-test/prism-runs/%d", summaryID), nil)
		req = req.WithContext(ctxForTenant(t, tenantUUID))
		req.SetPathValue("summaryID", fmt.Sprint(summaryID))
		rec := httptest.NewRecorder()
		m.handlePrismRunDetail(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{
			// rail
			"PARSE", "REGEX", "AGENT FAN-OUT", "DELIBERATION", "VERDICT",
			"failed tests", "each failure affects",
			// stage metas from the seeded states
			"1 of", "matched",
			// the PASSED peer on the result must not widen the failure's scope
			"only the node that ran the test: node-01",
			// cards
			`id="failure-`, // anchor id prefix
			"<nve-accordion",
			"no row in screentest_failure_classifications", // the seeded no-row failure
			"CORRECTED", // the seeded correction
			// agent prose renders quoted, machine text bare
			"&ldquo;The driver crashed during initialization.&rdquo;",
			"regex matched SOFTWARE",
			"segfault in harness",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("body missing %q", want)
			}
		}
		if strings.Contains(body, "&ldquo;segfault in harness") {
			t.Error("machine-written reason rendered in quotes")
		}
		if strings.Contains(body, prismGroupAffects(results.TestTypeWLST)) {
			t.Error("affects copy counted the PASSED peer")
		}
		// The built-in icon button is the accordion's only tab stop; overriding
		// its slot removes keyboard access.
		if strings.Contains(body, `slot="icon-button"`) {
			t.Error("accordion icon-button slot overridden")
		}
	})

	t.Run("an agreement badges AGREED, not CORRECTED", func(t *testing.T) {
		// The seeded correction is an overrule (NETWORK over software). Make it an
		// agreement and the badge must follow — on the card and on the group header,
		// which derives from its sub-cards. Asserting CORRECTED is gone as well as
		// AGREED present is what catches an inverted or misspelled template branch.
		if _, err := pool.Exec(t.Context(),
			`UPDATE screentest_classification_corrections SET original_category = 'NETWORK'
			   WHERE failure_id = $1`, firstFailureID); err != nil {
			t.Fatalf("make the seeded correction an agreement: %v", err)
		}
		t.Cleanup(func() {
			if _, err := pool.Exec(context.WithoutCancel(t.Context()),
				`UPDATE screentest_classification_corrections SET original_category = 'SOFTWARE'
				   WHERE failure_id = $1`, firstFailureID); err != nil {
				t.Fatalf("restore the seeded overrule: %v", err)
			}
		})

		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/screen-test/prism-runs/%d", summaryID), nil)
		req = req.WithContext(ctxForTenant(t, tenantUUID))
		req.SetPathValue("summaryID", fmt.Sprint(summaryID))
		rec := httptest.NewRecorder()
		m.handlePrismRunDetail(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "AGREED") {
			t.Error("body has no AGREED badge though the only correction is an agreement")
		}
		if strings.Contains(body, "CORRECTED") {
			t.Error("body still badges CORRECTED though the only correction is an agreement")
		}
		if !strings.Contains(body, `status="success"`) {
			t.Error("the AGREED badge does not carry success colour")
		}
		// The tail the movement guard drops, and the rationale that must stay on
		// the title line rather than move into the fork.
		if strings.Contains(body, "was NETWORK") {
			t.Error("an agreement still renders a was-clause")
		}
		if strings.Contains(body, "regex matched NETWORK") {
			t.Error("an agreement moved the classifier rationale into the fork")
		}
	})

	t.Run("a correction with no original category badges neither way", func(t *testing.T) {
		// original_category is what the operator was shown. Without it the row
		// supports no claim about the classifier, so CORRECTED would assert a
		// disagreement and AGREED would assert the opposite.
		if _, err := pool.Exec(t.Context(),
			`UPDATE screentest_classification_corrections SET original_category = NULL
			   WHERE failure_id = $1`, firstFailureID); err != nil {
			t.Fatalf("clear the seeded original category: %v", err)
		}
		t.Cleanup(func() {
			if _, err := pool.Exec(context.WithoutCancel(t.Context()),
				`UPDATE screentest_classification_corrections SET original_category = 'SOFTWARE'
				   WHERE failure_id = $1`, firstFailureID); err != nil {
				t.Fatalf("restore the seeded overrule: %v", err)
			}
		})

		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/screen-test/prism-runs/%d", summaryID), nil)
		req = req.WithContext(ctxForTenant(t, tenantUUID))
		req.SetPathValue("summaryID", fmt.Sprint(summaryID))
		rec := httptest.NewRecorder()
		m.handlePrismRunDetail(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "RECORDED") {
			t.Error("body has no RECORDED badge though the correction cannot be paired")
		}
		if strings.Contains(body, "CORRECTED") {
			t.Error("body badges CORRECTED though no original category was recorded")
		}
		if strings.Contains(body, "AGREED") {
			t.Error("body badges AGREED though no original category was recorded")
		}
	})

	t.Run("renders zero-failure rail without accordions", func(t *testing.T) {
		zeroID := seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
			workflowID: "wf-zero-failures", childRunID: "child-zero-failures",
			hostnames: []string{"node-02"}, testType: results.TestTypeWLST,
			totalTests: 3, failedTest: 0,
			status: runAnalysisStatusCompleted, recommendation: RunRecommendationRetest,
		})
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/screen-test/prism-runs/%d", zeroID), nil)
		req = req.WithContext(ctxForTenant(t, tenantUUID))
		req.SetPathValue("summaryID", fmt.Sprint(zeroID))
		rec := httptest.NewRecorder()
		m.handlePrismRunDetail(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{"no failures", "nothing to match"} {
			if !strings.Contains(body, want) {
				t.Errorf("body missing %q", want)
			}
		}
		if strings.Contains(body, "<nve-accordion") {
			t.Error("zero-failure page must not render accordions")
		}
		// No agent is dispatched without failures; the stage meta says so.
		if strings.Contains(body, prismDelibNoRunFallback) {
			t.Error("zero-failure page must not render the agent run fallback")
		}
	})

	t.Run("errored tests render no deliberation fallback", func(t *testing.T) {
		// Errored tests record failed_tests > 0 with zero failure rows and no
		// agent dispatch; the gate keys on failure rows like the rail's meta.
		erroredID := seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
			workflowID: "wf-errored-tests", childRunID: "child-errored-tests",
			hostnames: []string{"node-03"}, testType: results.TestTypeWLST,
			totalTests: 3, failedTest: 2,
			status: runAnalysisStatusCompleted,
		})
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/screen-test/prism-runs/%d", erroredID), nil)
		req = req.WithContext(ctxForTenant(t, tenantUUID))
		req.SetPathValue("summaryID", fmt.Sprint(erroredID))
		rec := httptest.NewRecorder()
		m.handlePrismRunDetail(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if strings.Contains(rec.Body.String(), prismDelibNoRunFallback) {
			t.Error("errored-tests page must not render the agent run fallback")
		}
	})

	t.Run("renders not analyzed", func(t *testing.T) {
		notAnalyzedID := seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
			workflowID: "wf-not-analyzed", childRunID: "child-not-analyzed",
			hostnames: []string{"host-c"}, testType: results.TestTypeWLST,
			totalTests: 3, failedTest: 1,
			status: "",
		})
		// A workflow that never completed carries NULL bounds; the header must
		// fall back to em dashes instead of crashing or inventing times.
		if _, err := pool.Exec(t.Context(), `
			UPDATE screentest_runs SET started_at = NULL, completed_at = NULL
			WHERE run_id = 'parent-child-not-analyzed' AND tenant_uuid = $1`, tenantUUID); err != nil {
			t.Fatalf("null out workflow bounds: %v", err)
		}
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/screen-test/prism-runs/%d", notAnalyzedID), nil)
		req = req.WithContext(ctxForTenant(t, tenantUUID))
		req.SetPathValue("summaryID", fmt.Sprint(notAnalyzedID))
		rec := httptest.NewRecorder()
		m.handlePrismRunDetail(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{"NOT ANALYZED", "— no analysis row"} {
			if !strings.Contains(body, want) {
				t.Errorf("body missing %q", want)
			}
		}
		// Shared navigation has its own timestamps; only run details can establish
		// whether NULL workflow bounds rendered an invented time.
		_, content, found := strings.Cut(body, "<main ")
		if !found {
			t.Fatal("page has no run detail content")
		}
		content, _, found = strings.Cut(content, "</main>")
		if !found {
			t.Fatal("run detail content has no closing main tag")
		}
		if got := strings.Count(content, "<time-renderer"); got != 1 {
			t.Errorf("run details render %d timestamps, want 1 (tested-at only)", got)
		}
		content = strings.Join(strings.Fields(content), " ")
		for _, label := range []string{"Started", "Completed"} {
			want := `>` + label + `</div> <span nve-text="body muted">—</span>`
			if !strings.Contains(content, want) {
				t.Errorf("run details must render %s as an em dash for a NULL workflow bound", label)
			}
		}
	})

	t.Run("404 on unknown id", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/screen-test/prism-runs/999999", nil)
		req = req.WithContext(ctxForTenant(t, tenantUUID))
		req.SetPathValue("summaryID", "999999")
		rec := httptest.NewRecorder()
		m.handlePrismRunDetail(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("404 on malformed id", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/screen-test/prism-runs/abc", nil)
		req.SetPathValue("summaryID", "abc")
		rec := httptest.NewRecorder()
		m.handlePrismRunDetail(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

func TestPrismTestTypeLabel(t *testing.T) {
	cases := map[string]string{
		"SNST": "SNST (single-node)", "MNST": "MNST (multi-node)",
		"MRST": "MRST (multi-rack)", "WLST": "WLST (workload)", "OTHER": "OTHER",
	}
	for in, want := range cases {
		if got := prismTestTypeLabel(in); got != want {
			t.Errorf("prismTestTypeLabel(%q) = %q, want %q", in, got, want)
		}
	}
}
