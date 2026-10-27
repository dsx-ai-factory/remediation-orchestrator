// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// baseTS is a fixed reference timestamp used across trend tests.
var baseTS = time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)

func trendInsertRun(t *testing.T, pool *pgxpool.Pool, runID string) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "workflow_id": "wf-" + runID, "run_id": runID})
	if err != nil {
		t.Fatalf("trendInsertRun %q: %v", runID, err)
	}
}

func trendInsertSummary(t *testing.T, pool *pgxpool.Pool, runID string, ts time.Time) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(context.Background(), `
		INSERT INTO screentest_run_summaries
		(tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed, total_tests, passed_tests, failed_tests, skipped_tests)
		VALUES (@tenant_uuid, @run_id, @ts, '1.0.2', 'SNST', 's3://test/r.json', true, 1, 1, 0, 0)
		RETURNING id
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": runID, "ts": ts}).Scan(&id)
	if err != nil {
		t.Fatalf("trendInsertSummary %q: %v", runID, err)
	}
	return id
}

func trendInsertResult(t *testing.T, pool *pgxpool.Pool, summaryID int64, testName string) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(context.Background(), `
		INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
		VALUES (@tenant_uuid, @summary_id, @test_name, '', 'PASSED')
		RETURNING id
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "summary_id": summaryID, "test_name": testName}).Scan(&id)
	if err != nil {
		t.Fatalf("trendInsertResult: %v", err)
	}
	return id
}

// trendInsertMetric inserts one row into screentest_run_result_metrics.
// hostname=nil produces a test-level (null hostname) row.
// value=nil stores a NULL value_numeric row.
// unit="" stores NULL unit.
func trendInsertMetric(t *testing.T, pool *pgxpool.Pool, summaryID, resultID int64, hostname *string, metricName string, value *float64, unit string) {
	t.Helper()
	valueText := ""
	if value != nil {
		valueText = fmt.Sprintf("%g", *value)
	}
	var unitArg *string
	if unit != "" {
		unitArg = &unit
	}
	_, err := pool.Exec(context.Background(), `
		INSERT INTO screentest_run_result_metrics
		(tenant_uuid, summary_id, result_id, hostname, metric_name, value_text, value_numeric, value_type, unit)
		VALUES (@tenant_uuid, @summary_id, @result_id, @hostname, @metric_name, @value_text, @value_numeric, 'number', @unit)
	`, pgx.NamedArgs{
		"tenant_uuid":   tenant.DefaultTenantUUID,
		"summary_id":    summaryID,
		"result_id":     resultID,
		"hostname":      hostname,
		"metric_name":   metricName,
		"value_text":    valueText,
		"value_numeric": value,
		"unit":          unitArg,
	})
	if err != nil {
		t.Fatalf("trendInsertMetric: %v", err)
	}
}

func trendInsertNode(t *testing.T, pool *pgxpool.Pool, resultID int64, hostname string) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO screentest_run_results_nodes (tenant_uuid, result_id, hostname) VALUES (@tenant_uuid, @result_id, @hostname)
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "result_id": resultID, "hostname": hostname})
	if err != nil {
		t.Fatalf("trendInsertNode: %v", err)
	}
}

func trendInsertTag(t *testing.T, pool *pgxpool.Pool, runID, tagValue string) {
	t.Helper()
	ctx := context.Background()
	var tagID int64
	// trendInsertRun must be called for runID first; screentest_run_tag.run_id references screentest_runs.
	err := pool.QueryRow(ctx, `
		INSERT INTO screentest_tags (tenant_uuid, value) VALUES (@tenant_uuid, @value)
		ON CONFLICT (tenant_uuid, value) DO UPDATE SET value = EXCLUDED.value
		RETURNING id
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "value": tagValue}).Scan(&tagID)
	if err != nil {
		t.Fatalf("trendInsertTag %q: %v", tagValue, err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO screentest_run_tag (tenant_uuid, run_id, tag_id) VALUES (@tenant_uuid, @run_id, @tag_id)`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": runID, "tag_id": tagID})
	if err != nil {
		t.Fatalf("trendInsertTag assoc: %v", err)
	}
}

// trendInsertPhaseRun inserts a screentest_phase_runs row and returns its id.
func trendInsertPhaseRun(t *testing.T, pool *pgxpool.Pool, parentRunID string, phaseNum int) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(context.Background(), `
		INSERT INTO screentest_phase_runs (tenant_uuid, screentest_run_id, workflow_id, phase_number)
		VALUES (@tenant_uuid, @screentest_run_id, @workflow_id, @phase_number)
		RETURNING id
	`, pgx.NamedArgs{
		"tenant_uuid":       tenant.DefaultTenantUUID,
		"screentest_run_id": parentRunID,
		"workflow_id":       "wf-phase-" + parentRunID,
		"phase_number":      phaseNum,
	}).Scan(&id)
	if err != nil {
		t.Fatalf("trendInsertPhaseRun: %v", err)
	}
	return id
}

