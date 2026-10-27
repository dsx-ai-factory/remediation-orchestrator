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

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

// seededFailure is the id set for one tenant's run+summary+result+failure graph.
type seededFailure struct {
	summaryID int64
	resultID  int64
	failureID int64
}

// seedFailureForTenant seeds a run + summary + result + one FAILED failure with
// an EXPLICIT tenant_uuid, so isolation tests can prove the tenant predicate —
// not id uniqueness — enforces separation. run_id is caller-supplied so two
// tenants can deliberately share it.
func seedFailureForTenant(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, runID string) seededFailure {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "workflow_id": "wf-" + runID, "run_id": runID}); err != nil {
		t.Fatalf("seed run: %v", err)
	}

	var s seededFailure
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_summaries (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
		VALUES (@tenant_uuid, @run_id, now(), '1.0.2', @test_type, 's3://test/r.json', false)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "run_id": runID, "test_type": results.TestTypeSNST}).Scan(&s.summaryID); err != nil {
		t.Fatalf("seed summary: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
		VALUES (@tenant_uuid, @summary_id, 'nccl', '', @status)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "summary_id": s.summaryID, "status": results.StatusFailed}).Scan(&s.resultID); err != nil {
		t.Fatalf("seed result: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_test_failures (tenant_uuid, result_id, test_name, error_message)
		VALUES (@tenant_uuid, @result_id, 'nccl', 'boom')
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "result_id": s.resultID}).Scan(&s.failureID); err != nil {
		t.Fatalf("seed failure: %v", err)
	}
	return s
}

// TestFailureClassificationStore_TenantIsolation proves the classification
// read/write paths are tenant-scoped: a regex classification written under one
// tenant is invisible to the other, and state reads never cross tenants.
func TestFailureClassificationStore_TenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)

	tenantA, tenantB := uuid.New(), uuid.New()
	ctxA, ctxB := ctxForTenant(t, tenantA), ctxForTenant(t, tenantB)
	seedA := seedFailureForTenant(t, pool, tenantA, "shared-run")
	seedB := seedFailureForTenant(t, pool, tenantB, "shared-run")

	// Write a regex classification for tenant A's failure.
	if err := store.WriteRegexClassification(ctxA, WriteRegexClassificationArgs{
		FailureID: seedA.failureID, Category: "gpu", Severity: "high",
		NormalizedReason: "n", LikelyRootCause: "r", Confidence: 0.9,
	}); err != nil {
		t.Fatalf("WriteRegexClassification tenantA: %v", err)
	}

	// The parent failure_category is set for tenant A and untouched for B, even
	// if their failure_ids happen to coincide.
	catA, err := store.GetCanonicalCategoryForFailure(ctxA, seedA.failureID)
	if err != nil || catA != "GPU" {
		t.Errorf("GetCanonicalCategoryForFailure tenantA = %q err=%v, want GPU/nil", catA, err)
	}
	catB, err := store.GetCanonicalCategoryForFailure(ctxB, seedB.failureID)
	if err != nil || catB != "" {
		t.Errorf("GetCanonicalCategoryForFailure tenantB = %q err=%v, want empty/nil", catB, err)
	}

	// A state read for tenant A's summary sees its regex_matched failure; the
	// same read scoped to tenant B (on tenant A's summary id) sees nothing.
	gotA, err := store.GetFailuresByState(ctxA, seedA.summaryID, results.ClassificationStateRegexMatched)
	if err != nil || len(gotA) != 1 {
		t.Errorf("GetFailuresByState tenantA: len=%d err=%v, want 1/nil", len(gotA), err)
	}
	gotB, err := store.GetFailuresByState(ctxB, seedA.summaryID, results.ClassificationStateRegexMatched)
	if err != nil || len(gotB) != 0 {
		t.Errorf("GetFailuresByState tenantB on tenantA summary: len=%d err=%v, want 0/nil", len(gotB), err)
	}

	// tenant B's failure has no classification row — an agent lock acquire under
	// tenant B must not be satisfied by tenant A's regex_matched row.
	acquired, _, err := store.AcquireAgentLock(ctxB, seedB.failureID, "run-b")
	if err != nil {
		t.Fatalf("AcquireAgentLock tenantB: %v", err)
	}
	if acquired {
		t.Errorf("AcquireAgentLock tenantB acquired a lock, want false (no regex_unmatched row for B)")
	}
}

