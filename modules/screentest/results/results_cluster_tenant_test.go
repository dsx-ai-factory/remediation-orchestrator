// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

// twoTenantParsedResult builds a results graph exercising every results-cluster
// write path: summary, one FAILED result with a node, a failure, a numeric
// metric, and a run-level artifact referenced by the test.
func twoTenantParsedResult(runID string) *parser.ParsedResult {
	return &parser.ParsedResult{
		Summary: &parser.ParsedSummary{
			RunID:         runID,
			TestTimestamp: customTimestamp,
			SchemaVersion: "1.0.1",
			TestType:      TestTypeSNST,
			ResultPath:    "s3://bucket/test/results.json",
			OverallPassed: false,
			TotalTests:    1,
			PassedTests:   0,
			FailedTests:   1,
			SkippedTests:  0,
		},
		Results: []*parser.ParsedTest{{
			TestName: "nccl",
			Status:   StatusFailed,
			Nodes:    []parser.ParsedNode{{Hostname: "node-001", HostStatus: ptr("FAILED")}},
			Failures: []parser.ParsedFailure{{
				TestName:     "nccl",
				ErrorMessage: "bandwidth below threshold",
			}},
			Metrics: []parser.ParsedMetric{{
				MetricName:   "busbw",
				ValueType:    "number",
				ValueNumeric: ptr(100.0),
				Unit:         ptr("GB/s"),
				OccurredAt:   ptr(customTimestamp),
			}},
			ArtifactIDs: []string{"artifact-uuid-1"},
		}},
		Artifacts: []*parser.ParsedArtifact{{
			ArtifactID: "artifact-uuid-1",
			Name:       "log.txt",
			Location:   "s3://bucket/log.txt",
			Type:       "log",
		}},
	}
}

