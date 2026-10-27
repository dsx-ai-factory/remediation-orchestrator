// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// Subtests share one pool per dbtest-use-cached-template-and-shared-pool;
// each leaf subtest truncates before seeding for isolation.
func TestRunAnalysisStore(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewRunAnalysisStore(pool)

	// GetClassifiedFailures pins the JOIN + state-filter contract. The
	// store excludes regex_unmatched (pending-with-row, awaiting the agent
	// path) and agent_running (in-flight); every other classification
	// outcome surfaces so the PROMPT sees a complete picture.
	t.Run("GetClassifiedFailures", func(t *testing.T) {
		t.Run("an operator correction reaches the read, and a failure without one stays NULL", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, ids := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "corrected", errMsg: "e1", hostname: "node-1"},
				{state: results.ClassificationStateRegexMatched, testName: "untouched", errMsg: "e2", hostname: "node-2"},
			})
			store := NewFailureClassificationStore(pool)
			original := "network"
			if err := store.UpsertCorrections(t.Context(), []UpsertCorrectionArgs{{
				FailureID:        ids[0],
				OperatorCategory: ClassificationCategoryGPU,
				OriginalCategory: &original,
				CorrectedBy:      "alice",
				Source:           correctionSourceDirect,
			}}); err != nil {
				t.Fatalf("seed correction: %v", err)
			}

			got, err := NewRunAnalysisStore(pool).GetClassifiedFailures(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetClassifiedFailures: %v", err)
			}
			byID := map[int64]*ClassifiedFailure{}
			for _, c := range got {
				byID[c.FailureID] = c
			}
			// The exemption must not downgrade a failure a human already read
			// and classified, so the operator's category has to reach the agent.
			corrected := byID[ids[0]]
			if corrected == nil || corrected.OperatorCategory == nil {
				t.Fatalf("operator_category did not reach the read for the corrected failure: %+v", corrected)
			}
			if *corrected.OperatorCategory != ClassificationCategoryGPU {
				t.Errorf("operator_category = %q, want %q", *corrected.OperatorCategory, ClassificationCategoryGPU)
			}
			// The LEFT JOIN must not invent a category for everyone else, and
			// must not drop the row either.
			untouched := byID[ids[1]]
			if untouched == nil {
				t.Fatalf("the uncorrected failure fell out of the read; the join is not LEFT")
			}
			if untouched.OperatorCategory != nil {
				t.Errorf("operator_category = %q on an uncorrected failure, want NULL", *untouched.OperatorCategory)
			}
			// Not a fan-out guard: UNIQUE (tenant_uuid, failure_id) on the
			// corrections table makes a second row unconstructible, so this
			// count cannot go red on a GROUP BY mistake. It pins that adding
			// the join dropped no failure from the read.
			if len(got) != 2 {
				t.Errorf("len = %d, want 2; both seeded failures must survive the corrections join", len(got))
			}
		})

		t.Run("returns failures across all classified states, excludes regex_unmatched and agent_running", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t1", errMsg: "e1", hostname: "node-1"},
				{state: results.ClassificationStateAgentClassified, testName: "t2", errMsg: "e2", hostname: "node-2"},
				{state: results.ClassificationStateAgentErrored, testName: "t3", errMsg: "e3", hostname: "node-3"},
				{state: results.ClassificationStateAgentCapped, testName: "t4", errMsg: "e4", hostname: "node-4"},
				{state: results.ClassificationStateUnclassifiable, testName: "t5", errMsg: "e5", hostname: "node-5"},
				{state: results.ClassificationStateRegexUnmatched, testName: "t6", errMsg: "e6", hostname: "node-6"},
				{state: results.ClassificationStateAgentRunning, testName: "t7", errMsg: "e7", hostname: "node-7"},
			})
			got, err := store.GetClassifiedFailures(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetClassifiedFailures: %v", err)
			}
			// Five classified outcomes; two excluded (regex_unmatched is
			// pending-with-row, agent_running is in-flight).
			if len(got) != 5 {
				t.Fatalf("len: got %d, want 5 (states t1-t5; excluded t6/t7)", len(got))
			}
			// Spot-check the state distribution surfaced.
			states := map[string]int{}
			for _, c := range got {
				states[c.ClassificationState]++
			}
			for _, want := range []string{
				results.ClassificationStateRegexMatched,
				results.ClassificationStateAgentClassified,
				results.ClassificationStateAgentErrored,
				results.ClassificationStateAgentCapped,
				results.ClassificationStateUnclassifiable,
			} {
				if states[want] != 1 {
					t.Errorf("state %q: got %d rows, want 1", want, states[want])
				}
			}
			if states[results.ClassificationStateRegexUnmatched] != 0 {
				t.Errorf("regex_unmatched leaked into result")
			}
			if states[results.ClassificationStateAgentRunning] != 0 {
				t.Errorf("agent_running leaked into result")
			}
		})

		t.Run("excludes budget_exhausted (no category produced, like regex_unmatched)", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: "e1", hostname: "node-1"},
				{state: results.ClassificationStateBudgetExhausted, testName: "t2", errMsg: "e2", hostname: "node-2"},
			})
			got, err := store.GetClassifiedFailures(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetClassifiedFailures: %v", err)
			}
			if len(got) != 1 {
				t.Fatalf("len: got %d, want 1 (budget_exhausted excluded)", len(got))
			}
			if got[0].ClassificationState == results.ClassificationStateBudgetExhausted {
				t.Errorf("budget_exhausted leaked into result")
			}
		})

		t.Run("missing summary returns empty slice (no error)", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			got, err := store.GetClassifiedFailures(t.Context(), 99999)
			if err != nil {
				t.Fatalf("GetClassifiedFailures: %v", err)
			}
			if len(got) != 0 {
				t.Errorf("expected empty slice for missing summary, got %d", len(got))
			}
		})

		t.Run("summary with only pending failures returns empty slice", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: "", testName: "t1", errMsg: "e1", hostname: "node-1"},
				{state: "", testName: "t2", errMsg: "e2", hostname: "node-2"},
			})
			got, err := store.GetClassifiedFailures(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetClassifiedFailures: %v", err)
			}
			if len(got) != 0 {
				t.Errorf("expected empty slice when only pending failures, got %d", len(got))
			}
		})

		t.Run("Confidence + ClassifierSource pointer NULL handling", func(t *testing.T) {
			// regex_matched writes a 0.60-0.90 confidence float; agent path
			// writes NULL. Confidence is *float64 + ClassifierSource is
			// *string in the read model — pin both nil and non-nil paths.
			truncateClassificationTables(t, t.Context(), pool)
			conf := 0.85
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t1", errMsg: "e1", hostname: "node-1", confidence: &conf},
				{state: results.ClassificationStateAgentClassified, testName: "t2", errMsg: "e2", hostname: "node-2"},
			})
			got, err := store.GetClassifiedFailures(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetClassifiedFailures: %v", err)
			}
			if len(got) != 2 {
				t.Fatalf("len: got %d, want 2", len(got))
			}
			// ORDER BY f.id ASC → first row is the regex-matched seed.
			if got[0].Confidence == nil || *got[0].Confidence != 0.85 {
				t.Errorf("got[0].Confidence: got %v, want non-nil 0.85", got[0].Confidence)
			}
			if got[0].ClassifierSource == nil || *got[0].ClassifierSource != results.ClassifierSourceRegex {
				t.Errorf("got[0].ClassifierSource: got %v, want non-nil %q", got[0].ClassifierSource, results.ClassifierSourceRegex)
			}
			// Second row is agent_classified — confidence NULL, source non-NULL.
			if got[1].Confidence != nil {
				t.Errorf("got[1].Confidence: got %v, want nil (agent path leaves NULL)", got[1].Confidence)
			}
			if got[1].ClassifierSource == nil || *got[1].ClassifierSource != results.ClassifierSourceAgent {
				t.Errorf("got[1].ClassifierSource: got %v, want non-nil %q", got[1].ClassifierSource, results.ClassifierSourceAgent)
			}
		})

		t.Run("ORDER BY failure_id ASC — sentinel pin", func(t *testing.T) {
			// Pin determinism per test-strict-desc-order-needs-explicit-timestamp-stagger
			// (the rule applies to ASC too — failure_id is monotonic so no
			// stagger needed, but sentinel pin guards against arbitrary order).
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, ids := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: "e1", hostname: "node-1"},
				{state: results.ClassificationStateAgentClassified, testName: "t2", errMsg: "e2", hostname: "node-2"},
				{state: results.ClassificationStateAgentClassified, testName: "t3", errMsg: "e3", hostname: "node-3"},
			})
			got, err := store.GetClassifiedFailures(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetClassifiedFailures: %v", err)
			}
			if len(got) != 3 {
				t.Fatalf("len: got %d, want 3", len(got))
			}
			if got[0].FailureID != ids[0] {
				t.Errorf("got[0].FailureID: got %d, want %d (first-seeded id)", got[0].FailureID, ids[0])
			}
			if got[2].FailureID != ids[2] {
				t.Errorf("got[2].FailureID: got %d, want %d (last-seeded id)", got[2].FailureID, ids[2])
			}
			for i := 1; i < len(got); i++ {
				if got[i-1].FailureID >= got[i].FailureID {
					t.Errorf("not strict ASC at i=%d: %d >= %d", i, got[i-1].FailureID, got[i].FailureID)
				}
			}
		})

		t.Run("excerpt truncates long error_message", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			longErr := ""
			for range 600 {
				longErr += "x"
			}
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: longErr, hostname: "node-1"},
			})
			got, err := store.GetClassifiedFailures(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetClassifiedFailures: %v", err)
			}
			if len(got) != 1 {
				t.Fatalf("len: got %d, want 1", len(got))
			}
			if len(got[0].ErrorMessageExcerpt) != runAnalysisExcerptChars {
				t.Errorf("excerpt length: got %d, want %d", len(got[0].ErrorMessageExcerpt), runAnalysisExcerptChars)
			}
		})

		t.Run("representative hostname picks from FAILED peer, not alphabetically-first PASSED peer", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{
					state:    results.ClassificationStateAgentClassified,
					testName: "mrst-t1", errMsg: "boom", hostname: "node-z",
					peerHosts: []peerHost{
						{hostname: "node-a", hostStatus: results.StatusPassed},
					},
				},
			})
			got, err := store.GetClassifiedFailures(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetClassifiedFailures: %v", err)
			}
			if len(got) != 1 {
				t.Fatalf("len: got %d, want 1", len(got))
			}
			if got[0].Hostname != "node-z" {
				t.Errorf("representative hostname leaked PASSED peer: got %q, want %q (FAILED host)", got[0].Hostname, "node-z")
			}
		})
	})

	// UpsertRunAnalysis pins the single-row-per-summary write contract: the
	// workflow stamps status=running on entry then upserts the terminal status
	// + recommendation, and ON CONFLICT (tenant_uuid, summary_id) keeps exactly one row.
	t.Run("UpsertRunAnalysis", func(t *testing.T) {
		t.Run("an overridden verdict is stored as its own column", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t1", errMsg: "e1", hostname: "node-1"},
			})
			if err := store.UpsertRunAnalysis(t.Context(), UpsertRunAnalysisArgs{
				SummaryID:      summaryID,
				Status:         "completed",
				Recommendation: RunRecommendationHold,
				StatusReason:   "downgraded from ESCALATE_HARDWARE: the only hardware signal was a test name",
				ExemptedFrom:   RunRecommendationEscalateHardware,
			}); err != nil {
				t.Fatalf("upsert: %v", err)
			}
			var exempted *string
			if err := pool.QueryRow(t.Context(),
				`SELECT exempted_from FROM screentest_run_analyses WHERE summary_id = @id`,
				pgx.NamedArgs{"id": summaryID}).Scan(&exempted); err != nil {
				t.Fatalf("read exempted_from: %v", err)
			}
			if exempted == nil || *exempted != RunRecommendationEscalateHardware {
				t.Errorf("exempted_from = %v, want %q", exempted, RunRecommendationEscalateHardware)
			}

			// An analysis that overrode nothing leaves it NULL, so the column
			// counts overrides on its own without a status filter.
			if err := store.UpsertRunAnalysis(t.Context(), UpsertRunAnalysisArgs{
				SummaryID:      summaryID,
				Status:         "completed",
				Recommendation: RunRecommendationRetest,
			}); err != nil {
				t.Fatalf("re-upsert: %v", err)
			}
			if err := pool.QueryRow(t.Context(),
				`SELECT exempted_from FROM screentest_run_analyses WHERE summary_id = @id`,
				pgx.NamedArgs{"id": summaryID}).Scan(&exempted); err != nil {
				t.Fatalf("re-read exempted_from: %v", err)
			}
			if exempted != nil {
				t.Errorf("exempted_from = %q after an un-overridden write, want NULL", *exempted)
			}
		})

		t.Run("running then completed upserts one row (UNIQUE summary_id)", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: "e1", hostname: "node-1"},
			})
			if err := store.UpsertRunAnalysis(t.Context(), UpsertRunAnalysisArgs{SummaryID: summaryID, Status: "running"}); err != nil {
				t.Fatalf("running upsert: %v", err)
			}
			status, rec := readRunAnalysis(t, t.Context(), pool, summaryID)
			if status != "running" || rec != nil {
				t.Fatalf("after running: status=%q rec=%v, want running/nil", status, rec)
			}
			if err := store.UpsertRunAnalysis(t.Context(), UpsertRunAnalysisArgs{
				SummaryID:          summaryID,
				Status:             "completed",
				Recommendation:     RunRecommendationRetest,
				SummaryText:        "looks transient",
				RootCauseSynthesis: "single network blip",
			}); err != nil {
				t.Fatalf("completed upsert: %v", err)
			}
			status, rec = readRunAnalysis(t, t.Context(), pool, summaryID)
			if status != "completed" || rec == nil || *rec != RunRecommendationRetest {
				t.Fatalf("after completed: status=%q rec=%v, want completed/RETEST", status, rec)
			}
			var n int
			if err := pool.QueryRow(t.Context(),
				`SELECT count(*) FROM screentest_run_analyses WHERE summary_id = @s`,
				pgx.NamedArgs{"s": summaryID}).Scan(&n); err != nil {
				t.Fatalf("count: %v", err)
			}
			if n != 1 {
				t.Errorf("row count: got %d, want 1 (upsert must not insert a second row)", n)
			}
		})

		t.Run("empty recommendation stored NULL", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t1", errMsg: "e1", hostname: "node-1"},
			})
			if err := store.UpsertRunAnalysis(t.Context(), UpsertRunAnalysisArgs{SummaryID: summaryID, Status: "completed"}); err != nil {
				t.Fatalf("upsert: %v", err)
			}
			_, rec := readRunAnalysis(t, t.Context(), pool, summaryID)
			if rec != nil {
				t.Errorf("recommendation: got %v, want nil (empty stored NULL)", rec)
			}
		})

		t.Run("invalid status and recommendation rejected before the DB", func(t *testing.T) {
			if err := store.UpsertRunAnalysis(t.Context(), UpsertRunAnalysisArgs{SummaryID: 1, Status: "bogus"}); err == nil {
				t.Error("expected error for invalid status, got nil")
			}
			if err := store.UpsertRunAnalysis(t.Context(), UpsertRunAnalysisArgs{SummaryID: 1, Status: "completed", Recommendation: "BOGUS"}); err == nil {
				t.Error("expected error for invalid recommendation, got nil")
			}
		})

		t.Run("DB CHECK rejects a non-canonical recommendation, accepts a canonical one", func(t *testing.T) {
			// Bypass the store to exercise the migration's CHECK constraint
			// directly — the store-level guard and the DB CHECK are independent
			// defense-in-depth layers.
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t1", errMsg: "e1", hostname: "node-1"},
			})
			if _, err := pool.Exec(t.Context(),
				`INSERT INTO screentest_run_analyses (tenant_uuid, summary_id, status, recommendation) VALUES (@tenant_uuid, @s, 'completed', 'BOGUS')`,
				pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "s": summaryID}); err == nil {
				t.Error("CHECK did not reject a non-canonical recommendation")
			}
			if _, err := pool.Exec(t.Context(),
				`INSERT INTO screentest_run_analyses (tenant_uuid, summary_id, status, recommendation) VALUES (@tenant_uuid, @s, 'completed', 'RETEST')`,
				pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "s": summaryID}); err != nil {
				t.Errorf("CHECK rejected a canonical recommendation: %v", err)
			}
		})
	})

	// GetHostnamesForSummary pins the per-group hostname list (from
	// screentest_history) consumed by the topology activity and the
	// node-history fan-out. Deterministic ASC ordering keeps Temporal
	// replay safe.
	// CountPendingClassifications is the other half of the retry read: it
	// counts exactly the states GetClassifiedFailures excludes, so together
	// they cover every failure with a classification row.
	t.Run("CountPendingClassifications", func(t *testing.T) {
		t.Run("counts only unsettled states", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t1", errMsg: "e1", hostname: "node-1"},
				{state: results.ClassificationStateAgentClassified, testName: "t2", errMsg: "e2", hostname: "node-2"},
				{state: results.ClassificationStateRegexUnmatched, testName: "t3", errMsg: "e3", hostname: "node-3"},
				{state: results.ClassificationStateAgentRunning, testName: "t4", errMsg: "e4", hostname: "node-4"},
				{state: results.ClassificationStateBudgetExhausted, testName: "t5", errMsg: "e5", hostname: "node-5"},
			})
			got, err := store.CountPendingClassifications(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("CountPendingClassifications: %v", err)
			}
			if got != 3 {
				t.Errorf("count: got %d, want 3 (regex_unmatched, agent_running, budget_exhausted)", got)
			}
		})

		t.Run("missing summary counts zero", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			got, err := store.CountPendingClassifications(t.Context(), 99999)
			if err != nil {
				t.Fatalf("CountPendingClassifications: %v", err)
			}
			if got != 0 {
				t.Errorf("count: got %d, want 0", got)
			}
		})

		t.Run("scopes to the tenant in context", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateBudgetExhausted, testName: "t1", errMsg: "e1", hostname: "node-1"},
			})
			gotOther, err := store.CountPendingClassifications(ctxForTenant(t, uuid.New()), summaryID)
			if err != nil {
				t.Fatalf("CountPendingClassifications other tenant: %v", err)
			}
			if gotOther != 0 {
				t.Errorf("other tenant counted the default tenant's rows: got %d, want 0", gotOther)
			}
			gotDefault, err := store.CountPendingClassifications(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("CountPendingClassifications default tenant: %v", err)
			}
			if gotDefault != 1 {
				t.Errorf("default tenant: got %d, want 1", gotDefault)
			}
		})
	})

	t.Run("GetHostnamesForSummary", func(t *testing.T) {
		t.Run("returns all hostnames in the summary's run, deterministic ASC order", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: "", testName: "t1", errMsg: "e1", hostname: "node-c"},
				{state: "", testName: "t2", errMsg: "e2", hostname: "node-a"},
				{state: "", testName: "t3", errMsg: "e3", hostname: "node-b"},
			})
			got, err := store.GetHostnamesForSummary(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetHostnamesForSummary: %v", err)
			}
			if len(got) != 3 {
				t.Fatalf("len: got %d, want 3", len(got))
			}
			if got[0] != "node-a" || got[1] != "node-b" || got[2] != "node-c" {
				t.Errorf("ASC order broken: got %v, want [node-a node-b node-c]", got)
			}
		})

		t.Run("missing summary returns empty slice (no error)", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			got, err := store.GetHostnamesForSummary(t.Context(), 99999)
			if err != nil {
				t.Fatalf("GetHostnamesForSummary: %v", err)
			}
			if len(got) != 0 {
				t.Errorf("expected empty slice, got %d", len(got))
			}
		})

		t.Run("returns the group's hosts, not the orchestration's", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID := seedSummaryUnderOrchestration(t, t.Context(), pool, tenant.DefaultTenantUUID,
				fmt.Sprintf("orch-%d", time.Now().UnixNano()),
				[]string{"node-d", "node-c", "node-b", "node-a"},
				[]string{"node-b", "node-a"})
			got, err := store.GetHostnamesForSummary(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetHostnamesForSummary: %v", err)
			}
			if len(got) != 2 || got[0] != "node-a" || got[1] != "node-b" {
				t.Errorf("group scoping broken: got %v, want [node-a node-b]", got)
			}
		})

		t.Run("duplicate host rows dedupe via DISTINCT", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: "", testName: "t1", errMsg: "e1", hostname: "node-a"},
				{state: "", testName: "t2", errMsg: "e2", hostname: "node-a"},
			})
			got, err := store.GetHostnamesForSummary(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetHostnamesForSummary: %v", err)
			}
			if len(got) != 1 || got[0] != "node-a" {
				t.Errorf("dedupe broken: got %v, want [node-a]", got)
			}
		})
	})

	t.Run("GetRunAnalysesForNonPassingSummaries", func(t *testing.T) {
		t.Run("returns each reasoning shape keyed by summary_id", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			agentID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: "e1", hostname: "node-1"},
			})
			shortID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t2", errMsg: "e2", hostname: "node-2"},
			})
			retestID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t3", errMsg: "e3", hostname: "node-3"},
			})
			// agent-decided: recommendation + summary_text, no status_reason.
			if err := store.UpsertRunAnalysis(t.Context(), UpsertRunAnalysisArgs{
				SummaryID: agentID, Status: "completed",
				Recommendation: RunRecommendationEscalateHardware, SummaryText: "fabric fault suspected",
			}); err != nil {
				t.Fatalf("seed agent row: %v", err)
			}
			// short-circuit: recommendation + status_reason, no summary_text.
			if err := store.UpsertRunAnalysis(t.Context(), UpsertRunAnalysisArgs{
				SummaryID: shortID, Status: "completed",
				Recommendation: RunRecommendationHold, StatusReason: "regex disabled — no failures classified",
			}); err != nil {
				t.Fatalf("seed short-circuit row: %v", err)
			}
			// zero-failure retest: recommendation only, neither reasoning field.
			if err := store.UpsertRunAnalysis(t.Context(), UpsertRunAnalysisArgs{
				SummaryID: retestID, Status: "completed", Recommendation: RunRecommendationRetest,
			}); err != nil {
				t.Fatalf("seed retest row: %v", err)
			}

			got, err := store.GetRunAnalysesForNonPassingSummaries(t.Context(), []int64{agentID, shortID, retestID})
			if err != nil {
				t.Fatalf("GetRunAnalysesForNonPassingSummaries: %v", err)
			}
			if len(got) != 3 {
				t.Fatalf("len: got %d, want 3", len(got))
			}

			agent := got[agentID]
			if agent == nil {
				t.Fatalf("agent summary %d missing from result", agentID)
			}
			if agent.Recommendation == nil || *agent.Recommendation != RunRecommendationEscalateHardware {
				t.Errorf("agent recommendation: got %v, want %q", agent.Recommendation, RunRecommendationEscalateHardware)
			}
			if agent.SummaryText == nil || *agent.SummaryText != "fabric fault suspected" {
				t.Errorf("agent summary_text: got %v, want set", agent.SummaryText)
			}
			if agent.StatusReason != nil {
				t.Errorf("agent status_reason: got %v, want nil", agent.StatusReason)
			}

			short := got[shortID]
			if short == nil {
				t.Fatalf("short-circuit summary %d missing from result", shortID)
			}
			if short.StatusReason == nil || *short.StatusReason != "regex disabled — no failures classified" {
				t.Errorf("short-circuit status_reason: got %v, want set", short.StatusReason)
			}
			if short.SummaryText != nil {
				t.Errorf("short-circuit summary_text: got %v, want nil", short.SummaryText)
			}

			retest := got[retestID]
			if retest == nil {
				t.Fatalf("retest summary %d missing from result", retestID)
			}
			if retest.Recommendation == nil || *retest.Recommendation != RunRecommendationRetest {
				t.Errorf("retest recommendation: got %v, want %q", retest.Recommendation, RunRecommendationRetest)
			}
			if retest.SummaryText != nil || retest.StatusReason != nil {
				t.Errorf("retest reasoning: got summary_text=%v status_reason=%v, want both nil", retest.SummaryText, retest.StatusReason)
			}
		})

		t.Run("empty input returns empty map without querying", func(t *testing.T) {
			got, err := store.GetRunAnalysesForNonPassingSummaries(t.Context(), nil)
			if err != nil {
				t.Fatalf("GetRunAnalysesForNonPassingSummaries(nil): %v", err)
			}
			if len(got) != 0 {
				t.Errorf("len: got %d, want 0", len(got))
			}
		})

		t.Run("failed-status row reads back with nil recommendation and its status_reason", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			failedID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t1", errMsg: "e1", hostname: "node-1"},
			})
			if err := store.UpsertRunAnalysis(t.Context(), UpsertRunAnalysisArgs{
				SummaryID: failedID, Status: "failed", StatusReason: "run analysis agent failed",
			}); err != nil {
				t.Fatalf("seed failed row: %v", err)
			}
			got, err := store.GetRunAnalysesForNonPassingSummaries(t.Context(), []int64{failedID})
			if err != nil {
				t.Fatalf("GetRunAnalysesForNonPassingSummaries: %v", err)
			}
			row := got[failedID]
			if row == nil {
				t.Fatalf("failed summary %d missing from result", failedID)
			}
			if row.Status != "failed" {
				t.Errorf("status: got %q, want failed", row.Status)
			}
			if row.Recommendation != nil {
				t.Errorf("recommendation: got %v, want nil", row.Recommendation)
			}
			if row.StatusReason == nil || *row.StatusReason != "run analysis agent failed" {
				t.Errorf("status_reason: got %v, want set", row.StatusReason)
			}
		})

		t.Run("summaries without an analysis row are absent from the map", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			withRow, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t1", errMsg: "e1", hostname: "node-1"},
			})
			noRow, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t2", errMsg: "e2", hostname: "node-2"},
			})
			if err := store.UpsertRunAnalysis(t.Context(), UpsertRunAnalysisArgs{
				SummaryID: withRow, Status: "completed", Recommendation: RunRecommendationRetest,
			}); err != nil {
				t.Fatalf("seed: %v", err)
			}
			got, err := store.GetRunAnalysesForNonPassingSummaries(t.Context(), []int64{withRow, noRow})
			if err != nil {
				t.Fatalf("GetRunAnalysesForNonPassingSummaries: %v", err)
			}
			if len(got) != 1 || got[withRow] == nil || got[noRow] != nil {
				t.Errorf("missing-row handling: got %d entries (withRow=%v noRow=%v), want only withRow present",
					len(got), got[withRow], got[noRow])
			}
		})

		t.Run("scopes to the tenant in context", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			// Summary + analysis are seeded under the default tenant (the seeder
			// and upsert both use the default-tenant context); the compound FK
			// (tenant_uuid, summary_id) requires them to share a tenant. The read
			// under a different tenant must not see the row — pinning the
			// tenant_uuid predicate against a future refactor that drops it.
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t1", errMsg: "e1", hostname: "node-1"},
			})
			if err := store.UpsertRunAnalysis(t.Context(), UpsertRunAnalysisArgs{
				SummaryID: summaryID, Status: "completed", Recommendation: RunRecommendationRetest,
			}); err != nil {
				t.Fatalf("seed analysis: %v", err)
			}
			gotOther, err := store.GetRunAnalysesForNonPassingSummaries(ctxForTenant(t, uuid.New()), []int64{summaryID})
			if err != nil {
				t.Fatalf("GetRunAnalysesForNonPassingSummaries other tenant: %v", err)
			}
			if len(gotOther) != 0 {
				t.Errorf("other tenant saw the default tenant's analysis: got %d entries, want 0", len(gotOther))
			}
			gotDefault, err := store.GetRunAnalysesForNonPassingSummaries(t.Context(), []int64{summaryID})
			if err != nil {
				t.Fatalf("GetRunAnalysesForNonPassingSummaries default tenant: %v", err)
			}
			if len(gotDefault) != 1 || gotDefault[summaryID] == nil {
				t.Errorf("default tenant missing its own analysis: got %d entries, want 1", len(gotDefault))
			}
		})

		t.Run("in-flight running row surfaces with nil recommendation", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			runningID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t1", errMsg: "e1", hostname: "node-1"},
			})
			if err := store.UpsertRunAnalysis(t.Context(), UpsertRunAnalysisArgs{
				SummaryID: runningID, Status: "running",
			}); err != nil {
				t.Fatalf("seed running row: %v", err)
			}
			got, err := store.GetRunAnalysesForNonPassingSummaries(t.Context(), []int64{runningID})
			if err != nil {
				t.Fatalf("GetRunAnalysesForNonPassingSummaries: %v", err)
			}
			row := got[runningID]
			if row == nil {
				t.Fatalf("running summary %d missing from result", runningID)
			}
			if row.Status != "running" {
				t.Errorf("status: got %q, want running", row.Status)
			}
			if row.Recommendation != nil {
				t.Errorf("recommendation: got %v, want nil", row.Recommendation)
			}
		})

		t.Run("omits analyses for passing summaries", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			passedID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t1", errMsg: "e1", hostname: "node-1"},
			})
			failedID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t2", errMsg: "e2", hostname: "node-2"},
			})
			// The table can hold an analysis row even though the summary
			// passed; the guard must keep it off the report card.
			for _, id := range []int64{passedID, failedID} {
				if err := store.UpsertRunAnalysis(t.Context(), UpsertRunAnalysisArgs{
					SummaryID: id, Status: "completed", Recommendation: RunRecommendationRetest,
				}); err != nil {
					t.Fatalf("seed analysis for %d: %v", id, err)
				}
			}
			if _, err := pool.Exec(t.Context(),
				`UPDATE screentest_run_summaries SET overall_passed = true WHERE id = @id`,
				pgx.NamedArgs{"id": passedID}); err != nil {
				t.Fatalf("mark summary passed: %v", err)
			}

			// An overridden-to-passing summary is hidden here too — the card
			// hides what the PRISM trace join deliberately keeps visible.
			overriddenID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t3", errMsg: "e3", hostname: "node-3"},
			})
			if err := store.UpsertRunAnalysis(t.Context(), UpsertRunAnalysisArgs{
				SummaryID: overriddenID, Status: "completed", Recommendation: RunRecommendationEscalateHardware,
			}); err != nil {
				t.Fatalf("seed analysis for %d: %v", overriddenID, err)
			}
			if _, err := pool.Exec(t.Context(),
				`UPDATE screentest_run_summaries SET overall_passed = true, overridden = true WHERE id = @id`,
				pgx.NamedArgs{"id": overriddenID}); err != nil {
				t.Fatalf("mark summary overridden: %v", err)
			}

			got, err := store.GetRunAnalysesForNonPassingSummaries(t.Context(), []int64{passedID, failedID, overriddenID})
			if err != nil {
				t.Fatalf("GetRunAnalysesForNonPassingSummaries: %v", err)
			}
			if _, ok := got[passedID]; ok {
				t.Errorf("passing summary's analysis must be omitted, got %+v", got[passedID])
			}
			if _, ok := got[overriddenID]; ok {
				t.Errorf("overridden summary's analysis must be omitted from the card read, got %+v", got[overriddenID])
			}
			if r, ok := got[failedID]; !ok || r.Recommendation == nil || *r.Recommendation != RunRecommendationRetest {
				t.Errorf("failing summary: got %+v, want RETEST kept", got[failedID])
			}
		})
	})

	// GetFailedHostnamesForSummary pins the subset of hostnames that
	// actually carry a failure under the summary (sourced from
	// screentest_run_results_nodes via the failures join). Distinct from
	// GetHostnamesForSummary which returns every host in the run.
	t.Run("GetFailedHostnamesForSummary", func(t *testing.T) {
		t.Run("returns only hostnames with at least one failure, ASC order, deduped", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: "", testName: "t1", errMsg: "e1", hostname: "node-c"},
				{state: "", testName: "t2", errMsg: "e2", hostname: "node-a"},
				{state: "", testName: "t3", errMsg: "e3", hostname: "node-a"},
			})
			got, err := store.GetFailedHostnamesForSummary(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetFailedHostnamesForSummary: %v", err)
			}
			if len(got) != 2 {
				t.Fatalf("len: got %d, want 2 (deduped node-a)", len(got))
			}
			if got[0] != "node-a" || got[1] != "node-c" {
				t.Errorf("ASC order broken: got %v, want [node-a node-c]", got)
			}
		})

		t.Run("missing summary returns empty slice", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			got, err := store.GetFailedHostnamesForSummary(t.Context(), 99999)
			if err != nil {
				t.Fatalf("GetFailedHostnamesForSummary: %v", err)
			}
			if len(got) != 0 {
				t.Errorf("expected empty slice, got %d", len(got))
			}
		})

		t.Run("mixed per-host status — PASSED and SKIPPED peers filtered, FAILED and NULL surface", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{
					state: "", testName: "mrst-t1", errMsg: "boom", hostname: "node-failed",
					peerHosts: []peerHost{
						{hostname: "node-passed", hostStatus: results.StatusPassed},
						{hostname: "node-skipped", hostStatus: results.StatusSkipped},
						{hostname: "node-null", hostStatus: ""},
					},
				},
			})
			got, err := store.GetFailedHostnamesForSummary(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetFailedHostnamesForSummary: %v", err)
			}
			if len(got) != 2 {
				t.Fatalf("len: got %d, want 2 (FAILED + NULL only)", len(got))
			}
			if got[0] != "node-failed" || got[1] != "node-null" {
				t.Errorf("PASSED/SKIPPED peers leaked: got %v, want [node-failed node-null]", got)
			}
		})
	})

	// GetNodeFailureHistoryBySummary pins the per-hostname breakfix +
	// recent-failure history bundle fanned across every host
	// participating in the summary's run. Reuses NodeFailureHistory +
	// NodeRecentScreentestFailure from the classification store.
	t.Run("GetNodeFailureHistoryBySummary", func(t *testing.T) {
		t.Run("returns per-host history bundle for every participating hostname", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			truncateNodeHistory(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: "e1", hostname: "node-a"},
				{state: results.ClassificationStateAgentClassified, testName: "t2", errMsg: "e2", hostname: "node-b"},
			})
			seedNodeHistoryEvents(t, t.Context(), pool, "node-a", "ENTERED_BREAKFIX",
				time.Now().Add(-3*24*time.Hour), 2)

			got, err := store.GetNodeFailureHistoryBySummary(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetNodeFailureHistoryBySummary: %v", err)
			}
			if len(got) != 2 {
				t.Fatalf("len: got %d, want 2 (one per participating hostname)", len(got))
			}
			// node-a comes first under ASC ordering.
			if got[0].Hostname != "node-a" {
				t.Fatalf("got[0].Hostname: got %q, want node-a", got[0].Hostname)
			}
			if got[0].History.BreakfixCount != 2 {
				t.Errorf("node-a BreakfixCount: got %d, want 2", got[0].History.BreakfixCount)
			}
			if got[1].Hostname != "node-b" {
				t.Errorf("got[1].Hostname: got %q, want node-b", got[1].Hostname)
			}
			if got[1].History.BreakfixCount != 0 {
				t.Errorf("node-b BreakfixCount: got %d, want 0 (no events)", got[1].History.BreakfixCount)
			}
		})

		t.Run("hosts differing only by domain collapse to one entry", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			truncateNodeHistory(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: "e1", hostname: "node-s.example-cluster-1"},
				{state: results.ClassificationStateAgentClassified, testName: "t2", errMsg: "e2", hostname: "node-s.example-cluster-2"},
			})
			seedNodeHistoryEvents(t, t.Context(), pool, "node-s", "ENTERED_BREAKFIX",
				time.Now().Add(-3*24*time.Hour), 2)

			got, err := store.GetNodeFailureHistoryBySummary(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetNodeFailureHistoryBySummary: %v", err)
			}
			if len(got) != 1 || got[0].Hostname != "node-s" {
				t.Fatalf("hosts: got %v, want one entry for node-s", got)
			}
			if got[0].History.BreakfixCount != 2 {
				t.Errorf("BreakfixCount: got %d, want 2", got[0].History.BreakfixCount)
			}
			names := make([]string, 0, len(got[0].History.RecentFailures))
			for _, f := range got[0].History.RecentFailures {
				names = append(names, f.TestName)
			}
			slices.Sort(names)
			if !slices.Equal(names, []string{"t1", "t2"}) {
				t.Errorf("RecentFailures: got %v, want both hosts' failures on the collapsed entry", names)
			}
		})

		t.Run("each host contributes at most the per-host cap, and the true total survives", func(t *testing.T) {
			// A failure is recorded against every host sharing its result, so
			// the group-wide read carries hosts times failures. Both hosts here
			// sit on one result holding 12 failures, which is what a collective
			// test produces.
			truncateClassificationTables(t, t.Context(), pool)
			truncateNodeHistory(t, t.Context(), pool)
			items := make([]seedFailureWithNode, 0, 12)
			for i := 0; i < 12; i++ {
				it := seedFailureWithNode{
					state:    results.ClassificationStateAgentClassified,
					testName: fmt.Sprintf("t%02d", i),
					errMsg:   fmt.Sprintf("e%02d", i),
					hostname: "node-a",
				}
				if i == 0 {
					it.peerHosts = []peerHost{{hostname: "node-b", hostStatus: ""}}
				}
				items = append(items, it)
			}
			summaryID, ids := seedFailuresWithStatesAndNodes(t, t.Context(), pool, items)
			// Stagger so the clip is decided by created_at rather than falling
			// through to the id tiebreak, which t11 would win either way.
			for i, id := range ids {
				if _, err := pool.Exec(t.Context(),
					`UPDATE screentest_test_failures SET created_at = @ts WHERE id = @id`,
					pgx.NamedArgs{"ts": time.Now().Add(time.Duration(i+1) * time.Minute), "id": id}); err != nil {
					t.Fatalf("stagger created_at[%d]: %v", i, err)
				}
			}

			got, err := store.GetNodeFailureHistoryBySummary(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetNodeFailureHistoryBySummary: %v", err)
			}
			if len(got) != 2 {
				t.Fatalf("hosts: got %d, want 2", len(got))
			}
			for _, b := range got {
				if len(b.History.RecentFailures) != summaryRecentFailuresPerHost {
					t.Errorf("%s RecentFailures: got %d, want %d (capped)",
						b.Hostname, len(b.History.RecentFailures), summaryRecentFailuresPerHost)
				}
				if b.History.RecentFailureCount != 12 {
					t.Errorf("%s RecentFailureCount: got %d, want 12 (unclipped total)",
						b.Hostname, b.History.RecentFailureCount)
				}
				// Both ends pin which slice of the ordering survives; the
				// newest alone would pass on a clip taken from the wrong end.
				if n := b.History.RecentFailures[0].TestName; n != "t11" {
					t.Errorf("%s newest: got %q, want t11", b.Hostname, n)
				}
				if n := b.History.RecentFailures[len(b.History.RecentFailures)-1].TestName; n != "t02" {
					t.Errorf("%s oldest kept: got %q, want t02", b.Hostname, n)
				}
			}
		})

		t.Run("hostname with failure but no breakfix events surfaces breakfix=0 + recent_failure marked pending", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			truncateNodeHistory(t, t.Context(), pool)
			// state="" leaves no row in screentest_failure_classifications, so
			// the LEFT JOIN + COALESCE in queryRecentFailuresByHost surfaces
			// the seeded failure with classification_state='pending'.
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: "", testName: "t1", errMsg: "e1", hostname: "node-x"},
			})
			got, err := store.GetNodeFailureHistoryBySummary(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetNodeFailureHistoryBySummary: %v", err)
			}
			if len(got) != 1 || got[0].Hostname != "node-x" {
				t.Fatalf("expected single node-x bundle, got %+v", got)
			}
			if got[0].History.BreakfixCount != 0 || got[0].History.LastBreakfixAt != nil {
				t.Errorf("BreakfixCount/LastBreakfixAt: got %d/%v, want 0/nil",
					got[0].History.BreakfixCount, got[0].History.LastBreakfixAt)
			}
			if len(got[0].History.RecentFailures) != 1 {
				t.Fatalf("RecentFailures len: got %d, want 1 (the seeded failure)",
					len(got[0].History.RecentFailures))
			}
			if got[0].History.RecentFailures[0].ClassificationState != "pending" {
				t.Errorf("RecentFailures[0].ClassificationState: got %q, want %q (COALESCE'd from NULL)",
					got[0].History.RecentFailures[0].ClassificationState, "pending")
			}
		})

		t.Run("hostname participates in run but has no failure under summary surfaces all-zero", func(t *testing.T) {
			// passedHostname participates in the group but carries no
			// screentest_run_results_nodes row, so GetHostnamesForSummary
			// returns it but queryRecentFailuresByHost finds no failures
			// for it — the genuine all-zero shape.
			truncateClassificationTables(t, t.Context(), pool)
			truncateNodeHistory(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: "e1", hostname: "node-a", passedHostname: "node-b"},
			})
			got, err := store.GetNodeFailureHistoryBySummary(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetNodeFailureHistoryBySummary: %v", err)
			}
			// Both hostnames participate in the run, but only node-a has a
			// failure. ASC order: node-a then node-b.
			if len(got) != 2 {
				t.Fatalf("len: got %d, want 2 (both nodes in run)", len(got))
			}
			var bBundle *HostnameFailureHistory
			for i := range got {
				if got[i].Hostname == "node-b" {
					bBundle = &got[i]
				}
			}
			if bBundle == nil {
				t.Fatalf("node-b missing from result; got %+v", got)
			}
			if bBundle.History.BreakfixCount != 0 || bBundle.History.LastBreakfixAt != nil ||
				len(bBundle.History.RecentFailures) != 0 {
				t.Errorf("node-b all-zero shape: got %+v", bBundle.History)
			}
		})

		t.Run("missing/empty summary returns empty slice (no error)", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			got, err := store.GetNodeFailureHistoryBySummary(t.Context(), 99999)
			if err != nil {
				t.Fatalf("GetNodeFailureHistoryBySummary: %v", err)
			}
			if len(got) != 0 {
				t.Errorf("expected empty slice, got %d", len(got))
			}
		})

		t.Run("duplicate (result_id, hostname) row does not inflate recent_failures count", func(t *testing.T) {
			// screentest_run_results_nodes has no UNIQUE on (result_id, hostname),
			// so a plain JOIN can fan out a single failure into multiple rows when
			// the same hostname is recorded twice. GetNodeFailureHistory uses
			// EXISTS for this reason; the by-summary fan-out must match.
			truncateClassificationTables(t, t.Context(), pool)
			truncateNodeHistory(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: "", testName: "t1", errMsg: "e1", hostname: "node-dup"},
			})
			// Manually insert a duplicate (result_id, hostname) row to simulate
			// the schema-permitted double-record.
			var resultID int64
			if err := pool.QueryRow(t.Context(),
				`SELECT result_id FROM screentest_run_results_nodes WHERE hostname = @hostname LIMIT 1`,
				pgx.NamedArgs{"hostname": "node-dup"}).Scan(&resultID); err != nil {
				t.Fatalf("lookup result_id: %v", err)
			}
			if _, err := pool.Exec(t.Context(),
				`INSERT INTO screentest_run_results_nodes (tenant_uuid, result_id, hostname, host_status) VALUES (@tenant_uuid, @result_id, @hostname, @status)`,
				pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "result_id": resultID, "hostname": "node-dup", "status": results.StatusFailed}); err != nil {
				t.Fatalf("insert duplicate node row: %v", err)
			}

			got, err := store.GetNodeFailureHistoryBySummary(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetNodeFailureHistoryBySummary: %v", err)
			}
			if len(got) != 1 || got[0].Hostname != "node-dup" {
				t.Fatalf("expected single bundle for node-dup, got %+v", got)
			}
			if len(got[0].History.RecentFailures) != 1 {
				t.Errorf("len(recent_failures): got %d, want 1 (duplicate row must not fan out)",
					len(got[0].History.RecentFailures))
			}
			// The cap clamps the list, so the count is the arm a weakened
			// dedupe would still show.
			if got[0].History.RecentFailureCount != 1 {
				t.Errorf("RecentFailureCount: got %d, want 1", got[0].History.RecentFailureCount)
			}
		})

		t.Run("recent_failures within a bundle pin DESC by staggered created_at", func(t *testing.T) {
			// Stagger explicit timestamps so a strict-DESC assertion can't
			// pass vacuously on tied NOW() values (postgres NOW() resolves
			// once per transaction in rapid-INSERT bursts).
			truncateClassificationTables(t, t.Context(), pool)
			truncateNodeHistory(t, t.Context(), pool)
			summaryID, ids := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: "", testName: "t1", errMsg: "e1", hostname: "node-q"},
				{state: "", testName: "t2", errMsg: "e2", hostname: "node-q"},
				{state: "", testName: "t3", errMsg: "e3", hostname: "node-q"},
			})
			// Set explicit created_at values so the DESC ordering is testable.
			for i, id := range ids {
				if _, err := pool.Exec(t.Context(),
					`UPDATE screentest_test_failures SET created_at = @ts WHERE id = @id`,
					pgx.NamedArgs{"ts": time.Now().Add(time.Duration(i+1) * time.Minute), "id": id}); err != nil {
					t.Fatalf("stagger created_at[%d]: %v", i, err)
				}
			}
			got, err := store.GetNodeFailureHistoryBySummary(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetNodeFailureHistoryBySummary: %v", err)
			}
			if len(got) != 1 || got[0].Hostname != "node-q" {
				t.Fatalf("expected single bundle for node-q, got %+v", got)
			}
			recent := got[0].History.RecentFailures
			if len(recent) != 3 {
				t.Fatalf("recent_failures len: got %d, want 3", len(recent))
			}
			// Pairwise strict-DESC assertion + sentinel pin (the most-recent
			// failure must be the last-seeded id) — both required per
			// test-strict-desc-order-needs-explicit-timestamp-stagger.
			for i := 1; i < len(recent); i++ {
				if !recent[i-1].CreatedAt.After(recent[i].CreatedAt) {
					t.Errorf("not strict DESC at i=%d: %v not after %v",
						i, recent[i-1].CreatedAt, recent[i].CreatedAt)
				}
			}
			if recent[0].FailureID != ids[2] {
				t.Errorf("recent[0].FailureID: got %d, want %d (last-seeded)", recent[0].FailureID, ids[2])
			}
		})

		t.Run("PASSED peer on failed multi-host result does not see the failure in recent_failures", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			truncateNodeHistory(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{
					state: "", testName: "mrst-t1", errMsg: "boom", hostname: "node-failed",
					peerHosts: []peerHost{
						{hostname: "node-passed", hostStatus: results.StatusPassed},
					},
				},
			})
			got, err := store.GetNodeFailureHistoryBySummary(t.Context(), summaryID)
			if err != nil {
				t.Fatalf("GetNodeFailureHistoryBySummary: %v", err)
			}
			if len(got) != 2 {
				t.Fatalf("len: got %d, want 2 (both hosts participate in the run)", len(got))
			}
			byHost := map[string]int{}
			for _, h := range got {
				byHost[h.Hostname] = len(h.History.RecentFailures)
			}
			if byHost["node-failed"] != 1 {
				t.Errorf("node-failed recent_failures: got %d, want 1", byHost["node-failed"])
			}
			if byHost["node-passed"] != 0 {
				t.Errorf("node-passed recent_failures leaked through host_status filter: got %d, want 0", byHost["node-passed"])
			}
		})
	})
}