// History events land under the writing tenant, and the composite FK rejects
// cross-tenant writes.
func TestCorrectionHistory_TenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)

	tenantA, tenantB := uuid.New(), uuid.New()
	ctxA, ctxB := ctxForTenant(t, tenantA), ctxForTenant(t, tenantB)
	seedA := seedFailureForTenant(t, pool, tenantA, "hist-iso-run-a")
	seedB := seedFailureForTenant(t, pool, tenantB, "hist-iso-run-b")

	if err := store.UpsertCorrections(ctxA, []UpsertCorrectionArgs{{
		FailureID: seedA.failureID, OperatorCategory: ClassificationCategoryGPU,
		CorrectedBy: "op-a", Source: correctionSourceDirect,
	}}); err != nil {
		t.Fatalf("upsert tenantA: %v", err)
	}
	if err := store.UpsertCorrections(ctxB, []UpsertCorrectionArgs{{
		FailureID: seedB.failureID, OperatorCategory: ClassificationCategoryNetwork,
		CorrectedBy: "op-b", Source: correctionSourceDirect,
	}}); err != nil {
		t.Fatalf("upsert tenantB: %v", err)
	}

	for _, tc := range []struct {
		tenantUUID uuid.UUID
		failureID  int64
		wantBy     string
	}{
		{tenantA, seedA.failureID, "op-a"},
		{tenantB, seedB.failureID, "op-b"},
	} {
		events := queryCorrectionHistory(t, t.Context(), pool, tc.tenantUUID, tc.failureID)
		if len(events) != 1 || events[0].CorrectedBy != tc.wantBy {
			t.Errorf("history for tenant %s failure %d = %+v, want one event by %s",
				tc.tenantUUID, tc.failureID, events, tc.wantBy)
		}
	}
	var crossTenantEvents int
	if err := pool.QueryRow(t.Context(), `
		SELECT COUNT(*) FROM screentest_classification_correction_history
		 WHERE tenant_uuid = @tenant_uuid AND failure_id = @id`,
		pgx.NamedArgs{"tenant_uuid": tenantA, "id": seedB.failureID}).Scan(&crossTenantEvents); err != nil {
		t.Fatalf("count cross-tenant events: %v", err)
	}
	if crossTenantEvents != 0 {
		t.Errorf("tenant A holds %d events for tenant B's failure, want 0", crossTenantEvents)
	}

	// This id exists under another tenant, unlike the Atomic test's missing id.
	err := store.UpsertCorrections(ctxA, []UpsertCorrectionArgs{{
		FailureID: seedB.failureID, OperatorCategory: ClassificationCategoryGPU,
		CorrectedBy: "op-a", Source: correctionSourceDirect,
	}})
	if err == nil {
		t.Fatal("tenant A wrote a correction for tenant B's failure")
	}
	var rows int
	if qerr := pool.QueryRow(t.Context(), `
		SELECT COUNT(*) FROM screentest_classification_corrections
		 WHERE tenant_uuid = @tenant_uuid AND failure_id = @id`,
		pgx.NamedArgs{"tenant_uuid": tenantA, "id": seedB.failureID}).Scan(&rows); qerr != nil {
		t.Fatalf("count projections: %v", qerr)
	}
	if rows != 0 {
		t.Errorf("cross-tenant projection rows = %d, want 0", rows)
	}
	if events := queryCorrectionHistory(t, t.Context(), pool, tenantA, seedB.failureID); len(events) != 0 {
		t.Errorf("cross-tenant history events = %d, want 0", len(events))
	}
}