// TestStore_ResultsCluster_TenantIsolation stores the SAME run_id under two
// tenants and asserts the results-cluster reads/writes are tenant-scoped: the
// two summaries coexist (per-tenant ON CONFLICT), every child read is scoped to
// the caller's tenant, and a cross-tenant lookup by another tenant's surrogate
// id returns nothing. Isolation is enforced by the tenant_uuid predicate, not
// id uniqueness — which is why both tenants deliberately share run_id.
func TestStore_ResultsCluster_TenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewStore(pool, nil)

	tenantA, tenantB := uuid.New(), uuid.New()
	ctxA, ctxB := ctxWithTenantUUID(tenantA), ctxWithTenantUUID(tenantB)
	const runID = "shared-run-id"

	summaryA, err := store.StoreResult(ctxA, twoTenantParsedResult(runID))
	if err != nil {
		t.Fatalf("StoreResult tenantA: %v", err)
	}
	summaryB, err := store.StoreResult(ctxB, twoTenantParsedResult(runID))
	if err != nil {
		t.Fatalf("StoreResult tenantB: %v", err)
	}
	if summaryA == summaryB {
		t.Fatalf("summaries collided across tenants (%d); per-tenant ON CONFLICT should keep them distinct", summaryA)
	}

	// run_id read is scoped: each tenant resolves its own summary.
	sumA, err := store.GetScreentestRunSummary(ctxA, runID)
	if err != nil {
		t.Fatalf("GetScreentestRunSummary tenantA: %v", err)
	}
	if sumA.RunID != runID {
		t.Errorf("tenantA summary run_id = %q, want %q", sumA.RunID, runID)
	}

	// Results are visible to the owning tenant and invisible to the other,
	// even when queried by tenant A's own summary id.
	resA, err := store.GetResultsBySummaryID(ctxA, summaryA)
	if err != nil {
		t.Fatalf("GetResultsBySummaryID tenantA: %v", err)
	}
	if len(resA) != 1 {
		t.Fatalf("tenantA results = %d, want 1", len(resA))
	}
	crossRes, err := store.GetResultsBySummaryID(ctxB, summaryA)
	if err != nil {
		t.Fatalf("GetResultsBySummaryID cross-tenant: %v", err)
	}
	if len(crossRes) != 0 {
		t.Errorf("tenantB read tenantA summary %d: got %d results, want 0", summaryA, len(crossRes))
	}

	resultA := resA[0].ID

	// GetResult by surrogate id is tenant-scoped.
	_, err = store.GetResult(ctxA, resultA)
	if err != nil {
		t.Errorf("GetResult tenantA own result: %v", err)
	}
	_, err = store.GetResult(ctxB, resultA)
	if err == nil {
		t.Errorf("GetResult tenantB read tenantA result %d: got nil error, want ErrResultNotFound", resultA)
	}

	// Failures (CopyFrom-inserted) are scoped.
	failA, err := store.GetFailuresBySummaryID(ctxA, summaryA)
	if err != nil || len(failA) != 1 {
		t.Errorf("GetFailuresBySummaryID tenantA: len=%d err=%v, want 1/nil", len(failA), err)
	}
	failB, err := store.GetFailuresBySummaryID(ctxB, summaryA)
	if err != nil || len(failB) != 0 {
		t.Errorf("GetFailuresBySummaryID tenantB on tenantA summary: len=%d err=%v, want 0/nil", len(failB), err)
	}

	// Nodes (CopyFrom-inserted) are scoped.
	nodesA, err := store.GetNodesForSummaries(ctxA, []int64{summaryA})
	if err != nil || len(nodesA[summaryA]) != 1 {
		t.Errorf("GetNodesForSummaries tenantA: %d nodes err=%v, want 1/nil", len(nodesA[summaryA]), err)
	}
	nodesB, err := store.GetNodesForSummaries(ctxB, []int64{summaryA})
	if err != nil || len(nodesB[summaryA]) != 0 {
		t.Errorf("GetNodesForSummaries tenantB on tenantA summary: %d nodes err=%v, want 0/nil", len(nodesB[summaryA]), err)
	}

	// Artifacts (CopyFrom-inserted) are scoped.
	artA, err := store.GetArtifactsForSummaries(ctxA, []int64{summaryA})
	if err != nil || len(artA[summaryA]) != 1 {
		t.Errorf("GetArtifactsForSummaries tenantA: %d artifacts err=%v, want 1/nil", len(artA[summaryA]), err)
	}
	artB, err := store.GetArtifactsForSummaries(ctxB, []int64{summaryA})
	if err != nil || len(artB[summaryA]) != 0 {
		t.Errorf("GetArtifactsForSummaries tenantB on tenantA summary: %d artifacts err=%v, want 0/nil", len(artB[summaryA]), err)
	}

	// ClassifyTestResults write path (override insert + FOR UPDATE lock) is
	// scoped: tenant B cannot classify tenant A's result, and the override it
	// writes is invisible cross-tenant.
	_, err = store.ClassifyTestResults(ctxB, []int64{resultA}, OverrideCategoryOther, "reason", "operator")
	if err == nil {
		t.Errorf("ClassifyTestResults tenantB on tenantA result: got nil error, want not-found")
	}
	_, err = store.ClassifyTestResults(ctxA, []int64{resultA}, OverrideCategoryOther, "reason", "operator")
	if err != nil {
		t.Fatalf("ClassifyTestResults tenantA: %v", err)
	}
	ovA, err := store.GetOverrides(ctxA, []int64{resultA})
	if err != nil || len(ovA[resultA]) != 1 {
		t.Errorf("GetOverrides tenantA: %d err=%v, want 1/nil", len(ovA[resultA]), err)
	}
	ovB, err := store.GetOverrides(ctxB, []int64{resultA})
	if err != nil || len(ovB[resultA]) != 0 {
		t.Errorf("GetOverrides tenantB on tenantA result: %d err=%v, want 0/nil", len(ovB[resultA]), err)
	}
}

