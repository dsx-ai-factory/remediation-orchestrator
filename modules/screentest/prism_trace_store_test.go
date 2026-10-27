// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"fmt"
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

// prismSeed describes one run_summaries row plus the parent-workflow chain the
// PRISM trace list joins through.
type prismSeed struct {
	workflowID string
	childRunID string
	hostnames  []string
	testType   string
	totalTests int
	failedTest int
	// overallPassed sets the summary's overall_passed column. A summary that
	// passed on its own must come back with empty analysis columns; one
	// overridden to passing keeps them.
	overallPassed bool
	overridden    bool

	// analysis is seeded only when status is non-empty; leaving it empty
	// exercises the LEFT JOIN branch the list must never drop.
	status         string
	recommendation string
	summaryText    string
	statusReason   string

	// classificationStates seeds one screentest_test_failures row per entry,
	// each with a classification in that state. An empty string seeds the
	// failure with no classification row (the "pending" representation per
	// schema/126). A nil slice seeds no failures — the parse stage reads zero.
	classificationStates []string
}

// sourceForClassificationState returns the source that the
// screentest_failure_classifications_state_source_couple CHECK (schema/159)
// requires for a given state. Seeding a mismatched pair is rejected by the DB.
func sourceForClassificationState(state string) any {
	switch state {
	case results.ClassificationStateRegexMatched:
		return results.ClassifierSourceRegex
	case results.ClassificationStateAgentClassified,
		results.ClassificationStateAgentErrored,
		results.ClassificationStateAgentCapped:
		return results.ClassifierSourceAgent
	default:
		return nil
	}
}

