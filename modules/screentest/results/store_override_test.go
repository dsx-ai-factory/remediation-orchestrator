// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

// seedFailedResult stores a result with one FAILED test and returns the summary ID and result ID.
func seedFailedResult(t *testing.T, store *Store, runID string) (summaryID, resultID int64) {
	t.Helper()
	ctx := context.Background()

	failedStatus := StatusFailed
	parsed := newTestParsedResult(runID,
		withOverallPassed(false),
		withTestResults([]*parser.ParsedTest{
			{
				TestName: "gpu_burn",
				Status:   StatusFailed,
				Nodes: []parser.ParsedNode{
					{Hostname: "node-001", HostStatus: &failedStatus},
				},
				Failures: []parser.ParsedFailure{
					{TestName: "gpu_burn", ErrorMessage: "GPU memory error"},
				},
			},
		}),
	)

	sid, err := store.StoreResult(ctx, parsed)
	if err != nil {
		t.Fatalf("seedFailedResult: StoreResult failed: %v", err)
	}

	results, err := store.GetResultsBySummaryID(ctx, sid)
	if err != nil {
		t.Fatalf("seedFailedResult: GetResultsBySummaryID failed: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("seedFailedResult: expected 1 result, got %d", len(results))
	}

	return sid, results[0].ID
}

// seedMixedResult stores a result with 1 PASSED and 1 FAILED test.
func seedMixedResult(t *testing.T, store *Store, runID string) (summaryID, failedResultID, passedResultID int64) {
	t.Helper()
	ctx := context.Background()

	failedStatus := StatusFailed
	passedStatus := StatusPassed
	parsed := newTestParsedResult(runID,
		withOverallPassed(false),
		withTestResults([]*parser.ParsedTest{
			{
				TestName: "healthcheck",
				Status:   StatusPassed,
				Nodes:    []parser.ParsedNode{{Hostname: "node-001", HostStatus: &passedStatus}},
			},
			{
				TestName: "gpu_burn",
				Status:   StatusFailed,
				Nodes:    []parser.ParsedNode{{Hostname: "node-001", HostStatus: &failedStatus}},
				Failures: []parser.ParsedFailure{{TestName: "gpu_burn", ErrorMessage: "GPU error"}},
			},
		}),
	)

	sid, err := store.StoreResult(ctx, parsed)
	if err != nil {
		t.Fatalf("seedMixedResult: StoreResult failed: %v", err)
	}

	results, err := store.GetResultsBySummaryID(ctx, sid)
	if err != nil {
		t.Fatalf("seedMixedResult: GetResultsBySummaryID failed: %v", err)
	}

	var fID, pID int64
	for _, r := range results {
		if r.Status == StatusFailed {
			fID = r.ID
		} else {
			pID = r.ID
		}
	}
	return sid, fID, pID
}

// seedMNSTFailedResult stores an MNST result with multiple nodes per test, mimicking production MNST data.
// Returns summaryID, resultID, and the list of hostnames.
func seedMNSTFailedResult(t *testing.T, store *Store, runID string, nodeCount int) (summaryID, resultID int64, hostnames []string) {
	t.Helper()
	ctx := context.Background()

	failedStatus := StatusFailed
	nodes := make([]parser.ParsedNode, nodeCount)
	hostnames = make([]string, nodeCount)
	for i := range nodeCount {
		hostnames[i] = fmt.Sprintf("mnst-node-%03d", i+1)
		nodes[i] = parser.ParsedNode{Hostname: hostnames[i], HostStatus: &failedStatus}
	}

	parsed := &parser.ParsedResult{
		Summary: &parser.ParsedSummary{
			RunID:         runID,
			TestTimestamp: time.Now(),
			SchemaVersion: "1.0.1",
			TestType:      TestTypeMNST,
			ResultPath:    "s3://bucket/mnst/results.json",
			OverallPassed: false,
			TotalTests:    1,
			PassedTests:   0,
			FailedTests:   1,
			SkippedTests:  0,
		},
		Results: []*parser.ParsedTest{
			{
				TestName: "nccl_loopback",
				Status:   StatusFailed,
				Nodes:    nodes,
				Failures: []parser.ParsedFailure{{TestName: "nccl_loopback", ErrorMessage: "NCCL bandwidth below threshold"}},
			},
		},
	}

	sid, err := store.StoreResult(ctx, parsed)
	if err != nil {
		t.Fatalf("seedMNSTFailedResult: StoreResult failed: %v", err)
	}

	results, err := store.GetResultsBySummaryID(ctx, sid)
	if err != nil || len(results) != 1 {
		t.Fatalf("seedMNSTFailedResult: GetResultsBySummaryID failed: %v (got %d results)", err, len(results))
	}

	return sid, results[0].ID, hostnames
}

func TestStoreOverrides(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewStore(pool, nil)

	truncate := func(t *testing.T) {
		t.Helper()
		_, err := pool.Exec(t.Context(), "TRUNCATE screentest_overrides, screentest_test_failures, screentest_run_results_nodes, screentest_run_result_metrics, screentest_run_results, screentest_run_summaries, screentest_runs RESTART IDENTITY CASCADE")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}
	}

	t.Run("TestClassifyTestResults_Transient", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		summaryID, resultID := seedFailedResult(t, store, "transient-run-001")

		overrides, err := store.ClassifyTestResults(ctx, []int64{resultID}, OverrideCategoryTransientFailure, "Network blip", "test-user")
		if err != nil {
			t.Fatalf("ClassifyTestResults failed: %v", err)
		}
		if len(overrides) != 1 {
			t.Fatalf("expected 1 override, got %d", len(overrides))
		}

		// Override should record FAILED -> FAILED
		o := overrides[0]
		if o.OriginalStatus != StatusFailed {
			t.Errorf("OriginalStatus = %q, want FAILED", o.OriginalStatus)
		}
		if o.NewStatus != StatusFailed {
			t.Errorf("NewStatus = %q, want FAILED (transient stays FAILED)", o.NewStatus)
		}
		if o.OverrideCategory != OverrideCategoryTransientFailure {
			t.Errorf("OverrideCategory = %q, want %q", o.OverrideCategory, OverrideCategoryTransientFailure)
		}

		// Result status should still be FAILED
		result, err := store.GetResult(ctx, resultID)
		if err != nil {
			t.Fatalf("GetResult failed: %v", err)
		}
		if result.Status != StatusFailed {
			t.Errorf("result status = %q, want FAILED (transient does not change status)", result.Status)
		}
		if !result.Overridden {
			t.Error("result.Overridden = false, want true")
		}

		// Summary should NOT change for transient
		var overallPassed bool
		var failedTests int
		err = pool.QueryRow(ctx, `SELECT overall_passed, failed_tests FROM screentest_run_summaries WHERE id = $1`, summaryID).Scan(&overallPassed, &failedTests)
		if err != nil {
			t.Fatalf("query summary failed: %v", err)
		}
		if overallPassed {
			t.Error("overall_passed = true, want false (transient does not cascade)")
		}
		if failedTests != 1 {
			t.Errorf("failed_tests = %d, want 1", failedTests)
		}
	})

	t.Run("TestClassifyTestResults_FalsePositive_Cascade", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		summaryID, resultID := seedFailedResult(t, store, "fp-run-001")

		overrides, err := store.ClassifyTestResults(ctx, []int64{resultID}, OverrideCategoryInfrastructureError, "Lustre mount flaky", "test-user")
		if err != nil {
			t.Fatalf("ClassifyTestResults failed: %v", err)
		}

		// Override should record FAILED -> PASSED
		o := overrides[0]
		if o.NewStatus != StatusPassed {
			t.Errorf("NewStatus = %q, want PASSED (false positive cascades)", o.NewStatus)
		}

		// Result status should change to PASSED
		result, err := store.GetResult(ctx, resultID)
		if err != nil {
			t.Fatalf("GetResult failed: %v", err)
		}
		if result.Status != StatusPassed {
			t.Errorf("result status = %q, want PASSED", result.Status)
		}

		// Node host_status should cascade to PASSED
		nodes, err := store.GetNodesByResultID(ctx, resultID)
		if err != nil {
			t.Fatalf("GetNodesByResultID failed: %v", err)
		}
		for _, n := range nodes {
			if n.HostStatus != nil && *n.HostStatus != StatusPassed {
				t.Errorf("node %s host_status = %q, want PASSED", n.Hostname, *n.HostStatus)
			}
		}

		// Summary should update: failed_tests=0, overall_passed=true
		var overallPassed bool
		var passedTests, failedTests, totalTests int
		err = pool.QueryRow(ctx, `
		SELECT overall_passed, passed_tests, failed_tests, total_tests
		FROM screentest_run_summaries WHERE id = $1`, summaryID).
			Scan(&overallPassed, &passedTests, &failedTests, &totalTests)
		if err != nil {
			t.Fatalf("query summary failed: %v", err)
		}
		if !overallPassed {
			t.Error("overall_passed = false, want true after FP cascade")
		}
		if failedTests != 0 {
			t.Errorf("failed_tests = %d, want 0", failedTests)
		}
		if passedTests != 1 {
			t.Errorf("passed_tests = %d, want 1", passedTests)
		}
		if totalTests != 1 {
			t.Errorf("total_tests = %d, want 1", totalTests)
		}
	})

	t.Run("TestClassifyTestResults_FalsePositive_MixedSummary", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		summaryID, failedID, _ := seedMixedResult(t, store, "fp-mixed-run-001")

		// Classify only the FAILED result as FP
		_, err := store.ClassifyTestResults(ctx, []int64{failedID}, OverrideCategoryInfrastructureError, "Infra flake", "test-user")
		if err != nil {
			t.Fatalf("ClassifyTestResults failed: %v", err)
		}

		// Summary: was 1 passed + 1 failed = 2 total. Now should be 2 passed + 0 failed.
		var overallPassed bool
		var passedTests, failedTests int
		err = pool.QueryRow(ctx, `
		SELECT overall_passed, passed_tests, failed_tests
		FROM screentest_run_summaries WHERE id = $1`, summaryID).
			Scan(&overallPassed, &passedTests, &failedTests)
		if err != nil {
			t.Fatalf("query summary failed: %v", err)
		}
		if !overallPassed {
			t.Error("overall_passed = false, want true (all failures resolved)")
		}
		if passedTests != 2 {
			t.Errorf("passed_tests = %d, want 2", passedTests)
		}
		if failedTests != 0 {
			t.Errorf("failed_tests = %d, want 0", failedTests)
		}
	})

	t.Run("TestClassifyTestResults_RejectNotFailed", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		_, _, passedResultID := seedMixedResult(t, store, "reject-passed-run-001")

		_, err := store.ClassifyTestResults(ctx, []int64{passedResultID}, OverrideCategoryTransientFailure, "reason", "test-user")
		if err == nil {
			t.Fatal("expected error classifying PASSED result, got nil")
		}
		if !errors.Is(err, ErrResultNotFailed) {
			t.Errorf("expected ErrResultNotFailed, got: %v", err)
		}
	})

	t.Run("TestClassifyTestResults_RejectNonexistent", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		_, err := store.ClassifyTestResults(ctx, []int64{999999}, OverrideCategoryTransientFailure, "reason", "test-user")
		if err == nil {
			t.Fatal("expected error for nonexistent result ID, got nil")
		}
		if !errors.Is(err, ErrInvalidInput) {
			t.Errorf("expected ErrInvalidInput, got: %v", err)
		}
	})

	t.Run("TestClassifyTestResults_Deduplication", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		_, resultID := seedFailedResult(t, store, "dedup-run-001")

		// Pass the same ID 5 times
		overrides, err := store.ClassifyTestResults(ctx, []int64{resultID, resultID, resultID, resultID, resultID}, OverrideCategoryTransientFailure, "dedup test", "test-user")
		if err != nil {
			t.Fatalf("ClassifyTestResults failed: %v", err)
		}
		if len(overrides) != 1 {
			t.Errorf("expected 1 override (deduped), got %d", len(overrides))
		}
	})

	t.Run("TestClassifyTestResults_ValidationErrors", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		tests := []struct {
			name        string
			resultIDs   []int64
			category    string
			reason      string
			performedBy string
			wantErr     string
		}{
			{"empty result_ids", nil, OverrideCategoryTransientFailure, "reason", "user", "result_ids cannot be empty"},
			{"invalid category", []int64{1}, "INVALID", "reason", "user", "invalid category"},
			{"empty reason", []int64{1}, OverrideCategoryTransientFailure, "", "user", "reason cannot be empty"},
			{"empty performedBy", []int64{1}, OverrideCategoryTransientFailure, "reason", "", "performed_by cannot be empty"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				_, err := store.ClassifyTestResults(ctx, tt.resultIDs, tt.category, tt.reason, tt.performedBy)
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if !errors.Is(err, ErrInvalidInput) {
					t.Errorf("expected ErrInvalidInput, got: %v", err)
				}
			})
		}
	})

	t.Run("TestClassifyTestResults_ReparseProtection", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		_, resultID := seedFailedResult(t, store, "reparse-run-001")

		// Classify as transient
		_, err := store.ClassifyTestResults(ctx, []int64{resultID}, OverrideCategoryTransientFailure, "transient", "test-user")
		if err != nil {
			t.Fatalf("ClassifyTestResults failed: %v", err)
		}

		// Try to re-store the same result — should be blocked by hasExistingOverrides
		reparsed := newTestParsedResult("reparse-run-001",
			withOverallPassed(true),
			withTestResults([]*parser.ParsedTest{
				{TestName: "gpu_burn", Status: StatusPassed, Nodes: []parser.ParsedNode{{Hostname: "node-001"}}},
			}),
		)

		_, err = store.StoreResult(ctx, reparsed)
		if err == nil {
			t.Fatal("expected ErrOverridesExist, got nil")
		}
		if !errors.Is(err, ErrOverridesExist) {
			t.Errorf("expected ErrOverridesExist, got: %v", err)
		}
	})

	t.Run("TestGetOverrides", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		_, resultID1 := seedFailedResult(t, store, "history-run-001")
		_, resultID2 := seedFailedResult(t, store, "history-run-002")

		// Classify both
		_, err := store.ClassifyTestResults(ctx, []int64{resultID1}, OverrideCategoryTransientFailure, "reason 1", "user-a")
		if err != nil {
			t.Fatalf("ClassifyTestResults (1) failed: %v", err)
		}
		_, err = store.ClassifyTestResults(ctx, []int64{resultID2}, OverrideCategoryInfrastructureError, "reason 2", "user-b")
		if err != nil {
			t.Fatalf("ClassifyTestResults (2) failed: %v", err)
		}

		// Query both
		overrides, err := store.GetOverrides(ctx, []int64{resultID1, resultID2})
		if err != nil {
			t.Fatalf("GetOverrides failed: %v", err)
		}

		if len(overrides[resultID1]) != 1 {
			t.Errorf("expected 1 override for result %d, got %d", resultID1, len(overrides[resultID1]))
		}
		if len(overrides[resultID2]) != 1 {
			t.Errorf("expected 1 override for result %d, got %d", resultID2, len(overrides[resultID2]))
		}

		if overrides[resultID1][0].OverrideCategory != OverrideCategoryTransientFailure {
			t.Errorf("result %d category = %q, want %q", resultID1, overrides[resultID1][0].OverrideCategory, OverrideCategoryTransientFailure)
		}
		if overrides[resultID2][0].OverrideCategory != OverrideCategoryInfrastructureError {
			t.Errorf("result %d category = %q, want %q", resultID2, overrides[resultID2][0].OverrideCategory, OverrideCategoryInfrastructureError)
		}
	})

	t.Run("TestGetOverrides_Empty", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		result, err := store.GetOverrides(ctx, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result != nil {
			t.Errorf("expected nil for empty input, got %v", result)
		}
	})

	t.Run("TestClassifyTestResults_MNST_FalsePositive_AllNodesCascade", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		summaryID, resultID, hostnames := seedMNSTFailedResult(t, store, "mnst-fp-run-001", 10)

		// Classify as false positive
		overrides, err := store.ClassifyTestResults(ctx, []int64{resultID}, OverrideCategoryInfrastructureError, "Lustre mount flaky", "test-user")
		if err != nil {
			t.Fatalf("ClassifyTestResults failed: %v", err)
		}
		if len(overrides) != 1 {
			t.Fatalf("expected 1 override, got %d", len(overrides))
		}

		// ALL 10 nodes should have host_status = PASSED
		nodes, err := store.GetNodesByResultID(ctx, resultID)
		if err != nil {
			t.Fatalf("GetNodesByResultID failed: %v", err)
		}
		if len(nodes) != len(hostnames) {
			t.Fatalf("expected %d nodes, got %d", len(hostnames), len(nodes))
		}
		for _, n := range nodes {
			if n.HostStatus == nil || *n.HostStatus != StatusPassed {
				status := "nil"
				if n.HostStatus != nil {
					status = *n.HostStatus
				}
				t.Errorf("node %s host_status = %s, want PASSED", n.Hostname, status)
			}
		}

		// Summary should show 0 failed, 1 passed, overall_passed = true
		var overallPassed bool
		var failedTests, passedTests int
		err = pool.QueryRow(ctx, `SELECT overall_passed, passed_tests, failed_tests FROM screentest_run_summaries WHERE id = $1`, summaryID).
			Scan(&overallPassed, &passedTests, &failedTests)
		if err != nil {
			t.Fatalf("query summary failed: %v", err)
		}
		if !overallPassed {
			t.Error("overall_passed = false, want true")
		}
		if failedTests != 0 {
			t.Errorf("failed_tests = %d, want 0", failedTests)
		}
	})

	t.Run("TestClassifyTestResults_BulkAcrossMultipleSummaries", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		sid1, rid1 := seedFailedResult(t, store, "bulk-run-001")
		sid2, rid2 := seedFailedResult(t, store, "bulk-run-002")
		sid3, rid3 := seedFailedResult(t, store, "bulk-run-003")

		// Classify all 3 as false positive in one call (spans 3 summaries)
		overrides, err := store.ClassifyTestResults(ctx, []int64{rid1, rid2, rid3}, OverrideCategoryInfrastructureError, "Bulk FP", "test-user")
		if err != nil {
			t.Fatalf("ClassifyTestResults failed: %v", err)
		}
		if len(overrides) != 3 {
			t.Fatalf("expected 3 overrides, got %d", len(overrides))
		}

		// All 3 summaries should be updated independently
		for _, sid := range []int64{sid1, sid2, sid3} {
			var overallPassed bool
			var failedTests int
			err := pool.QueryRow(ctx, `SELECT overall_passed, failed_tests FROM screentest_run_summaries WHERE id = $1`, sid).
				Scan(&overallPassed, &failedTests)
			if err != nil {
				t.Fatalf("query summary %d failed: %v", sid, err)
			}
			if !overallPassed {
				t.Errorf("summary %d: overall_passed = false, want true", sid)
			}
			if failedTests != 0 {
				t.Errorf("summary %d: failed_tests = %d, want 0", sid, failedTests)
			}
		}
	})

	t.Run("TestClassifyTestResults_TransientTwice_AppendsAudit", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		_, resultID := seedFailedResult(t, store, "double-transient-run-001")

		// First classification
		_, err := store.ClassifyTestResults(ctx, []int64{resultID}, OverrideCategoryTransientFailure, "First transient", "user-a")
		if err != nil {
			t.Fatalf("first ClassifyTestResults failed: %v", err)
		}

		// Second classification on same (still FAILED) result
		_, err = store.ClassifyTestResults(ctx, []int64{resultID}, OverrideCategoryTransientFailure, "Second transient", "user-b")
		if err != nil {
			t.Fatalf("second ClassifyTestResults failed: %v", err)
		}

		// Should have 2 audit records
		overrides, err := store.GetOverrides(ctx, []int64{resultID})
		if err != nil {
			t.Fatalf("GetOverrides failed: %v", err)
		}
		if len(overrides[resultID]) != 2 {
			t.Errorf("expected 2 overrides (audit trail), got %d", len(overrides[resultID]))
		}

		// Most recent should be from user-b (ordered DESC)
		if overrides[resultID][0].PerformedBy != "user-b" {
			t.Errorf("most recent override performed_by = %q, want user-b", overrides[resultID][0].PerformedBy)
		}
	})

	t.Run("TestClassifyTestResults_AllCategories_CorrectStatus", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		categories := []struct {
			category      string
			expectStatus  string
			shouldCascade bool
		}{
			{OverrideCategoryTransientFailure, StatusFailed, false},
			{OverrideCategoryInfrastructureError, StatusPassed, true},
			{OverrideCategoryTestConfigError, StatusPassed, true},
			{OverrideCategoryEnvironmentError, StatusPassed, true},
			{OverrideCategoryThresholdError, StatusPassed, true},
			{OverrideCategoryOther, StatusFailed, false},
		}

		for i, tc := range categories {
			t.Run(tc.category, func(t *testing.T) {
				runID := fmt.Sprintf("category-test-run-%03d", i)
				_, resultID := seedFailedResult(t, store, runID)

				overrides, err := store.ClassifyTestResults(ctx, []int64{resultID}, tc.category, "category test", "test-user")
				if err != nil {
					t.Fatalf("ClassifyTestResults failed: %v", err)
				}

				if overrides[0].NewStatus != tc.expectStatus {
					t.Errorf("NewStatus = %q, want %q for category %s", overrides[0].NewStatus, tc.expectStatus, tc.category)
				}

				result, err := store.GetResult(ctx, resultID)
				if err != nil {
					t.Fatalf("GetResult failed: %v", err)
				}
				if result.Status != tc.expectStatus {
					t.Errorf("result status = %q, want %q for category %s", result.Status, tc.expectStatus, tc.category)
				}
			})
		}
	})

	t.Run("TestClassifyTestResults_FailuresPreservedAfterFPCascade", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		_, resultID := seedFailedResult(t, store, "failures-preserved-run-001")

		// Verify failure exists before classification
		failuresBefore, err := store.GetFailuresByResultID(ctx, resultID)
		if err != nil {
			t.Fatalf("GetFailuresByResultID (before) failed: %v", err)
		}
		if len(failuresBefore) != 1 {
			t.Fatalf("expected 1 failure before classification, got %d", len(failuresBefore))
		}

		// Classify as false positive
		_, err = store.ClassifyTestResults(ctx, []int64{resultID}, OverrideCategoryInfrastructureError, "Infra flake", "test-user")
		if err != nil {
			t.Fatalf("ClassifyTestResults failed: %v", err)
		}

		// Failure records should still exist (audit trail preserved)
		failuresAfter, err := store.GetFailuresByResultID(ctx, resultID)
		if err != nil {
			t.Fatalf("GetFailuresByResultID (after) failed: %v", err)
		}
		if len(failuresAfter) != 1 {
			t.Errorf("expected 1 failure preserved after FP cascade, got %d", len(failuresAfter))
		}
		if failuresAfter[0].ErrorMessage != "GPU memory error" {
			t.Errorf("failure message changed: %q", failuresAfter[0].ErrorMessage)
		}
	})

	t.Run("TestClassifyTestResults_GetTests_ReflectsOverrides", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		// Seed a run and insert history so GetTests can resolve it
		_, resultID := seedFailedResult(t, store, "gettest-run-001")

		// Query FAILED results — should find our result
		beforeResult, err := store.GetTests(ctx, GetTestsOptions{
			StatusFilter: StatusFailed,
			Page:         1,
			PageSize:     100,
		})
		if err != nil {
			t.Fatalf("GetTests (before) failed: %v", err)
		}

		failedCountBefore := beforeResult.TotalCount

		// Classify as false positive
		_, err = store.ClassifyTestResults(ctx, []int64{resultID}, OverrideCategoryInfrastructureError, "FP test", "test-user")
		if err != nil {
			t.Fatalf("ClassifyTestResults failed: %v", err)
		}

		// Query FAILED results again — count should decrease
		afterResult, err := store.GetTests(ctx, GetTestsOptions{
			StatusFilter: StatusFailed,
			Page:         1,
			PageSize:     100,
		})
		if err != nil {
			t.Fatalf("GetTests (after) failed: %v", err)
		}

		if afterResult.TotalCount >= failedCountBefore {
			t.Errorf("FAILED count did not decrease after FP cascade: before=%d, after=%d", failedCountBefore, afterResult.TotalCount)
		}

		// Query PASSED results — should include the reclassified result with overridden=true
		passedResult, err := store.GetTests(ctx, GetTestsOptions{
			StatusFilter: StatusPassed,
			Page:         1,
			PageSize:     100,
		})
		if err != nil {
			t.Fatalf("GetTests (PASSED) failed: %v", err)
		}

		foundOverridden := false
		for _, row := range passedResult.Rows {
			if row.ResultID == resultID {
				if !row.Overridden {
					t.Error("overridden result in PASSED filter should have Overridden=true")
				}
				foundOverridden = true
			}
		}
		if !foundOverridden {
			t.Error("FP-classified result not found in PASSED filter results")
		}
	})

	t.Run("TestClassifyTestResults_RejectPartialBatch", func(t *testing.T) {
		truncate(t)
		ctx := t.Context()

		_, resultID := seedFailedResult(t, store, "partial-batch-run-001")

		_, err := store.ClassifyTestResults(ctx, []int64{resultID, 999999}, OverrideCategoryTransientFailure, "partial batch test", "test-user")
		if err == nil {
			t.Fatal("expected error for partial batch with nonexistent ID, got nil")
		}
		if !errors.Is(err, ErrInvalidInput) {
			t.Errorf("expected ErrInvalidInput, got: %v", err)
		}

		// Verify the valid result was NOT modified (atomic rejection)
		result, err := store.GetResult(ctx, resultID)
		if err != nil {
			t.Fatalf("GetResult failed: %v", err)
		}
		if result.Overridden {
			t.Error("valid result was modified despite batch rejection — transaction not atomic")
		}
	})
}