// TestMetricTrend_TenantIsolation asserts the metric-trend base CTE (and the
// GetTestMetricMap read) only surface the caller tenant's metric rows.
func TestMetricTrend_TenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewStore(pool, nil)

	tenantA, tenantB := uuid.New(), uuid.New()
	ctxA, ctxB := ctxWithTenantUUID(tenantA), ctxWithTenantUUID(tenantB)

	// Both tenants store the SAME run_id + metric so the CTE must partition by
	// tenant_uuid — a dropped or swapped predicate would surface a count of 2.
	if _, err := store.StoreResult(ctxA, twoTenantParsedResult("metric-run")); err != nil {
		t.Fatalf("StoreResult tenantA: %v", err)
	}
	if _, err := store.StoreResult(ctxB, twoTenantParsedResult("metric-run")); err != nil {
		t.Fatalf("StoreResult tenantB: %v", err)
	}

	opts := MetricTrendOptions{
		TestName:   "nccl",
		MetricName: "busbw",
		From:       customTimestamp.Add(-time.Hour),
		To:         customTimestamp.Add(time.Hour),
	}

	trendA, err := store.GetMetricTrend(ctxA, opts)
	if err != nil {
		t.Fatalf("GetMetricTrend tenantA: %v", err)
	}
	if trendA.Stats.Count != 1 {
		t.Errorf("tenantA metric count = %d, want 1 (tenantB's metric must not leak in)", trendA.Stats.Count)
	}

	trendB, err := store.GetMetricTrend(ctxB, opts)
	if err != nil {
		t.Fatalf("GetMetricTrend tenantB: %v", err)
	}
	if trendB.Stats.Count != 1 {
		t.Errorf("tenantB metric count = %d, want 1 (tenantA's metric must not leak in)", trendB.Stats.Count)
	}

	// Each tenant stored its own nccl metric, so GetTestMetricMap resolves nccl
	// for both — the partitioning itself is proven by the Count == 1 checks above.
	mapA, err := store.GetTestMetricMap(ctxA)
	if err != nil {
		t.Fatalf("GetTestMetricMap tenantA: %v", err)
	}
	if len(mapA["nccl"]) == 0 {
		t.Errorf("tenantA GetTestMetricMap missing nccl metrics")
	}
	mapB, err := store.GetTestMetricMap(ctxB)
	if err != nil {
		t.Fatalf("GetTestMetricMap tenantB: %v", err)
	}
	if len(mapB["nccl"]) == 0 {
		t.Errorf("tenantB GetTestMetricMap missing nccl metrics")
	}
}