func seedFailuresWithClassifications(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, summaryID int64, states []string) {
	t.Helper()
	ctx := t.Context()

	var resultID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
		VALUES (@tenant_uuid, @summary_id, 'nccl', '', @status)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "summary_id": summaryID, "status": results.StatusFailed}).Scan(&resultID); err != nil {
		t.Fatalf("seed run_result: %v", err)
	}

	for i, state := range states {
		var failureID int64
		if err := pool.QueryRow(ctx, `
			INSERT INTO screentest_test_failures (tenant_uuid, result_id, test_name, error_message)
			VALUES (@tenant_uuid, @result_id, @test_name, 'boom')
			RETURNING id`,
			pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
				"result_id":   resultID,
				"test_name":   fmt.Sprintf("nccl-%d", i),
			}).Scan(&failureID); err != nil {
			t.Fatalf("seed failure %d: %v", i, err)
		}
		if state == "" {
			continue
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO screentest_failure_classifications (tenant_uuid, failure_id, state, source)
			VALUES (@tenant_uuid, @failure_id, @state, @source)`,
			pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
				"failure_id":  failureID,
				"state":       state,
				"source":      sourceForClassificationState(state),
			}); err != nil {
			t.Fatalf("seed classification %d (%s): %v", i, state, err)
		}
	}
}

// seedPrismTraceRow seeds screentest_runs -> phase_runs -> node_group_runs ->
// run_summaries (and optionally run_analyses) with an EXPLICIT tenant_uuid on
// every row, so isolation tests prove the tenant predicate rather than id
// uniqueness. Returns the summary id.
func seedPrismTraceRow(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, s prismSeed) int64 {
	t.Helper()
	ctx := t.Context()
	parentRunID := "parent-" + s.childRunID

	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, started_at, completed_at)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1, '2026-01-02T03:04:05Z', '2026-01-02T04:04:05Z')`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "workflow_id": s.workflowID, "run_id": parentRunID}); err != nil {
		t.Fatalf("seed run: %v", err)
	}

	var phaseRunID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_phase_runs (tenant_uuid, screentest_run_id, workflow_id, phase_number)
		VALUES (@tenant_uuid, @screentest_run_id, @workflow_id, 1)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "screentest_run_id": parentRunID, "workflow_id": "phase-wf-" + s.childRunID}).Scan(&phaseRunID); err != nil {
		t.Fatalf("seed phase_run: %v", err)
	}

	// node_group_runs.workflow_id is the CHILD validation workflow, never the
	// parent — seeding a distinct value here keeps the test honest about which
	// column the list read must select.
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_node_group_runs (tenant_uuid, phase_run_id, workflow_id, run_id, node_hostnames)
		VALUES (@tenant_uuid, @phase_run_id, @workflow_id, @run_id, @node_hostnames)`,
		pgx.NamedArgs{
			"tenant_uuid":    tenantUUID,
			"phase_run_id":   phaseRunID,
			"workflow_id":    "child-wf-" + s.childRunID,
			"run_id":         s.childRunID,
			"node_hostnames": s.hostnames,
		}); err != nil {
		t.Fatalf("seed node_group_run: %v", err)
	}

	testType := s.testType
	if testType == "" {
		testType = results.TestTypeSNST
	}
	var summaryID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_summaries
			(tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed, overridden, total_tests, failed_tests)
		VALUES (@tenant_uuid, @run_id, now(), '1.0.2', @test_type, 's3://test/r.json', @overall_passed, @overridden, @total_tests, @failed_tests)
		RETURNING id`,
		pgx.NamedArgs{
			"tenant_uuid":    tenantUUID,
			"run_id":         s.childRunID,
			"test_type":      testType,
			"overall_passed": s.overallPassed,
			"overridden":     s.overridden,
			"total_tests":    s.totalTests,
			"failed_tests":   s.failedTest,
		}).Scan(&summaryID); err != nil {
		t.Fatalf("seed summary: %v", err)
	}

	if s.status != "" {
		var recommendation any
		if s.recommendation != "" {
			recommendation = s.recommendation
		}
		var summaryText any
		if s.summaryText != "" {
			summaryText = s.summaryText
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO screentest_run_analyses (tenant_uuid, summary_id, status, recommendation, summary_text, status_reason)
			VALUES (@tenant_uuid, @summary_id, @status, @recommendation, @summary_text, NULLIF(@status_reason, ''))`,
			pgx.NamedArgs{
				"tenant_uuid":    tenantUUID,
				"summary_id":     summaryID,
				"status":         s.status,
				"recommendation": recommendation,
				"summary_text":   summaryText,
				"status_reason":  s.statusReason,
			}); err != nil {
			t.Fatalf("seed run_analysis: %v", err)
		}
	}

	if s.classificationStates != nil {
		seedFailuresWithClassifications(t, pool, tenantUUID, summaryID, s.classificationStates)
	}

	return summaryID
}

// testPrismTraceStore_ListRows covers the happy path: the four-hop join
// resolves, the parent workflow id (not the child) is returned, and the
// hostname array round-trips with its count.
func testPrismTraceStore_ListRows(t *testing.T, pool *pgxpool.Pool) {
	store := NewRunAnalysisStore(pool)

	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)
	runID := fmt.Sprintf("prism-list-%s", uuid.NewString())

	summaryID := seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID:     "screen-test-parent-wf",
		childRunID:     runID,
		hostnames:      []string{"node-01", "node-02"},
		testType:       results.TestTypeSNST,
		totalTests:     18,
		failedTest:     7,
		status:         "completed",
		recommendation: RunRecommendationHold,
	})

	rows, total, err := store.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{PageSize: 25})
	if err != nil {
		t.Fatalf("ListPrismTraceRows: %v", err)
	}
	if total != 1 || len(rows) != 1 {
		t.Fatalf("got %d rows (total %d), want 1/1", len(rows), total)
	}

	got := rows[0]
	if got.SummaryID != summaryID {
		t.Errorf("SummaryID = %d, want %d", got.SummaryID, summaryID)
	}
	if got.WorkflowID != "screen-test-parent-wf" {
		t.Errorf("WorkflowID = %q, want %q", got.WorkflowID, "screen-test-parent-wf")
	}
	if len(got.Hostnames) != 2 || got.Hostnames[0] != "node-01" || got.Hostnames[1] != "node-02" {
		t.Errorf("Hostnames = %v, want [node-01 node-02]", got.Hostnames)
	}
	if got.TestType != results.TestTypeSNST {
		t.Errorf("TestType = %q, want %q", got.TestType, results.TestTypeSNST)
	}
	if got.FailedTests != 7 || got.TotalTests != 18 {
		t.Errorf("failed/total = %d/%d, want 7/18", got.FailedTests, got.TotalTests)
	}
	if got.Recommendation == nil || *got.Recommendation != RunRecommendationHold {
		t.Errorf("Recommendation = %v, want %s", got.Recommendation, RunRecommendationHold)
	}
	if got.AnalysisStatus == nil || *got.AnalysisStatus != "completed" {
		t.Errorf("AnalysisStatus = %v, want completed", got.AnalysisStatus)
	}
	if got.TestTimestamp.IsZero() {
		t.Error("TestTimestamp is zero, want the seeded timestamp")
	}
}

// testPrismTraceStore_PassingSummaryAnalysisSuppressed checks that a run that
// passed on its own, and was never overridden, is excluded from the list
// entirely. A run overridden to passing keeps its analysis visible — the
// PRISM-versus-human disagreement is the trace page's signal.
func testPrismTraceStore_PassingSummaryAnalysisSuppressed(t *testing.T, pool *pgxpool.Pool) {
	store := NewRunAnalysisStore(pool)
	tenantUUID := uuid.New()

	seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID: "wf-passed", childRunID: "run-passed", hostnames: []string{"host-a"},
		totalTests: 5, failedTest: 0, overallPassed: true,
		status: "completed", recommendation: "RETEST",
	})
	failedID := seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID: "wf-failed", childRunID: "run-failed", hostnames: []string{"host-b"},
		totalTests: 5, failedTest: 2,
		status: "completed", recommendation: "RETEST",
	})
	overriddenID := seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID: "wf-overridden", childRunID: "run-overridden", hostnames: []string{"host-c"},
		totalTests: 5, failedTest: 0, overallPassed: true, overridden: true,
		status: "completed", recommendation: "ESCALATE_HARDWARE",
	})

	ctx := ctxForTenant(t, tenantUUID)

	rows, total, err := store.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{})
	if err != nil {
		t.Fatalf("ListPrismTraceRows: %v", err)
	}
	if total != 2 {
		t.Fatalf("total: got %d, want 2 (the passing, non-overridden run must not list)", total)
	}
	byID := map[int64]*PrismTraceRow{}
	for _, r := range rows {
		byID[r.SummaryID] = r
	}
	if f := byID[failedID]; f == nil || f.Recommendation == nil || *f.Recommendation != "RETEST" {
		t.Errorf("failing summary: got %+v, want RETEST kept", f)
	}
	if o := byID[overriddenID]; o == nil || o.Recommendation == nil || *o.Recommendation != "ESCALATE_HARDWARE" {
		t.Errorf("overridden summary: got %+v, want analysis kept visible", o)
	}

	rows, _, err = store.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{
		Filters: PrismTraceFilters{Verdicts: []string{"RETEST"}},
	})
	if err != nil {
		t.Fatalf("ListPrismTraceRows(verdict=RETEST): %v", err)
	}
	if len(rows) != 1 || rows[0].SummaryID != failedID {
		t.Errorf("verdict filter: got %d rows, want only the failing summary", len(rows))
	}

	// no_verdict means "analyzed, but no recommendation" — neither remaining
	// row qualifies, both have one.
	rows, _, err = store.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{
		Filters: PrismTraceFilters{Verdicts: []string{PrismTraceFilterNoVerdict}},
	})
	if err != nil {
		t.Fatalf("ListPrismTraceRows(verdict=no_verdict): %v", err)
	}
	if len(rows) != 0 {
		t.Errorf("no_verdict filter: got %d rows, want none", len(rows))
	}
}

// insertPrismRun / insertPrismPhase / insertPrismGroup / insertPrismSummary are
// low-level seeders that let a test choose each foreign key explicitly.
func insertPrismRun(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, runID, workflowID string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "workflow_id": workflowID, "run_id": runID}); err != nil {
		t.Fatalf("insert run: %v", err)
	}
}

func insertPrismPhase(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, screentestRunID string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(t.Context(), `
		INSERT INTO screentest_phase_runs (tenant_uuid, screentest_run_id, workflow_id, phase_number)
		VALUES (@tenant_uuid, @screentest_run_id, 'phase-wf', 1) RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "screentest_run_id": screentestRunID}).Scan(&id); err != nil {
		t.Fatalf("insert phase_run: %v", err)
	}
	return id
}

// insertPrismPhaseWithID pins the phase id. screentest_phase_runs' primary key
// is (tenant_uuid, id), so two tenants may legitimately hold the same id.
func insertPrismPhaseWithID(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, id int64, screentestRunID string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO screentest_phase_runs (tenant_uuid, id, screentest_run_id, workflow_id, phase_number)
		VALUES (@tenant_uuid, @id, @screentest_run_id, 'phase-wf', 1)`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "id": id, "screentest_run_id": screentestRunID}); err != nil {
		t.Fatalf("insert phase_run with explicit id: %v", err)
	}
}

func insertPrismGroup(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, phaseRunID int64, runID string, hostnames []string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO screentest_node_group_runs (tenant_uuid, phase_run_id, workflow_id, run_id, node_hostnames)
		VALUES (@tenant_uuid, @phase_run_id, 'child-wf', @run_id, @node_hostnames)`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "phase_run_id": phaseRunID, "run_id": runID, "node_hostnames": hostnames}); err != nil {
		t.Fatalf("insert node_group_run: %v", err)
	}
}

func insertPrismAnalysis(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, summaryID int64, status, recommendation string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO screentest_run_analyses (tenant_uuid, summary_id, status, recommendation)
		VALUES (@tenant_uuid, @summary_id, @status, NULLIF(@recommendation, ''))`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "summary_id": summaryID, "status": status, "recommendation": recommendation}); err != nil {
		t.Fatalf("insert run_analysis: %v", err)
	}
}

func insertPrismSummary(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, runID string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(t.Context(), `
		INSERT INTO screentest_run_summaries
			(tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
		VALUES (@tenant_uuid, @run_id, now(), '1.0.2', @test_type, 's3://test/r.json', false)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "run_id": runID, "test_type": results.TestTypeSNST}).Scan(&id); err != nil {
		t.Fatalf("insert summary: %v", err)
	}
	return id
}

