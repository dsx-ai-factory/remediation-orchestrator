// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func TestComputeControlLimits(t *testing.T) {
	cases := []struct {
		name             string
		mean, stddev, k  float64
		wantMin, wantMax float64
	}{
		{"zero_mean_unit_stddev", 0.0, 1.0, 3.0, -3.0, 3.0},
		{"positive_mean", 10.0, 2.0, 3.0, 4.0, 16.0},
		{"negative_mean", -5.0, 1.0, 3.0, -8.0, -2.0},
		{"zero_stddev_collapses_to_mean", 5.0, 0.0, 3.0, 5.0, 5.0},
		{"k_one_sigma", 100.0, 10.0, 1.0, 90.0, 110.0},
		{"large_stddev", 50.0, 25.0, 3.0, -25.0, 125.0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotMin, gotMax := computeControlLimits(tc.mean, tc.stddev, tc.k)
			if gotMin != tc.wantMin || gotMax != tc.wantMax {
				t.Errorf("computeControlLimits(%v, %v, %v): got (%v, %v), want (%v, %v)",
					tc.mean, tc.stddev, tc.k, gotMin, gotMax, tc.wantMin, tc.wantMax)
			}
		})
	}
}

func TestThresholdGenerator(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewStore(pool, nil)
	gen := NewThresholdGenerator(store, 3)
	ctx := t.Context()

	truncate := func(t *testing.T) {
		t.Helper()
		_, err := pool.Exec(ctx, `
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

	baseTS := time.Date(2026, 5, 22, 12, 0, 0, 0, time.UTC)

	seedBusbw := func(t *testing.T, values []float64) {
		t.Helper()
		for i, v := range values {
			runID := fmt.Sprintf("g-%d", i)
			sid := thresholdInsertSummary(t, pool, runID, baseTS)
			rid := thresholdInsertResult(t, pool, sid, "nccl_allreduce")
			val := v
			thresholdInsertMetric(t, pool, sid, rid, "busbw", &val, "GB/s")
		}
	}

	expiresAt := time.Date(2026, 6, 22, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name        string
		seed        []float64
		generatedBy string
		expiresAt   *time.Time
		wantCount   int
		verify      func(t *testing.T, pool *pgxpool.Pool, ctx context.Context)
	}{
		{
			name:        "EmptyAggregates",
			seed:        nil,
			generatedBy: "test",
			wantCount:   0,
			verify: func(t *testing.T, pool *pgxpool.Pool, ctx context.Context) {
				var c int
				if err := pool.QueryRow(ctx,
					`SELECT COUNT(*) FROM screentest_dynamic_thresholds`).Scan(&c); err != nil {
					t.Fatalf("count: %v", err)
				}
				if c != 0 {
					t.Fatalf("expected 0 thresholds in DB, got %d", c)
				}
			},
		},
		{
			name:        "GeneratesGlobalThreshold",
			seed:        []float64{1, 2, 3, 4},
			generatedBy: "test",
			wantCount:   1,
			verify: func(t *testing.T, pool *pgxpool.Pool, ctx context.Context) {
				var min, max float64
				var mean, stddev *float64
				err := pool.QueryRow(ctx, `
					SELECT threshold_min, threshold_max, sample_mean, sample_stddev
					FROM screentest_dynamic_thresholds
					WHERE active = TRUE AND test_name = 'nccl_allreduce' AND metric_name = 'busbw'
					  AND hardware_config IS NULL AND software_config IS NULL
				`).Scan(&min, &max, &mean, &stddev)
				if err != nil {
					t.Fatalf("select threshold: %v", err)
				}
				if mean == nil || *mean < 2.4 || *mean > 2.6 {
					t.Errorf("mean ~ 2.5 expected, got %v", mean)
				}
				if min > -1.0 || max < 5.0 {
					t.Errorf("UCL/LCL outside expected range: min=%v, max=%v", min, max)
				}
			},
		},
		{
			name:        "BelowMinSamplesProducesNothing",
			seed:        []float64{1, 2}, // 2 samples, minSamples=3
			generatedBy: "test",
			wantCount:   0,
		},
		{
			name:        "CreatedByPropagated",
			seed:        []float64{1, 2, 3, 4},
			generatedBy: "system:scheduled",
			wantCount:   1,
			verify: func(t *testing.T, pool *pgxpool.Pool, ctx context.Context) {
				var createdBy string
				err := pool.QueryRow(ctx,
					`SELECT created_by FROM screentest_dynamic_thresholds WHERE active = TRUE`).Scan(&createdBy)
				if err != nil {
					t.Fatalf("read created_by: %v", err)
				}
				if createdBy != "system:scheduled" {
					t.Errorf("created_by: got %q, want %q", createdBy, "system:scheduled")
				}
			},
		},
		{
			name:        "UnitPropagated",
			seed:        []float64{1, 2, 3, 4},
			generatedBy: "test",
			wantCount:   1,
			verify: func(t *testing.T, pool *pgxpool.Pool, ctx context.Context) {
				var unit *string
				err := pool.QueryRow(ctx,
					`SELECT unit FROM screentest_dynamic_thresholds WHERE active = TRUE`).Scan(&unit)
				if err != nil {
					t.Fatalf("read unit: %v", err)
				}
				if unit == nil || *unit != "GB/s" {
					t.Errorf("unit: got %v, want %q", unit, "GB/s")
				}
			},
		},
		{
			name:        "ExpiresAtPropagated",
			seed:        []float64{1, 2, 3, 4},
			generatedBy: "test",
			expiresAt:   &expiresAt,
			wantCount:   1,
			verify: func(t *testing.T, pool *pgxpool.Pool, ctx context.Context) {
				var got *time.Time
				err := pool.QueryRow(ctx,
					`SELECT expires_at FROM screentest_dynamic_thresholds WHERE active = TRUE`).Scan(&got)
				if err != nil {
					t.Fatalf("read expires_at: %v", err)
				}
				if got == nil || !got.Equal(expiresAt) {
					t.Errorf("expires_at: got %v, want %v", got, expiresAt)
				}
			},
		},
		{
			name:        "ExpiresAtNilStoresNull",
			seed:        []float64{1, 2, 3, 4},
			generatedBy: "test",
			expiresAt:   nil,
			wantCount:   1,
			verify: func(t *testing.T, pool *pgxpool.Pool, ctx context.Context) {
				var got *time.Time
				err := pool.QueryRow(ctx,
					`SELECT expires_at FROM screentest_dynamic_thresholds WHERE active = TRUE`).Scan(&got)
				if err != nil {
					t.Fatalf("read expires_at: %v", err)
				}
				if got != nil {
					t.Errorf("expires_at: got %v, want nil", got)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			if len(tc.seed) > 0 {
				seedBusbw(t, tc.seed)
			}
			n, err := gen.Generate(ctx, tc.generatedBy, tc.expiresAt)
			if err != nil {
				t.Fatalf("Generate: %v", err)
			}
			if n != tc.wantCount {
				t.Fatalf("count: got %d, want %d", n, tc.wantCount)
			}
			if tc.verify != nil {
				tc.verify(t, pool, ctx)
			}
		})
	}

	// IdempotentNoChange exercises two consecutive Generate calls; doesn't
	// fit the single-call table shape above.
	t.Run("IdempotentNoChange", func(t *testing.T) {
		truncate(t)
		seedBusbw(t, []float64{1, 2, 3, 4})
		if _, err := gen.Generate(ctx, "test", nil); err != nil {
			t.Fatalf("Generate (first): %v", err)
		}
		var firstID int64
		if err := pool.QueryRow(ctx,
			`SELECT id FROM screentest_dynamic_thresholds WHERE active = TRUE`).Scan(&firstID); err != nil {
			t.Fatalf("read first id: %v", err)
		}
		if _, err := gen.Generate(ctx, "test", nil); err != nil {
			t.Fatalf("Generate (second): %v", err)
		}
		var active, inactive int
		err := pool.QueryRow(ctx, `
			SELECT
				COUNT(*) FILTER (WHERE active = TRUE),
				COUNT(*) FILTER (WHERE active = FALSE)
			FROM screentest_dynamic_thresholds
		`).Scan(&active, &inactive)
		if err != nil {
			t.Fatalf("count: %v", err)
		}
		if active != 1 || inactive != 0 {
			t.Fatalf("expected 1 active + 0 inactive (idempotent), got %d/%d", active, inactive)
		}
		var stillID int64
		if err := pool.QueryRow(ctx,
			`SELECT id FROM screentest_dynamic_thresholds WHERE active = TRUE`).Scan(&stillID); err != nil {
			t.Fatalf("read still id: %v", err)
		}
		if stillID != firstID {
			t.Errorf("active id changed across idempotent regenerate: %d -> %d", firstID, stillID)
		}
	})
}
