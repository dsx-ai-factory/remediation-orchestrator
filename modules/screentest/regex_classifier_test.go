// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

type activityTestFailure struct {
	errMsg   string
	testName string
}

// assertMatched checks that a post-activity row has the expected regex
// classification applied — exact category and severity on the failure row,
// state 'regex_matched' with source 'regex' on the classification row.
func assertMatched(t *testing.T, label string, row *results.FailureWithClassification, wantCategory, wantSeverity string, wantConfidence float64) {
	t.Helper()
	if row == nil || row.Failure == nil {
		t.Fatalf("%s: row not found", label)
	}
	if row.Classification == nil {
		t.Fatalf("%s: classification row missing", label)
	}
	if row.Classification.State != results.ClassificationStateRegexMatched {
		t.Errorf("%s state: got %q, want %q", label, row.Classification.State, results.ClassificationStateRegexMatched)
	}
	if row.Classification.Source == nil || *row.Classification.Source != results.ClassifierSourceRegex {
		t.Errorf("%s source: got %v, want %q", label, row.Classification.Source, results.ClassifierSourceRegex)
	}
	if row.Failure.FailureCategory == nil || *row.Failure.FailureCategory != wantCategory {
		t.Errorf("%s failure_category: got %v, want %q", label, row.Failure.FailureCategory, wantCategory)
	}
	if row.Failure.FailureSeverity == nil || *row.Failure.FailureSeverity != wantSeverity {
		t.Errorf("%s failure_severity: got %v, want %q", label, row.Failure.FailureSeverity, wantSeverity)
	}
	if row.Classification.Confidence == nil || *row.Classification.Confidence != wantConfidence {
		t.Errorf("%s confidence: got %v, want %v", label, row.Classification.Confidence, wantConfidence)
	}
}

// fetchFailuresBySummary returns every failure row for a summary, joined with
// its classification (or nil classification if pending). Used to read
// post-activity state for every seeded row.
func fetchFailuresBySummary(t *testing.T, ctx context.Context, pool *pgxpool.Pool, summaryID int64) []*results.FailureWithClassification {
	t.Helper()
	rows, err := pool.Query(ctx, `
		SELECT f.id, f.result_id, f.test_name, f.test_step, f.error_message,
		       f.normalized_reason, f.failure_category, f.failure_severity, f.likely_root_cause,
		       f.created_at,
		       c.failure_id, c.state, c.source, c.confidence,
		       c.shadow_agent_category, c.shadow_agent_confidence,
		       c.created_at, c.updated_at
		FROM screentest_test_failures f
		JOIN screentest_run_results r ON f.result_id = r.id
		LEFT JOIN screentest_failure_classifications c ON c.failure_id = f.id
		WHERE r.summary_id = @summary_id
		ORDER BY f.id ASC`, pgx.NamedArgs{"summary_id": summaryID})
	if err != nil {
		t.Fatalf("query failures: %v", err)
	}
	defer rows.Close()
	var out []*results.FailureWithClassification
	for rows.Next() {
		f := &results.ScreentestTestFailure{}
		var (
			cFailureID             *int64
			cState                 *string
			cSource                *string
			cConfidence            *float64
			cShadowAgentCategory   *string
			cShadowAgentConfidence *float64
			cCreatedAt, cUpdatedAt *time.Time
		)
		if err := rows.Scan(
			&f.ID, &f.ResultID, &f.TestName, &f.TestStep, &f.ErrorMessage,
			&f.NormalizedReason, &f.FailureCategory, &f.FailureSeverity, &f.LikelyRootCause,
			&f.CreatedAt,
			&cFailureID, &cState, &cSource, &cConfidence,
			&cShadowAgentCategory, &cShadowAgentConfidence,
			&cCreatedAt, &cUpdatedAt,
		); err != nil {
			t.Fatalf("scan failure+classification: %v", err)
		}
		row := &results.FailureWithClassification{Failure: f}
		if cFailureID != nil {
			row.Classification = &results.FailureClassification{
				FailureID:             *cFailureID,
				State:                 *cState,
				Source:                cSource,
				Confidence:            cConfidence,
				ShadowAgentCategory:   cShadowAgentCategory,
				ShadowAgentConfidence: cShadowAgentConfidence,
				CreatedAt:             *cCreatedAt,
				UpdatedAt:             *cUpdatedAt,
			}
		}
		out = append(out, row)
	}
	return out
}

// seedFailuresForActivity inserts a fresh run + summary + result + N pending
// failures with caller-provided error_message + test_name. Returns the summaryID.
func seedFailuresForActivity(t *testing.T, ctx context.Context, pool *pgxpool.Pool, failures []activityTestFailure) int64 {
	t.Helper()
	runID := fmt.Sprintf("run-act-%d", time.Now().UnixNano())
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "workflow_id": "wf-" + runID, "run_id": runID}); err != nil {
		t.Fatalf("seed run: %v", err)
	}
	var summaryID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_summaries
		  (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
		VALUES (@tenant_uuid, @run_id, now(), '1.0.2', @test_type, 's3://test/r.json', false)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": runID, "test_type": results.TestTypeSNST}).Scan(&summaryID); err != nil {
		t.Fatalf("seed summary: %v", err)
	}
	var resultID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
		VALUES (@tenant_uuid, @summary_id, 'test-suite', '', @status)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "summary_id": summaryID, "status": results.StatusFailed}).Scan(&resultID); err != nil {
		t.Fatalf("seed result: %v", err)
	}
	for _, f := range failures {
		if _, err := pool.Exec(ctx, `
			INSERT INTO screentest_test_failures (tenant_uuid, result_id, test_name, error_message)
			VALUES (@tenant_uuid, @rid, @name, @msg)`,
			pgx.NamedArgs{
				"tenant_uuid": tenant.DefaultTenantUUID,
				"rid":         resultID,
				"name":        f.testName,
				"msg":         f.errMsg,
			}); err != nil {
			t.Fatalf("seed failure: %v", err)
		}
	}
	return summaryID
}

// execRegexActivity runs sta.runRegexClassification via a Temporal test
// activity environment so activity.RecordHeartbeat has a valid context.
func execRegexActivity(t *testing.T, sta *screentestActivities, args runRegexClassificationArgs) (*runRegexClassificationResult, error) {
	t.Helper()
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(sta.runRegexClassification)
	val, err := env.ExecuteActivity(sta.runRegexClassification, args)
	if err != nil {
		return nil, err
	}
	var result runRegexClassificationResult
	if err := val.Get(&result); err != nil {
		t.Fatalf("decode activity result: %v", err)
	}
	return &result, nil
}