// testPrismTraceStore_JoinLegsAreTenantScoped proves all four per-leg tenant
// predicates are load-bearing.
//
// Every leg joins on a key that collides across tenants by design — the primary
// keys are compound, e.g. screentest_phase_runs is (tenant_uuid, id) and
// screentest_runs is (tenant_uuid, run_id) — so each tenant
// may legitimately hold the same id. Each subtest below seeds that collision.
func testPrismTraceStore_JoinLegsAreTenantScoped(t *testing.T, pool *pgxpool.Pool) {
	store := NewRunAnalysisStore(pool)

	t.Run("node group hop", func(t *testing.T) {
		tenantA, tenantB := uuid.New(), uuid.New()
		sharedChildRun := "child-" + uuid.NewString()

		// Tenant A owns the only node_group_runs row carrying sharedChildRun.
		seedPrismTraceRow(t, pool, tenantA, prismSeed{
			workflowID: "wf-tenant-a", childRunID: sharedChildRun, hostnames: []string{"node-01"},
			status: "completed",
		})
		// Tenant B has a summary (with its own analysis, so a leaky join is the
		// only thing that could zero it out) but no group row of its own.
		summaryB := insertPrismSummary(t, pool, tenantB, sharedChildRun)
		insertPrismAnalysis(t, pool, tenantB, summaryB, "completed", "")

		// Positive control first. This is the only leg whose isolation assertion
		// is "zero rows", which a globally broken query also satisfies — so prove
		// the chain reads at all before concluding anything from an empty result.
		if _, total, err := store.ListPrismTraceRows(ctxForTenant(t, tenantA), ListPrismTraceRowsOptions{}); err != nil {
			t.Fatalf("ListPrismTraceRows tenantA: %v", err)
		} else if total != 1 {
			t.Fatalf("tenantA reads %d rows, want 1 — the seed or the join is broken, so the zero below proves nothing", total)
		}

		rows, total, err := store.ListPrismTraceRows(ctxForTenant(t, tenantB), ListPrismTraceRowsOptions{})
		if err != nil {
			t.Fatalf("ListPrismTraceRows tenantB: %v", err)
		}
		if total != 0 || len(rows) != 0 {
			t.Errorf("tenantB joined tenantA's node group: %d rows (total %d), want 0", len(rows), total)
		}
	})

	t.Run("phase hop", func(t *testing.T) {
		tenantA, tenantB := uuid.New(), uuid.New()

		// Both tenants own a phase with the SAME id, each pointing at its own
		// parent run. Only the p predicate stops B's group matching A's phase.
		parentA, parentB := "parent-"+uuid.NewString(), "parent-"+uuid.NewString()
		insertPrismRun(t, pool, tenantA, parentA, "wf-tenant-a")
		insertPrismRun(t, pool, tenantB, parentB, "wf-tenant-b")
		phaseID := insertPrismPhase(t, pool, tenantA, parentA)
		insertPrismPhaseWithID(t, pool, tenantB, phaseID, parentB)

		childB := "child-" + uuid.NewString()
		insertPrismGroup(t, pool, tenantB, phaseID, childB, []string{"node-04"})
		summaryB := insertPrismSummary(t, pool, tenantB, childB)
		insertPrismAnalysis(t, pool, tenantB, summaryB, "completed", "")

		rows, total, err := store.ListPrismTraceRows(ctxForTenant(t, tenantB), ListPrismTraceRowsOptions{})
		if err != nil {
			t.Fatalf("ListPrismTraceRows tenantB: %v", err)
		}
		if total != 1 || len(rows) != 1 {
			t.Fatalf("tenantB got %d rows (total %d), want 1 — a second row means it matched tenantA's phase", len(rows), total)
		}
		if rows[0].WorkflowID != "wf-tenant-b" {
			t.Errorf("tenantB read workflow %q, want wf-tenant-b", rows[0].WorkflowID)
		}
	})

	t.Run("parent run hop", func(t *testing.T) {
		tenantA, tenantB := uuid.New(), uuid.New()

		// Both tenants own a run with the SAME run_id (PK is
		// (tenant_uuid, run_id)). Only the w predicate stops B's phase matching
		// A's run and reporting A's workflow id.
		sharedParent := "parent-" + uuid.NewString()
		insertPrismRun(t, pool, tenantA, sharedParent, "wf-tenant-a")
		insertPrismRun(t, pool, tenantB, sharedParent, "wf-tenant-b")

		childB := "child-" + uuid.NewString()
		phaseB := insertPrismPhase(t, pool, tenantB, sharedParent)
		insertPrismGroup(t, pool, tenantB, phaseB, childB, []string{"node-05"})
		summaryB := insertPrismSummary(t, pool, tenantB, childB)
		insertPrismAnalysis(t, pool, tenantB, summaryB, "completed", "")

		rows, total, err := store.ListPrismTraceRows(ctxForTenant(t, tenantB), ListPrismTraceRowsOptions{})
		if err != nil {
			t.Fatalf("ListPrismTraceRows tenantB: %v", err)
		}
		if total != 1 || len(rows) != 1 {
			t.Fatalf("tenantB got %d rows (total %d), want 1 — a second row means it matched tenantA's run", len(rows), total)
		}
		if rows[0].WorkflowID != "wf-tenant-b" {
			t.Errorf("tenantB read workflow %q, want wf-tenant-b", rows[0].WorkflowID)
		}
	})

	t.Run("analyses hop", func(t *testing.T) {
		tenantA, tenantB := uuid.New(), uuid.New()

		// Tenant A: a summary WITH a verdict.
		summaryA := seedPrismTraceRow(t, pool, tenantA, prismSeed{
			workflowID: "wf-tenant-a", childRunID: "child-" + uuid.NewString(), hostnames: []string{"node-01"},
			status: runAnalysisStatusCompleted, recommendation: RunRecommendationHold,
		})

		// Tenant B: a complete chain whose summary id collides with A's, with its
		// own distinct analysis. Only the ra tenant predicate stops A's verdict
		// attaching to B's row.
		childB := "child-" + uuid.NewString()
		parentB := "parent-" + childB
		insertPrismRun(t, pool, tenantB, parentB, "wf-tenant-b")
		phaseB := insertPrismPhase(t, pool, tenantB, parentB)
		insertPrismGroup(t, pool, tenantB, phaseB, childB, []string{"node-09"})
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO screentest_run_summaries
				(tenant_uuid, id, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
			VALUES (@tenant_uuid, @id, @run_id, now(), '1.0.2', @test_type, 's3://test/r.json', false)`,
			pgx.NamedArgs{"tenant_uuid": tenantB, "id": summaryA, "run_id": childB, "test_type": results.TestTypeSNST}); err != nil {
			t.Fatalf("insert tenantB summary with colliding id: %v", err)
		}
		insertPrismAnalysis(t, pool, tenantB, summaryA, runAnalysisStatusCompleted, RunRecommendationRetest)

		rows, _, err := store.ListPrismTraceRows(ctxForTenant(t, tenantB), ListPrismTraceRowsOptions{})
		if err != nil {
			t.Fatalf("ListPrismTraceRows tenantB: %v", err)
		}
		if len(rows) != 1 {
			t.Fatalf("tenantB got %d rows, want 1", len(rows))
		}
		if rows[0].Recommendation == nil || *rows[0].Recommendation != RunRecommendationRetest {
			t.Errorf("tenantB read recommendation %v, want its own %q — not tenantA's Hold", rows[0].Recommendation, RunRecommendationRetest)
		}
	})
}

// testPrismTraceStore_NullHostnames proves a NULL node_hostnames array comes
// back as an empty slice rather than dropping the row.
func testPrismTraceStore_NullHostnames(t *testing.T, pool *pgxpool.Pool) {
	store := NewRunAnalysisStore(pool)

	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)
	seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID: "wf-null-hosts",
		childRunID: uuid.NewString(),
		hostnames:  nil,
		status:     "completed",
	})

	rows, _, err := store.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{})
	if err != nil {
		t.Fatalf("ListPrismTraceRows: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1", len(rows))
	}
	if len(rows[0].Hostnames) != 0 {
		t.Errorf("Hostnames = %v, want empty", rows[0].Hostnames)
	}
}

// testPrismTraceStore_TenantIsolation covers the driving predicate,
// WHERE s.tenant_uuid. Only tenant A seeds; the assertion that bites is that
// the foreign tenant reads ZERO rows, since asserting only that the owner sees
// its own row would pass with the predicate deleted.
func testPrismTraceStore_TenantIsolation(t *testing.T, pool *pgxpool.Pool) {
	store := NewRunAnalysisStore(pool)

	tenantA, tenantB := uuid.New(), uuid.New()
	ctxA, ctxB := ctxForTenant(t, tenantA), ctxForTenant(t, tenantB)
	sharedRunID := fmt.Sprintf("shared-%s", uuid.NewString())

	seedPrismTraceRow(t, pool, tenantA, prismSeed{
		workflowID: "wf-tenant-a",
		childRunID: sharedRunID,
		hostnames:  []string{"node-01"},
		status:     "completed",
	})

	// Tenant A owns exactly one row.
	rowsA, totalA, err := store.ListPrismTraceRows(ctxA, ListPrismTraceRowsOptions{})
	if err != nil {
		t.Fatalf("ListPrismTraceRows tenantA: %v", err)
	}
	if totalA != 1 || len(rowsA) != 1 {
		t.Fatalf("tenantA got %d rows (total %d), want 1/1", len(rowsA), totalA)
	}

	// Tenant B has seeded nothing and must read nothing, even though tenant A's
	// rows share its run id space.
	rowsB, totalB, err := store.ListPrismTraceRows(ctxB, ListPrismTraceRowsOptions{})
	if err != nil {
		t.Fatalf("ListPrismTraceRows tenantB: %v", err)
	}
	if totalB != 0 || len(rowsB) != 0 {
		t.Fatalf("tenantB read %d rows (total %d) of tenantA's data, want 0/0", len(rowsB), totalB)
	}

	avail, err := store.GetPrismTraceAvailability(ctxB)
	if err != nil {
		t.Fatalf("GetPrismTraceAvailability tenantB: %v", err)
	}
	if avail.HasRows {
		t.Error("GetPrismTraceAvailability tenantB HasRows = true, want false")
	}
}

// testPrismTraceStore_HasRows covers the empty-state signal the handler uses to
// decide between a table and a single explanatory line.
func testPrismTraceStore_HasRows(t *testing.T, pool *pgxpool.Pool) {
	store := NewRunAnalysisStore(pool)

	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)

	avail, err := store.GetPrismTraceAvailability(ctx)
	if err != nil {
		t.Fatalf("GetPrismTraceAvailability on empty tenant: %v", err)
	}
	if avail.HasRows {
		t.Error("GetPrismTraceAvailability on empty tenant HasRows = true, want false")
	}

	seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID: "wf-has-rows",
		childRunID: uuid.NewString(),
		hostnames:  []string{"node-01"},
	})

	avail, err = store.GetPrismTraceAvailability(ctx)
	if err != nil {
		t.Fatalf("GetPrismTraceAvailability after seeding: %v", err)
	}
	if !avail.HasRows {
		t.Error("GetPrismTraceAvailability after seeding HasRows = false, want true")
	}
	// An unanalyzed run must not read as an analysis, or the page loses the only
	// signal that distinguishes "not classified yet" from a working verdict set.
	if avail.HasAnalyses {
		t.Error("HasAnalyses = true after seeding a run with no analysis, want false")
	}

	seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID:     "wf-analyzed",
		childRunID:     uuid.NewString(),
		hostnames:      []string{"node-01"},
		status:         runAnalysisStatusCompleted,
		recommendation: RunRecommendationHold,
	})

	avail, err = store.GetPrismTraceAvailability(ctx)
	if err != nil {
		t.Fatalf("GetPrismTraceAvailability after seeding an analysis: %v", err)
	}
	if !avail.HasAnalyses {
		t.Error("HasAnalyses = false after seeding an analyzed run, want true")
	}
}

// testPrismTraceStore_SortAllowlist pins the default newest-first order and
// proves an unrecognized sort key degrades to it instead of reaching the query.
func testPrismTraceStore_SortAllowlist(t *testing.T, pool *pgxpool.Pool) {
	store := NewRunAnalysisStore(pool)

	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)

	older := seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID: "wf-older", childRunID: uuid.NewString(), hostnames: []string{"node-01"},
		status: "completed",
	})
	if _, err := pool.Exec(t.Context(),
		`UPDATE screentest_run_summaries SET test_timestamp = now() - interval '1 day'
		  WHERE tenant_uuid = @tenant_uuid AND id = @summary_id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "summary_id": older}); err != nil {
		t.Fatalf("age the older summary: %v", err)
	}
	newer := seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID: "wf-newer", childRunID: uuid.NewString(), hostnames: []string{"node-02"},
		status: "completed",
	})

	tests := []struct {
		name   string
		sortBy string
		desc   bool
		want   int64
	}{
		{name: "default is newest first", want: newer},
		{name: "unknown sort key falls back to default", sortBy: "'; drop table --", want: newer},
		{name: "explicit timestamp ascending", sortBy: ColPrismTestTimestamp, desc: false, want: older},
		{name: "explicit timestamp descending", sortBy: ColPrismTestTimestamp, desc: true, want: newer},
		{name: "workflow ascending", sortBy: ColPrismWorkflow, desc: false, want: newer}, // wf-newer < wf-older
		// Closed-set columns are not sortable: their headers offer no control,
		// and a hand-edited URL must not reach a column the allowlist dropped.
		{name: "test type is not sortable", sortBy: ColPrismTestType, desc: false, want: newer},
		{name: "choice is not sortable", sortBy: ColPrismVerdict, desc: false, want: newer},
		{name: "status is not sortable", sortBy: ColPrismStatus, desc: false, want: newer},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, _, err := store.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{SortBy: tt.sortBy, SortDesc: tt.desc})
			if err != nil {
				t.Fatalf("ListPrismTraceRows: %v", err)
			}
			if len(rows) != 2 {
				t.Fatalf("got %d rows, want 2", len(rows))
			}
			if rows[0].SummaryID != tt.want {
				t.Errorf("first row = %d, want %d", rows[0].SummaryID, tt.want)
			}
		})
	}
}