// trendInsertNodeGroupRun links a child script workflow to a phase run via screentest_node_group_runs.
// childRunID is the Temporal RunID (UUID) stored in screentest_run_summaries.run_id for the child
// workflow; workflow_id is a distinct deterministic WorkflowID string (different Temporal concept).
func trendInsertNodeGroupRun(t *testing.T, pool *pgxpool.Pool, phaseRunID int64, childRunID string) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO screentest_node_group_runs (tenant_uuid, phase_run_id, workflow_id, run_id)
		VALUES (@tenant_uuid, @phase_run_id, @workflow_id, @run_id)
	`, pgx.NamedArgs{
		"tenant_uuid":  tenant.DefaultTenantUUID,
		"phase_run_id": phaseRunID,
		"workflow_id":  "wf-child-" + childRunID,
		"run_id":       childRunID,
	})
	if err != nil {
		t.Fatalf("trendInsertNodeGroupRun: %v", err)
	}
}

// setupTrendBase inserts one run/summary/result/metric row and returns the opts
// configured to retrieve it. The runID prefix must be unique across tests that
// share a database.
func setupTrendBase(t *testing.T, pool *pgxpool.Pool, runID string, ts time.Time, hostname string, value float64) MetricTrendOptions {
	t.Helper()
	sid := trendInsertSummary(t, pool, runID, ts)
	rid := trendInsertResult(t, pool, sid, "healthcheck")
	trendInsertMetric(t, pool, sid, rid, &hostname, "bandwidth", &value, "GB/s")
	return MetricTrendOptions{
		TestName:   "healthcheck",
		MetricName: "bandwidth",
		From:       ts.Add(-time.Hour),
		To:         ts.Add(time.Hour),
	}
}

func TestMetricTrendStore(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)

	truncate := func(t *testing.T) {
		t.Helper()
		_, err := pool.Exec(t.Context(), "TRUNCATE screentest_run_tag, screentest_tags, screentest_run_result_metrics, screentest_run_results_nodes, screentest_run_results, screentest_run_summaries, screentest_node_group_runs, screentest_phase_runs, screentest_runs RESTART IDENTITY CASCADE")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}
	}

	t.Run("TestGetTestMetricMap", func(t *testing.T) {
		t.Run("happy path - numeric test included, null-only excluded", func(t *testing.T) {
			truncate(t)
			store := NewStore(pool, nil)

			// alpha-test: two numeric metrics
			sid := trendInsertSummary(t, pool, "map-run-1", baseTS)
			rid := trendInsertResult(t, pool, sid, "alpha-test")
			trendInsertMetric(t, pool, sid, rid, ptr("node-1"), "bandwidth", ptr(1.0), "GB/s")
			trendInsertMetric(t, pool, sid, rid, ptr("node-1"), "latency", ptr(2.0), "ms")

			// beta-test: only NULL value_numeric rows — must be excluded
			sid2 := trendInsertSummary(t, pool, "map-run-2", baseTS)
			rid2 := trendInsertResult(t, pool, sid2, "beta-test")
			trendInsertMetric(t, pool, sid2, rid2, ptr("node-1"), "score", nil, "")

			// gamma-test: no metric rows at all
			sid3 := trendInsertSummary(t, pool, "map-run-3", baseTS)
			trendInsertResult(t, pool, sid3, "gamma-test")

			got, err := store.GetTestMetricMap(t.Context())
			if err != nil {
				t.Fatalf("GetTestMetricMap: %v", err)
			}
			if len(got) != 1 {
				t.Fatalf("len(got) = %d, want 1", len(got))
			}
			metrics, ok := got["alpha-test"]
			if !ok {
				t.Fatal("alpha-test not in result")
			}
			if len(metrics) != 2 || metrics[0] != "bandwidth" || metrics[1] != "latency" {
				t.Errorf("alpha-test metrics = %v, want [bandwidth latency]", metrics)
			}
		})

		t.Run("empty db returns empty map", func(t *testing.T) {
			truncate(t)
			store := NewStore(pool, nil)

			got, err := store.GetTestMetricMap(t.Context())
			if err != nil {
				t.Fatalf("GetTestMetricMap: %v", err)
			}
			if len(got) != 0 {
				t.Errorf("expected empty map, got %v", got)
			}
		})

		t.Run("results older than the lookback window are excluded", func(t *testing.T) {
			truncate(t)
			store := NewStore(pool, nil)

			sid := trendInsertSummary(t, pool, "map-run-recent", baseTS)
			rid := trendInsertResult(t, pool, sid, "recent-test")
			trendInsertMetric(t, pool, sid, rid, ptr("node-1"), "bandwidth", ptr(1.0), "GB/s")

			staleSID := trendInsertSummary(t, pool, "map-run-stale", baseTS)
			staleRID := trendInsertResult(t, pool, staleSID, "stale-test")
			trendInsertMetric(t, pool, staleSID, staleRID, ptr("node-1"), "bandwidth", ptr(2.0), "GB/s")
			// The window is measured against screentest_run_results.created_at,
			// which defaults to NOW() on insert — the summary's test_timestamp
			// plays no part — so the row has to be aged after the fact.
			if _, err := pool.Exec(t.Context(),
				`UPDATE screentest_run_results SET created_at = NOW() - INTERVAL '91 days' WHERE id = @id`,
				pgx.NamedArgs{"id": staleRID}); err != nil {
				t.Fatalf("age stale result: %v", err)
			}

			got, err := store.GetTestMetricMap(t.Context())
			if err != nil {
				t.Fatalf("GetTestMetricMap: %v", err)
			}
			if _, ok := got["stale-test"]; ok {
				t.Errorf("stale-test present in %v, want it dropped by the %d day lookback", got, TestMetricCatalogLookbackDays)
			}
			if metrics := got["recent-test"]; len(metrics) != 1 || metrics[0] != "bandwidth" {
				t.Errorf("recent-test metrics = %v, want [bandwidth]", metrics)
			}
		})
	})

	t.Run("TestGetMetricTrend_EmptyResult", func(t *testing.T) {
		truncate(t)
		store := NewStore(pool, nil)

		opts := MetricTrendOptions{
			TestName:   "no-such-test",
			MetricName: "no-such-metric",
			From:       baseTS.Add(-time.Hour),
			To:         baseTS.Add(time.Hour),
		}
		got, err := store.GetMetricTrend(t.Context(), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend: %v", err)
		}
		if got == nil {
			t.Fatal("expected non-nil result for empty set")
		}
		if got.Stats.Count != 0 {
			t.Errorf("Stats.Count = %d, want 0", got.Stats.Count)
		}
		if got.ScatterPoints != nil || got.TrendBuckets != nil || got.HistBuckets != nil || got.BoxBuckets != nil {
			t.Error("expected all slice fields to be nil for empty result")
		}
	})

	// Pins the tenant predicates in the tag EXISTS clause. run_ids and tag
	// ids collide across tenants (legal under the compound PKs), so dropping
	// a tag-chain tenant condition surfaces tenant B's untagged or decoy
	// data point and fails the exact-count assertions below.
	t.Run("TestGetMetricTrend_TenantIsolation", func(t *testing.T) {
		truncate(t)
		store := NewStore(pool, nil)

		tenantA, tenantB, tenantC := uuid.New(), uuid.New(), uuid.New()
		bg := context.Background()
		const tagVal = "trend-iso-tag"
		const sharedRunID = "trend-iso-shared-run"

		seedPoint := func(tenant uuid.UUID, runID string, value float64) {
			t.Helper()
			var summaryID int64
			if err := pool.QueryRow(bg, `
				INSERT INTO screentest_run_summaries (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed, total_tests, passed_tests, failed_tests, skipped_tests)
				VALUES ($1, $2, $3, '1.0', 'SNST', 'path', true, 1, 1, 0, 0) RETURNING id`,
				tenant, runID, baseTS).Scan(&summaryID); err != nil {
				t.Fatalf("seed summary: %v", err)
			}
			var resultID int64
			if err := pool.QueryRow(bg, `
				INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, status, artifact_path)
				VALUES ($1, $2, 'iso_trend_test', 'PASSED', '') RETURNING id`, tenant, summaryID).Scan(&resultID); err != nil {
				t.Fatalf("seed result: %v", err)
			}
			if _, err := pool.Exec(bg, `
				INSERT INTO screentest_run_result_metrics (tenant_uuid, summary_id, result_id, hostname, metric_name, value_text, value_numeric, value_type, unit)
				VALUES ($1, $2, $3, NULL, 'bw', '', $4, 'number', 'GB/s')`, tenant, summaryID, resultID, value); err != nil {
				t.Fatalf("seed metric: %v", err)
			}
		}

		// Tenant A: the shared run_id, tagged, with one data point.
		seedTenantRun(t, pool, tenantA, sharedRunID)
		seedTenantTag(t, pool, tenantA, 9001, tagVal)
		tagTenantRun(t, pool, tenantA, sharedRunID, 9001)
		seedPoint(tenantA, sharedRunID, 42.0)

		// Tenant B: same run_id and same tag id/value as A, but the shared
		// run is NOT tagged under B — its point must stay hidden even though
		// tenant A tagged the colliding run_id.
		seedTenantRun(t, pool, tenantB, sharedRunID)
		seedTenantTag(t, pool, tenantB, 9001, tagVal)
		seedPoint(tenantB, sharedRunID, 43.0)

		// Tenant B: its own tagged run — the only point B may see with the
		// tag filter.
		seedTenantRun(t, pool, tenantB, "trend-iso-tagged-b")
		tagTenantRun(t, pool, tenantB, "trend-iso-tagged-b", 9001)
		seedPoint(tenantB, "trend-iso-tagged-b", 44.0)

		// Tenant B: a decoy run tagged with a different value whose tag id
		// collides with tenant C's tagVal row — leaks in if the tag-value
		// lookup ignores tenant.
		seedTenantRun(t, pool, tenantB, "trend-iso-decoy-b")
		seedTenantTag(t, pool, tenantB, 9002, "trend-decoy-b")
		tagTenantRun(t, pool, tenantB, "trend-iso-decoy-b", 9002)
		seedPoint(tenantB, "trend-iso-decoy-b", 45.0)
		seedTenantTag(t, pool, tenantC, 9002, tagVal)

		// Bridged path: a tag on the parent orchestration run reaches child
		// summaries through phase/node-group runs. Tenant A gets a real
		// bridge; tenant B has colliding parent and child run_ids and its own
		// tagVal attachment on the parent, but NO bridge rows — its child
		// point leaks only if the bridge subquery ignores tenant.
		const bridgeParentID = "trend-bridge-parent"
		const bridgeChildID = "trend-bridge-child"
		seedTenantRun(t, pool, tenantA, bridgeParentID)
		tagTenantRun(t, pool, tenantA, bridgeParentID, 9001)
		var phaseRunID int64
		if err := pool.QueryRow(bg, `
			INSERT INTO screentest_phase_runs (tenant_uuid, screentest_run_id, workflow_id, phase_number)
			VALUES ($1, $2, $3, 1) RETURNING id`, tenantA, bridgeParentID, "phase-wf-"+bridgeParentID).Scan(&phaseRunID); err != nil {
			t.Fatalf("seed phase_run: %v", err)
		}
		if _, err := pool.Exec(bg, `
			INSERT INTO screentest_node_group_runs (tenant_uuid, phase_run_id, workflow_id, run_id)
			VALUES ($1, $2, $3, $4)`, tenantA, phaseRunID, "child-wf-"+bridgeChildID, bridgeChildID); err != nil {
			t.Fatalf("seed node_group_run: %v", err)
		}
		seedPoint(tenantA, bridgeChildID, 46.0)

		seedTenantRun(t, pool, tenantB, bridgeParentID)
		tagTenantRun(t, pool, tenantB, bridgeParentID, 9001)
		seedPoint(tenantB, bridgeChildID, 47.0)

		// Colliding phase-run ids (explicit, like the tag ids above): tenant
		// A's phase run 9100 points at a parent run_id that tenant B has
		// tagged, while tenant B's own phase run 9100 points at an untagged
		// parent. B's child point leaks only if the phase-run join ignores
		// tenant.
		const pridSharedParent = "trend-prid-shared-parent"
		seedTenantRun(t, pool, tenantA, pridSharedParent)
		if _, err := pool.Exec(bg, `
			INSERT INTO screentest_phase_runs (tenant_uuid, id, screentest_run_id, workflow_id, phase_number)
			VALUES ($1, 9100, $2, 'phase-wf-prid-a', 1)`, tenantA, pridSharedParent); err != nil {
			t.Fatalf("seed phase_run 9100 (A): %v", err)
		}
		seedTenantRun(t, pool, tenantB, pridSharedParent)
		tagTenantRun(t, pool, tenantB, pridSharedParent, 9001)
		seedTenantRun(t, pool, tenantB, "trend-prid-parent-b")
		if _, err := pool.Exec(bg, `
			INSERT INTO screentest_phase_runs (tenant_uuid, id, screentest_run_id, workflow_id, phase_number)
			VALUES ($1, 9100, $2, 'phase-wf-prid-b', 1)`, tenantB, "trend-prid-parent-b"); err != nil {
			t.Fatalf("seed phase_run 9100 (B): %v", err)
		}
		if _, err := pool.Exec(bg, `
			INSERT INTO screentest_node_group_runs (tenant_uuid, phase_run_id, workflow_id, run_id)
			VALUES ($1, 9100, 'child-wf-prid-b', $2)`, tenantB, "trend-prid-child-b"); err != nil {
			t.Fatalf("seed node_group_run (B): %v", err)
		}
		seedPoint(tenantB, "trend-prid-child-b", 48.0)

		opts := MetricTrendOptions{
			TestName:   "iso_trend_test",
			MetricName: "bw",
			From:       baseTS.Add(-time.Hour),
			To:         baseTS.Add(time.Hour),
			Tags:       []string{tagVal},
		}

		resultA, err := store.GetMetricTrend(ctxWithTenantUUID(tenantA), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend(A): %v", err)
		}
		if resultA.Stats.Count != 2 {
			t.Errorf("tenant A tag filter: got %d points, want its own 2 (direct + bridged)", resultA.Stats.Count)
		}

		resultB, err := store.GetMetricTrend(ctxWithTenantUUID(tenantB), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend(B): %v", err)
		}
		if resultB.Stats.Count != 1 {
			t.Errorf("tenant B tag filter: got %d points, want exactly its own 1", resultB.Stats.Count)
		}
	})

	t.Run("TestGetMetricTrend_HappyPath", func(t *testing.T) {
		truncate(t)
		store := NewStore(pool, nil)

		// Two data points 2 hours apart in a 5-day window (→ daily buckets, same bucket).
		ts1 := baseTS
		ts2 := baseTS.Add(2 * time.Hour)
		sid1 := trendInsertSummary(t, pool, "hp-run-1", ts1)
		rid1 := trendInsertResult(t, pool, sid1, "healthcheck")
		trendInsertMetric(t, pool, sid1, rid1, ptr("node-001"), "bandwidth", ptr(100.0), "GB/s")

		sid2 := trendInsertSummary(t, pool, "hp-run-2", ts2)
		rid2 := trendInsertResult(t, pool, sid2, "healthcheck")
		trendInsertMetric(t, pool, sid2, rid2, ptr("node-002"), "bandwidth", ptr(200.0), "GB/s")

		opts := MetricTrendOptions{
			TestName:   "healthcheck",
			MetricName: "bandwidth",
			From:       ts1.Add(-time.Minute),
			To:         ts2.Add(time.Minute),
		}
		got, err := store.GetMetricTrend(t.Context(), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend: %v", err)
		}

		if got.Stats.Count != 2 {
			t.Errorf("Stats.Count = %d, want 2", got.Stats.Count)
		}
		if got.Unit != "GB/s" {
			t.Errorf("Unit = %q, want GB/s", got.Unit)
		}
		if len(got.ScatterPoints) != 2 {
			t.Errorf("ScatterPoints len = %d, want 2", len(got.ScatterPoints))
		}
		if len(got.TrendBuckets) == 0 {
			t.Error("TrendBuckets is empty")
		}
		if len(got.HistBuckets) == 0 {
			t.Error("HistBuckets is empty")
		}
		if len(got.BoxBuckets) == 0 {
			t.Error("BoxBuckets is empty")
		}
	})

	t.Run("TestGetMetricTrend_SinglePoint", func(t *testing.T) {
		truncate(t)
		store := NewStore(pool, nil)

		opts := setupTrendBase(t, pool, "sp-run-1", baseTS, "node-001", 42.0)
		got, err := store.GetMetricTrend(t.Context(), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend: %v", err)
		}

		if got.Stats.Count != 1 {
			t.Errorf("Stats.Count = %d, want 1", got.Stats.Count)
		}
		if got.Stats.StdDev != 0 {
			t.Errorf("Stats.StdDev = %v, want 0 for single point", got.Stats.StdDev)
		}
		if got.Stats.OutlierCount != 0 {
			t.Errorf("Stats.OutlierCount = %d, want 0", got.Stats.OutlierCount)
		}
		// Single point → all values equal → single histogram bucket
		if len(got.HistBuckets) != 1 {
			t.Errorf("HistBuckets len = %d, want 1 for single distinct value", len(got.HistBuckets))
		}
		if len(got.ScatterPoints) != 1 || got.ScatterPoints[0].IsOutlier {
			t.Error("expected 1 non-outlier scatter point")
		}
	})

	t.Run("TestGetMetricTrend_OutlierDetection", func(t *testing.T) {
		truncate(t)
		store := NewStore(pool, nil)

		// 5 normal values at 10.0 + 1 outlier at 200.0.
		// With this dataset stddev_pop ≈ 70.8 and mean ≈ 41.7;
		// ABS(200 - 41.7) ≈ 158 > 2 * 70.8 ≈ 141.6, so 200.0 is a 2σ outlier.
		for i := 1; i <= 5; i++ {
			runID := fmt.Sprintf("out-run-%d", i)
			sid := trendInsertSummary(t, pool, runID, baseTS)
			rid := trendInsertResult(t, pool, sid, "healthcheck")
			hostname := fmt.Sprintf("node-%03d", i)
			trendInsertMetric(t, pool, sid, rid, ptr(hostname), "bandwidth", ptr(10.0), "GB/s")
		}
		sid := trendInsertSummary(t, pool, "out-run-6", baseTS)
		rid := trendInsertResult(t, pool, sid, "healthcheck")
		trendInsertMetric(t, pool, sid, rid, ptr("node-006"), "bandwidth", ptr(200.0), "GB/s")

		opts := MetricTrendOptions{
			TestName:   "healthcheck",
			MetricName: "bandwidth",
			From:       baseTS.Add(-time.Hour),
			To:         baseTS.Add(time.Hour),
		}
		got, err := store.GetMetricTrend(t.Context(), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend: %v", err)
		}

		if got.Stats.OutlierCount != 1 {
			t.Errorf("OutlierCount = %d, want 1", got.Stats.OutlierCount)
		}
		var outlierFound bool
		for _, p := range got.ScatterPoints {
			if p.Hostname != nil && *p.Hostname == "node-006" {
				if !p.IsOutlier {
					t.Error("node-006 (value=200) should be flagged as outlier")
				}
				outlierFound = true
			}
		}
		if !outlierFound {
			t.Error("node-006 scatter point not found")
		}
	})

	t.Run("TestGetMetricTrend_NullHostnameScatter", func(t *testing.T) {
		truncate(t)
		store := NewStore(pool, nil)

		sid := trendInsertSummary(t, pool, "nh-run-1", baseTS)
		rid := trendInsertResult(t, pool, sid, "healthcheck")
		// Per-host metric: Hostname set in scatter point.
		trendInsertMetric(t, pool, sid, rid, ptr("node-001"), "bandwidth", ptr(10.0), "GB/s")
		// Test-level aggregate (null hostname): RunID set, Hostname nil in scatter point.
		trendInsertMetric(t, pool, sid, rid, nil, "bandwidth", ptr(99.0), "GB/s")

		opts := MetricTrendOptions{
			TestName:   "healthcheck",
			MetricName: "bandwidth",
			From:       baseTS.Add(-time.Hour),
			To:         baseTS.Add(time.Hour),
		}
		got, err := store.GetMetricTrend(t.Context(), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend: %v", err)
		}

		// Both rows appear in scatter: per-host point has Hostname set, aggregate has RunID set.
		if len(got.ScatterPoints) != 2 {
			t.Errorf("ScatterPoints len = %d, want 2", len(got.ScatterPoints))
		}
		var perHostFound, aggregateFound bool
		for _, p := range got.ScatterPoints {
			if p.Hostname != nil && *p.Hostname == "node-001" {
				perHostFound = true
			}
			if p.Hostname == nil && p.RunID != nil {
				aggregateFound = true
			}
		}
		if !perHostFound {
			t.Error("expected per-host scatter point for node-001")
		}
		if !aggregateFound {
			t.Error("expected aggregate scatter point with RunID set")
		}

		if got.Stats.Count != 2 {
			t.Errorf("Stats.Count = %d, want 2", got.Stats.Count)
		}
	})

	// Both array and regex hostname filters should include the matched node's per-host row
	// plus any null-hostname aggregate row tied to that result, and exclude the other node.
	for _, tc := range []struct {
		name  string
		apply func(*MetricTrendOptions)
	}{
		{"array", func(o *MetricTrendOptions) { o.ResolvedHostnames = []string{"node-001"} }},
		{"regex", func(o *MetricTrendOptions) { o.HostnameRegex = ptr("^node-001$") }},
	} {
		t.Run("TestGetMetricTrend_HostnameFilter/"+tc.name, func(t *testing.T) {
			truncate(t)
			store := NewStore(pool, nil)

			sid := trendInsertSummary(t, pool, "hf-run-1", baseTS)
			rid := trendInsertResult(t, pool, sid, "healthcheck")
			trendInsertMetric(t, pool, sid, rid, ptr("node-001"), "bandwidth", ptr(10.0), "GB/s")
			trendInsertMetric(t, pool, sid, rid, ptr("node-002"), "bandwidth", ptr(20.0), "GB/s")
			trendInsertMetric(t, pool, sid, rid, nil, "bandwidth", ptr(99.0), "GB/s")
			trendInsertNode(t, pool, rid, "node-001")
			trendInsertNode(t, pool, rid, "node-002")

			opts := MetricTrendOptions{
				TestName:   "healthcheck",
				MetricName: "bandwidth",
				From:       baseTS.Add(-time.Hour),
				To:         baseTS.Add(time.Hour),
			}
			tc.apply(&opts)

			got, err := store.GetMetricTrend(t.Context(), opts)
			if err != nil {
				t.Fatalf("GetMetricTrend: %v", err)
			}

			// node-001 per-host row + null-hostname aggregate row = 2; node-002 excluded.
			if got.Stats.Count != 2 {
				t.Errorf("Stats.Count = %d, want 2", got.Stats.Count)
			}
			if len(got.ScatterPoints) != 2 {
				t.Errorf("ScatterPoints len = %d, want 2", len(got.ScatterPoints))
			}
			var node001Found bool
			for _, p := range got.ScatterPoints {
				if p.Hostname != nil && *p.Hostname == "node-001" {
					node001Found = true
				}
				if p.Hostname != nil && *p.Hostname == "node-002" {
					t.Error("node-002 should be excluded by hostname filter")
				}
			}
			if !node001Found {
				t.Error("node-001 scatter point not found")
			}
		})
	}

	t.Run("TestGetMetricTrend_TagFilter", func(t *testing.T) {
		truncate(t)
		store := NewStore(pool, nil)

		// tagged-run: has tag "env:prod"
		trendInsertRun(t, pool, "tf-run-tagged")
		sid1 := trendInsertSummary(t, pool, "tf-run-tagged", baseTS)
		rid1 := trendInsertResult(t, pool, sid1, "healthcheck")
		trendInsertMetric(t, pool, sid1, rid1, ptr("node-001"), "bandwidth", ptr(10.0), "GB/s")
		trendInsertTag(t, pool, "tf-run-tagged", "env:prod")

		// untagged-run: no tag
		sid2 := trendInsertSummary(t, pool, "tf-run-untagged", baseTS)
		rid2 := trendInsertResult(t, pool, sid2, "healthcheck")
		trendInsertMetric(t, pool, sid2, rid2, ptr("node-002"), "bandwidth", ptr(99.0), "GB/s")

		opts := MetricTrendOptions{
			TestName:   "healthcheck",
			MetricName: "bandwidth",
			From:       baseTS.Add(-time.Hour),
			To:         baseTS.Add(time.Hour),
			Tags:       []string{"env:prod"},
		}
		got, err := store.GetMetricTrend(t.Context(), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend: %v", err)
		}

		if got.Stats.Count != 1 {
			t.Errorf("Stats.Count = %d, want 1 (only tagged run)", got.Stats.Count)
		}
		if len(got.ScatterPoints) != 1 {
			t.Errorf("ScatterPoints len = %d, want 1 (only tagged run)", len(got.ScatterPoints))
		} else if got.ScatterPoints[0].Value != 10.0 {
			t.Errorf("ScatterPoints[0].Value = %v, want 10.0", got.ScatterPoints[0].Value)
		}
	})

	t.Run("TestGetMetricTrend_TagFilter_OrchestratorFlow", func(t *testing.T) {
		// Regression: tag filter must bridge child summary run_id → parent orchestration
		// run_id via screentest_node_group_runs → screentest_phase_runs.screentest_run_id.
		// Without the fix, the filter returns zero results for orchestrator-flow data.
		truncate(t)
		store := NewStore(pool, nil)

		// Parent orchestration run with a tag attached.
		trendInsertRun(t, pool, "orch-parent-run")
		trendInsertTag(t, pool, "orch-parent-run", "hw_config:h100-8gpu")

		// Wire child script workflow to parent via the 092 bridge tables.
		phaseRunID := trendInsertPhaseRun(t, pool, "orch-parent-run", 1)
		trendInsertNodeGroupRun(t, pool, phaseRunID, "orch-child-run")

		// Metric data is stored under the child run_id (as the orchestrator produces).
		sid := trendInsertSummary(t, pool, "orch-child-run", baseTS)
		rid := trendInsertResult(t, pool, sid, "healthcheck")
		trendInsertMetric(t, pool, sid, rid, ptr("node-001"), "bandwidth", ptr(42.0), "GB/s")

		// Untagged run seeded alongside to confirm exclusion.
		sid2 := trendInsertSummary(t, pool, "orch-other-run", baseTS)
		rid2 := trendInsertResult(t, pool, sid2, "healthcheck")
		trendInsertMetric(t, pool, sid2, rid2, ptr("node-002"), "bandwidth", ptr(99.0), "GB/s")

		opts := MetricTrendOptions{
			TestName:   "healthcheck",
			MetricName: "bandwidth",
			From:       baseTS.Add(-time.Hour),
			To:         baseTS.Add(time.Hour),
			Tags:       []string{"hw_config:h100-8gpu"},
		}
		got, err := store.GetMetricTrend(t.Context(), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend: %v", err)
		}

		if got.Stats.Count != 1 {
			t.Errorf("Stats.Count = %d, want 1 (orchestrator-flow child run matched via parent tag)", got.Stats.Count)
		}
		if len(got.ScatterPoints) != 1 || got.ScatterPoints[0].Value != 42.0 {
			t.Errorf("ScatterPoints = %v, want single point with value 42.0", got.ScatterPoints)
		}
	})

	t.Run("TestGetMetricTrend_NullValueExcluded", func(t *testing.T) {
		truncate(t)
		store := NewStore(pool, nil)

		sid := trendInsertSummary(t, pool, "nv-run-1", baseTS)
		rid := trendInsertResult(t, pool, sid, "healthcheck")
		trendInsertMetric(t, pool, sid, rid, ptr("node-001"), "bandwidth", ptr(10.0), "GB/s")
		// NULL value_numeric row — must not appear in stats or any section.
		trendInsertMetric(t, pool, sid, rid, ptr("node-002"), "bandwidth", nil, "GB/s")

		opts := MetricTrendOptions{
			TestName:   "healthcheck",
			MetricName: "bandwidth",
			From:       baseTS.Add(-time.Hour),
			To:         baseTS.Add(time.Hour),
		}
		got, err := store.GetMetricTrend(t.Context(), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend: %v", err)
		}

		if got.Stats.Count != 1 {
			t.Errorf("Stats.Count = %d, want 1 (NULL row excluded)", got.Stats.Count)
		}
	})

	t.Run("TestGetMetricTrend_Granularity", func(t *testing.T) {
		tests := []struct {
			name        string
			windowDays  int
			gapHours    int
			wantBuckets int // expected distinct trend buckets
		}{
			// Two points 48 hours apart in a 10-day window → daily buckets → 2 buckets
			{name: "daily (<=14d)", windowDays: 10, gapHours: 48, wantBuckets: 2},
			// Two points 336 hours (14 days) apart in a 30-day window → weekly buckets → 2 buckets
			// baseTS is 2026-01-15 (Thu, week 3); +14 days = 2026-01-29 (Thu, week 5).
			{name: "weekly (>14d)", windowDays: 30, gapHours: 336, wantBuckets: 2},
		}

		for _, tc := range tests {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				truncate(t)
				store := NewStore(pool, nil)

				slug := fmt.Sprintf("gran-%d", tc.windowDays)
				ts1 := baseTS
				ts2 := baseTS.Add(time.Duration(tc.gapHours) * time.Hour)

				sid1 := trendInsertSummary(t, pool, slug+"-r1", ts1)
				rid1 := trendInsertResult(t, pool, sid1, "healthcheck")
				trendInsertMetric(t, pool, sid1, rid1, ptr("node-001"), "bandwidth", ptr(10.0), "GB/s")

				sid2 := trendInsertSummary(t, pool, slug+"-r2", ts2)
				rid2 := trendInsertResult(t, pool, sid2, "healthcheck")
				trendInsertMetric(t, pool, sid2, rid2, ptr("node-001"), "bandwidth", ptr(20.0), "GB/s")

				window := time.Duration(tc.windowDays) * 24 * time.Hour
				opts := MetricTrendOptions{
					TestName:   "healthcheck",
					MetricName: "bandwidth",
					From:       ts1.Add(-time.Hour),
					To:         ts1.Add(window),
				}
				got, err := store.GetMetricTrend(t.Context(), opts)
				if err != nil {
					t.Fatalf("GetMetricTrend: %v", err)
				}
				if len(got.TrendBuckets) != tc.wantBuckets {
					t.Errorf("TrendBuckets len = %d, want %d", len(got.TrendBuckets), tc.wantBuckets)
				}
			})
		}
	})

	t.Run("TestGetMetricTrend_WMinWMaxOutlierBounds", func(t *testing.T) {
		truncate(t)
		store := NewStore(pool, nil)

		// 5 normal values at 10.0 and 1 outlier at 200.0.
		// WMin and WMax should reflect the non-outlier floor/ceiling (both 10.0).
		for i := 1; i <= 5; i++ {
			runID := fmt.Sprintf("ww-run-%d", i)
			sid := trendInsertSummary(t, pool, runID, baseTS)
			rid := trendInsertResult(t, pool, sid, "healthcheck")
			trendInsertMetric(t, pool, sid, rid, ptr(fmt.Sprintf("node-%03d", i)), "bandwidth", ptr(10.0), "GB/s")
		}
		sidOut := trendInsertSummary(t, pool, "ww-run-6", baseTS)
		ridOut := trendInsertResult(t, pool, sidOut, "healthcheck")
		trendInsertMetric(t, pool, sidOut, ridOut, ptr("node-006"), "bandwidth", ptr(200.0), "GB/s")

		opts := MetricTrendOptions{
			TestName:   "healthcheck",
			MetricName: "bandwidth",
			From:       baseTS.Add(-time.Hour),
			To:         baseTS.Add(time.Hour),
		}
		got, err := store.GetMetricTrend(t.Context(), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend: %v", err)
		}

		if len(got.BoxBuckets) != 1 {
			t.Fatalf("BoxBuckets len = %d, want 1", len(got.BoxBuckets))
		}
		b := got.BoxBuckets[0]

		// WMax must be less than the outlier value — confirming it's the non-outlier ceiling.
		if b.WMax >= 200.0 {
			t.Errorf("WMax = %v, want < 200.0 (non-outlier ceiling)", b.WMax)
		}
		if len(b.Outliers) != 1 || b.Outliers[0] != 200.0 {
			t.Errorf("Outliers = %v, want [200]", b.Outliers)
		}
		if len(b.Items) == 0 {
			t.Errorf("Items is empty, want non-empty (5 non-outlier values)")
		}
	})

	t.Run("TestGetMetricTrend_BoxOutliersNilWhenNone", func(t *testing.T) {
		truncate(t)
		store := NewStore(pool, nil)

		// Two identical values — no outliers possible.
		for i := 1; i <= 2; i++ {
			sid := trendInsertSummary(t, pool, fmt.Sprintf("bon-run-%d", i), baseTS)
			rid := trendInsertResult(t, pool, sid, "healthcheck")
			trendInsertMetric(t, pool, sid, rid, ptr(fmt.Sprintf("node-%03d", i)), "bandwidth", ptr(50.0), "GB/s")
		}

		opts := MetricTrendOptions{
			TestName:   "healthcheck",
			MetricName: "bandwidth",
			From:       baseTS.Add(-time.Hour),
			To:         baseTS.Add(time.Hour),
		}
		got, err := store.GetMetricTrend(t.Context(), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend: %v", err)
		}
		if len(got.BoxBuckets) != 1 {
			t.Fatalf("BoxBuckets len = %d, want 1", len(got.BoxBuckets))
		}
		if got.BoxBuckets[0].Outliers != nil {
			t.Errorf("Outliers = %v, want nil when no outliers exist", got.BoxBuckets[0].Outliers)
		}
	})

	t.Run("TestGetMetricTrend_HistBucketsContiguous", func(t *testing.T) {
		truncate(t)
		store := NewStore(pool, nil)

		// Insert 20 distinct values spread across [1, 20] so WIDTH_BUCKET fills
		// all histogram bins.
		for i := 1; i <= 20; i++ {
			sid := trendInsertSummary(t, pool, fmt.Sprintf("hist-run-%02d", i), baseTS)
			rid := trendInsertResult(t, pool, sid, "healthcheck")
			trendInsertMetric(t, pool, sid, rid, ptr(fmt.Sprintf("node-%02d", i)), "bandwidth", ptr(float64(i)), "GB/s")
		}

		opts := MetricTrendOptions{
			TestName:   "healthcheck",
			MetricName: "bandwidth",
			From:       baseTS.Add(-time.Hour),
			To:         baseTS.Add(time.Hour),
		}
		got, err := store.GetMetricTrend(t.Context(), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend: %v", err)
		}

		// Always exactly histogramBuckets bins regardless of data density.
		if len(got.HistBuckets) != histogramBuckets {
			t.Fatalf("HistBuckets len = %d, want %d", len(got.HistBuckets), histogramBuckets)
		}
		// Buckets are contiguous: High of bucket N == Low of bucket N+1.
		for i := 1; i < len(got.HistBuckets); i++ {
			prev := got.HistBuckets[i-1]
			curr := got.HistBuckets[i]
			if prev.High != curr.Low {
				t.Errorf("bucket %d High=%v != bucket %d Low=%v (not contiguous)",
					i-1, prev.High, i, curr.Low)
			}
		}
		// Total count across all buckets must match inserted rows.
		total := 0
		for _, b := range got.HistBuckets {
			total += b.Count
		}
		if total != 20 {
			t.Errorf("total histogram count = %d, want 20", total)
		}
	})

	t.Run("TestGetMetricTrend_HistBucketsSparse", func(t *testing.T) {
		truncate(t)
		store := NewStore(pool, nil)

		// Only 2 values at the extremes — most bins will be empty.
		for i, v := range []float64{1.0, 20.0} {
			sid := trendInsertSummary(t, pool, fmt.Sprintf("sparse-run-%d", i), baseTS)
			rid := trendInsertResult(t, pool, sid, "healthcheck")
			trendInsertMetric(t, pool, sid, rid, ptr(fmt.Sprintf("node-%02d", i)), "bandwidth", ptr(v), "GB/s")
		}

		opts := MetricTrendOptions{
			TestName:   "healthcheck",
			MetricName: "bandwidth",
			From:       baseTS.Add(-time.Hour),
			To:         baseTS.Add(time.Hour),
		}
		got, err := store.GetMetricTrend(t.Context(), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend: %v", err)
		}

		// Sparse data must still produce a full-length slice with zero-count gaps.
		if len(got.HistBuckets) != histogramBuckets {
			t.Fatalf("HistBuckets len = %d, want %d (zero-count bins must be filled)", len(got.HistBuckets), histogramBuckets)
		}
		total := 0
		for _, b := range got.HistBuckets {
			total += b.Count
		}
		if total != 2 {
			t.Errorf("total histogram count = %d, want 2", total)
		}
	})

	t.Run("TestGetMetricTrend_InvalidInput", func(t *testing.T) {
		truncate(t)
		store := NewStore(pool, nil)

		validOpts := MetricTrendOptions{
			TestName:   "test",
			MetricName: "metric",
			From:       baseTS.Add(-time.Hour),
			To:         baseTS.Add(time.Hour),
		}

		cases := []struct {
			name string
			opts MetricTrendOptions
		}{
			{
				name: "empty test name",
				opts: func() MetricTrendOptions {
					o := validOpts
					o.TestName = ""
					return o
				}(),
			},
			{
				name: "empty metric name",
				opts: func() MetricTrendOptions {
					o := validOpts
					o.MetricName = ""
					return o
				}(),
			},
			{
				name: "from after to",
				opts: func() MetricTrendOptions {
					o := validOpts
					o.From = baseTS.Add(time.Hour)
					o.To = baseTS.Add(-time.Hour)
					return o
				}(),
			},
			{
				name: "invalid hostname regex",
				opts: func() MetricTrendOptions {
					o := validOpts
					bad := "[invalid"
					o.HostnameRegex = &bad
					return o
				}(),
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := store.GetMetricTrend(t.Context(), tc.opts)
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if !errors.Is(err, ErrInvalidInput) {
					t.Errorf("expected ErrInvalidInput, got: %v", err)
				}
			})
		}
	})

	// 10 values in a tight range (1.0–1.6). All fall within 2 sigma of the mean,
	// so none should be flagged as outliers.
	t.Run("TestGetMetricTrend_Q1GEWMin", func(t *testing.T) {
		// Regression test: Q1 must always be >= WMin.
		//
		// Bug: PERCENTILE_CONT was computed over all bucket values (including
		// outliers), while WMin was computed only over non-outlier values. When
		// enough outliers existed in a bucket, Q1 fell below WMin — an impossible
		// box plot configuration that caused outlier dots to render inside the box.
		//
		// Setup: 10 background runs at value=400 (baseTS) and 7 target-bucket runs
		// at baseTS+3d (4 at value=400, 3 at value=200). Global STDDEV_POP ≈ 76,
		// threshold ≈ 152. Value=200 is ~165 from global mean → outlier. The target
		// bucket then has 3 outliers (200) and 4 non-outliers (400): Q1 over all 7
		// would be 200 (< WMin=400), while Q1 over non-outliers is 400 (= WMin=400).
		truncate(t)
		store := NewStore(pool, nil)

		ts2 := baseTS.Add(3 * 24 * time.Hour)

		for i := 1; i <= 10; i++ {
			sid := trendInsertSummary(t, pool, fmt.Sprintf("q1bg-%02d", i), baseTS)
			rid := trendInsertResult(t, pool, sid, "bandwidth_test")
			trendInsertMetric(t, pool, sid, rid, ptr(fmt.Sprintf("node-%03d", i)), "busbw", ptr(400.0), "GB/s")
		}
		for i := 1; i <= 4; i++ {
			sid := trendInsertSummary(t, pool, fmt.Sprintf("q1nm-%02d", i), ts2)
			rid := trendInsertResult(t, pool, sid, "bandwidth_test")
			trendInsertMetric(t, pool, sid, rid, ptr(fmt.Sprintf("node-n%02d", i)), "busbw", ptr(400.0), "GB/s")
		}
		for i := 1; i <= 3; i++ {
			sid := trendInsertSummary(t, pool, fmt.Sprintf("q1out-%02d", i), ts2)
			rid := trendInsertResult(t, pool, sid, "bandwidth_test")
			trendInsertMetric(t, pool, sid, rid, ptr(fmt.Sprintf("node-o%02d", i)), "busbw", ptr(200.0), "GB/s")
		}

		opts := MetricTrendOptions{
			TestName:   "bandwidth_test",
			MetricName: "busbw",
			From:       baseTS.Add(-time.Hour),
			To:         ts2.Add(time.Hour),
		}
		got, err := store.GetMetricTrend(t.Context(), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend: %v", err)
		}

		// Find the target bucket (ts2 day).
		var target *BoxBucket
		for i := range got.BoxBuckets {
			if got.BoxBuckets[i].Bucket.After(baseTS) {
				target = &got.BoxBuckets[i]
				break
			}
		}
		if target == nil {
			t.Fatalf("target bucket not found in BoxBuckets (got %d buckets)", len(got.BoxBuckets))
		}

		if target.Q1 < target.WMin {
			t.Errorf("Q1 (%.4f) < WMin (%.4f): box plot quartiles computed over outlier values — violates box plot invariant", target.Q1, target.WMin)
		}
		if len(target.Outliers) == 0 {
			t.Errorf("expected outliers in target bucket (value=200 should be classified as outlier)")
		}
	})

	t.Run("TestGetMetricTrend_NoOutliersInNarrowRange", func(t *testing.T) {
		truncate(t)
		store := NewStore(pool, nil)

		for i := 0; i < 10; i++ {
			runID := fmt.Sprintf("narrow-run-%d", i)
			sid := trendInsertSummary(t, pool, runID, baseTS)
			rid := trendInsertResult(t, pool, sid, "latency_check")
			hostname := fmt.Sprintf("node-%03d", i)
			value := 1.0 + float64(i)*0.06
			trendInsertMetric(t, pool, sid, rid, ptr(hostname), "latency", ptr(value), "us")
		}

		opts := MetricTrendOptions{
			TestName:   "latency_check",
			MetricName: "latency",
			From:       baseTS.Add(-time.Hour),
			To:         baseTS.Add(time.Hour),
		}
		got, err := store.GetMetricTrend(t.Context(), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend: %v", err)
		}

		if got.Stats.Count != 10 {
			t.Fatalf("Count = %d, want 10", got.Stats.Count)
		}

		if got.Stats.OutlierCount != 0 {
			t.Errorf("OutlierCount = %d, want 0 (all values within 2 sigma)", got.Stats.OutlierCount)
		}
		for _, p := range got.ScatterPoints {
			if p.IsOutlier {
				t.Errorf("scatter point value=%.4f should not be an outlier", p.Value)
			}
		}
	})
}

func TestTrendBucketUnit(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{1 * time.Hour, "day"},
		{24 * time.Hour, "day"},
		{14 * 24 * time.Hour, "day"},
		{15 * 24 * time.Hour, "week"},
		{30 * 24 * time.Hour, "week"},
		{90 * 24 * time.Hour, "week"},
	}
	for _, tc := range cases {
		t.Run(tc.d.String(), func(t *testing.T) {
			got := trendBucketUnit(tc.d)
			if got != tc.want {
				t.Errorf("trendBucketUnit(%v) = %q, want %q", tc.d, got, tc.want)
			}
		})
	}
}

// TestGetMetricTrend_ConfigFilterANDs proves the hw/sw config trend filter uses
// AND semantics: a run must carry BOTH selected config tags to match. Selecting
// hardware alone matches any run with that hardware regardless of software.
func TestGetMetricTrend_ConfigFilterANDs(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewStore(pool, nil)

	seed := func(runID, hw, sw string, value float64) {
		trendInsertRun(t, pool, runID)
		sid := trendInsertSummary(t, pool, runID, baseTS)
		rid := trendInsertResult(t, pool, sid, "healthcheck")
		host := runID + "-node"
		trendInsertMetric(t, pool, sid, rid, &host, "bandwidth", &value, "GB/s")
		trendInsertTag(t, pool, runID, "hw_config:"+hw)
		trendInsertTag(t, pool, runID, "sw_config:"+sw)
	}
	// A carries both gb200+cuda-12.6; B shares only the hardware; C shares only the software.
	seed("cfgand-a", "gb200", "cuda-12.6", 10.0)
	seed("cfgand-b", "gb200", "cuda-12.4", 20.0)
	seed("cfgand-c", "gb300", "cuda-12.6", 30.0)

	base := MetricTrendOptions{
		TestName:   "healthcheck",
		MetricName: "bandwidth",
		From:       baseTS.Add(-time.Hour),
		To:         baseTS.Add(time.Hour),
	}

	t.Run("BothConfigsAND", func(t *testing.T) {
		opts := base
		opts.HardwareConfig = "gb200"
		opts.SoftwareConfig = "cuda-12.6"
		got, err := store.GetMetricTrend(t.Context(), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend: %v", err)
		}
		if len(got.ScatterPoints) != 1 {
			t.Fatalf("points = %d, want 1 (only run A carries both tags): %+v", len(got.ScatterPoints), got.ScatterPoints)
		}
		if got.ScatterPoints[0].RunID == nil || *got.ScatterPoints[0].RunID != "cfgand-a" {
			t.Errorf("run_id = %v, want cfgand-a", got.ScatterPoints[0].RunID)
		}
	})

	t.Run("HardwareOnlyMatchesAllSoftware", func(t *testing.T) {
		opts := base
		opts.HardwareConfig = "gb200"
		got, err := store.GetMetricTrend(t.Context(), opts)
		if err != nil {
			t.Fatalf("GetMetricTrend: %v", err)
		}
		if len(got.ScatterPoints) != 2 {
			t.Fatalf("points = %d, want 2 (runs A and B share gb200): %+v", len(got.ScatterPoints), got.ScatterPoints)
		}
	})
}