// TestRunAnalysisStore_TenantIsolation proves the run-analysis upsert and the
// classified-failures read are tenant-scoped.
func TestRunAnalysisStore_TenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	fcStore := NewFailureClassificationStore(pool)
	raStore := NewRunAnalysisStore(pool)

	tenantA, tenantB := uuid.New(), uuid.New()
	ctxA, ctxB := ctxForTenant(t, tenantA), ctxForTenant(t, tenantB)
	seedA := seedFailureForTenant(t, pool, tenantA, fmt.Sprintf("ra-run-%d", time.Now().UnixNano()))
	// Seed tenant B's graph so the cross-tenant reads have a real "other tenant"
	// to be isolated from, rather than an empty tenant.
	seedB := seedFailureForTenant(t, pool, tenantB, fmt.Sprintf("ra-run-%d", time.Now().UnixNano()+1))

	// Classify tenant A's failure so it qualifies for GetClassifiedFailures.
	if err := fcStore.WriteRegexClassification(ctxA, WriteRegexClassificationArgs{
		FailureID: seedA.failureID, Category: ClassificationCategoryGPU, Severity: "high", Confidence: 0.9,
	}); err != nil {
		t.Fatalf("classify tenantA: %v", err)
	}

	// UpsertRunAnalysis writes under tenant A; a read of tenant B's summary sees
	// no analysis row.
	if err := raStore.UpsertRunAnalysis(ctxA, UpsertRunAnalysisArgs{SummaryID: seedA.summaryID, Status: "completed"}); err != nil {
		t.Fatalf("UpsertRunAnalysis tenantA: %v", err)
	}
	var countB int
	if err := pool.QueryRow(context.Background(), `
		SELECT COUNT(*) FROM screentest_run_analyses WHERE tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantB}).Scan(&countB); err != nil {
		t.Fatalf("count tenantB analyses: %v", err)
	}
	if countB != 0 {
		t.Errorf("tenantB run_analyses count = %d, want 0", countB)
	}

	// GetClassifiedFailures for tenant A's summary returns its one classified
	// failure; scoped to tenant B (on tenant A's summary id) it returns none.
	if got, err := raStore.GetClassifiedFailures(ctxA, seedA.summaryID); err != nil || len(got) != 1 {
		t.Errorf("GetClassifiedFailures tenantA: len=%d err=%v, want 1/nil", len(got), err)
	}
	if got, err := raStore.GetClassifiedFailures(ctxB, seedA.summaryID); err != nil || len(got) != 0 {
		t.Errorf("GetClassifiedFailures tenantB on tenantA summary: len=%d err=%v, want 0/nil", len(got), err)
	}

	// The corrections leg joins on failure_id, so its tenant predicate is only
	// proven by a forced id collision: tenant B holding a correction at the SAME
	// failure_id as tenant A. The corrections FK is (tenant_uuid, failure_id),
	// so tenant B needs its own failure row at that id, and the shared BIGSERIAL
	// would never hand the same id to both tenants on its own — which is exactly
	// why a same-tenant-only fixture passes with the predicate deleted.
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO screentest_test_failures (tenant_uuid, id, result_id, test_name, error_message)
		VALUES (@tenant_uuid, @id, @result_id, 'nccl', 'boom')`,
		pgx.NamedArgs{"tenant_uuid": tenantB, "id": seedA.failureID, "result_id": seedB.resultID}); err != nil {
		t.Fatalf("seed tenantB failure at tenantA's id: %v", err)
	}
	seedCorrectionForTenant(t, pool, tenantB, seedA.failureID, "MEMORY")

	got, err := raStore.GetClassifiedFailures(ctxA, seedA.summaryID)
	if err != nil {
		t.Fatalf("GetClassifiedFailures tenantA after collision: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("GetClassifiedFailures tenantA after collision: len=%d, want 1 — a cross-tenant correction must not fan the row out either", len(got))
	}
	if got[0].OperatorCategory != nil {
		t.Errorf("tenantA read carries operator_category %q from tenantB's correction on the same failure_id; the cc.tenant_uuid predicate is not holding", *got[0].OperatorCategory)
	}
}