// TestGetMetricAggregates_TenantIsolation proves the threshold-store observations
// CTE is tenant-scoped. GetMetricAggregates has no threshold gate, so it is the
// clearest check that the CTE partitions by tenant: each tenant seeds two
// differing values for the same (test, metric) and must see a global rollup of
// exactly its own two observations, never the other tenant's.
func TestGetMetricAggregates_TenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewStore(pool, nil)

	tenantA, tenantB := uuid.New(), uuid.New()

	seedMetricPair := func(tenantUUID uuid.UUID, runID string, v1, v2 float64) {
		ctx := context.Background()
		var sid, rid int64
		if err := pool.QueryRow(ctx, `
			INSERT INTO screentest_run_summaries
			  (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
			VALUES (@tenant_uuid, @run_id, now(), '1.0.1', 'SNST', 's3://x', TRUE)
			RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID, "run_id": runID}).Scan(&sid); err != nil {
			t.Fatalf("seed summary: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
			VALUES (@tenant_uuid, @sid, 'nccl', '', 'PASSED') RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID, "sid": sid}).Scan(&rid); err != nil {
			t.Fatalf("seed result: %v", err)
		}
		for _, v := range []float64{v1, v2} {
			val := v
			if _, err := pool.Exec(ctx, `
				INSERT INTO screentest_run_result_metrics
				  (tenant_uuid, summary_id, result_id, hostname, metric_name, value_text, value_numeric, value_type, unit)
				VALUES (@tenant_uuid, @sid, @rid, NULL, 'busbw', '', @vn, 'number', 'GB/s')`,
				pgx.NamedArgs{"tenant_uuid": tenantUUID, "sid": sid, "rid": rid, "vn": &val}); err != nil {
				t.Fatalf("seed metric: %v", err)
			}
		}
	}

	seedMetricPair(tenantA, "agg-run-a", 100, 200)
	seedMetricPair(tenantB, "agg-run-b", 300, 400)

	assertGlobalMean := func(ctx context.Context, tenant string, wantMean float64) {
		aggs, err := store.GetMetricAggregates(ctx, 2)
		if err != nil {
			t.Fatalf("GetMetricAggregates %s: %v", tenant, err)
		}
		var globals []MetricAggregate
		for _, a := range aggs {
			if a.HardwareConfig == nil && a.SoftwareConfig == nil {
				globals = append(globals, a)
			}
		}
		if len(globals) != 1 {
			t.Fatalf("%s: got %d global rollup rows, want 1", tenant, len(globals))
		}
		if globals[0].SampleCount != 2 {
			t.Errorf("%s: sample_count = %d, want 2 (other tenant's observations must not leak)", tenant, globals[0].SampleCount)
		}
		if globals[0].Mean != wantMean {
			t.Errorf("%s: mean = %v, want %v", tenant, globals[0].Mean, wantMean)
		}
	}

	assertGlobalMean(ctxWithTenantUUID(tenantA), "tenantA", 150)
	assertGlobalMean(ctxWithTenantUUID(tenantB), "tenantB", 350)
}

// TestGetAvailableConfigPairs_TenantIsolation proves the config-pair dropdown
// query is tenant-scoped: each tenant tags a run with its own hw/sw config and
// must see only its own pair, never the other tenant's config labels.
func TestGetAvailableConfigPairs_TenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewStore(pool, nil)

	tenantA, tenantB := uuid.New(), uuid.New()

	seedConfigTags := func(tenantUUID uuid.UUID, runID, hw, sw string) {
		ctx := context.Background()
		// screentest_run_tag.run_id FKs to screentest_runs(tenant_uuid, run_id).
		if _, err := pool.Exec(ctx, `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
			VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID, "workflow_id": "wf-" + runID, "run_id": runID}); err != nil {
			t.Fatalf("seed run: %v", err)
		}
		for _, value := range []string{"hw_config:" + hw, "sw_config:" + sw} {
			var tagID int64
			if err := pool.QueryRow(ctx, `
				INSERT INTO screentest_tags (tenant_uuid, value) VALUES (@tenant_uuid, @value) RETURNING id`,
				pgx.NamedArgs{"tenant_uuid": tenantUUID, "value": value}).Scan(&tagID); err != nil {
				t.Fatalf("seed tag %q: %v", value, err)
			}
			if _, err := pool.Exec(ctx, `
				INSERT INTO screentest_run_tag (tenant_uuid, run_id, tag_id) VALUES (@tenant_uuid, @run_id, @tag_id)`,
				pgx.NamedArgs{"tenant_uuid": tenantUUID, "run_id": runID, "tag_id": tagID}); err != nil {
				t.Fatalf("seed run_tag: %v", err)
			}
		}
	}

	seedConfigTags(tenantA, "cfg-run-a", "gb200", "fw-a")
	seedConfigTags(tenantB, "cfg-run-b", "h100", "fw-b")

	pairsA, err := store.GetAvailableConfigPairs(ctxWithTenantUUID(tenantA))
	if err != nil {
		t.Fatalf("GetAvailableConfigPairs tenantA: %v", err)
	}
	if len(pairsA) != 1 || pairsA[0].HardwareConfig != "gb200" || pairsA[0].SoftwareConfig != "fw-a" {
		t.Errorf("tenantA pairs = %+v, want exactly [{gb200, fw-a}] (tenantB's config must not leak)", pairsA)
	}

	pairsB, err := store.GetAvailableConfigPairs(ctxWithTenantUUID(tenantB))
	if err != nil {
		t.Fatalf("GetAvailableConfigPairs tenantB: %v", err)
	}
	if len(pairsB) != 1 || pairsB[0].HardwareConfig != "h100" || pairsB[0].SoftwareConfig != "fw-b" {
		t.Errorf("tenantB pairs = %+v, want exactly [{h100, fw-b}]", pairsB)
	}
}