// testPrismTraceStore_Pagination covers the page window. An out-of-range page
// returns nothing, and reports a total of zero with it: the count is a window
// function over the returned rows, so no rows means no count to carry.
func testPrismTraceStore_Pagination(t *testing.T, pool *pgxpool.Pool) {
	store := NewRunAnalysisStore(pool)

	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)
	for i := range 3 {
		seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
			workflowID: fmt.Sprintf("wf-page-%d", i),
			childRunID: uuid.NewString(),
			hostnames:  []string{"node-01"},
			status:     "completed",
		})
	}

	tests := []struct {
		name      string
		page      int
		pageSize  int
		wantRows  int
		wantTotal int
	}{
		{name: "first page", page: 1, pageSize: 2, wantRows: 2, wantTotal: 3},
		{name: "last page is partial", page: 2, pageSize: 2, wantRows: 1, wantTotal: 3},
		{name: "page beyond the end is empty", page: 99, pageSize: 2, wantRows: 0, wantTotal: 0},
		{name: "zero page size uses the default", page: 1, pageSize: 0, wantRows: 3, wantTotal: 3},
		{name: "negative page clamps to the first", page: -5, pageSize: 2, wantRows: 2, wantTotal: 3},
		{name: "page size above the UI cap is clamped to it", page: 1, pageSize: prismTraceMaxPageSize + 1, wantRows: 3, wantTotal: 3},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, total, err := store.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{Page: tt.page, PageSize: tt.pageSize})
			if err != nil {
				t.Fatalf("ListPrismTraceRows: %v", err)
			}
			if total != tt.wantTotal {
				t.Errorf("total = %d, want %d", total, tt.wantTotal)
			}
			if len(rows) != tt.wantRows {
				t.Errorf("got %d rows, want %d", len(rows), tt.wantRows)
			}
		})
	}
}