// seedCorrectionForTenant writes one operator correction under an explicit
// tenant so isolation tests prove the tenant predicate — not id uniqueness —
// separates the few-shot corrections read.
func seedCorrectionForTenant(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, failureID int64, category string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO screentest_classification_corrections
		  (tenant_uuid, failure_id, operator_category, corrected_by, corrected_at)
		VALUES (@tenant_uuid, @failure_id, @cat, 'op-test', now())`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "failure_id": failureID, "cat": category}); err != nil {
		t.Fatalf("seed correction: %v", err)
	}
}

// linkResultNode records that a result ran on a hostname under an explicit
// tenant — the (result_id, hostname) link a node's failure-history read joins on.
func linkResultNode(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, resultID int64, hostname string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO screentest_run_results_nodes (tenant_uuid, result_id, hostname, host_status)
		VALUES (@tenant_uuid, @result_id, @hostname, @status)`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "result_id": resultID, "hostname": hostname, "status": results.StatusFailed}); err != nil {
		t.Fatalf("seed result node: %v", err)
	}
}

// seedNodeHistoryForTenant writes n breakfix events for a hostname under an
// explicit tenant, so a test can give two tenants different counts on the same
// hostname and assert each sees only its own — not the combined total.
func seedNodeHistoryForTenant(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, hostname string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if _, err := pool.Exec(context.Background(), `
			INSERT INTO node_history (tenant_uuid, hostname, workflow_id, event_type, tags, occurred_at)
			VALUES (@tenant_uuid, @hostname, @wf, 'ENTERED_BREAKFIX', '{}'::jsonb, now())`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID, "hostname": hostname, "wf": fmt.Sprintf("wf-bx-%s-%d", tenantUUID.String()[:8], i)}); err != nil {
			t.Fatalf("seed node_history: %v", err)
		}
	}
}

// TestGetSimilarPastFailures_TenantIsolation proves the few-shot corrections
// read is tenant-scoped even when both tenants share a test_name (the natural
// join key), so one tenant's classifier prompt never ingests another tenant's
// operator corrections.
func TestGetSimilarPastFailures_TenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)

	tenantA, tenantB := uuid.New(), uuid.New()
	ctxA, ctxB := ctxForTenant(t, tenantA), ctxForTenant(t, tenantB)
	seedA := seedFailureForTenant(t, pool, tenantA, "sim-run-a")
	seedB := seedFailureForTenant(t, pool, tenantB, "sim-run-b")
	seedCorrectionForTenant(t, pool, tenantA, seedA.failureID, "NETWORK")
	seedCorrectionForTenant(t, pool, tenantB, seedB.failureID, "GPU")

	// seedFailureForTenant gives both failures test_name 'nccl', so only the
	// tenant predicate can keep the corrections apart.
	gotA, err := store.GetSimilarPastFailures(ctxA, "nccl")
	if err != nil {
		t.Fatalf("GetSimilarPastFailures tenantA: %v", err)
	}
	if len(gotA) != 1 || gotA[0].OperatorCategory != "NETWORK" {
		t.Errorf("tenantA = %+v, want exactly its own NETWORK correction", gotA)
	}
	gotB, err := store.GetSimilarPastFailures(ctxB, "nccl")
	if err != nil {
		t.Fatalf("GetSimilarPastFailures tenantB: %v", err)
	}
	if len(gotB) != 1 || gotB[0].OperatorCategory != "GPU" {
		t.Errorf("tenantB = %+v, want exactly its own GPU correction", gotB)
	}
}

