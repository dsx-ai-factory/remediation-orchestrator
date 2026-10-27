// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestGetOutliers(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewStore(pool, nil)

	// Outlier query filters by NOW() - INTERVAL '@lookback_days days', so
	// seed timestamps must be relative to wall-clock NOW(). Using a fixed
	// time.Date(...) like sibling tests would fall outside the 365-day
	// window once the calendar moves past that date. -12h is enough offset
	// to keep timestamps in the past while well inside the widest lookback.
	baseTS := time.Now().UTC().Add(-12 * time.Hour)

	truncate := func(t *testing.T) {
		t.Helper()
		_, err := pool.Exec(t.Context(), `
			TRUNCATE screentest_dynamic_thresholds,
			         screentest_run_tag, screentest_tags,
			         screentest_run_result_metrics, screentest_run_results_nodes,
			         screentest_run_results, screentest_run_summaries,
			         screentest_node_group_runs, screentest_phase_runs,
			         screentest_runs
			RESTART IDENTITY CASCADE
		`)
		if err != nil {
			t.Fatalf("truncate: %v", err)
		}
	}

	// Read-path scoping: tenant A's threshold AND its breaching observation are
	// both seeded under A. A GetOutliers call as tenant B must see nothing —
	// neither the threshold (active_thresholds CTE) nor the observation
	// (observations CTE). Fails if either CTE's tenant predicate is
	// removed. The observation graph is seeded under A's tenant_uuid on purpose
	// so it also exercises the observations-CTE scoping, not just the threshold.
	t.Run("TenantIsolation", func(t *testing.T) {
		truncate(t)
		tenantA, tenantB := uuid.New(), uuid.New()
		ctxA := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantA.String())
		ctxB := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantB.String())

		lo, hi := -1.0, 5.0
		mean, stddev := 2.0, 1.0
		count := 100
		if err := store.SetActiveThresholds(ctxA, []*DynamicThreshold{{
			TestName: "nccl_allreduce", MetricName: "busbw",
			ThresholdMin: &lo, ThresholdMax: &hi,
			SampleCount: &count, SampleMean: &mean, SampleStdDev: &stddev,
			Active: true, GeneratedAt: baseTS, CreatedBy: "test",
		}}); err != nil {
			t.Fatalf("SetActiveThresholds(A): %v", err)
		}

		// Seed a breaching observation (7.5 > hi=5.0) under tenant A's tenant_uuid.
		out := 7.5
		var sid, rid int64
		if err := pool.QueryRow(context.Background(), `
			INSERT INTO screentest_run_summaries
			  (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
			VALUES (@tenant_uuid, 'run-iso', @ts, '1.0.1', 'SNST', 's3://x', TRUE)
			RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenantA, "ts": baseTS}).Scan(&sid); err != nil {
			t.Fatalf("seed summary(A): %v", err)
		}
		if err := pool.QueryRow(context.Background(), `
			INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
			VALUES (@tenant_uuid, @sid, 'nccl_allreduce', '', 'PASSED') RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenantA, "sid": sid}).Scan(&rid); err != nil {
			t.Fatalf("seed result(A): %v", err)
		}
		if _, err := pool.Exec(context.Background(), `
			INSERT INTO screentest_run_result_metrics
			  (tenant_uuid, summary_id, result_id, hostname, metric_name, value_text, value_numeric, value_type, unit)
			VALUES (@tenant_uuid, @sid, @rid, NULL, 'busbw', '', @vn, 'number', 'GB/s')`,
			pgx.NamedArgs{"tenant_uuid": tenantA, "sid": sid, "rid": rid, "vn": &out}); err != nil {
			t.Fatalf("seed metric(A): %v", err)
		}

		gotB, _, err := store.GetOutliers(ctxB, 365)
		if err != nil {
			t.Fatalf("GetOutliers(B): %v", err)
		}
		if len(gotB) != 0 {
			t.Errorf("tenant B saw %d outliers, want 0 (A's threshold+observation must not apply to B)", len(gotB))
		}
		gotA, _, err := store.GetOutliers(ctxA, 365)
		if err != nil {
			t.Fatalf("GetOutliers(A): %v", err)
		}
		if len(gotA) == 0 {
			t.Error("tenant A saw 0 outliers, want >=1 (its own threshold+observation should apply)")
		}
	})

	t.Run("Empty", func(t *testing.T) {
		truncate(t)
		got, trunc, err := store.GetOutliers(t.Context(), 90)
		if err != nil {
			t.Fatalf("GetOutliers: %v", err)
		}
		if got == nil {
			t.Fatalf("expected non-nil empty slice, got nil — would serialize as JSON null")
		}
		if len(got) != 0 {
			t.Fatalf("expected empty slice with no thresholds, got %d outliers", len(got))
		}
		if trunc {
			t.Errorf("expected truncated=false on empty result")
		}
	})

	t.Run("RejectsZeroLookback", func(t *testing.T) {
		truncate(t)
		for _, lookback := range []int{0, -1, -365} {
			_, _, err := store.GetOutliers(t.Context(), lookback)
			if err == nil {
				t.Errorf("GetOutliers(%d): expected error, got nil", lookback)
				continue
			}
			if !errors.Is(err, ErrInvalidInput) {
				t.Errorf("GetOutliers(%d): expected ErrInvalidInput, got %v", lookback, err)
			}
		}
	})

	t.Run("GlobalThreshold", func(t *testing.T) {
		truncate(t)

		lo, hi := -1.0, 5.0
		mean, stddev := 2.0, 1.0
		count := 100
		thresh := &DynamicThreshold{
			TestName:     "nccl_allreduce",
			MetricName:   "busbw",
			ThresholdMin: &lo,
			ThresholdMax: &hi,
			SampleCount:  &count,
			SampleMean:   &mean,
			SampleStdDev: &stddev,
			Active:       true,
			GeneratedAt:  baseTS,
			CreatedBy:    "test",
		}
		if err := store.SetActiveThresholds(t.Context(), []*DynamicThreshold{thresh}); err != nil {
			t.Fatalf("SetActiveThresholds: %v", err)
		}

		in, hiOut, loOut := 3.0, 7.5, -3.0
		sid0 := thresholdInsertSummary(t, pool, "run-in", baseTS.Add(0*time.Hour))
		rid0 := thresholdInsertResult(t, pool, sid0, "nccl_allreduce")
		thresholdInsertMetric(t, pool, sid0, rid0, "busbw", &in, "GB/s")
		sid1 := thresholdInsertSummary(t, pool, "run-hi", baseTS.Add(1*time.Hour))
		rid1 := thresholdInsertResult(t, pool, sid1, "nccl_allreduce")
		thresholdInsertMetric(t, pool, sid1, rid1, "busbw", &hiOut, "GB/s")
		sid2 := thresholdInsertSummary(t, pool, "run-lo", baseTS.Add(2*time.Hour))
		rid2 := thresholdInsertResult(t, pool, sid2, "nccl_allreduce")
		thresholdInsertMetric(t, pool, sid2, rid2, "busbw", &loOut, "GB/s")

		got, trunc, err := store.GetOutliers(t.Context(), 365)
		if err != nil {
			t.Fatalf("GetOutliers: %v", err)
		}
		if trunc {
			t.Errorf("expected truncated=false with 2 outliers under the cap")
		}
		if len(got) != 2 {
			t.Fatalf("expected 2 outliers, got %d: %+v", len(got), got)
		}
		if got[0].RunID != "run-lo" {
			t.Errorf("expected run-lo first (most recent), got %s", got[0].RunID)
		}
		if got[1].RunID != "run-hi" {
			t.Errorf("expected run-hi second, got %s", got[1].RunID)
		}
		if got[0].Value != loOut {
			t.Errorf("got[0].Value: got %v, want %v", got[0].Value, loOut)
		}
		if got[0].ThresholdMin == nil || *got[0].ThresholdMin != lo {
			t.Errorf("ThresholdMin: got %v, want %v", got[0].ThresholdMin, lo)
		}
		if got[0].Unit == nil || *got[0].Unit != "GB/s" {
			t.Errorf("Unit: got %v, want GB/s", got[0].Unit)
		}
	})

	t.Run("PerConfigPrecedence", func(t *testing.T) {
		truncate(t)

		gLo, gHi := -10.0, 10.0
		pLo, pHi := 4.0, 6.0
		mean, stddev := 5.0, 1.0
		count := 100
		hw, sw := "H100", "CUDA12"

		thresholds := []*DynamicThreshold{{
			TestName:     "nccl_allreduce",
			MetricName:   "busbw",
			ThresholdMin: &gLo,
			ThresholdMax: &gHi,
			SampleCount:  &count,
			SampleMean:   &mean,
			SampleStdDev: &stddev,
			Active:       true,
			GeneratedAt:  baseTS,
			CreatedBy:    "test",
		}, {
			TestName:       "nccl_allreduce",
			MetricName:     "busbw",
			HardwareConfig: &hw,
			SoftwareConfig: &sw,
			ThresholdMin:   &pLo,
			ThresholdMax:   &pHi,
			SampleCount:    &count,
			SampleMean:     &mean,
			SampleStdDev:   &stddev,
			Active:         true,
			GeneratedAt:    baseTS,
			CreatedBy:      "test",
		}}
		if err := store.SetActiveThresholds(t.Context(), thresholds); err != nil {
			t.Fatalf("SetActiveThresholds: %v", err)
		}

		// Tag inserts must complete before GetOutliers; runTagsCTE reads
		// at query time and there's no caching layer. If the helpers ever
		// batch or go async, this ordering becomes a real race.
		sid := thresholdInsertBridgedSummary(t, pool, "parent-1", "child-1", baseTS)
		thresholdInsertTag(t, pool, "parent-1", "hw_config:H100")
		thresholdInsertTag(t, pool, "parent-1", "sw_config:CUDA12")
		rid := thresholdInsertResult(t, pool, sid, "nccl_allreduce")
		val := 3.0
		thresholdInsertMetric(t, pool, sid, rid, "busbw", &val, "GB/s")

		got, _, err := store.GetOutliers(t.Context(), 365)
		if err != nil {
			t.Fatalf("GetOutliers: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 outlier (per-config narrow wins), got %d: %+v", len(got), got)
		}
		if got[0].HardwareConfig == nil || *got[0].HardwareConfig != "H100" {
			t.Errorf("HardwareConfig: got %v, want H100", got[0].HardwareConfig)
		}
		if got[0].ThresholdMin == nil || *got[0].ThresholdMin != pLo {
			t.Errorf("ThresholdMin: got %v, want %v (per-config narrow bound)", got[0].ThresholdMin, pLo)
		}
		if got[0].ThresholdMax == nil || *got[0].ThresholdMax != pHi {
			t.Errorf("ThresholdMax: got %v, want %v (per-config narrow bound)", got[0].ThresholdMax, pHi)
		}
	})

	t.Run("AsymmetricTagsFallBackToGlobal", func(t *testing.T) {
		truncate(t)

		gLo, gHi := 4.0, 6.0
		pLo, pHi := 0.0, 100.0
		mean, stddev := 5.0, 1.0
		count := 100
		hw, sw := "H100", "CUDA12"

		thresholds := []*DynamicThreshold{{
			TestName:     "nccl_allreduce",
			MetricName:   "busbw",
			ThresholdMin: &gLo,
			ThresholdMax: &gHi,
			SampleCount:  &count,
			SampleMean:   &mean,
			SampleStdDev: &stddev,
			Active:       true,
			GeneratedAt:  baseTS,
			CreatedBy:    "test",
		}, {
			TestName:       "nccl_allreduce",
			MetricName:     "busbw",
			HardwareConfig: &hw,
			SoftwareConfig: &sw,
			ThresholdMin:   &pLo,
			ThresholdMax:   &pHi,
			SampleCount:    &count,
			SampleMean:     &mean,
			SampleStdDev:   &stddev,
			Active:         true,
			GeneratedAt:    baseTS,
			CreatedBy:      "test",
		}}
		if err := store.SetActiveThresholds(t.Context(), thresholds); err != nil {
			t.Fatalf("SetActiveThresholds: %v", err)
		}

		sid := thresholdInsertBridgedSummary(t, pool, "asym-parent", "asym-child", baseTS)
		thresholdInsertTag(t, pool, "asym-parent", "hw_config:H100")
		rid := thresholdInsertResult(t, pool, sid, "nccl_allreduce")
		val := 8.0
		thresholdInsertMetric(t, pool, sid, rid, "busbw", &val, "GB/s")

		got, _, err := store.GetOutliers(t.Context(), 365)
		if err != nil {
			t.Fatalf("GetOutliers: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 outlier (asymmetric tags → global bound applies), got %d", len(got))
		}
		if got[0].ThresholdMax == nil || *got[0].ThresholdMax != gHi {
			t.Errorf("ThresholdMax: got %v, want %v (global, since per-config requires both tags)", got[0].ThresholdMax, gHi)
		}
		if got[0].HardwareConfig != nil {
			t.Errorf("HardwareConfig: got %v, want nil (global fallback)", got[0].HardwareConfig)
		}
	})

	t.Run("Truncated", func(t *testing.T) {
		truncate(t)

		lo, hi := -1.0, 5.0
		mean, stddev := 2.0, 1.0
		count := 100
		thresh := &DynamicThreshold{
			TestName:     "nccl_allreduce",
			MetricName:   "busbw",
			ThresholdMin: &lo,
			ThresholdMax: &hi,
			SampleCount:  &count,
			SampleMean:   &mean,
			SampleStdDev: &stddev,
			Active:       true,
			GeneratedAt:  baseTS,
			CreatedBy:    "test",
		}
		if err := store.SetActiveThresholds(t.Context(), []*DynamicThreshold{thresh}); err != nil {
			t.Fatalf("SetActiveThresholds: %v", err)
		}

		out := 99.0
		for i := 0; i < 4; i++ {
			runID := "trunc-" + string(rune('a'+i))
			sid := thresholdInsertSummary(t, pool, runID, baseTS.Add(time.Duration(i)*time.Hour))
			rid := thresholdInsertResult(t, pool, sid, "nccl_allreduce")
			thresholdInsertMetric(t, pool, sid, rid, "busbw", &out, "GB/s")
		}

		got, trunc, err := store.getOutliers(t.Context(), 365, 3)
		if err != nil {
			t.Fatalf("getOutliers (over cap): %v", err)
		}
		if !trunc {
			t.Errorf("expected truncated=true with 4 outliers under cap=3")
		}
		if len(got) != 3 {
			t.Fatalf("expected exactly cap rows, got %d", len(got))
		}

		// Drop the most recent metric so exactly cap rows remain.
		// Postgres has no DELETE...LIMIT, so address by id.
		if _, err = pool.Exec(t.Context(), `
			DELETE FROM screentest_run_result_metrics
			WHERE id = (SELECT id FROM screentest_run_result_metrics ORDER BY id DESC LIMIT 1)
		`); err != nil {
			t.Fatalf("delete one metric: %v", err)
		}

		got, trunc, err = store.getOutliers(t.Context(), 365, 3)
		if err != nil {
			t.Fatalf("getOutliers (exact cap): %v", err)
		}
		if trunc {
			t.Errorf("expected truncated=false with exactly cap outliers, got true")
		}
		if len(got) != 3 {
			t.Fatalf("expected 3 rows at cap, got %d", len(got))
		}
	})
}