// testPrismTraceStore_PagingCoversEveryRow pins the contract the streaming CSV
// export walks: consecutive pages tile the result set exactly once, and the page
// past the end comes back empty so the walk has a terminator. Seeded to an exact
// multiple of the page size, which is the case a short-page terminator misses.
func testPrismTraceStore_PagingCoversEveryRow(t *testing.T, pool *pgxpool.Pool) {
	store := NewRunAnalysisStore(pool)

	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)

	const (
		seeded   = 4
		pageSize = 2
	)
	for i := range seeded {
		seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
			workflowID: fmt.Sprintf("wf-tile-%d", i),
			childRunID: uuid.NewString(),
			hostnames:  []string{"node-01"},
			status:     "completed",
		})
	}

	seen := map[int64]bool{}
	for page := 1; page <= seeded/pageSize+1; page++ {
		rows, total, err := store.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{
			Page: page, PageSize: pageSize,
		})
		if err != nil {
			t.Fatalf("ListPrismTraceRows page %d: %v", page, err)
		}

		wantRows, wantTotal := pageSize, seeded
		if page > seeded/pageSize {
			wantRows, wantTotal = 0, 0
		}
		if len(rows) != wantRows {
			t.Errorf("page %d returned %d rows, want %d", page, len(rows), wantRows)
		}
		if total != wantTotal {
			t.Errorf("page %d total = %d, want %d", page, total, wantTotal)
		}
		for _, row := range rows {
			if seen[row.SummaryID] {
				t.Errorf("page %d re-served summary %d", page, row.SummaryID)
			}
			seen[row.SummaryID] = true
		}
	}

	if len(seen) != seeded {
		t.Errorf("paging covered %d distinct rows, want %d", len(seen), seeded)
	}
}

// TestClampPrismTracePage pins the page bound directly, without a database.
func TestClampPrismTracePage(t *testing.T) {
	tests := []struct {
		name         string
		page         int
		pageSize     int
		wantPage     int
		wantPageSize int
	}{
		{name: "zero page size uses the default", page: 1, pageSize: 0, wantPage: 1, wantPageSize: prismTraceDefaultPageSize},
		{name: "UI page size is capped", page: 1, pageSize: 5000, wantPage: 1, wantPageSize: prismTraceMaxPageSize},
		// page_size is an unvalidated query param, so an enormous one must still
		// clamp. Nothing clears this bound — the CSV export pages through it.
		{name: "huge page size on the UI path stays capped", page: 1, pageSize: 1000000, wantPage: 1, wantPageSize: prismTraceMaxPageSize},
		// The page number is deliberately NOT bounded above: OFFSET runs off the
		// end and returns nothing, which is what every other Remediation Orchestrator table does.
		{name: "page beyond the end is passed through", page: 99, pageSize: 10, wantPage: 99, wantPageSize: 10},
		// (page-1)*pageSize is the OFFSET, so an unbounded page overflows int64
		// and Postgres errors on the negative result instead of returning empty.
		{name: "an absurd page is capped so the offset cannot overflow", page: math.MaxInt64, pageSize: 200, wantPage: prismTraceMaxPage, wantPageSize: 200},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page, pageSize := clampPrismTracePage(tt.page, tt.pageSize)
			if page != tt.wantPage || pageSize != tt.wantPageSize {
				t.Errorf("clampPrismTracePage(%d, %d) = (%d, %d), want (%d, %d)",
					tt.page, tt.pageSize, page, pageSize, tt.wantPage, tt.wantPageSize)
			}
		})
	}
}

// testPrismTraceStore_DuplicateGroupRunIDDoesNotFanOut covers a gap the schema
// leaves open: screentest_node_group_runs is unique on
// (tenant_uuid, phase_run_id, group_id), not on run_id, so a second group row
// may carry a run_id already in use. A plain join would emit the summary twice
// and count it twice; the LATERAL leg collapses it to the newest row.
func testPrismTraceStore_DuplicateGroupRunIDDoesNotFanOut(t *testing.T, pool *pgxpool.Pool) {
	store := NewRunAnalysisStore(pool)

	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)

	parentRunID, childRunID := uuid.NewString(), uuid.NewString()
	insertPrismRun(t, pool, tenantUUID, parentRunID, "wf-fanout")
	phaseRunID := insertPrismPhase(t, pool, tenantUUID, parentRunID)
	insertPrismGroup(t, pool, tenantUUID, phaseRunID, childRunID, []string{"node-old"})
	insertPrismGroup(t, pool, tenantUUID, phaseRunID, childRunID, []string{"node-new"})
	summaryID := insertPrismSummary(t, pool, tenantUUID, childRunID)
	insertPrismAnalysis(t, pool, tenantUUID, summaryID, "completed", "")

	rows, total, err := store.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{})
	if err != nil {
		t.Fatalf("ListPrismTraceRows: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1 — the duplicate group row fanned out", len(rows))
	}
	// The count drives pagination and the CSV export terminator, so an inflated
	// total is not merely cosmetic.
	if total != 1 {
		t.Errorf("total = %d, want 1", total)
	}
	if got := rows[0].Hostnames; len(got) != 1 || got[0] != "node-new" {
		t.Errorf("hostnames = %v, want the newest group row [node-new]", got)
	}
}