// TestGetNodeFailureHistory_TenantIsolation proves breakfix counts and recent
// failures are tenant-scoped even when two tenants share a hostname (hostnames
// recycle across hardware).
func TestGetNodeFailureHistory_TenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)

	tenantA, tenantB := uuid.New(), uuid.New()
	ctxA := ctxForTenant(t, tenantA)
	seedA := seedFailureForTenant(t, pool, tenantA, "hist-run-a")
	seedB := seedFailureForTenant(t, pool, tenantB, "hist-run-b")

	const host = "node-shared"
	linkResultNode(t, pool, tenantA, seedA.resultID, host)
	linkResultNode(t, pool, tenantB, seedB.resultID, host)
	seedNodeHistoryForTenant(t, pool, tenantA, host, 2)
	seedNodeHistoryForTenant(t, pool, tenantB, host, 5)

	got, err := store.GetNodeFailureHistory(ctxA, host, 90*24*time.Hour)
	if err != nil {
		t.Fatalf("GetNodeFailureHistory tenantA: %v", err)
	}
	if got.BreakfixCount != 2 {
		t.Errorf("tenantA BreakfixCount = %d, want 2 (must not see tenantB's 5)", got.BreakfixCount)
	}
	if len(got.RecentFailures) != 1 {
		t.Errorf("tenantA RecentFailures = %d, want 1 (only its own)", len(got.RecentFailures))
	}
}