func TestRunRegexClassification_Activity(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)
	store := NewFailureClassificationStore(pool)

	buildActivities := func() *screentestActivities {
		return &screentestActivities{module: &Module{
			pool:                pool,
			logger:              logger,
			config:              &ModuleConfig{},
			classificationStore: store,
		}}
	}

	t.Run("classifies match and miss rows with correct per-row state", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		sta := buildActivities()
		summaryID := seedFailuresForActivity(t, t.Context(), pool, []activityTestFailure{
			{errMsg: "GPU memory error on device 0", testName: "nvssvt_memtest"},      // rule 1 -> gpu
			{errMsg: "NCCL transport failed", testName: "multinccl_run"},              // rule 4 -> network
			{errMsg: "completely unrelated thing happened", testName: "mystery_test"}, // no match
		})

		result, err := execRegexActivity(t, sta, runRegexClassificationArgs{SummaryID: summaryID})
		if err != nil {
			t.Fatalf("runRegexClassification: %v", err)
		}
		if result.Matched != 2 {
			t.Errorf("matched: got %d, want 2", result.Matched)
		}
		if result.Unmatched != 1 {
			t.Errorf("unmatched: got %d, want 1", result.Unmatched)
		}

		unclassified, err := store.GetFailuresWithoutClassifications(t.Context(), summaryID)
		if err != nil {
			t.Fatalf("GetFailuresWithoutClassifications: %v", err)
		}
		if len(unclassified) != 0 {
			t.Errorf("expected 0 unclassified after classification, got %d", len(unclassified))
		}

		// Full post-state tuple — count assertions above don't catch wrong
		// source, missing severity/reason, or swapped categories.
		rows := fetchFailuresBySummary(t, t.Context(), pool, summaryID)
		byTestName := make(map[string]*results.FailureWithClassification, len(rows))
		for _, r := range rows {
			byTestName[r.Failure.TestName] = r
		}

		memtest := byTestName["nvssvt_memtest"]
		assertMatched(t, "nvssvt_memtest", memtest, "GPU", "critical", 0.85)
		multinccl := byTestName["multinccl_run"]
		assertMatched(t, "multinccl_run", multinccl, "NETWORK", "high", 0.85)

		mystery := byTestName["mystery_test"]
		if mystery.Classification == nil {
			t.Fatalf("mystery_test: classification row missing after MarkRegexUnmatched")
		}
		if mystery.Classification.State != results.ClassificationStateRegexUnmatched {
			t.Errorf("mystery_test state: got %q, want %q", mystery.Classification.State, results.ClassificationStateRegexUnmatched)
		}
		if mystery.Classification.Source != nil {
			t.Errorf("mystery_test source: got %v, want nil (agent owns it)", mystery.Classification.Source)
		}
	})

	t.Run("zero unclassified failures returns zero counts", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		sta := buildActivities()
		summaryID := seedFailuresForActivity(t, t.Context(), pool, nil)
		result, err := execRegexActivity(t, sta, runRegexClassificationArgs{SummaryID: summaryID})
		if err != nil {
			t.Fatalf("runRegexClassification: %v", err)
		}
		if result.Matched != 0 || result.Unmatched != 0 {
			t.Errorf("zero pending: got matched=%d unmatched=%d, want both 0", result.Matched, result.Unmatched)
		}
	})

	t.Run("invalid summaryID returns non-retryable error with descriptive message", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		sta := buildActivities()
		_, err := execRegexActivity(t, sta, runRegexClassificationArgs{SummaryID: 0})
		if err == nil {
			t.Fatal("expected error for summaryID=0, got nil")
		}
		if !strings.Contains(err.Error(), "invalid summary_id") {
			t.Errorf("error should describe the failure: got %q, want substring %q", err.Error(), "invalid summary_id")
		}
	})

	t.Run("second run on same summary is a no-op (temporal retry contract)", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		sta := buildActivities()
		summaryID := seedFailuresForActivity(t, t.Context(), pool, []activityTestFailure{
			{errMsg: "GPU memory error on device 0", testName: "nvssvt_memtest"},
			{errMsg: "completely unrelated thing happened", testName: "mystery_test"},
		})

		first, err := execRegexActivity(t, sta, runRegexClassificationArgs{SummaryID: summaryID})
		if err != nil {
			t.Fatalf("first runRegexClassification: %v", err)
		}
		if first.Matched+first.Unmatched != 2 {
			t.Fatalf("first run: got matched=%d unmatched=%d, want sum=2", first.Matched, first.Unmatched)
		}

		second, err := execRegexActivity(t, sta, runRegexClassificationArgs{SummaryID: summaryID})
		if err != nil {
			t.Fatalf("second runRegexClassification: %v", err)
		}
		if second.Matched != 0 || second.Unmatched != 0 {
			t.Errorf("second run: got matched=%d unmatched=%d, want both 0", second.Matched, second.Unmatched)
		}

		rowsAfterFirst := fetchFailuresBySummary(t, t.Context(), pool, summaryID)
		rowsAfterSecond := fetchFailuresBySummary(t, t.Context(), pool, summaryID)
		if len(rowsAfterFirst) != len(rowsAfterSecond) {
			t.Fatalf("row count changed between runs: %d -> %d", len(rowsAfterFirst), len(rowsAfterSecond))
		}
		for i, before := range rowsAfterFirst {
			after := rowsAfterSecond[i]
			if before.Classification == nil || after.Classification == nil {
				t.Fatalf("row %d: classification row missing after run", before.Failure.ID)
			}
			if before.Classification.State != after.Classification.State {
				t.Errorf("row %d state changed: %q -> %q", before.Failure.ID, before.Classification.State, after.Classification.State)
			}
			if !before.Classification.UpdatedAt.Equal(after.Classification.UpdatedAt) {
				t.Errorf("row %d updated_at changed (trigger should not have fired on no-op INSERT): %v -> %v",
					before.Failure.ID, before.Classification.UpdatedAt, after.Classification.UpdatedAt)
			}
		}
	})
}