func testPrismTraceStore_Detail(t *testing.T, pool *pgxpool.Pool) {
	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)
	store := NewRunAnalysisStore(pool)

	summaryID := seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID:     "wf-detail",
		childRunID:     "child-detail",
		hostnames:      []string{"host-a", "host-b", "host-c"},
		testType:       results.TestTypeWLST,
		totalTests:     3,
		failedTest:     2,
		status:         runAnalysisStatusCompleted,
		recommendation: RunRecommendationRetest,
		summaryText:    "only infrastructure failures, retest",
		classificationStates: []string{
			results.ClassificationStateRegexMatched,
			results.ClassificationStateAgentClassified,
			"", // failure with no classification row
		},
	})

	detail, err := store.GetPrismTraceDetail(ctx, summaryID)
	if err != nil {
		t.Fatalf("GetPrismTraceDetail: %v", err)
	}
	if detail == nil {
		t.Fatal("expected a detail row, got nil")
	}
	if detail.ScriptName != "test.star" || detail.EntrypointName != "fn" {
		t.Errorf("script/entrypoint = %q/%q, want test.star/fn", detail.ScriptName, detail.EntrypointName)
	}
	if detail.ParentRunID != "parent-child-detail" {
		t.Errorf("ParentRunID = %q, want parent-child-detail", detail.ParentRunID)
	}
	if detail.WorkflowStatus == "" {
		t.Error("WorkflowStatus is empty, want the screentest_runs status value")
	}
	if detail.WorkflowStartedAt == nil || detail.WorkflowCompletedAt == nil {
		t.Fatalf("workflow bounds = %v/%v, want the seeded timestamps", detail.WorkflowStartedAt, detail.WorkflowCompletedAt)
	}
	if !detail.WorkflowCompletedAt.After(*detail.WorkflowStartedAt) {
		t.Errorf("WorkflowCompletedAt %v not after WorkflowStartedAt %v", detail.WorkflowCompletedAt, detail.WorkflowStartedAt)
	}
	if len(detail.Hostnames) != 3 {
		t.Errorf("Hostnames len = %d, want 3", len(detail.Hostnames))
	}
	if detail.SummaryText == nil || *detail.SummaryText != "only infrastructure failures, retest" {
		t.Errorf("SummaryText = %v, want the seeded basis", detail.SummaryText)
	}
	if detail.WorkflowID != "wf-detail" {
		t.Errorf("WorkflowID = %q, want the PARENT workflow id wf-detail", detail.WorkflowID)
	}
	if detail.FailureCount != 3 || detail.RegexCount != 1 || detail.AgentCount != 1 {
		t.Errorf("stage counts = %d/%d/%d, want 3/1/1", detail.FailureCount, detail.RegexCount, detail.AgentCount)
	}
	if !detail.AgentDecided {
		t.Error("AgentDecided = false for an analysis carrying summary_text")
	}
}

// testPrismTraceStore_DetailSuppressedPassingRun proves the detail read obeys
// the same analyses-join guard as the list: a run that passed on its own hides
// its analysis but reports OverallPassed, while a run a human overrode to
// passing keeps the analysis visible.
func testPrismTraceStore_DetailSuppressedPassingRun(t *testing.T, pool *pgxpool.Pool) {
	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)
	store := NewRunAnalysisStore(pool)

	suppressedID := seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID: "wf-detail-passed", childRunID: "child-detail-passed",
		hostnames: []string{"host-a"}, totalTests: 5, failedTest: 0, overallPassed: true,
		status: runAnalysisStatusCompleted, recommendation: RunRecommendationRetest,
	})
	detail, err := store.GetPrismTraceDetail(ctx, suppressedID)
	if err != nil {
		t.Fatalf("GetPrismTraceDetail: %v", err)
	}
	if detail == nil {
		t.Fatal("expected a detail row, got nil")
	}
	if !detail.OverallPassed {
		t.Error("OverallPassed = false, want true")
	}
	if detail.Overridden {
		t.Error("Overridden = true, want false for a run that passed on its own")
	}
	if detail.AnalysisStatus != nil || detail.Recommendation != nil || detail.SummaryText != nil || detail.StatusReason != nil {
		t.Errorf("analysis columns = %v/%v/%v/%v, want all nil for a passing run",
			detail.AnalysisStatus, detail.Recommendation, detail.SummaryText, detail.StatusReason)
	}

	overriddenID := seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID: "wf-detail-overridden", childRunID: "child-detail-overridden",
		hostnames: []string{"host-b"}, totalTests: 5, failedTest: 0,
		overallPassed: true, overridden: true,
		status: runAnalysisStatusCompleted, recommendation: RunRecommendationEscalateHardware,
		summaryText: "hardware fault despite the override",
	})
	detail, err = store.GetPrismTraceDetail(ctx, overriddenID)
	if err != nil {
		t.Fatalf("GetPrismTraceDetail: %v", err)
	}
	if detail == nil {
		t.Fatal("expected a detail row, got nil")
	}
	if !detail.Overridden {
		t.Error("Overridden = false, want true for the overridden run")
	}
	if detail.Recommendation == nil || *detail.Recommendation != RunRecommendationEscalateHardware {
		t.Errorf("Recommendation = %v, want %s kept on the overridden run", detail.Recommendation, RunRecommendationEscalateHardware)
	}
	if detail.SummaryText == nil || *detail.SummaryText != "hardware fault despite the override" {
		t.Errorf("SummaryText = %v, want the seeded basis kept", detail.SummaryText)
	}
}

func testPrismTraceStore_DetailNotFound(t *testing.T, pool *pgxpool.Pool) {
	ctx := ctxForTenant(t, uuid.New())
	store := NewRunAnalysisStore(pool)
	detail, err := store.GetPrismTraceDetail(ctx, 999999)
	if err != nil {
		t.Fatalf("GetPrismTraceDetail: %v", err)
	}
	if detail != nil {
		t.Fatalf("expected nil for a missing summary, got %+v", detail)
	}
}