// readRunAnalysis returns the status and (nullable) recommendation for a
// summary's screentest_run_analyses row.
func readRunAnalysis(t *testing.T, ctx context.Context, pool *pgxpool.Pool, summaryID int64) (string, *string) {
	t.Helper()
	var status string
	var rec *string
	if err := pool.QueryRow(ctx,
		`SELECT status, recommendation FROM screentest_run_analyses WHERE summary_id = @s`,
		pgx.NamedArgs{"s": summaryID}).Scan(&status, &rec); err != nil {
		t.Fatalf("read run analysis for summary %d: %v", summaryID, err)
	}
	return status, rec
}

// seedSummaryUnderOrchestration seeds the two-run shape an orchestration
// actually writes. Passing more orchestrationHosts than groupHosts is what
// makes a read of the orchestration's participation rows distinguishable from
// a read of the summary's own group. Returns the summary id.
func seedSummaryUnderOrchestration(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tenantUUID uuid.UUID, runSuffix string, orchestrationHosts, groupHosts []string) int64 {
	t.Helper()
	parentRunID := "run-orch-" + runSuffix
	childRunID := "run-group-" + runSuffix

	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "workflow_id": "wf-" + parentRunID, "run_id": parentRunID}); err != nil {
		t.Fatalf("seed parent run: %v", err)
	}
	for _, h := range orchestrationHosts {
		if _, err := pool.Exec(ctx, `
			INSERT INTO screentest_runs_nodes (tenant_uuid, run_id, hostname)
			VALUES (@tenant_uuid, @run_id, @hostname)`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID, "run_id": parentRunID, "hostname": h}); err != nil {
			t.Fatalf("seed run node %q: %v", h, err)
		}
	}

	orchestrationID := time.Now().UnixNano()
	phase, group := 1, "group-1"
	if err := history.Insert(ctx, pool, &history.ScreenTestHistory{
		OccurredAt: time.Now(), OrchestrationID: orchestrationID,
		TestKind: "kind", EventType: history.EventTypeRunning,
		WorkflowID: "wf-" + parentRunID, RunID: parentRunID,
	}); err != nil {
		t.Fatalf("seed orchestration history: %v", err)
	}
	// A phase row on the child run is the shape the entity_type filter excludes.
	// No hostless group row is seeded: every writer that sets a hostname also
	// sets group_id.
	if err := history.Insert(ctx, pool, &history.ScreenTestHistory{
		OccurredAt: time.Now(), OrchestrationID: orchestrationID, PhaseNumber: &phase,
		PhaseName: ptr("phase-1"), TestKind: "kind", EventType: history.EventTypeRunning,
		WorkflowID: "wf-" + childRunID, RunID: childRunID,
	}); err != nil {
		t.Fatalf("seed phase history: %v", err)
	}
	for i, h := range groupHosts {
		// Terminal on the first host: the read deliberately keeps RUNNING rows,
		// so both event types must reach it.
		event := history.EventTypeRunning
		if i == 0 {
			event = history.EventTypePassed
		}
		host := h
		if err := history.Insert(ctx, pool, &history.ScreenTestHistory{
			OccurredAt: time.Now(), OrchestrationID: orchestrationID, PhaseNumber: &phase,
			PhaseName: ptr("phase-1"), GroupID: &group, Hostname: &host, TestKind: "kind",
			EventType: event, WorkflowID: "wf-" + childRunID, RunID: childRunID,
		}); err != nil {
			t.Fatalf("seed group history %q: %v", h, err)
		}
	}

	var summaryID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_summaries
		  (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
		VALUES (@tenant_uuid, @run_id, now(), '1.0.2', @test_type, 's3://test/r.json', false)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "run_id": childRunID, "test_type": results.TestTypeSNST}).Scan(&summaryID); err != nil {
		t.Fatalf("seed summary: %v", err)
	}
	return summaryID
}