func TestGetFailuresWithClassificationsForSummary(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)
	tenantA := uuid.New()
	ctxA := ctxForTenant(t, tenantA)

	t.Run("zero_failures", func(t *testing.T) {
		seed := seedFailureForTenant(t, pool, tenantA, "zf-run")
		if _, err := pool.Exec(context.Background(),
			`DELETE FROM screentest_test_failures WHERE tenant_uuid = $1 AND id = $2`,
			tenantA, seed.failureID); err != nil {
			t.Fatalf("delete failure: %v", err)
		}
		got, err := store.GetFailuresWithClassificationsForSummary(ctxA, seed.summaryID)
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if got == nil {
			t.Fatal("got nil, want empty non-nil slice")
		}
		if len(got) != 0 {
			t.Errorf("len = %d, want 0", len(got))
		}
	})

	t.Run("unclassified_failure", func(t *testing.T) {
		seed := seedFailureForTenant(t, pool, tenantA, "uc-run")
		got, err := store.GetFailuresWithClassificationsForSummary(ctxA, seed.summaryID)
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if len(got) != 1 {
			t.Fatalf("len = %d, want 1", len(got))
		}
		if got[0].Failure == nil || got[0].Failure.ID != seed.failureID {
			t.Errorf("failure id = %v, want %d", got[0].Failure, seed.failureID)
		}
		if got[0].Classification != nil {
			t.Errorf("classification = %v, want nil (pending by absence)", got[0].Classification)
		}
		if got[0].Correction != nil {
			t.Errorf("correction = %v, want nil", got[0].Correction)
		}
		if got[0].Hostnames == nil || len(got[0].Hostnames) != 0 {
			t.Errorf("hostnames = %v, want empty non-nil (result has no node rows)", got[0].Hostnames)
		}
	})

	t.Run("hostnames_deduped_sorted", func(t *testing.T) {
		seed := seedFailureForTenant(t, pool, tenantA, "hn-run")
		// Out of order with a duplicate, so passing proves the read dedupes and
		// sorts rather than echoing insertion order.
		for _, h := range []string{"node-02", "node-01", "node-02"} {
			linkResultNode(t, pool, tenantA, seed.resultID, h)
		}
		// A peer that passed took part in the result but did not contribute
		// to the failure; the read must leave it out.
		if _, err := pool.Exec(context.Background(), `
			INSERT INTO screentest_run_results_nodes (tenant_uuid, result_id, hostname, host_status)
			VALUES (@tenant_uuid, @result_id, 'node-00', 'PASSED')`,
			pgx.NamedArgs{"tenant_uuid": tenantA, "result_id": seed.resultID}); err != nil {
			t.Fatalf("seed passed node: %v", err)
		}
		got, err := store.GetFailuresWithClassificationsForSummary(ctxA, seed.summaryID)
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if len(got) != 1 {
			t.Fatalf("len = %d, want 1", len(got))
		}
		want := []string{"node-01", "node-02"}
		if !slices.Equal(got[0].Hostnames, want) {
			t.Errorf("hostnames = %v, want %v", got[0].Hostnames, want)
		}
	})

	t.Run("classified_no_correction", func(t *testing.T) {
		seed := seedFailureForTenant(t, pool, tenantA, "cls-run")
		if err := store.WriteRegexClassification(ctxA, WriteRegexClassificationArgs{
			FailureID:        seed.failureID,
			Category:         "GPU",
			Severity:         "high",
			NormalizedReason: "normalized",
			LikelyRootCause:  "root",
			Confidence:       0.9,
		}); err != nil {
			t.Fatalf("WriteRegexClassification: %v", err)
		}
		got, err := store.GetFailuresWithClassificationsForSummary(ctxA, seed.summaryID)
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if len(got) != 1 {
			t.Fatalf("len = %d, want 1", len(got))
		}
		if got[0].Classification == nil {
			t.Fatal("classification nil, want non-nil")
		}
		if got[0].Classification.State != results.ClassificationStateRegexMatched {
			t.Errorf("state = %q, want %q", got[0].Classification.State, results.ClassificationStateRegexMatched)
		}
		if got[0].Correction != nil {
			t.Errorf("correction = %v, want nil", got[0].Correction)
		}
	})

	t.Run("classified_with_correction", func(t *testing.T) {
		seed := seedFailureForTenant(t, pool, tenantA, "corr-run")
		if err := store.WriteRegexClassification(ctxA, WriteRegexClassificationArgs{
			FailureID:        seed.failureID,
			Category:         "GPU",
			Severity:         "high",
			NormalizedReason: "normalized",
			LikelyRootCause:  "root",
			Confidence:       0.9,
		}); err != nil {
			t.Fatalf("WriteRegexClassification: %v", err)
		}
		// 'MEMORY' differs from both the parent's GPU and the operator's NETWORK,
		// so asserting it proves the read returns the corrections snapshot.
		if _, err := pool.Exec(context.Background(), `
			INSERT INTO screentest_classification_corrections
			  (tenant_uuid, failure_id, operator_category, original_category, corrected_by, corrected_at)
			VALUES (@tenant_uuid, @failure_id, 'NETWORK', 'MEMORY', 'op-test', now())`,
			pgx.NamedArgs{"tenant_uuid": tenantA, "failure_id": seed.failureID}); err != nil {
			t.Fatalf("insert correction: %v", err)
		}
		got, err := store.GetFailuresWithClassificationsForSummary(ctxA, seed.summaryID)
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if len(got) != 1 {
			t.Fatalf("len = %d, want 1", len(got))
		}
		if got[0].Classification == nil {
			t.Fatal("classification nil, want non-nil")
		}
		if got[0].Correction == nil {
			t.Fatal("correction nil, want non-nil")
		}
		if got[0].Correction.OperatorCategory == nil || *got[0].Correction.OperatorCategory != "NETWORK" {
			t.Errorf("operator_category = %v, want NETWORK", got[0].Correction.OperatorCategory)
		}
		if got[0].Correction.OriginalCategory == nil || *got[0].Correction.OriginalCategory != "MEMORY" {
			t.Errorf("original_category = %v, want MEMORY (the classification snapshot the operator corrected)", got[0].Correction.OriginalCategory)
		}
	})

	t.Run("correction_without_label", func(t *testing.T) {
		seed := seedFailureForTenant(t, pool, tenantA, "nolabel-run")
		if _, err := pool.Exec(context.Background(), `
			INSERT INTO screentest_classification_corrections
				(tenant_uuid, failure_id, corrected_by, corrected_at, mapped_from_override_category)
			VALUES ($1, $2, 'op-test', now(), $3)`,
			tenantA, seed.failureID, results.OverrideCategoryTransientFailure); err != nil {
			t.Fatalf("insert unlabelled correction: %v", err)
		}
		got, err := store.GetFailuresWithClassificationsForSummary(ctxA, seed.summaryID)
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if len(got) != 1 {
			t.Fatalf("len = %d, want 1", len(got))
		}
		if got[0].Correction == nil {
			t.Fatal("correction nil, want non-nil (advance-without-label row must surface)")
		}
		if got[0].Correction.OperatorCategory != nil {
			t.Errorf("operator_category = %v, want nil", got[0].Correction.OperatorCategory)
		}
		if got[0].Correction.OriginalCategory != nil {
			t.Errorf("original_category = %v, want nil (nothing classified before the operator acted)", got[0].Correction.OriginalCategory)
		}
		if got[0].Correction.MappedFromOverrideCategory == nil ||
			*got[0].Correction.MappedFromOverrideCategory != results.OverrideCategoryTransientFailure {
			t.Errorf("mapped_from_override_category = %v, want %q",
				got[0].Correction.MappedFromOverrideCategory, results.OverrideCategoryTransientFailure)
		}
		if got[0].Correction.CorrectedBy == "" {
			t.Error("corrected_by empty, want non-empty")
		}
		if got[0].ReviewState() != results.ReviewCorrectedOnly {
			t.Errorf("review state = %q, want %q", got[0].ReviewState(), results.ReviewCorrectedOnly)
		}
	})

	t.Run("ordered_by_failure_id", func(t *testing.T) {
		seed := seedFailureForTenant(t, pool, tenantA, "ord-run")
		var failureID2 int64
		if err := pool.QueryRow(context.Background(), `
			INSERT INTO screentest_test_failures (tenant_uuid, result_id, test_name, error_message)
			VALUES ($1, $2, 'nccl2', 'boom2')
			RETURNING id`, tenantA, seed.resultID).Scan(&failureID2); err != nil {
			t.Fatalf("insert second failure: %v", err)
		}
		got, err := store.GetFailuresWithClassificationsForSummary(ctxA, seed.summaryID)
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if len(got) != 2 {
			t.Fatalf("len = %d, want 2", len(got))
		}
		if got[0].Failure.ID > got[1].Failure.ID {
			t.Errorf("not ordered ASC: ids %d, %d", got[0].Failure.ID, got[1].Failure.ID)
		}
	})
}