// TestRegexRulesAreLowercase guards against a silent-no-match bug where a
// rule author writes a pattern with uppercase characters. RegexClassifyFailure
// lower-cases the inputs once per call; an uppercased pattern would never fire.
func TestRegexRulesAreLowercase(t *testing.T) {
	if len(regexRules) == 0 {
		t.Fatal("no regex rules; the assertions below would pass on an empty table")
	}
	for i, rule := range regexRules {
		for _, p := range rule.errorPatterns {
			if p != strings.ToLower(p) {
				t.Errorf("rule %d errorPattern %q contains uppercase characters; patterns must be authored lowercase", i, p)
			}
		}
		for _, p := range rule.testPatterns {
			if p != strings.ToLower(p) {
				t.Errorf("rule %d testPattern %q contains uppercase characters; patterns must be authored lowercase", i, p)
			}
		}
		// Empty is the worse failure here: it matches every test name, so an
		// override would claim every failure the rule fires on.
		for _, o := range rule.rootCauseOverrides {
			if len(o.testPatterns) == 0 {
				t.Errorf("rule %d has a rootCauseOverride with no testPatterns; it would never fire", i)
			}
			for _, p := range o.testPatterns {
				if p == "" || p != strings.ToLower(p) {
					t.Errorf("rule %d rootCauseOverride testPattern %q must be non-empty and lowercase", i, p)
				}
			}
		}
	}
}

// TestRegexRuleCategoriesAreInTaxonomy keeps every rule compatible with the
// category CHECK constraints; a drifted rule would make classification writes
// fail instead of classifying the failure.
func TestRegexRuleCategoriesAreInTaxonomy(t *testing.T) {
	if len(regexRules) == 0 {
		t.Fatal("no regex rules; the assertions below would pass on an empty table")
	}
	for i, rule := range regexRules {
		if !IsValidClassificationCategory(normalizeCategory(rule.category)) {
			t.Errorf("rule %d category %q is not in the canonical PRISM taxonomy", i, rule.category)
		}
	}
}