func testPrismTraceStore_DetailTenantIsolation(t *testing.T, pool *pgxpool.Pool) {
	owner, other := uuid.New(), uuid.New()
	store := NewRunAnalysisStore(pool)
	summaryID := seedPrismTraceRow(t, pool, owner, prismSeed{
		workflowID: "wf-owner", childRunID: "child-owner",
		hostnames: []string{"host-a"}, totalTests: 1, failedTest: 1,
	})
	detail, err := store.GetPrismTraceDetail(ctxForTenant(t, other), summaryID)
	if err != nil {
		t.Fatalf("GetPrismTraceDetail: %v", err)
	}
	if detail != nil {
		t.Fatal("cross-tenant read returned a row; the tenant predicate is broken")
	}
}

func TestPrismTraceStore_StageCounts(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewRunAnalysisStore(pool)

	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)

	seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID:  "wf-stages",
		childRunID:  uuid.NewString(),
		hostnames:   []string{"node-01"},
		status:      runAnalysisStatusCompleted,
		summaryText: "agent reasoning recorded",
		classificationStates: []string{
			results.ClassificationStateRegexMatched,    // regex: 1
			results.ClassificationStateRegexMatched,    // regex: 2
			results.ClassificationStateAgentClassified, // agent: 1
			results.ClassificationStateAgentErrored,    // agent error: 1
			results.ClassificationStateAgentCapped,     // unsettled: 1 (no category, not an error)
			results.ClassificationStateBudgetExhausted, // budget: 1
			results.ClassificationStateUnclassifiable,  // unclassifiable: 1
			// These three have a row but no settled category, so they count as
			// unsettled; the row-less failure stays unbucketed.
			results.ClassificationStateRegexUnmatched, // unsettled: 2
			results.ClassificationStateAgentRunning,   // unsettled: 3
			"",                                        // pending: failure with no classification row
		},
	})

	rows, _, err := store.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{})
	if err != nil {
		t.Fatalf("ListPrismTraceRows: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1", len(rows))
	}

	got := rows[0]
	assertCount := func(name string, actual, want int32) {
		t.Helper()
		if actual != want {
			t.Errorf("%s = %d, want %d", name, actual, want)
		}
	}
	assertCount("FailureCount", got.FailureCount, 10)
	assertCount("RegexCount", got.RegexCount, 2)
	assertCount("AgentCount", got.AgentCount, 1)
	assertCount("AgentErrorCount", got.AgentErrorCount, 1)
	assertCount("BudgetExhaustedCount", got.BudgetExhaustedCount, 1)
	assertCount("UnclassifiableCount", got.UnclassifiableCount, 1)
	assertCount("UnsettledCount", got.UnsettledCount, 3)
	// summary_text is the only signal separating an agent-written verdict from a
	// rule-written one, and it drives the verdict dot's wording.
	if !got.AgentDecided {
		t.Error("AgentDecided = false for an analysis carrying summary_text; the verdict dot would credit a rule")
	}
	// Only the row-less pending failure is counted in FailureCount and nowhere
	// else: 2+1+1+1+1 bucketed plus 3 unsettled leaves 1 unbucketed.
	bucketed := got.RegexCount + got.AgentCount + got.AgentErrorCount +
		got.BudgetExhaustedCount + got.UnclassifiableCount + got.UnsettledCount
	if got.FailureCount-bucketed != 1 {
		t.Errorf("unbucketed failures = %d, want 1 (no-row pending)", got.FailureCount-bucketed)
	}
}

func TestPrismTraceStore_StageCountsAbsent(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewRunAnalysisStore(pool)

	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)
	seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID: "wf-no-failures",
		childRunID: uuid.NewString(),
		hostnames:  []string{"node-01"},
		status:     runAnalysisStatusCompleted,
		// no summaryText: a rule-written verdict must read AgentDecided false
	})

	rows, _, err := store.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{})
	if err != nil {
		t.Fatalf("ListPrismTraceRows: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1", len(rows))
	}
	if rows[0].FailureCount != 0 {
		t.Errorf("FailureCount = %d, want 0 for a summary with no failures", rows[0].FailureCount)
	}
	if rows[0].AgentDecided {
		t.Error("AgentDecided = true for an analysis with no summary_text; the verdict dot would credit the agent")
	}
}