func TestGetFailuresWithClassificationsForSummary_TenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)

	// Bites when WHERE f.tenant_uuid = @tenant_uuid is removed: ctxB reads tenantA's failure.
	t.Run("failures_predicate", func(t *testing.T) {
		tenantA, tenantB := uuid.New(), uuid.New()
		ctxA, ctxB := ctxForTenant(t, tenantA), ctxForTenant(t, tenantB)
		seedA := seedFailureForTenant(t, pool, tenantA, "fp-run")

		gotB, err := store.GetFailuresWithClassificationsForSummary(ctxB, seedA.summaryID)
		if err != nil {
			t.Fatalf("ctxB err = %v, want nil", err)
		}
		if len(gotB) != 0 {
			t.Errorf("ctxB len = %d, want 0 (foreign tenant must not read owning tenant's failure)", len(gotB))
		}
		gotA, err := store.GetFailuresWithClassificationsForSummary(ctxA, seedA.summaryID)
		if err != nil {
			t.Fatalf("ctxA err = %v, want nil", err)
		}
		if len(gotA) != 1 {
			t.Errorf("ctxA len = %d, want 1 (owning tenant must read its own failure)", len(gotA))
		}
	})

	// BIGSERIAL increments globally, so bare IDs never collide across tenants in a
	// fresh test DB — the JOIN tenant predicates are not individually bitable here.
	t.Run("classifications_predicate", func(t *testing.T) {
		tenantA, tenantB := uuid.New(), uuid.New()
		ctxA, ctxB := ctxForTenant(t, tenantA), ctxForTenant(t, tenantB)
		seedA := seedFailureForTenant(t, pool, tenantA, "cp-run")
		if err := store.WriteRegexClassification(ctxA, WriteRegexClassificationArgs{
			FailureID:        seedA.failureID,
			Category:         "GPU",
			Severity:         "high",
			NormalizedReason: "n",
			LikelyRootCause:  "r",
			Confidence:       0.9,
		}); err != nil {
			t.Fatalf("WriteRegexClassification: %v", err)
		}

		gotB, err := store.GetFailuresWithClassificationsForSummary(ctxB, seedA.summaryID)
		if err != nil {
			t.Fatalf("ctxB err = %v, want nil", err)
		}
		if len(gotB) != 0 {
			t.Errorf("ctxB len = %d, want 0", len(gotB))
		}
		gotA, err := store.GetFailuresWithClassificationsForSummary(ctxA, seedA.summaryID)
		if err != nil {
			t.Fatalf("ctxA err = %v, want nil", err)
		}
		if len(gotA) != 1 {
			t.Fatalf("ctxA len = %d, want 1", len(gotA))
		}
		if gotA[0].Classification == nil {
			t.Error("ctxA classification nil, want non-nil")
		}
	})

	// BIGSERIAL never hands two tenants the same result id in a fresh test DB, so
	// this seeds tenant B's result with tenant A's id explicitly — otherwise the
	// nodes join's tenant predicate could be dropped without any test noticing.
	t.Run("nodes_predicate", func(t *testing.T) {
		tenantA, tenantB := uuid.New(), uuid.New()
		ctxA := ctxForTenant(t, tenantA)
		seedA := seedFailureForTenant(t, pool, tenantA, "np-run")
		linkResultNode(t, pool, tenantA, seedA.resultID, "node-01")

		seedB := seedFailureForTenant(t, pool, tenantB, "np-run-b")
		if _, err := pool.Exec(context.Background(), `
			INSERT INTO screentest_run_results (tenant_uuid, id, summary_id, test_name, artifact_path, status)
			VALUES (@tenant_uuid, @id, @summary_id, 'nccl', '', @status)`,
			pgx.NamedArgs{"tenant_uuid": tenantB, "id": seedA.resultID, "summary_id": seedB.summaryID, "status": results.StatusFailed}); err != nil {
			t.Fatalf("seed colliding result id for tenantB: %v", err)
		}
		linkResultNode(t, pool, tenantB, seedA.resultID, "node-02")

		gotA, err := store.GetFailuresWithClassificationsForSummary(ctxA, seedA.summaryID)
		if err != nil {
			t.Fatalf("ctxA err = %v, want nil", err)
		}
		if len(gotA) != 1 {
			t.Fatalf("ctxA len = %d, want 1", len(gotA))
		}
		want := []string{"node-01"}
		if !slices.Equal(gotA[0].Hostnames, want) {
			t.Errorf("hostnames = %v, want %v (tenantB's node row on the same result id must not leak)", gotA[0].Hostnames, want)
		}
	})

	t.Run("corrections_predicate", func(t *testing.T) {
		tenantA, tenantB := uuid.New(), uuid.New()
		ctxA, ctxB := ctxForTenant(t, tenantA), ctxForTenant(t, tenantB)
		seedA := seedFailureForTenant(t, pool, tenantA, "corrp-run")
		if err := store.WriteRegexClassification(ctxA, WriteRegexClassificationArgs{
			FailureID:        seedA.failureID,
			Category:         "GPU",
			Severity:         "high",
			NormalizedReason: "n",
			LikelyRootCause:  "r",
			Confidence:       0.9,
		}); err != nil {
			t.Fatalf("WriteRegexClassification: %v", err)
		}
		seedCorrectionForTenant(t, pool, tenantA, seedA.failureID, "NETWORK")

		gotB, err := store.GetFailuresWithClassificationsForSummary(ctxB, seedA.summaryID)
		if err != nil {
			t.Fatalf("ctxB err = %v, want nil", err)
		}
		if len(gotB) != 0 {
			t.Errorf("ctxB len = %d, want 0", len(gotB))
		}
		gotA, err := store.GetFailuresWithClassificationsForSummary(ctxA, seedA.summaryID)
		if err != nil {
			t.Fatalf("ctxA err = %v, want nil", err)
		}
		if len(gotA) != 1 {
			t.Fatalf("ctxA len = %d, want 1", len(gotA))
		}
		if gotA[0].Correction == nil {
			t.Error("ctxA correction nil, want non-nil")
		}
	})
}