// TestRegexClassifyFailure asserts per-rule positive and negative matches plus
// a few ordering edge cases. Subtest names follow the rule number so coverage
// against the 21-rule list is scannable in test output.
func TestRegexClassifyFailure(t *testing.T) {
	tests := []struct {
		name           string
		errorMessage   string
		testName       string
		testStep       string
		wantCategory   string
		wantConfidence float64
	}{
		// No-results rule. The nccl variant is the prod case: without
		// this rule the test-name fallback labels it network/0.75, a hardware
		// category that feeds the run-level veto.
		{"no_results_nccl_not_network", "Screen test completed: 0/0 tests passed", "single_node_nccl_loopback", "", "SOFTWARE", 0.90},
		{"no_results_plain", "Screen test completed: 0/0 tests passed", "some_test", "", "SOFTWARE", 0.90},
		// Image-import rule. The nccl variant is the prod case: without this rule
		// the test-name fallback labels a registry failure network, a hardware
		// category, when the node was never even reached.
		{"image_import_registry_not_network", "error importing image from NVIDIA Container Registry", "single_node_nccl_loopback", "", "INFRASTRUCTURE", 0.90},
		{"image_import_timeout", "image import timed out", "some_test", "", "INFRASTRUCTURE", 0.90},
		// Synthetic: the harness message is fixed text, so a real row never carries
		// both markers. Ordering is what breaks silently here, so this fails if the
		// rule moves above the specific-error rules and starts masking node faults.
		{"no_results_with_hardware_signal_routes_to_hardware", "GPU memory error detected on device 0. Screen test completed: 0/0 tests passed", "single_node_nccl_loopback", "", "GPU", 0.85},
		// Rule 1: GPU memory/diagnostic
		{"rule01_gpu_memory_error_match", "GPU memory error detected on device 0", "some_test", "", "GPU", 0.85},
		{"rule01_ecc_error_match", "ECC error threshold exceeded", "test", "", "GPU", 0.85},
		{"rule01_negative_unrelated", "something completely different happened", "randomtest", "", "", 0},
		// Rule 2: GPU thermal
		{"rule02_thermal_match", "temperature threshold exceeded: GPU at 93C", "t", "", "GPU", 0.80},
		// Rule 3: GPU compute accuracy
		{"rule03_accuracy_match", "numerical accuracy below threshold in FMA test", "t", "", "GPU", 0.80},
		// Rule 4: NCCL/NVLink
		{"rule04_nccl_match", "NCCL transport configuration issue on rank 2", "t", "", "NETWORK", 0.85},
		{"rule04_nvlink_match", "NVLink status: DOWN", "t", "", "NETWORK", 0.85},
		// Rule 5: multi-node network - requires BOTH error AND test_name match
		{"rule05_multi_node_match", "cross-rack bandwidth below threshold", "multinccl_run", "", "NETWORK", 0.80},
		{"rule05_no_test_match_falls_through", "cross-rack failure without test suite match", "unrelated_test", "", "", 0},
		// "multiperf_run" rather than "multinccl_run" so the test-name-only
		// rule doesn't fire on the "nccl" substring and turn the no-match
		// expectation into a network/0.75 match.
		{"rule05_test_match_only_no_error_no_match", "totally unrelated symptom", "multiperf_run", "", "", 0},
		// NCCL test-name-only rule (cluster-a fixture).
		// Historical rows carry the unexpanded variable, newer ones the numeric code.
		{"nccl_test_name_only_template_substitution_bug", "MNST exit code $_mnst_ec", "multinccl", "", "NETWORK", 0.75},
		{"nccl_test_name_only_bare_exit_code", "MNST exit code 137", "multinccl", "", "NETWORK", 0.75},
		{"nccl_test_name_only_hyphen_tokenization_multi_node_nccl", "AssertionError: False is not true : Bad busbw for size=17179869184", "Multi-Node_NCCL", "", "NETWORK", 0.75},
		{"nccl_test_name_only_nvlink_no_error_signal", "test failed with exit code: 1", "nvssvt_nvlink_perf", "", "NETWORK", 0.75},
		{"nccl_test_name_only_allreduce_no_error_signal", "shell command returned 2", "allreduce_bench", "", "NETWORK", 0.75},
		// Negative: unrelated test_name falls through to the exit-code rule.
		{"nccl_test_name_only_no_fire_on_multiperf", "test failed with exit code: 1", "multiperf_run", "", "SOFTWARE", 0.60},
		// Pins the no-tighten constraint from the exit-code rule's boundary
		// comment.
		{"bare_exit_code_nccl_routes_to_test_name_only_not_exit_code_rule", "test failed with exit code: 1", "single_node_nccl", "", "NETWORK", 0.75},
		// Ordering: errMsg-NCCL rule wins over the test-name-only rule on
		// co-occurrence (0.85 vs 0.75 — error+name agreement is stronger).
		{"errmsg_nccl_rule_wins_over_test_name_only_on_match", "NCCL transport failed", "multinccl", "", "NETWORK", 0.85},
		// Rule 6: memory/PCIe bandwidth
		{"rule06_memory_bandwidth_match", "memory bandwidth below 500 GB/s", "t", "", "MEMORY", 0.75},
		// Rule 7: memory latency — requires BOTH error AND latency test_name match
		{"rule07_latency_match", "memory latency exceeded threshold", "lat_mem_rd", "", "MEMORY", 0.75},
		{"rule07_short_token_no_false_positive_outside_latency_suite", "null1 access denied", "random_test", "", "", 0},
		{"rule07_l1l3latency_test_name_match", "l1 cache misses 45%", "l1l3latency", "", "MEMORY", 0.75},
		// Rule 7 over-scope regression guard. Rule 7 enumerates the four
		// STREAM operations (triad, copy, add, scale) rather than a bare
		// "stream_" prefix so that test names containing "stream" as a
		// substring — livestream_*, upstream_*, downstream_*, and
		// workload_streaming — cannot false-positive memory-latency
		// classification when combined with an error containing "l1" as a
		// substring of an unrelated token ("null1").
		{"rule07_no_false_positive_on_streaming_suite", "null1 access denied", "workload_streaming", "", "", 0},
		{"rule07_no_false_positive_on_livestream", "null1 access denied", "livestream_broadcast", "", "", 0},
		{"rule07_no_false_positive_on_upstream", "null1 access denied", "upstream_sync", "", "", 0},
		{"rule07_no_false_positive_on_downstream", "null1 access denied", "downstream_check", "", "", 0},
		{"rule07_stream_triad_matches", "memory latency exceeded threshold", "nvssvt_stream_triad", "", "MEMORY", 0.75},
		{"rule07_stream_copy_matches", "memory latency exceeded threshold", "stream_copy", "", "MEMORY", 0.75},
		{"rule07_stream_add_matches", "memory latency exceeded threshold", "stream_add", "", "MEMORY", 0.75},
		{"rule07_stream_scale_matches", "memory latency exceeded threshold", "stream_scale", "", "MEMORY", 0.75},
		// Rule 8: CUDA device busy
		{"rule08_cuda_busy_match", "cuda-capable device(s) is/are busy", "t", "", "INFRASTRUCTURE", 0.90},
		// Rule 9: scheduler
		{"rule09_scheduler_match", "slurm scheduling error: allocation failed", "t", "", "INFRASTRUCTURE", 0.90},
		// Rule 10: timeouts
		{"rule10_timeout_match", "timeout exceeded: connection refused", "t", "", "INFRASTRUCTURE", 0.85},
		// Rule 11: driver mismatch
		{"rule11_driver_match", "driver version mismatch between host and container", "t", "", "SOFTWARE", 0.85},
		// Rule 12: storage
		{"rule12_storage_match", "fio iops below 10000", "t", "", "INFRASTRUCTURE", 0.80},
		// Rule 13: power
		{"rule13_power_match", "power supply reading insufficient", "t", "", "INFRASTRUCTURE", 0.80},
		// Rule 14: exit-code generic (lowest conf catch-all)
		{"rule14_exit_code_match", "test failed with exit code: 1", "t", "", "SOFTWARE", 0.60},
		// Rule 15: validation / output mismatch - when standalone
		{"rule15_standalone_match", "output mismatch in validation step", "t", "", "GPU", 0.70},
		// Rule 14 vs Rule 15 ordering: rule 14 (exit-code) wins on co-occurrence
		{"rule15_vs_rule14_ordering", "validation failed with exit code: 1", "t", "", "SOFTWARE", 0.60},
		// Rule 16: healthcheck GPU sub-check
		{"rule16_health_gpu_match", "hw_drv_gpu subcheck failed", "healthcheck", "hw_drv_gpu_bar1", "GPU", 0.80},
		// Rule 17: healthcheck network sub-check
		{"rule17_health_net_match", "hw_drv_net ib_devinfo failed", "healthcheck", "hw_drv_net_ib_devinfo", "NETWORK", 0.80},
		// Rule 18: healthcheck infrastructure sub-check
		{"rule18_health_infra_match", "sw_sys_fs_lustre mount failure", "healthcheck", "sw_sys_fs_lustre", "INFRASTRUCTURE", 0.80},
		// Rule 9 vs Rule 18 regression guard: healthcheck + "node_scheduling"
		// must route to rule 18 (healthcheck-scoped) not rule 9 (scheduler).
		// Different rules produce different normalized_reason under same
		// infrastructure category; downstream consumers key on the reason
		// string so the ordering matters.
		{"rule18_wins_over_rule9_for_healthcheck_node_scheduling", "node_scheduling error", "healthcheck", "node_scheduling", "INFRASTRUCTURE", 0.80},
		// Rule 19: healthcheck generic fallback
		{"rule19_health_generic_fallback", "generic failure", "healthcheck", "", "HEALTH", 0.60},
		{"rule19_non_healthcheck_test_does_not_fire", "generic failure", "some_unrelated_suite", "", "", 0},
		// Rule 20: remapped_rows -> MEMORY (healthcheck-scoped)
		{"rule20_remapped_rows_match", "3/63 checks failed. (hw_drv_gpu_ecc_remapped_rows)", "healthcheck", "", "MEMORY", 0.85},
		{"rule20_outside_healthcheck_does_not_fire", "nvidia-smi reports remapped_rows on GPU 3", "nvssvt", "", "", 0},
		{"rule20_wins_over_rule16_on_healthcheck_cascade", "3/63 checks failed. (hw_drv_gpu_ecc_error,hw_drv_gpu_ecc_remapped_rows,sw_sys_logs_nvidia_xid)", "healthcheck", "", "MEMORY", 0.85},
		// Rule 21: nvidia_persistenced -> GPU (healthcheck-scoped)
		{"rule21_nvidia_persistenced_match", "16/63 checks failed. (sw_sys_logs_nvidia_persistenced)", "healthcheck", "", "GPU", 0.85},
		{"rule21_outside_healthcheck_does_not_fire", "nvidia_persistenced failed to open /dev/nvidia0", "nvssvt", "", "", 0},
		{"rule21_wins_over_rule4_on_healthcheck_nvlink_cascade", "16/63 checks failed. (sw_sys_logs_nvidia_xid,sw_sys_logs_nvidia_persistenced,sw_sys_logs_nvlink)", "healthcheck", "", "GPU", 0.85},
		// sw_sys_mem healthcheck-scoped rule precedes the generic sw_sys rule
		// so an isolated sw_sys_mem sub-check routes to memory, not the
		// infrastructure bucket.
		{"sw_sys_mem_rule_match", "1/87 checks failed. (sw_sys_mem)", "healthcheck", "", "MEMORY", 0.80},
		{"sw_sys_mem_outside_healthcheck_does_not_fire", "1/87 checks failed. (sw_sys_mem)", "random_suite", "", "", 0},
		{"rule18_still_wins_for_non_mem_sw_sys", "1/62 checks failed. (sw_sys_fs_part_free)", "healthcheck", "", "INFRASTRUCTURE", 0.80},
		// nvidia_xid healthcheck-scoped rule precedes the sw_sys catch-all.
		{"nvidia_xid_rule_match", "1/85 checks failed. (sw_sys_logs_nvidia_xid)", "healthcheck", "", "GPU", 0.85},
		{"nvidia_xid_outside_healthcheck_does_not_fire", "1/85 checks failed. (sw_sys_logs_nvidia_xid)", "random_suite", "", "", 0},
		// Cluster-b node-071 cascade — nvidia_persistenced fires first; xid co-occurs.
		{"nvidia_xid_cascade_with_persistenced_routes_gpu", "16/63 checks failed. (sw_sys_logs_nvidia_xid,sw_sys_logs_rminit_adapter,sw_sys_logs_bmc_health,sw_sys_logs_nvlink,sw_sys_logs_nvrm_nvlink_status,sw_sys_logs_general_error,sw_sys_logs_mce_errors,sw_sys_logs_nvidia_persistenced)", "healthcheck", "", "GPU", 0.85},
		// Cluster-b node-070 cascade — remapped_rows fires first; xid co-occurs.
		{"nvidia_xid_cascade_with_remapped_rows_routes_memory", "3/63 checks failed. (hw_drv_gpu_ecc_error,hw_drv_gpu_ecc_remapped_rows,sw_sys_logs_nvidia_xid)", "healthcheck", "", "MEMORY", 0.85},
		// sw_sys_logs_nvlink healthcheck-scoped rule precedes the broad nccl/nvlink rule.
		{"sw_sys_logs_nvlink_rule_match", "8/63 checks failed. (sw_sys_logs_bmc_health,sw_sys_logs_nvrm_nvlink_status,sw_sys_logs_lustre_error,sw_sys_logs_hca_fw_error,sw_sys_logs_nvidia_fabricmanager,sw_sys_logs_fabric_mngr_not_present,sw_sys_logs_rdma_linkflap_fatal,sw_sys_logs_numa_oom)", "healthcheck", "", "INFRASTRUCTURE", 0.80},
		{"sw_sys_logs_nvlink_isolated_match", "1/63 checks failed. (sw_sys_logs_nvlink)", "healthcheck", "", "INFRASTRUCTURE", 0.80},
		{"sw_sys_logs_nvlink_outside_healthcheck_routes_to_rule4_network", "sw_sys_logs_nvlink test failed", "nvssvt_nccl", "", "NETWORK", 0.85},
		{"plain_nvlink_outside_healthcheck_still_routes_network", "NVLink status: DOWN", "multinccl", "", "NETWORK", 0.85},
		// Empty error message, no match to any rule
		{"empty_error_no_match", "", "some_random_test", "", "", 0},
		// Specificity: NCCL wins over exit code 1
		{"rule04_vs_rule14_ordering", "NCCL transport failed with exit code: 1", "t", "", "NETWORK", 0.85},
		// test_step fallback — error pattern matches via test_step when absent from error_message
		{"test_step_fallback_healthcheck_gpu", "", "healthcheck", "hw_drv_gpu_bar1", "GPU", 0.80},
		// DCGM lock-contention rule (last in the rule table)
		{"dcgmi_lock_contention_match", "DCGMI diag already running?", "dcgmi", "", "INFRASTRUCTURE", 0.90},
		{"dcgmi_lock_contention_requires_dcgmi_test", "DCGMI diag already running?", "randomtest", "", "", 0},
		{"dcgmi_lock_contention_requires_lock_string", "DCGMI failed tests:[TestResult(category='Stress', name='targeted_power', status='Fail')]", "dcgmi", "", "", 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var testStepPtr *string
			if tc.testStep != "" {
				s := tc.testStep
				testStepPtr = &s
			}
			failure := &results.ScreentestTestFailure{
				ParsedFailure: parser.ParsedFailure{
					TestName:     tc.testName,
					ErrorMessage: tc.errorMessage,
					TestStep:     testStepPtr,
				},
			}
			got := RegexClassifyFailure(failure)
			if tc.wantCategory == "" {
				if got != nil {
					t.Fatalf("expected no match, got category=%q confidence=%v", got.FailureCategory, got.Confidence)
				}
				return
			}
			if got == nil {
				t.Fatalf("expected category=%q, got no match", tc.wantCategory)
			}
			if got.FailureCategory != tc.wantCategory {
				t.Errorf("category: got %q, want %q", got.FailureCategory, tc.wantCategory)
			}
			if got.Confidence != tc.wantConfidence {
				t.Errorf("confidence: got %v, want %v", got.Confidence, tc.wantConfidence)
			}
		})
	}
}