// prismTraceStagesJoin carries four predicates that bound the counts to one
// tenant's one summary, and this test is built so removing ANY ONE turns it red.
// Every id involved is a BIGSERIAL from a shared sequence, so tenants never
// collide naturally and each predicate would look safe for the wrong reason; the
// PKs are all (tenant_uuid, id), so an explicit duplicate id under a second
// tenant is legal and is the adversarial case. Tenant B therefore mirrors tenant
// A's summary id, run-result id and one failure id, owns exactly one failure with
// no classification, and owns a second summary of its own.
//
// The lateral returns one row per summary whatever the inner WHERE says, so every
// mutation shows up as a wrong count, never as a wrong row count:
//
//	r.tenant_uuid = s.tenant_uuid -> without it tenant A's rows for the colliding
//	    summary id are aggregated too, so FailureCount reads 4 instead of 1.
//	r.summary_id = s.id           -> without it tenant B's second summary's
//	    failures fold in, so FailureCount reads 3 instead of 1.
//	f.tenant_uuid = r.tenant_uuid -> without it tenant A's failures join tenant B's
//	    colliding result id, so FailureCount reads 4 instead of 1.
//	c.tenant_uuid = f.tenant_uuid -> without it tenant B's colliding failure id
//	    picks up tenant A's regex_matched row, so RegexCount stops being 0.
func TestPrismTraceStore_StageCountsTenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewRunAnalysisStore(pool)

	tenantA, tenantB := uuid.New(), uuid.New()
	ctxB := ctxForTenant(t, tenantB)
	ctx := t.Context()

	summaryA := seedPrismTraceRow(t, pool, tenantA, prismSeed{
		workflowID: "wf-tenant-a-stages",
		childRunID: uuid.NewString(),
		hostnames:  []string{"node-01"},
		status:     runAnalysisStatusCompleted,
		classificationStates: []string{
			results.ClassificationStateRegexMatched,
			results.ClassificationStateAgentClassified,
			results.ClassificationStateAgentErrored,
		},
	})

	var resultA, regexFailureA int64
	if err := pool.QueryRow(ctx, `
		SELECT id FROM screentest_run_results
		 WHERE tenant_uuid = @tenant_uuid AND summary_id = @summary_id`,
		pgx.NamedArgs{"tenant_uuid": tenantA, "summary_id": summaryA}).Scan(&resultA); err != nil {
		t.Fatalf("look up tenantA run_result: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT f.id
		  FROM screentest_test_failures f
		  JOIN screentest_failure_classifications c ON c.failure_id = f.id
		                                          AND c.tenant_uuid = f.tenant_uuid
		 WHERE f.tenant_uuid = @tenant_uuid AND c.state = @state`,
		pgx.NamedArgs{"tenant_uuid": tenantA, "state": results.ClassificationStateRegexMatched}).Scan(&regexFailureA); err != nil {
		t.Fatalf("look up tenantA regex-matched failure: %v", err)
	}

	childRunB := uuid.NewString()
	parentRunB := "parent-" + childRunB
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, 'wf-tenant-b-stages', @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
		pgx.NamedArgs{"tenant_uuid": tenantB, "run_id": parentRunB}); err != nil {
		t.Fatalf("seed tenantB run: %v", err)
	}
	var phaseRunB int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_phase_runs (tenant_uuid, screentest_run_id, workflow_id, phase_number)
		VALUES (@tenant_uuid, @screentest_run_id, @workflow_id, 1) RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenantB, "screentest_run_id": parentRunB, "workflow_id": "phase-wf-" + childRunB}).Scan(&phaseRunB); err != nil {
		t.Fatalf("seed tenantB phase_run: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_node_group_runs (tenant_uuid, phase_run_id, workflow_id, run_id, node_hostnames)
		VALUES (@tenant_uuid, @phase_run_id, @workflow_id, @run_id, @node_hostnames)`,
		pgx.NamedArgs{
			"tenant_uuid": tenantB, "phase_run_id": phaseRunB,
			"workflow_id": "child-wf-" + childRunB, "run_id": childRunB,
			"node_hostnames": []string{"node-02"},
		}); err != nil {
		t.Fatalf("seed tenantB node_group_run: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_run_summaries
			(tenant_uuid, id, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
		VALUES (@tenant_uuid, @id, @run_id, now(), '1.0.2', @test_type, 's3://test/r.json', false)`,
		pgx.NamedArgs{
			"tenant_uuid": tenantB, "id": summaryA, "run_id": childRunB,
			"test_type": results.TestTypeSNST,
		}); err != nil {
		t.Fatalf("seed tenantB summary with colliding id: %v", err)
	}

	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_run_results (tenant_uuid, id, summary_id, test_name, artifact_path, status)
		VALUES (@tenant_uuid, @id, @summary_id, 'nccl', '', @status)`,
		pgx.NamedArgs{
			"tenant_uuid": tenantB, "id": resultA, "summary_id": summaryA,
			"status": results.StatusFailed,
		}); err != nil {
		t.Fatalf("seed tenantB run_result with colliding id: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_test_failures (tenant_uuid, id, result_id, test_name, error_message)
		VALUES (@tenant_uuid, @id, @result_id, 'nccl-b', 'boom')`,
		pgx.NamedArgs{
			"tenant_uuid": tenantB, "id": regexFailureA, "result_id": resultA,
		}); err != nil {
		t.Fatalf("seed tenantB failure with colliding id: %v", err)
	}
	insertPrismAnalysis(t, pool, tenantB, summaryA, "completed", "")

	// A second tenant-B summary carrying its own failures. Without it, dropping the
	// r.summary_id = s.id correlation is undetectable: aggregating across all of
	// tenant B's failures would return the same answer as aggregating one summary's.
	seedPrismTraceRow(t, pool, tenantB, prismSeed{
		workflowID: "wf-tenant-b-second",
		childRunID: uuid.NewString(),
		hostnames:  []string{"node-03"},
		status:     runAnalysisStatusCompleted,
		classificationStates: []string{
			results.ClassificationStateRegexMatched,
			results.ClassificationStateAgentErrored,
		},
	})

	rows, _, err := store.ListPrismTraceRows(ctxB, ListPrismTraceRowsOptions{})
	if err != nil {
		t.Fatalf("ListPrismTraceRows tenantB: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("tenantB got %d rows, want 2", len(rows))
	}
	var collided *PrismTraceRow
	for _, r := range rows {
		if r.SummaryID == summaryA {
			collided = r
		}
	}
	if collided == nil {
		t.Fatalf("tenantB did not return the colliding summary id %d", summaryA)
	}
	if collided.FailureCount != 1 {
		t.Errorf("tenantB FailureCount = %d, want 1 — tenantA's failures joined tenantB's colliding result id", collided.FailureCount)
	}
	if collided.RegexCount != 0 {
		t.Errorf("tenantB RegexCount = %d, want 0 — tenantA's classification attached to tenantB's colliding failure id", collided.RegexCount)
	}
	if collided.AgentErrorCount != 0 {
		t.Errorf("tenantB AgentErrorCount = %d, want 0 — tenantA's errored classifications leaked", collided.AgentErrorCount)
	}

	// The detail read builds the stages lateral independently of the list read,
	// so its tenant correlation needs its own probe against the colliding ids.
	det, err := store.GetPrismTraceDetail(ctxB, summaryA)
	if err != nil {
		t.Fatalf("GetPrismTraceDetail tenantB: %v", err)
	}
	if det == nil {
		t.Fatalf("GetPrismTraceDetail tenantB returned nil for colliding summary id %d", summaryA)
	}
	if det.FailureCount != 1 {
		t.Errorf("tenantB detail FailureCount = %d, want 1 — tenantA's failures joined tenantB's colliding result id", det.FailureCount)
	}
	if det.RegexCount != 0 {
		t.Errorf("tenantB detail RegexCount = %d, want 0 — tenantA's classification attached to tenantB's colliding failure id", det.RegexCount)
	}
	if det.AgentErrorCount != 0 {
		t.Errorf("tenantB detail AgentErrorCount = %d, want 0 — tenantA's errored classifications leaked", det.AgentErrorCount)
	}
}

// TestPrismTraceStore drives the store's cases against one database.
func TestPrismTraceStore(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)

	t.Run("detail", func(t *testing.T) { testPrismTraceStore_Detail(t, pool) })
	t.Run("detail suppressed passing run", func(t *testing.T) { testPrismTraceStore_DetailSuppressedPassingRun(t, pool) })
	t.Run("detail not found", func(t *testing.T) { testPrismTraceStore_DetailNotFound(t, pool) })
	t.Run("detail tenant isolation", func(t *testing.T) { testPrismTraceStore_DetailTenantIsolation(t, pool) })
	t.Run("list rows", func(t *testing.T) { testPrismTraceStore_ListRows(t, pool) })
	t.Run("join legs are tenant scoped", func(t *testing.T) { testPrismTraceStore_JoinLegsAreTenantScoped(t, pool) })
	t.Run("passing summary analysis suppressed", func(t *testing.T) { testPrismTraceStore_PassingSummaryAnalysisSuppressed(t, pool) })
	t.Run("null hostnames", func(t *testing.T) { testPrismTraceStore_NullHostnames(t, pool) })
	t.Run("tenant isolation", func(t *testing.T) { testPrismTraceStore_TenantIsolation(t, pool) })
	t.Run("has rows", func(t *testing.T) { testPrismTraceStore_HasRows(t, pool) })
	t.Run("sort allowlist", func(t *testing.T) { testPrismTraceStore_SortAllowlist(t, pool) })
	t.Run("pagination", func(t *testing.T) { testPrismTraceStore_Pagination(t, pool) })
	t.Run("paging covers every row", func(t *testing.T) { testPrismTraceStore_PagingCoversEveryRow(t, pool) })
	t.Run("duplicate group run id does not fan out", func(t *testing.T) { testPrismTraceStore_DuplicateGroupRunIDDoesNotFanOut(t, pool) })
}