// TestRegexClassifyFailure_FullTupleSpotCheck asserts severity, normalized
// reason, and root cause in addition to category/confidence for a cross-
// section of rules. Guards against copy-paste bugs that swap two rules with
// the same category but different severity or reason.
func TestRegexClassifyFailure_FullTupleSpotCheck(t *testing.T) {
	cases := []struct {
		name, errorMessage, testName string
		wantCategory, wantSeverity   string
		wantReason, wantRootCause    string
		wantConfidence               float64
	}{
		{
			name:           "rule01_full_tuple",
			errorMessage:   "GPU memory error detected",
			testName:       "t",
			wantCategory:   "GPU",
			wantSeverity:   "critical",
			wantReason:     "GPU memory/diagnostic failure",
			wantRootCause:  "GPU hardware degradation",
			wantConfidence: 0.85,
		},
		{
			name:           "rule08_cuda_busy_full_tuple",
			errorMessage:   "cuda-capable device(s) is/are busy",
			testName:       "t",
			wantCategory:   "INFRASTRUCTURE",
			wantSeverity:   "medium",
			wantReason:     "GPU device busy or unavailable",
			wantRootCause:  "GPU occupied by another process, not hardware damage",
			wantConfidence: 0.90,
		},
		{
			name:           "rule14_exit_code_full_tuple",
			errorMessage:   "test failed with exit code: 1",
			testName:       "t",
			wantCategory:   "SOFTWARE",
			wantSeverity:   "medium",
			wantReason:     "Test process exited with error",
			wantRootCause:  "Software error or misconfiguration",
			wantConfidence: 0.60,
		},
		{
			name:           "rule20_remapped_rows_full_tuple",
			errorMessage:   "3/63 checks failed. (hw_drv_gpu_ecc_remapped_rows)",
			testName:       "healthcheck",
			wantCategory:   "MEMORY",
			wantSeverity:   "high",
			wantReason:     "GPU row-remapping events detected",
			wantRootCause:  "GPU memory row-remapping (ECC event) indicates memory subsystem degradation",
			wantConfidence: 0.85,
		},
		{
			name:           "nvidia_xid_full_tuple",
			errorMessage:   "1/85 checks failed. (sw_sys_logs_nvidia_xid)",
			testName:       "healthcheck",
			wantCategory:   "GPU",
			wantSeverity:   "high",
			wantReason:     "GPU driver Xid event in health check",
			wantRootCause:  "GPU driver Xid error code; deterministic GPU routing for healthcheck nvidia_xid sub-check",
			wantConfidence: 0.85,
		},
		{
			name:           "sw_sys_logs_nvlink_full_tuple",
			errorMessage:   "8/63 checks failed. (sw_sys_logs_bmc_health,sw_sys_logs_nvrm_nvlink_status,sw_sys_logs_lustre_error,sw_sys_logs_hca_fw_error,sw_sys_logs_nvidia_fabricmanager,sw_sys_logs_fabric_mngr_not_present,sw_sys_logs_rdma_linkflap_fatal,sw_sys_logs_numa_oom)",
			testName:       "healthcheck",
			wantCategory:   "INFRASTRUCTURE",
			wantSeverity:   "low",
			wantReason:     "NVLink log sub-check failure in health check",
			wantRootCause:  "NVLink status sub-check fired inside healthcheck; secondary signal alongside infrastructure causes",
			wantConfidence: 0.80,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RegexClassifyFailure(&results.ScreentestTestFailure{
				ParsedFailure: parser.ParsedFailure{TestName: tc.testName, ErrorMessage: tc.errorMessage},
			})
			if got == nil {
				t.Fatalf("expected match for %q", tc.name)
			}
			if got.FailureCategory != tc.wantCategory {
				t.Errorf("category: got %q, want %q", got.FailureCategory, tc.wantCategory)
			}
			if got.FailureSeverity != tc.wantSeverity {
				t.Errorf("severity: got %q, want %q", got.FailureSeverity, tc.wantSeverity)
			}
			if got.NormalizedReason != tc.wantReason {
				t.Errorf("reason: got %q, want %q", got.NormalizedReason, tc.wantReason)
			}
			if got.LikelyRootCause != tc.wantRootCause {
				t.Errorf("root cause: got %q, want %q", got.LikelyRootCause, tc.wantRootCause)
			}
			if got.Confidence != tc.wantConfidence {
				t.Errorf("confidence: got %v, want %v", got.Confidence, tc.wantConfidence)
			}
		})
	}
}

// TestEvidenceBasis pins the mapping the hardware-veto exemption reads. The
// rule the exemption exists for reads "NCCL/NVLink communication test failure"
// and a rule that must keep vetoing reads "NVLink/NCCL communication failure" —
// the same five words reordered — so this is the seam that tells them apart.
func TestEvidenceBasis(t *testing.T) {
	if got := evidenceBasis(nil, nil); got != evidenceBasisAgent {
		t.Errorf("evidenceBasis(nil, nil) = %q, want %q", got, evidenceBasisAgent)
	}
	// Spelled out rather than ranged over testNameOnlyHardwareReasonHistory:
	// evidenceBasis decides by scanning that same slice, so a loop over it
	// passes for whatever the slice happens to contain and cannot go red.
	// These literals are the independent side of the comparison.
	for _, reason := range []string{
		"Multi-node communication test failure",
		"NCCL/NVLink communication test failure",
	} {
		if got := evidenceBasis(&reason, nil); got != evidenceBasisTestNameOnly {
			t.Errorf("evidenceBasis(%q) = %q, want %q; a name the rule has carried stays exempt because its rows are write-once",
				reason, got, evidenceBasisTestNameOnly)
		}
	}
	for _, reason := range []string{
		"NVLink/NCCL communication failure",
		"Multi-node network failure",
		"DCGM diagnostic lock contention",
	} {
		if got := evidenceBasis(&reason, nil); got != evidenceBasisErrorPattern {
			t.Errorf("evidenceBasis(%q) = %q, want %q; this rule matched error text and must keep vetoing",
				reason, got, evidenceBasisErrorPattern)
		}
	}
}

// TestEvidenceBasisOperatorOutranksTheClassifier pins that a corrected failure
// reports "operator" whatever the classifier's own evidence was. That is what
// keeps the exemption from applying to a failure a person has already read,
// without rule 2 carrying a clause to carve corrections back out.
func TestEvidenceBasisOperatorOutranksTheClassifier(t *testing.T) {
	exemptReason := "NCCL/NVLink communication test failure"
	vetoReason := "NVLink/NCCL communication failure"
	operator := "SOFTWARE"
	empty := ""

	for _, tc := range []struct {
		name     string
		reason   *string
		operator *string
		want     string
	}{
		{"corrected over a test-name-only label", &exemptReason, &operator, evidenceBasisOperator},
		{"corrected over an error-pattern label", &vetoReason, &operator, evidenceBasisOperator},
		{"corrected over an agent label", nil, &operator, evidenceBasisOperator},
		{"empty correction is not a correction", &exemptReason, &empty, evidenceBasisTestNameOnly},
		{"uncorrected keeps the classifier's basis", &exemptReason, nil, evidenceBasisTestNameOnly},
	} {
		if got := evidenceBasis(tc.reason, tc.operator); got != tc.want {
			t.Errorf("%s: evidenceBasis = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestEffectiveCategory pins the precedence every other reader already applies.
func TestEffectiveCategory(t *testing.T) {
	network := "NETWORK"
	software := "SOFTWARE"
	empty := ""

	for _, tc := range []struct {
		name           string
		classification *string
		operator       *string
		want           string
	}{
		{"operator wins", &network, &software, "SOFTWARE"},
		{"operator wins over nothing", nil, &software, "SOFTWARE"},
		{"classifier when uncorrected", &network, nil, "NETWORK"},
		{"empty correction is not a correction", &network, &empty, "NETWORK"},
		{"no category at all", nil, nil, ""},
		{"empty classifier category stays empty", &empty, nil, ""},
	} {
		if got := effectiveCategory(tc.classification, tc.operator); got != tc.want {
			t.Errorf("%s: effectiveCategory = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestHardwareVetoExemptionCoversExactlyOneRule guards the rule table against
// the exemption widening past the one rule it was written for, or losing it.
func TestHardwareVetoExemptionCoversExactlyOneRule(t *testing.T) {
	// A digest rather than a copy of the strings: a copy does not survive the
	// edit this guards against. Renaming the rule repo-wide rewrites the rule,
	// the history entry and any plaintext anchor in one pass, which the other
	// checks here cannot see, leaving rows that carry the replaced name — never
	// backfilled — no longer exempt.
	//
	// A tripwire, not a lock. Nothing in code can know every name the rule has
	// carried, so it fires on any change and makes a human read why. The window
	// is the whole slice on purpose: freezing a fixed prefix leaves every later
	// entry unguarded the moment one is appended.
	//
	// It stands in for a stable rule identifier: the reason string is the only
	// handle a classification row has.
	const historyDigest = "a316c871f599b21a8ab2725d6352450ca4d746e2044d1dcc6937f7f9ec84c7df"
	sum := sha256.Sum256([]byte(strings.Join(testNameOnlyHardwareReasonHistory, "\n")))
	if got := hex.EncodeToString(sum[:]); got != historyDigest {
		t.Fatalf("the reason history is now %q, digest %s.\nAppending a renamed rule's new name is the one legitimate edit: paste that digest.\nEditing or removing an entry is not, because rows still carry it and would silently lose the exemption.",
			testNameOnlyHardwareReasonHistory, got)
	}

	exemptReason := testNameOnlyHardwareReasonHistory[len(testNameOnlyHardwareReasonHistory)-1]
	retiredReasons := testNameOnlyHardwareReasonHistory[:len(testNameOnlyHardwareReasonHistory)-1]
	isHardware := map[string]bool{}
	for _, c := range hardwareCategories {
		isHardware[normalizeCategory(c)] = true
	}

	var testNameOnlyReasons []string
	for _, r := range regexRules {
		if len(r.errorPatterns) == 0 && len(r.testPatterns) > 0 && isHardware[normalizeCategory(r.category)] {
			testNameOnlyReasons = append(testNameOnlyReasons, r.normalizedReason)
		}
	}
	if len(testNameOnlyReasons) != 1 {
		t.Fatalf("hardware rules matching on test name alone: got %d %q, want exactly 1; the history tracks one such rule and cannot cover several",
			len(testNameOnlyReasons), testNameOnlyReasons)
	}
	if testNameOnlyReasons[0] != exemptReason {
		t.Errorf("test-name-only reason = %q but the history ends with %q; append the new name rather than editing the last entry, or rows carrying the replaced name lose the exemption",
			testNameOnlyReasons[0], exemptReason)
	}

	for _, r := range regexRules {
		for _, retired := range retiredReasons {
			if r.normalizedReason == retired {
				t.Errorf("a live rule reuses the retired reason %q, which resolves to %q; a rule matching error text would be exempted",
					retired, evidenceBasisTestNameOnly)
			}
		}
	}

	// The reason string is the only handle — there is no rule-ID column — so two
	// rules sharing one make evidenceBasis answer for both at once.
	seen := map[string]int{}
	for _, r := range regexRules {
		seen[r.normalizedReason]++
	}
	for reason, n := range seen {
		if n > 1 {
			t.Errorf("%d rules share normalizedReason %q; it is what evidenceBasis keys on, so they cannot be told apart", n, reason)
		}
	}
}

// Pin the public category contract independently of deployment scripts.
func TestHardwareCategoriesMatchContract(t *testing.T) {
	inGo := map[string]bool{}
	for _, c := range hardwareCategories {
		inGo[normalizeCategory(c)] = true
	}

	want := []string{ClassificationCategoryGPU, ClassificationCategoryNetwork, ClassificationCategoryMemory}
	if len(hardwareCategories) != len(want) {
		t.Errorf("hardware categories = %v, want exactly %v", hardwareCategories, want)
	}
	for _, category := range want {
		if !inGo[category] {
			t.Errorf("hardware categories omit %q", category)
		}
	}

	// A category no classifier rule produces would make the veto unreachable.
	produced := map[string]bool{}
	for _, r := range regexRules {
		produced[normalizeCategory(r.category)] = true
	}
	for c := range inGo {
		if !produced[c] {
			t.Errorf("no classifier rule produces %q, so the veto can never fire on it", c)
		}
	}
}

// TestClassifiedFailureStarItemCarriesTheVetoFields pins the agent-facing
// payload. evidence_basis and category reach the script only through this map,
// so a key dropped here reverts the exemption without erroring anywhere.
func TestClassifiedFailureStarItemCarriesTheVetoFields(t *testing.T) {
	category := "NETWORK"
	operator := "SOFTWARE"
	source := "regex"
	confidence := 0.75

	full := classifiedFailureItem{
		FailureID:              7,
		Hostname:               "node-1",
		TestName:               "nccl_all_reduce",
		ErrorMessageExcerpt:    "job failed with exit code 1",
		ClassificationCategory: &category,
		OperatorCategory:       &operator,
		EvidenceBasis:          evidenceBasisTestNameOnly,
		ClassifierSource:       &source,
		Confidence:             &confidence,
		ClassificationState:    string(results.ClassificationStateRegexMatched),
	}

	full.Category = effectiveCategory(full.ClassificationCategory, full.OperatorCategory)

	got := full.toStarItem()
	want := map[string]any{
		"failure_id":              int64(7),
		"category":                "SOFTWARE",
		"hostname":                "node-1",
		"test_name":               "nccl_all_reduce",
		"error_message_excerpt":   "job failed with exit code 1",
		"classification_category": "NETWORK",
		"operator_category":       "SOFTWARE",
		"evidence_basis":          evidenceBasisTestNameOnly,
		"classifier_source":       "regex",
		"confidence":              confidence,
		"classification_state":    string(results.ClassificationStateRegexMatched),
	}
	if len(got) != len(want) {
		t.Errorf("payload has %d keys, want %d: got %v", len(got), len(want), got)
	}
	for k, w := range want {
		v, ok := got[k]
		if !ok {
			t.Errorf("payload is missing %q; the prompt reads this field by name", k)
			continue
		}
		if v != w {
			t.Errorf("payload[%q] = %v, want %v", k, v, w)
		}
	}

	// Every nullable field is absent on a row no rule classified. The keys must
	// still be present so the script never reads a missing index.
	empty := classifiedFailureItem{EvidenceBasis: evidenceBasisAgent}.toStarItem()
	for _, k := range []string{"classification_category", "operator_category", "classifier_source"} {
		if empty[k] != "" {
			t.Errorf("unset %q = %v, want the empty string", k, empty[k])
		}
	}
	if empty["confidence"] != "" {
		t.Errorf("unset confidence = %v, want the empty string", empty["confidence"])
	}
	// The reason strings are the near-twins the evidence_basis indirection
	// exists to keep away from the model. Go still reads the column to derive
	// the token; shipping it in the payload would hand the model the very
	// comparison the prompt contract asserts it never sees.
	if _, present := got["normalized_reason"]; present {
		t.Error("payload carries normalized_reason; no rule reads it and it puts the near-twin reason strings in front of the model")
	}
	if empty["evidence_basis"] != evidenceBasisAgent {
		t.Errorf("evidence_basis = %v, want %q", empty["evidence_basis"], evidenceBasisAgent)
	}
}

// TestNCCLRootCauseFollowsTheFailingPath asserts on prose because rootCause is
// display text nothing branches on, so a narrowing back to one unqualified
// claim for both paths would otherwise go unnoticed. Both subtests assert the
// same reason and category, which is what pins the class against a split.
func TestNCCLRootCauseFollowsTheFailingPath(t *testing.T) {
	const sharedReason = "NVLink/NCCL communication failure"

	// The NCCL token matters in both: without it these reach the test-name-only
	// fallback instead, whose root cause already claims no hardware.
	const shortfall = "nccl all_reduce below threshold - 25.28 GB/s < 63.00 GB/s"

	t.Run("loopback does not blame NVLink", func(t *testing.T) {
		match := RegexClassifyFailure(&results.ScreentestTestFailure{
			ParsedFailure: parser.ParsedFailure{
				TestName:     "single_node_nccl_loopback",
				ErrorMessage: shortfall,
			},
		})
		if match == nil {
			t.Fatal("loopback bandwidth shortfall matched no rule; the assertions below would be vacuous")
		}
		if got, want := normalizeCategory(match.FailureCategory), normalizeCategory(ClassificationCategoryNetwork); got != want {
			t.Errorf("category = %q, want %q", got, want)
		}
		if got := match.NormalizedReason; got != sharedReason {
			t.Errorf("normalizedReason = %q, want %q", got, sharedReason)
		}

		rootCause := strings.ToLower(match.LikelyRootCause)
		if !strings.Contains(rootCause, "disabled") {
			t.Errorf("rootCause %q does not say the intra-node transports are disabled, which is the reason NVLink is absent from the path", match.LikelyRootCause)
		}
		if !strings.Contains(rootCause, "does not use nvlink") {
			t.Errorf("rootCause %q does not exonerate NVLink; a loopback collective cannot reach it", match.LikelyRootCause)
		}
		// Which transport carries the collective instead is deliberately not
		// asserted: the runbook defaults MELLANOX_VISIBLE_DEVICES to "none", so
		// the fabric is not a safe answer either and only the exoneration is
		// provable here.
		if strings.Contains(rootCause, "network transport") {
			t.Errorf("rootCause %q asserts the collective runs over the network transport; with no Mellanox device exposed that is not established", match.LikelyRootCause)
		}
	})

	// The non-loopback path is the case the original text was right about, so it
	// must not inherit a loopback qualification that does not apply to it.
	t.Run("non-loopback keeps the unqualified NVLink cause", func(t *testing.T) {
		match := RegexClassifyFailure(&results.ScreentestTestFailure{
			ParsedFailure: parser.ParsedFailure{
				TestName:     "single_node_nccl",
				ErrorMessage: shortfall,
			},
		})
		if match == nil {
			t.Fatal("non-loopback bandwidth shortfall matched no rule; the assertions below would be vacuous")
		}
		if got, want := normalizeCategory(match.FailureCategory), normalizeCategory(ClassificationCategoryNetwork); got != want {
			t.Errorf("category = %q, want %q", got, want)
		}
		if got := match.NormalizedReason; got != sharedReason {
			t.Errorf("normalizedReason = %q, want %q; both paths must keep one class key", got, sharedReason)
		}
		if got, want := match.LikelyRootCause, "NVLink or NVSwitch connectivity issue"; got != want {
			t.Errorf("rootCause = %q, want %q; NVLink does carry this collective, so the text must stay unqualified here", got, want)
		}
	})

	// The exoneration is only supportable for names whose runner is known to
	// disable the transports, so the override lists them rather than matching a
	// "loopback" substring. The name here is synthetic on purpose: a real id
	// would be a claim about that runner, and if it turned out to disable the
	// transports too this case would be pinning the wrong answer.
	t.Run("an unlisted loopback-shaped name keeps the default cause", func(t *testing.T) {
		match := RegexClassifyFailure(&results.ScreentestTestFailure{
			ParsedFailure: parser.ParsedFailure{
				TestName:     "synthetic-nccl-loopback-name",
				ErrorMessage: shortfall,
			},
		})
		if match == nil {
			t.Fatal("bandwidth shortfall matched no rule; the assertion below would be vacuous")
		}
		if got, want := match.LikelyRootCause, "NVLink or NVSwitch connectivity issue"; got != want {
			t.Errorf("rootCause = %q, want %q; the exoneration must not spread to names whose transports are unverified", got, want)
		}
	})
}
