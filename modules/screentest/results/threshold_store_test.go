// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestDynamicThresholdValidate(t *testing.T) {
	now := time.Now()
	min := 1.0
	max := 2.0

	tests := []struct {
		name    string
		t       DynamicThreshold
		wantErr string
	}{
		{
			name: "valid global threshold (no hw/sw)",
			t: DynamicThreshold{
				TestName: "nccl_allreduce", MetricName: "busbw",
				ThresholdMin: &min, ThresholdMax: &max,
				CreatedBy: "test", GeneratedAt: now,
			},
		},
		{
			name: "valid per-config threshold",
			t: DynamicThreshold{
				TestName: "nccl_allreduce", MetricName: "busbw",
				HardwareConfig: ptr("h100-8gpu"), SoftwareConfig: ptr("cuda-12.4"),
				ThresholdMin: &min, ThresholdMax: &max,
				CreatedBy: "test", GeneratedAt: now,
			},
		},
		{
			name: "valid with only ThresholdMin",
			t: DynamicThreshold{
				TestName: "x", MetricName: "y",
				ThresholdMin: &min,
				CreatedBy:    "test", GeneratedAt: now,
			},
		},
		{
			name: "missing TestName",
			t: DynamicThreshold{
				MetricName: "busbw", ThresholdMin: &min,
				CreatedBy: "test", GeneratedAt: now,
			},
			wantErr: "TestName",
		},
		{
			name: "missing MetricName",
			t: DynamicThreshold{
				TestName: "nccl", ThresholdMin: &min,
				CreatedBy: "test", GeneratedAt: now,
			},
			wantErr: "MetricName",
		},
		{
			name: "both ThresholdMin and ThresholdMax nil",
			t: DynamicThreshold{
				TestName: "x", MetricName: "y",
				CreatedBy: "test", GeneratedAt: now,
			},
			wantErr: "ThresholdMin",
		},
		{
			name: "only HardwareConfig set",
			t: DynamicThreshold{
				TestName: "x", MetricName: "y",
				HardwareConfig: ptr("h100-8gpu"),
				ThresholdMin:   &min,
				CreatedBy:      "test", GeneratedAt: now,
			},
			wantErr: "HardwareConfig",
		},
		{
			name: "only SoftwareConfig set",
			t: DynamicThreshold{
				TestName: "x", MetricName: "y",
				SoftwareConfig: ptr("cuda-12.4"),
				ThresholdMin:   &min,
				CreatedBy:      "test", GeneratedAt: now,
			},
			wantErr: "HardwareConfig",
		},
		{
			name: "missing CreatedBy",
			t: DynamicThreshold{
				TestName: "x", MetricName: "y", ThresholdMin: &min,
				GeneratedAt: now,
			},
			wantErr: "CreatedBy",
		},
		{
			name: "zero GeneratedAt",
			t: DynamicThreshold{
				TestName: "x", MetricName: "y", ThresholdMin: &min,
				CreatedBy: "test",
			},
			wantErr: "GeneratedAt",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.t.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}

// thresholdInsertParentRun inserts a screentest_runs row with the given run_id
// (the parent orchestration's Temporal RunID). Idempotent.
func thresholdInsertParentRun(t *testing.T, pool *pgxpool.Pool, parentRunID string) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, @wf, @run_id, 'unit-test', 'fn', '{}'::jsonb, 1)
		ON CONFLICT DO NOTHING
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "wf": "wf-" + parentRunID, "run_id": parentRunID})
	if err != nil {
		t.Fatalf("thresholdInsertParentRun: %v", err)
	}
}

// thresholdInsertSummary inserts a flat (no orchestrator bridge) summary —
// parent run row + summary row sharing the same run_id. Use this for tests
// that don't exercise the per-config aggregate path; the run_bridge LEFT JOIN
// returns NULL so these summaries contribute only to the global rollup.
func thresholdInsertSummary(t *testing.T, pool *pgxpool.Pool, runID string, ts time.Time) int64 {
	t.Helper()
	thresholdInsertParentRun(t, pool, runID)
	var sid int64
	err := pool.QueryRow(context.Background(), `
		INSERT INTO screentest_run_summaries (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed, total_tests, passed_tests, failed_tests, skipped_tests)
		VALUES (@tenant_uuid, @run_id, @ts, '1.0.1', 'SNST', 's3://x', TRUE, 1, 1, 0, 0)
		RETURNING id
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": runID, "ts": ts}).Scan(&sid)
	if err != nil {
		t.Fatalf("thresholdInsertSummary: %v", err)
	}
	return sid
}

// thresholdInsertBridgedSummary inserts the full orchestrator-flow shape: parent
// screentest_runs row, screentest_phase_runs and screentest_node_group_runs rows
// that bridge child to parent, and a screentest_run_summaries row keyed by the
// child workflow's run_id. Returns the new summary id.
func thresholdInsertBridgedSummary(t *testing.T, pool *pgxpool.Pool, parentRunID, childRunID string, ts time.Time) int64 {
	t.Helper()
	thresholdInsertParentRun(t, pool, parentRunID)
	ctx := context.Background()

	var phaseRunID int64
	err := pool.QueryRow(ctx, `
		INSERT INTO screentest_phase_runs (tenant_uuid, screentest_run_id, workflow_id, phase_number)
		VALUES (@tenant_uuid, @parent, @wf, 1)
		RETURNING id
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "parent": parentRunID, "wf": "phase-wf-" + parentRunID}).Scan(&phaseRunID)
	if err != nil {
		t.Fatalf("thresholdInsertBridgedSummary phase_run: %v", err)
	}

	_, err = pool.Exec(ctx, `
		INSERT INTO screentest_node_group_runs (tenant_uuid, phase_run_id, workflow_id, run_id)
		VALUES (@tenant_uuid, @prid, @wf, @child)
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "prid": phaseRunID, "wf": "child-wf-" + childRunID, "child": childRunID})
	if err != nil {
		t.Fatalf("thresholdInsertBridgedSummary node_group_run: %v", err)
	}

	var sid int64
	err = pool.QueryRow(ctx, `
		INSERT INTO screentest_run_summaries (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed, total_tests, passed_tests, failed_tests, skipped_tests)
		VALUES (@tenant_uuid, @run_id, @ts, '1.0.1', 'SNST', 's3://x', TRUE, 1, 1, 0, 0)
		RETURNING id
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": childRunID, "ts": ts}).Scan(&sid)
	if err != nil {
		t.Fatalf("thresholdInsertBridgedSummary summary: %v", err)
	}
	return sid
}

func thresholdInsertResult(t *testing.T, pool *pgxpool.Pool, summaryID int64, testName string) int64 {
	t.Helper()
	var rid int64
	err := pool.QueryRow(context.Background(), `
		INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
		VALUES (@tenant_uuid, @sid, @tn, '', 'PASSED') RETURNING id
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "sid": summaryID, "tn": testName}).Scan(&rid)
	if err != nil {
		t.Fatalf("thresholdInsertResult: %v", err)
	}
	return rid
}

func thresholdInsertMetric(t *testing.T, pool *pgxpool.Pool, summaryID, resultID int64, metricName string, value *float64, unit string) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO screentest_run_result_metrics
		(tenant_uuid, summary_id, result_id, hostname, metric_name, value_text, value_numeric, value_type, unit)
		VALUES (@tenant_uuid, @sid, @rid, NULL, @mn, '', @vn, 'number', @unit)
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "sid": summaryID, "rid": resultID, "mn": metricName, "vn": value, "unit": unit})
	if err != nil {
		t.Fatalf("thresholdInsertMetric: %v", err)
	}
}

// thresholdInsertTag attaches a tag to a parent run_id (matching the production
// flow where tags link to screentest_runs.run_id, never to summary.run_id).
func thresholdInsertTag(t *testing.T, pool *pgxpool.Pool, parentRunID, tagValue string) {
	t.Helper()
	ctx := context.Background()
	var tagID int64
	err := pool.QueryRow(ctx, `
		INSERT INTO screentest_tags (tenant_uuid, value) VALUES (@tenant_uuid, @v)
		ON CONFLICT (tenant_uuid, value) DO UPDATE SET value = EXCLUDED.value
		RETURNING id
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "v": tagValue}).Scan(&tagID)
	if err != nil {
		t.Fatalf("thresholdInsertTag value: %v", err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO screentest_run_tag (tenant_uuid, run_id, tag_id) VALUES (@tenant_uuid, @r, @t)`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "r": parentRunID, "t": tagID})
	if err != nil {
		t.Fatalf("thresholdInsertTag assoc: %v", err)
	}
}

// TestStore consolidates the DB-backed store tests behind a single shared
// embedded-Postgres pool. Each subtest still owns its truncate closure for
// isolation; this saves two postgres spin-ups per `bazel test` on this file.
func TestStore(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewStore(pool, nil)

	t.Run("MetricAggregates", func(t *testing.T) { testMetricAggregates(t, pool, store) })
	t.Run("Thresholds", func(t *testing.T) { testThresholds(t, pool, store) })
	t.Run("Compare", func(t *testing.T) { testCompare(t, pool, store) })
	t.Run("TenantIsolation", func(t *testing.T) { testTenantIsolation(t, pool, store) })
	t.Run("ConfigPairsTenantIsolation", func(t *testing.T) { testConfigPairsTenantIsolation(t, pool, store) })
	t.Run("Lookup", func(t *testing.T) { testThresholdLookup(t, pool, store) })
}

// truncateThresholdsTable clears the thresholds table between subtests that
// share the TestStore pool.
func truncateThresholdsTable(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(t.Context(), `TRUNCATE screentest_dynamic_thresholds RESTART IDENTITY`)
	if err != nil {
		t.Fatalf("truncate thresholds: %v", err)
	}
}

func testThresholdLookup(t *testing.T, pool *pgxpool.Pool, store *Store) {
	truncateThresholds := func(t *testing.T) { truncateThresholdsTable(t, pool) }

	t.Run("RejectsEmptyIdentifiers", func(t *testing.T) {
		if _, err := store.GetThresholdForMetric(t.Context(), "", "busbw", "", ""); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("empty testName: got %v, want ErrInvalidInput", err)
		}
		if _, err := store.GetThresholdForMetric(t.Context(), "nccl", "", "", ""); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("empty metricName: got %v, want ErrInvalidInput", err)
		}
	})

	t.Run("NoThreshold", func(t *testing.T) {
		truncateThresholds(t)
		th, err := store.GetThresholdForMetric(t.Context(), "no_such_test", "no_such_metric", "", "")
		if !errors.Is(err, ErrThresholdNotFound) {
			t.Fatalf("got err %v, want ErrThresholdNotFound", err)
		}
		if th != nil {
			t.Errorf("got %+v, want nil", th)
		}
	})

	t.Run("GlobalAndPerConfigPreference", func(t *testing.T) {
		truncateThresholds(t)
		globalID := insertThresholdRow(t, pool, *validThreshold("lookup_test", "busbw", nil, nil))
		gb200ID := insertThresholdRow(t, pool, *validThreshold("lookup_test", "busbw", ptr("gb200"), ptr("cuda-13.0")))
		h100ID := insertThresholdRow(t, pool, *validThreshold("lookup_test", "busbw", ptr("h100"), ptr("cuda-12.4")))

		cases := []struct {
			name   string
			hw, sw string
			wantID int64
		}{
			{"NoConfigReturnsGlobal", "", "", globalID},
			{"MatchingConfigReturnsItsOwnRow", "gb200", "cuda-13.0", gb200ID},
			{"OtherConfigReturnsItsOwnRow", "h100", "cuda-12.4", h100ID},
			{"NonMatchingConfigFallsBackToGlobal", "gh200", "cuda-11.0", globalID},
			{"CrossedConfigFallsBackToGlobal", "gb200", "cuda-12.4", globalID},
			{"PartialConfigHwOnlyIsGlobalLookup", "gb200", "", globalID},
			{"PartialConfigSwOnlyIsGlobalLookup", "", "cuda-13.0", globalID},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				th, err := store.GetThresholdForMetric(t.Context(), "lookup_test", "busbw", tc.hw, tc.sw)
				if err != nil {
					t.Fatalf("GetThresholdForMetric: %v", err)
				}
				if th == nil || th.ID != tc.wantID {
					t.Fatalf("got %+v, want row %d", th, tc.wantID)
				}
			})
		}
	})

	t.Run("PopulatesAllFields", func(t *testing.T) {
		truncateThresholds(t)
		seed := validThreshold("field_test", "busbw", nil, nil)
		insertThresholdRow(t, pool, *seed)

		th, err := store.GetThresholdForMetric(t.Context(), "field_test", "busbw", "", "")
		if err != nil {
			t.Fatalf("GetThresholdForMetric: %v", err)
		}
		if th == nil {
			t.Fatal("got nil, want threshold")
		}
		if th.ThresholdMin == nil || *th.ThresholdMin != *seed.ThresholdMin {
			t.Errorf("ThresholdMin: got %v, want %v", th.ThresholdMin, *seed.ThresholdMin)
		}
		if th.ThresholdMax == nil || *th.ThresholdMax != *seed.ThresholdMax {
			t.Errorf("ThresholdMax: got %v, want %v", th.ThresholdMax, *seed.ThresholdMax)
		}
		if !ptrEq(th.Unit, seed.Unit) {
			t.Errorf("Unit: got %v, want %v", th.Unit, seed.Unit)
		}
		if th.SampleCount == nil || *th.SampleCount != *seed.SampleCount {
			t.Errorf("SampleCount: got %v, want %v", th.SampleCount, *seed.SampleCount)
		}
		if th.SampleMean == nil || *th.SampleMean != *seed.SampleMean {
			t.Errorf("SampleMean: got %v, want %v", th.SampleMean, *seed.SampleMean)
		}
		if th.SampleStdDev == nil || *th.SampleStdDev != *seed.SampleStdDev {
			t.Errorf("SampleStdDev: got %v, want %v", th.SampleStdDev, *seed.SampleStdDev)
		}
		if !th.GeneratedAt.Equal(seed.GeneratedAt) {
			t.Errorf("GeneratedAt: got %v, want %v", th.GeneratedAt, seed.GeneratedAt)
		}
		if !th.Active {
			t.Errorf("Active: got false, want true")
		}
	})

	t.Run("SkipsInactivePerConfig", func(t *testing.T) {
		truncateThresholds(t)
		globalID := insertThresholdRow(t, pool, *validThreshold("inactive_test", "busbw", nil, nil))
		stale := validThreshold("inactive_test", "busbw", ptr("gb200"), ptr("cuda-13.0"))
		stale.Active = false
		insertThresholdRow(t, pool, *stale)

		th, err := store.GetThresholdForMetric(t.Context(), "inactive_test", "busbw", "gb200", "cuda-13.0")
		if err != nil {
			t.Fatalf("GetThresholdForMetric: %v", err)
		}
		if th == nil || th.ID != globalID {
			t.Fatalf("got %+v, want global row %d (inactive per-config must be skipped)", th, globalID)
		}
	})

	t.Run("TenantScoped", func(t *testing.T) {
		truncateThresholds(t)
		ctxA := tenantcontext.WithTenantUUIDInContext(context.Background(), uuid.New().String())
		ctxB := tenantcontext.WithTenantUUIDInContext(context.Background(), uuid.New().String())

		thA := validThreshold("tenant_test", "busbw", nil, nil)
		minA := 111.0
		thA.ThresholdMin = &minA
		if err := store.SetActiveThresholds(ctxA, []*DynamicThreshold{thA}); err != nil {
			t.Fatalf("SetActiveThresholds(A): %v", err)
		}
		thB := validThreshold("tenant_test", "busbw", nil, nil)
		minB := 222.0
		thB.ThresholdMin = &minB
		if err := store.SetActiveThresholds(ctxB, []*DynamicThreshold{thB}); err != nil {
			t.Fatalf("SetActiveThresholds(B): %v", err)
		}

		gotA, err := store.GetThresholdForMetric(ctxA, "tenant_test", "busbw", "", "")
		if err != nil {
			t.Fatalf("GetThresholdForMetric(A): %v", err)
		}
		if gotA == nil || gotA.ThresholdMin == nil || *gotA.ThresholdMin != minA {
			t.Errorf("tenant A lookup: got %+v, want ThresholdMin %v", gotA, minA)
		}
		gotB, err := store.GetThresholdForMetric(ctxB, "tenant_test", "busbw", "", "")
		if err != nil {
			t.Fatalf("GetThresholdForMetric(B): %v", err)
		}
		if gotB == nil || gotB.ThresholdMin == nil || *gotB.ThresholdMin != minB {
			t.Errorf("tenant B lookup: got %+v, want ThresholdMin %v", gotB, minB)
		}
		// Default-tenant context must not see either tenant's row.
		gotDefault, err := store.GetThresholdForMetric(t.Context(), "tenant_test", "busbw", "", "")
		if !errors.Is(err, ErrThresholdNotFound) {
			t.Errorf("default tenant lookup: got (%+v, %v), want ErrThresholdNotFound", gotDefault, err)
		}
	})
}

func testMetricAggregates(t *testing.T, pool *pgxpool.Pool, store *Store) {
	baseTS := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	truncate := func(t *testing.T) {
		t.Helper()
		_, err := pool.Exec(t.Context(), `
			TRUNCATE screentest_run_tag, screentest_tags,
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

	t.Run("InvalidMinSamples", func(t *testing.T) {
		truncate(t)
		_, err := store.GetMetricAggregates(t.Context(), 0)
		if err == nil {
			t.Fatalf("expected error for minSamples=0, got nil")
		}
		if !errors.Is(err, ErrInvalidInput) {
			t.Errorf("expected ErrInvalidInput, got %v", err)
		}
	})

	t.Run("Empty", func(t *testing.T) {
		truncate(t)
		got, err := store.GetMetricAggregates(t.Context(), 3)
		if err != nil {
			t.Fatalf("GetMetricAggregates: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected 0 aggregates, got %d", len(got))
		}
	})

	t.Run("GlobalOnly", func(t *testing.T) {
		truncate(t)
		// 4 untagged runs (flat shape, no orchestrator bridge) — values 1,2,3,4
		for i, v := range []float64{1, 2, 3, 4} {
			runID := "g-" + string(rune('a'+i))
			sid := thresholdInsertSummary(t, pool, runID, baseTS)
			rid := thresholdInsertResult(t, pool, sid, "nccl_allreduce")
			val := v
			thresholdInsertMetric(t, pool, sid, rid, "busbw", &val, "GB/s")
		}
		got, err := store.GetMetricAggregates(t.Context(), 3)
		if err != nil {
			t.Fatalf("GetMetricAggregates: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 global aggregate, got %d", len(got))
		}
		a := got[0]
		if a.HardwareConfig != nil || a.SoftwareConfig != nil {
			t.Errorf("expected global aggregate (nil hw/sw), got hw=%v sw=%v", a.HardwareConfig, a.SoftwareConfig)
		}
		if a.SampleCount != 4 {
			t.Errorf("expected SampleCount=4, got %d", a.SampleCount)
		}
		if a.Mean < 2.4 || a.Mean > 2.6 {
			t.Errorf("expected Mean≈2.5, got %v", a.Mean)
		}
	})

	t.Run("PerConfig", func(t *testing.T) {
		truncate(t)
		// 4 orchestrator-flow runs: distinct parent and child run_ids, bridged
		// via screentest_phase_runs + screentest_node_group_runs. Tags attach
		// to the parent. Values 10,11,12,13.
		for i, v := range []float64{10, 11, 12, 13} {
			suffix := string(rune('a' + i))
			parentID := "pc-parent-" + suffix
			childID := "pc-child-" + suffix
			sid := thresholdInsertBridgedSummary(t, pool, parentID, childID, baseTS)
			rid := thresholdInsertResult(t, pool, sid, "nccl_allreduce")
			val := v
			thresholdInsertMetric(t, pool, sid, rid, "busbw", &val, "GB/s")
			thresholdInsertTag(t, pool, parentID, "hw_config:h100-8gpu")
			thresholdInsertTag(t, pool, parentID, "sw_config:cuda-12.4")
		}
		got, err := store.GetMetricAggregates(t.Context(), 3)
		if err != nil {
			t.Fatalf("GetMetricAggregates: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("expected 2 aggregates (1 global + 1 per-config), got %d: %+v", len(got), got)
		}
		var global, perConfig *MetricAggregate
		for i := range got {
			if got[i].HardwareConfig == nil {
				global = &got[i]
			} else {
				perConfig = &got[i]
			}
		}
		if global == nil || perConfig == nil {
			t.Fatalf("expected one global and one per-config aggregate; got %+v", got)
		}
		if perConfig.HardwareConfig == nil || *perConfig.HardwareConfig != "h100-8gpu" {
			t.Errorf("expected hw_config=h100-8gpu, got %v", perConfig.HardwareConfig)
		}
		if perConfig.SoftwareConfig == nil || *perConfig.SoftwareConfig != "cuda-12.4" {
			t.Errorf("expected sw_config=cuda-12.4, got %v", perConfig.SoftwareConfig)
		}
		if perConfig.SampleCount != 4 {
			t.Errorf("expected per-config SampleCount=4, got %d", perConfig.SampleCount)
		}
	})

	t.Run("OnlyHwConfig", func(t *testing.T) {
		truncate(t)
		// 4 bridged runs with only hw_config: tag (no sw_config:). Per-config
		// row should be filtered out by HAVING; global rollup should still include
		// these observations.
		for i, v := range []float64{1, 2, 3, 4} {
			suffix := string(rune('a' + i))
			parentID := "oh-parent-" + suffix
			childID := "oh-child-" + suffix
			sid := thresholdInsertBridgedSummary(t, pool, parentID, childID, baseTS)
			rid := thresholdInsertResult(t, pool, sid, "nccl_allreduce")
			val := v
			thresholdInsertMetric(t, pool, sid, rid, "busbw", &val, "GB/s")
			thresholdInsertTag(t, pool, parentID, "hw_config:h100-8gpu")
		}
		got, err := store.GetMetricAggregates(t.Context(), 3)
		if err != nil {
			t.Fatalf("GetMetricAggregates: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 aggregate (global only — partial tag drops per-config), got %d: %+v", len(got), got)
		}
		if got[0].HardwareConfig != nil || got[0].SoftwareConfig != nil {
			t.Errorf("expected global rollup (nil hw/sw), got hw=%v sw=%v", got[0].HardwareConfig, got[0].SoftwareConfig)
		}
		if got[0].SampleCount != 4 {
			t.Errorf("expected global SampleCount=4 (partially-tagged runs still feed the global), got %d", got[0].SampleCount)
		}
	})

	t.Run("OnlySwConfig", func(t *testing.T) {
		truncate(t)
		// Mirror of OnlyHwConfig: only sw_config: tagged.
		for i, v := range []float64{1, 2, 3, 4} {
			suffix := string(rune('a' + i))
			parentID := "os-parent-" + suffix
			childID := "os-child-" + suffix
			sid := thresholdInsertBridgedSummary(t, pool, parentID, childID, baseTS)
			rid := thresholdInsertResult(t, pool, sid, "nccl_allreduce")
			val := v
			thresholdInsertMetric(t, pool, sid, rid, "busbw", &val, "GB/s")
			thresholdInsertTag(t, pool, parentID, "sw_config:cuda-12.4")
		}
		got, err := store.GetMetricAggregates(t.Context(), 3)
		if err != nil {
			t.Fatalf("GetMetricAggregates: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 aggregate (global only), got %d", len(got))
		}
		if got[0].HardwareConfig != nil || got[0].SoftwareConfig != nil {
			t.Errorf("expected global rollup (nil hw/sw), got hw=%v sw=%v", got[0].HardwareConfig, got[0].SoftwareConfig)
		}
	})

	t.Run("BelowMinSamples", func(t *testing.T) {
		truncate(t)
		for i, v := range []float64{1, 2} {
			runID := "lo-" + string(rune('a'+i))
			sid := thresholdInsertSummary(t, pool, runID, baseTS)
			rid := thresholdInsertResult(t, pool, sid, "nccl_allreduce")
			val := v
			thresholdInsertMetric(t, pool, sid, rid, "busbw", &val, "GB/s")
		}
		got, err := store.GetMetricAggregates(t.Context(), 3)
		if err != nil {
			t.Fatalf("GetMetricAggregates: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected 0 aggregates (below minSamples), got %d", len(got))
		}
	})

	t.Run("ZeroVariance", func(t *testing.T) {
		truncate(t)
		for i := range 4 {
			runID := "zv-" + string(rune('a'+i))
			sid := thresholdInsertSummary(t, pool, runID, baseTS)
			rid := thresholdInsertResult(t, pool, sid, "nccl_allreduce")
			val := 5.0
			thresholdInsertMetric(t, pool, sid, rid, "busbw", &val, "GB/s")
		}
		got, err := store.GetMetricAggregates(t.Context(), 3)
		if err != nil {
			t.Fatalf("GetMetricAggregates: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected 0 aggregates (zero variance), got %d", len(got))
		}
	})

	t.Run("NullValues", func(t *testing.T) {
		truncate(t)
		for i := range 4 {
			runID := "nv-" + string(rune('a'+i))
			sid := thresholdInsertSummary(t, pool, runID, baseTS)
			rid := thresholdInsertResult(t, pool, sid, "nccl_allreduce")
			thresholdInsertMetric(t, pool, sid, rid, "busbw", nil, "GB/s")
		}
		got, err := store.GetMetricAggregates(t.Context(), 3)
		if err != nil {
			t.Fatalf("GetMetricAggregates: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected 0 aggregates (all NULL value_numeric), got %d", len(got))
		}
	})
}

// insertThresholdRow seeds rows without going through the writer under test.
func insertThresholdRow(t *testing.T, pool *pgxpool.Pool, r DynamicThreshold) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(t.Context(), `
		INSERT INTO screentest_dynamic_thresholds
		    (tenant_uuid, test_name, metric_name, hardware_config, software_config,
		     threshold_min, threshold_max, unit,
		     sample_count, sample_mean, sample_stddev,
		     active, generated_at, expires_at, created_by, notes)
		VALUES (@tenant_uuid, @test_name, @metric_name, @hardware_config, @software_config,
		        @threshold_min, @threshold_max, @unit,
		        @sample_count, @sample_mean, @sample_stddev,
		        @active, @generated_at, @expires_at, @created_by, @notes)
		RETURNING id
	`, pgx.NamedArgs{
		"tenant_uuid":     tenant.DefaultTenantUUID,
		"test_name":       r.TestName,
		"metric_name":     r.MetricName,
		"hardware_config": r.HardwareConfig,
		"software_config": r.SoftwareConfig,
		"threshold_min":   r.ThresholdMin,
		"threshold_max":   r.ThresholdMax,
		"unit":            r.Unit,
		"sample_count":    r.SampleCount,
		"sample_mean":     r.SampleMean,
		"sample_stddev":   r.SampleStdDev,
		"active":          r.Active,
		"generated_at":    r.GeneratedAt,
		"expires_at":      r.ExpiresAt,
		"created_by":      r.CreatedBy,
		"notes":           r.Notes,
	}).Scan(&id)
	if err != nil {
		t.Fatalf("insertThresholdRow: %v", err)
	}
	return id
}

// testTenantIsolation is the cross-tenant isolation case. Both tenants
// use the same (test, metric, hw, sw) key: per-tenant uniqueness must let both
// active rows coexist, and neither SetActiveThresholds may deactivate or
// suppress the other tenant's row.
func testTenantIsolation(t *testing.T, pool *pgxpool.Pool, store *Store) {
	if _, err := pool.Exec(t.Context(),
		`TRUNCATE screentest_dynamic_thresholds RESTART IDENTITY CASCADE`); err != nil {
		t.Fatalf("truncate: %v", err)
	}

	ctxA := tenantcontext.WithTenantUUIDInContext(context.Background(), uuid.New().String())
	ctxB := tenantcontext.WithTenantUUIDInContext(context.Background(), uuid.New().String())

	countActive := func(t *testing.T, ctx context.Context) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx,
			`SELECT COUNT(*) FROM screentest_dynamic_thresholds
			   WHERE active = TRUE AND tenant_uuid = @tenant_uuid`,
			pgx.NamedArgs{"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)}).Scan(&n); err != nil {
			t.Fatalf("count active: %v", err)
		}
		return n
	}

	if err := store.SetActiveThresholds(ctxA, []*DynamicThreshold{validThreshold("nccl", "busbw", nil, nil)}); err != nil {
		t.Fatalf("SetActiveThresholds(A): %v", err)
	}
	// Same key under tenant B must succeed: the insert's LEFT JOIN existing must
	// not treat A's row as "existing" and suppress B's insert.
	if err := store.SetActiveThresholds(ctxB, []*DynamicThreshold{validThreshold("nccl", "busbw", nil, nil)}); err != nil {
		t.Fatalf("SetActiveThresholds(B) on shared key: %v", err)
	}
	if got := countActive(t, ctxA); got != 1 {
		t.Errorf("tenant A active = %d, want 1 (B's write must not deactivate or suppress A)", got)
	}
	if got := countActive(t, ctxB); got != 1 {
		t.Errorf("tenant B active = %d, want 1", got)
	}
	// Total active for the shared key must be 2 — catches a bug that wrote B's
	// row under tenant A while deactivating A's (which would still leave A at 1).
	var totalActive int
	if err := pool.QueryRow(t.Context(),
		`SELECT COUNT(*) FROM screentest_dynamic_thresholds
		   WHERE active = TRUE AND test_name = @test AND metric_name = @metric`,
		pgx.NamedArgs{"test": "nccl", "metric": "busbw"}).Scan(&totalActive); err != nil {
		t.Fatalf("count total active for shared key: %v", err)
	}
	if totalActive != 2 {
		t.Errorf("total active rows for shared key = %d, want 2 (one per tenant)", totalActive)
	}

	// A re-publishes a changed value: deactivate+insert must touch only A's row.
	changed := validThreshold("nccl", "busbw", nil, nil)
	newMax := 99.0
	changed.ThresholdMax = &newMax
	if err := store.SetActiveThresholds(ctxA, []*DynamicThreshold{changed}); err != nil {
		t.Fatalf("SetActiveThresholds(A, changed): %v", err)
	}
	if got := countActive(t, ctxA); got != 1 {
		t.Errorf("tenant A active after rewrite = %d, want 1", got)
	}
	if got := countActive(t, ctxB); got != 1 {
		t.Errorf("tenant B active after A's rewrite = %d, want 1 (cross-tenant deactivation leak)", got)
	}
}

func validThreshold(test, metric string, hw, sw *string) *DynamicThreshold {
	min, max := 1.0, 2.0
	mean, stddev := 1.5, 0.5
	count := 100
	return &DynamicThreshold{
		TestName:       test,
		MetricName:     metric,
		HardwareConfig: hw,
		SoftwareConfig: sw,
		ThresholdMin:   &min,
		ThresholdMax:   &max,
		SampleMean:     &mean,
		SampleStdDev:   &stddev,
		SampleCount:    &count,
		Unit:           ptr("GB/s"),
		Active:         true,
		GeneratedAt:    time.Date(2026, 5, 19, 12, 0, 0, 0, time.UTC),
		CreatedBy:      "test",
	}
}

func ptrEq(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func testThresholds(t *testing.T, pool *pgxpool.Pool, store *Store) {
	truncateThresholds := func(t *testing.T) { truncateThresholdsTable(t, pool) }

	countRows := func(t *testing.T) (active, inactive int) {
		t.Helper()
		err := pool.QueryRow(t.Context(), `
			SELECT
				COUNT(*) FILTER (WHERE active = TRUE),
				COUNT(*) FILTER (WHERE active = FALSE)
			FROM screentest_dynamic_thresholds
		`).Scan(&active, &inactive)
		if err != nil {
			t.Fatalf("count: %v", err)
		}
		return active, inactive
	}

	type rowKey struct {
		test, metric string
		hw, sw       *string
	}

	t.Run("SetActive/Empty", func(t *testing.T) {
		truncateThresholds(t)
		if err := store.SetActiveThresholds(t.Context(), nil); err != nil {
			t.Fatalf("nil slice: %v", err)
		}
		if err := store.SetActiveThresholds(t.Context(), []*DynamicThreshold{}); err != nil {
			t.Fatalf("empty slice: %v", err)
		}
		if active, inactive := countRows(t); active != 0 || inactive != 0 {
			t.Fatalf("expected 0/0 rows, got %d/%d", active, inactive)
		}
	})

	t.Run("SetActive/RejectsInvalid", func(t *testing.T) {
		nan := math.NaN()
		posInf := math.Inf(1)
		negInf := math.Inf(-1)

		cases := []struct {
			name       string
			input      []*DynamicThreshold
			wantErrTag string
			wantErr    error
		}{
			{
				name: "NaN_ThresholdMin",
				input: []*DynamicThreshold{func() *DynamicThreshold {
					th := validThreshold("nccl", "busbw", nil, nil)
					th.ThresholdMin = &nan
					return th
				}()},
				wantErrTag: "non-finite",
				wantErr:    ErrInvalidInput,
			},
			{
				name: "PosInf_ThresholdMax",
				input: []*DynamicThreshold{func() *DynamicThreshold {
					th := validThreshold("nccl", "busbw", nil, nil)
					th.ThresholdMax = &posInf
					return th
				}()},
				wantErrTag: "non-finite",
				wantErr:    ErrInvalidInput,
			},
			{
				name: "NegInf_SampleMean",
				input: []*DynamicThreshold{func() *DynamicThreshold {
					th := validThreshold("nccl", "busbw", nil, nil)
					th.SampleMean = &negInf
					return th
				}()},
				wantErrTag: "non-finite",
				wantErr:    ErrInvalidInput,
			},
			{
				name: "EmptyTestName",
				input: []*DynamicThreshold{
					validThreshold("", "busbw", nil, nil),
				},
				wantErrTag: "TestName",
				wantErr:    ErrInvalidInput,
			},
			{
				name:       "NilEntry",
				input:      []*DynamicThreshold{nil},
				wantErrTag: "nil",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				truncateThresholds(t)
				err := store.SetActiveThresholds(t.Context(), tc.input)
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if !strings.Contains(err.Error(), tc.wantErrTag) {
					t.Errorf("expected error containing %q, got %v", tc.wantErrTag, err)
				}
				if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
					t.Errorf("expected errors.Is %v, got %v", tc.wantErr, err)
				}
				if active, inactive := countRows(t); active != 0 || inactive != 0 {
					t.Errorf("expected 0/0 rows after rejected input, got %d/%d", active, inactive)
				}
			})
		}
	})

	t.Run("SetActive/Deactivation", func(t *testing.T) {
		cases := []struct {
			name         string
			seed         []DynamicThreshold
			input        []*DynamicThreshold
			wantActive   int
			wantInactive int
			wantKeys     []rowKey
		}{
			{
				name: "InsertNew",
				seed: nil,
				input: []*DynamicThreshold{
					validThreshold("nccl", "busbw", nil, nil),
					validThreshold("nccl", "busbw", ptr("h100"), ptr("cuda-12.4")),
				},
				wantActive:   2,
				wantInactive: 0,
				wantKeys: []rowKey{
					{"nccl", "busbw", nil, nil},
					{"nccl", "busbw", ptr("h100"), ptr("cuda-12.4")},
				},
			},
			{
				name: "DeactivatesOldGlobal",
				// Seed has a different ThresholdMax so the F3 idempotency
				// check sees a value diff and forces deactivate+insert.
				seed: []DynamicThreshold{func() DynamicThreshold {
					th := *validThreshold("nccl", "busbw", nil, nil)
					stale := 99.0
					th.ThresholdMax = &stale
					return th
				}()},
				input: []*DynamicThreshold{
					validThreshold("nccl", "busbw", nil, nil),
				},
				wantActive:   1,
				wantInactive: 1,
				wantKeys:     []rowKey{{"nccl", "busbw", nil, nil}},
			},
			{
				name: "DeactivatesOldPerConfig_LeavesSibling",
				// Target seed differs in ThresholdMax; sibling at a different
				// key keeps default values and stays untouched.
				seed: []DynamicThreshold{
					func() DynamicThreshold {
						th := *validThreshold("nccl", "busbw", ptr("h100"), ptr("cuda-12.4"))
						stale := 99.0
						th.ThresholdMax = &stale
						return th
					}(),
					*validThreshold("nccl", "busbw", ptr("h100"), ptr("cuda-12.5")),
				},
				input: []*DynamicThreshold{
					validThreshold("nccl", "busbw", ptr("h100"), ptr("cuda-12.4")),
				},
				wantActive:   2,
				wantInactive: 1,
				wantKeys: []rowKey{
					{"nccl", "busbw", ptr("h100"), ptr("cuda-12.4")},
					{"nccl", "busbw", ptr("h100"), ptr("cuda-12.5")},
				},
			},
			{
				name: "GlobalSetLeavesPerConfigUntouched",
				seed: []DynamicThreshold{
					*validThreshold("nccl", "busbw", ptr("h100"), ptr("cuda-12.4")),
				},
				input: []*DynamicThreshold{
					validThreshold("nccl", "busbw", nil, nil),
				},
				wantActive:   2,
				wantInactive: 0,
				wantKeys: []rowKey{
					{"nccl", "busbw", nil, nil},
					{"nccl", "busbw", ptr("h100"), ptr("cuda-12.4")},
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				truncateThresholds(t)
				for i := range tc.seed {
					insertThresholdRow(t, pool, tc.seed[i])
				}
				if err := store.SetActiveThresholds(t.Context(), tc.input); err != nil {
					t.Fatalf("SetActiveThresholds: %v", err)
				}
				active, inactive := countRows(t)
				if active != tc.wantActive || inactive != tc.wantInactive {
					t.Fatalf("active/inactive: got %d/%d, want %d/%d",
						active, inactive, tc.wantActive, tc.wantInactive)
				}
				queryRows, err := pool.Query(t.Context(),
					`SELECT test_name, metric_name, hardware_config, software_config
					 FROM screentest_dynamic_thresholds
					 WHERE active = TRUE`)
				if err != nil {
					t.Fatalf("query active keys: %v", err)
				}
				gotKeys := make(map[rowKey]bool)
				for queryRows.Next() {
					var tn, mn string
					var hw, sw *string
					if err := queryRows.Scan(&tn, &mn, &hw, &sw); err != nil {
						queryRows.Close()
						t.Fatalf("scan active key: %v", err)
					}
					gotKeys[rowKey{tn, mn, hw, sw}] = true
				}
				queryRows.Close()
				if len(gotKeys) != len(tc.wantKeys) {
					t.Fatalf("active key count: got %d, want %d", len(gotKeys), len(tc.wantKeys))
				}
				for _, k := range tc.wantKeys {
					var found bool
					for g := range gotKeys {
						if g.test == k.test && g.metric == k.metric &&
							ptrEq(g.hw, k.hw) && ptrEq(g.sw, k.sw) {
							found = true
							break
						}
					}
					if !found {
						t.Errorf("expected active key %+v not found in %+v", k, gotKeys)
					}
				}
			})
		}
	})

	t.Run("SetActive/AtomicRollback", func(t *testing.T) {
		truncateThresholds(t)
		// Seed values must differ from the input so the idempotency check
		// doesn't filter out the duplicate keys before they reach CopyFrom.
		seed := *validThreshold("nccl", "busbw", nil, nil)
		seedMax := 99.0
		seed.ThresholdMax = &seedMax
		seedID := insertThresholdRow(t, pool, seed)
		in := []*DynamicThreshold{
			validThreshold("nccl", "busbw", nil, nil),
			validThreshold("nccl", "busbw", nil, nil),
		}
		err := store.SetActiveThresholds(t.Context(), in)
		if err == nil {
			t.Fatal("expected duplicate-key error, got nil")
		}
		// The duplicate-key violation fires on the second INSERT row inside
		// the same statement (both land in the same partial-unique-index
		// slot), tx rolls back. Pin the failure mode so a future pre-insert
		// dedup can't silently turn this into no-error.
		if !strings.Contains(err.Error(), "insert active thresholds") {
			t.Fatalf("expected error from insert stage, got: %v", err)
		}
		var active bool
		if err := pool.QueryRow(t.Context(),
			`SELECT active FROM screentest_dynamic_thresholds WHERE id = @id`,
			pgx.NamedArgs{"id": seedID}).Scan(&active); err != nil {
			t.Fatalf("read seed row: %v", err)
		}
		if !active {
			t.Fatal("rollback failed: seed row deactivated despite failed SetActiveThresholds")
		}
	})

	// Helper: returns the id of the unique active row (asserts exactly one).
	activeID := func(t *testing.T) int64 {
		t.Helper()
		var id int64
		err := pool.QueryRow(t.Context(),
			`SELECT id FROM screentest_dynamic_thresholds WHERE active = TRUE`).Scan(&id)
		if err != nil {
			t.Fatalf("read active id: %v", err)
		}
		return id
	}

	t.Run("SetActive/Idempotency/IdempotentNoOp", func(t *testing.T) {
		truncateThresholds(t)
		seedID := insertThresholdRow(t, pool, *validThreshold("nccl", "busbw", nil, nil))

		in := []*DynamicThreshold{validThreshold("nccl", "busbw", nil, nil)}
		if err := store.SetActiveThresholds(t.Context(), in); err != nil {
			t.Fatalf("SetActiveThresholds: %v", err)
		}
		if active, inactive := countRows(t); active != 1 || inactive != 0 {
			t.Fatalf("active/inactive: got %d/%d, want 1/0", active, inactive)
		}
		if got := activeID(t); got != seedID {
			t.Errorf("active id: got %d, want seed id %d (no replacement expected)", got, seedID)
		}
	})

	t.Run("SetActive/Idempotency/PartialChange", func(t *testing.T) {
		truncateThresholds(t)
		seedGlobalID := insertThresholdRow(t, pool, *validThreshold("nccl", "busbw", nil, nil))
		_ = insertThresholdRow(t, pool, *validThreshold("nccl", "busbw", ptr("h100"), ptr("cuda-12.4")))

		// Input 1 (global): identical to seedGlobal → should be skipped.
		// Input 2 (per-config): different threshold_max → should be replaced.
		changedPerConfig := validThreshold("nccl", "busbw", ptr("h100"), ptr("cuda-12.4"))
		newMax := 9.0
		changedPerConfig.ThresholdMax = &newMax
		in := []*DynamicThreshold{
			validThreshold("nccl", "busbw", nil, nil),
			changedPerConfig,
		}
		if err := store.SetActiveThresholds(t.Context(), in); err != nil {
			t.Fatalf("SetActiveThresholds: %v", err)
		}
		if active, inactive := countRows(t); active != 2 || inactive != 1 {
			t.Fatalf("active/inactive: got %d/%d, want 2/1", active, inactive)
		}
		// Seed global must still be the active global row (no replacement).
		var stillActiveGlobalID int64
		err := pool.QueryRow(t.Context(),
			`SELECT id FROM screentest_dynamic_thresholds
			 WHERE active = TRUE AND hardware_config IS NULL AND software_config IS NULL`).Scan(&stillActiveGlobalID)
		if err != nil {
			t.Fatalf("read active global id: %v", err)
		}
		if stillActiveGlobalID != seedGlobalID {
			t.Errorf("global active id: got %d, want seed id %d", stillActiveGlobalID, seedGlobalID)
		}
	})

	t.Run("SetActive/Idempotency/UnitChange", func(t *testing.T) {
		truncateThresholds(t)
		insertThresholdRow(t, pool, *validThreshold("nccl", "busbw", nil, nil)) // Unit = ptr("GB/s") via validThreshold

		changed := validThreshold("nccl", "busbw", nil, nil)
		changed.Unit = ptr("MB/s")
		if err := store.SetActiveThresholds(t.Context(), []*DynamicThreshold{changed}); err != nil {
			t.Fatalf("SetActiveThresholds: %v", err)
		}
		if active, inactive := countRows(t); active != 1 || inactive != 1 {
			t.Fatalf("active/inactive: got %d/%d, want 1/1", active, inactive)
		}
	})

	t.Run("SetActive/Idempotency/NullUnitToNonNull", func(t *testing.T) {
		truncateThresholds(t)
		seed := *validThreshold("nccl", "busbw", nil, nil)
		seed.Unit = nil
		insertThresholdRow(t, pool, seed)

		// Input has Unit = ptr("GB/s") (validThreshold default) — differs from nil.
		if err := store.SetActiveThresholds(t.Context(),
			[]*DynamicThreshold{validThreshold("nccl", "busbw", nil, nil)}); err != nil {
			t.Fatalf("SetActiveThresholds: %v", err)
		}
		if active, inactive := countRows(t); active != 1 || inactive != 1 {
			t.Fatalf("active/inactive: got %d/%d, want 1/1", active, inactive)
		}
	})

	t.Run("SetActive/Idempotency/HardcodesActiveTrue", func(t *testing.T) {
		// Greptile P1 regression guard: the writer must override the
		// caller-supplied Active flag so a misconfigured input cannot
		// deactivate the existing row and then insert an inactive row,
		// leaving the key with no active threshold.
		truncateThresholds(t)
		in := validThreshold("nccl", "busbw", nil, nil)
		in.Active = false
		if err := store.SetActiveThresholds(t.Context(), []*DynamicThreshold{in}); err != nil {
			t.Fatalf("SetActiveThresholds: %v", err)
		}
		if active, inactive := countRows(t); active != 1 || inactive != 0 {
			t.Fatalf("active/inactive: got %d/%d, want 1/0", active, inactive)
		}
	})

	t.Run("SetActive/Idempotency/IgnoresInactiveOnDiff", func(t *testing.T) {
		// Inactive history at the same key with matching values must not
		// poison the diff — otherwise the new input would be skipped and
		// no active row would be left.
		truncateThresholds(t)
		seed := *validThreshold("nccl", "busbw", nil, nil)
		seed.Active = false
		seedID := insertThresholdRow(t, pool, seed)

		if err := store.SetActiveThresholds(t.Context(),
			[]*DynamicThreshold{validThreshold("nccl", "busbw", nil, nil)}); err != nil {
			t.Fatalf("SetActiveThresholds: %v", err)
		}
		if active, inactive := countRows(t); active != 1 || inactive != 1 {
			t.Fatalf("active/inactive: got %d/%d, want 1/1", active, inactive)
		}
		// The new active row must have a different id from the inactive seed.
		if got := activeID(t); got == seedID {
			t.Errorf("active id: got %d (inactive seed id) — inactive row was wrongly promoted/reused", got)
		}
	})
}

func testCompare(t *testing.T, pool *pgxpool.Pool, store *Store) {
	baseTS := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	truncate := func(t *testing.T) {
		t.Helper()
		_, err := pool.Exec(t.Context(), `
			TRUNCATE screentest_run_tag, screentest_tags,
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

	t.Run("GetAvailableConfigPairs_Empty", func(t *testing.T) {
		truncate(t)
		got, err := store.GetAvailableConfigPairs(t.Context())
		if err != nil {
			t.Fatalf("GetAvailableConfigPairs: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected 0 pairs, got %d", len(got))
		}
	})

	t.Run("GetAvailableConfigPairs_DistinctSortedPairs", func(t *testing.T) {
		truncate(t)
		// Three runs: two tagged (gb200, firmware-1.2.0); one tagged
		// (h100-8gpu, firmware-1.3.0). Expect distinct, alphabetical-by-hw
		// then sw: [(gb200, firmware-1.2.0), (h100-8gpu, firmware-1.3.0)].
		seedRun := func(parentID, hw, sw string) {
			thresholdInsertParentRun(t, pool, parentID)
			thresholdInsertTag(t, pool, parentID, "hw_config:"+hw)
			thresholdInsertTag(t, pool, parentID, "sw_config:"+sw)
		}
		seedRun("p-a", "h100-8gpu", "firmware-1.3.0")
		seedRun("p-b", "gb200", "firmware-1.2.0")
		seedRun("p-c", "gb200", "firmware-1.2.0")

		got, err := store.GetAvailableConfigPairs(t.Context())
		if err != nil {
			t.Fatalf("GetAvailableConfigPairs: %v", err)
		}
		want := []ConfigPair{
			{HardwareConfig: "gb200", SoftwareConfig: "firmware-1.2.0"},
			{HardwareConfig: "h100-8gpu", SoftwareConfig: "firmware-1.3.0"},
		}
		if len(got) != len(want) {
			t.Fatalf("got %d pairs %+v, want %d %+v", len(got), got, len(want), want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("got[%d]=%+v, want %+v", i, got[i], want[i])
			}
		}
	})

	t.Run("GetAvailableConfigPairs_OnlyReturnsPairsOnSameRun", func(t *testing.T) {
		truncate(t)
		// Run A: hw only. Run B: sw only. A pair (h100-8gpu, firmware-1.2.0)
		// must NOT be returned because the two tags never co-occur on one run.
		thresholdInsertParentRun(t, pool, "hw-only")
		thresholdInsertTag(t, pool, "hw-only", "hw_config:h100-8gpu")
		thresholdInsertParentRun(t, pool, "sw-only")
		thresholdInsertTag(t, pool, "sw-only", "sw_config:firmware-1.2.0")

		got, err := store.GetAvailableConfigPairs(t.Context())
		if err != nil {
			t.Fatalf("GetAvailableConfigPairs: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected 0 pairs (tags on different runs), got %d: %+v", len(got), got)
		}
	})

	t.Run("GetMetricAggregatesForConfigs_EmptyInput", func(t *testing.T) {
		truncate(t)
		got, err := store.GetMetricAggregatesForConfigs(t.Context(), nil)
		if err != nil {
			t.Fatalf("expected nil error for nil input, got %v", err)
		}
		if got != nil {
			t.Fatalf("expected nil result for nil input, got %+v", got)
		}
		got, err = store.GetMetricAggregatesForConfigs(t.Context(), []ConfigPair{})
		if err != nil {
			t.Fatalf("expected nil error for empty input, got %v", err)
		}
		if got != nil {
			t.Fatalf("expected nil result for empty input, got %+v", got)
		}
	})

	t.Run("GetMetricAggregatesForConfigs_ReturnsOnlySelectedTuples", func(t *testing.T) {
		truncate(t)
		seed := func(suffix, hw, sw string, val float64) {
			parentID := "p-" + suffix
			childID := "c-" + suffix
			sid := thresholdInsertBridgedSummary(t, pool, parentID, childID, baseTS)
			rid := thresholdInsertResult(t, pool, sid, "nccl_allreduce")
			v := val
			thresholdInsertMetric(t, pool, sid, rid, "busbw", &v, "GB/s")
			thresholdInsertTag(t, pool, parentID, "hw_config:"+hw)
			thresholdInsertTag(t, pool, parentID, "sw_config:"+sw)
		}
		// Three tuples: (gb200, fw-1.2) x2, (gb200, fw-1.3) x2, (h100, fw-1.2) x2.
		seed("a", "gb200", "firmware-1.2.0", 10)
		seed("b", "gb200", "firmware-1.2.0", 12)
		seed("c", "gb200", "firmware-1.3.0", 20)
		seed("d", "gb200", "firmware-1.3.0", 22)
		seed("e", "h100-8gpu", "firmware-1.2.0", 30)
		seed("f", "h100-8gpu", "firmware-1.2.0", 32)

		// Select only (gb200, fw-1.2). Expect 1 row.
		got, err := store.GetMetricAggregatesForConfigs(t.Context(),
			[]ConfigPair{{HardwareConfig: "gb200", SoftwareConfig: "firmware-1.2.0"}})
		if err != nil {
			t.Fatalf("GetMetricAggregatesForConfigs: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 row (gb200, firmware-1.2.0) only, got %d: %+v", len(got), got)
		}
		if got[0].SoftwareConfig == nil || *got[0].SoftwareConfig != "firmware-1.2.0" {
			t.Errorf("expected sw_config=firmware-1.2.0, got %v", got[0].SoftwareConfig)
		}
		if got[0].HardwareConfig == nil || *got[0].HardwareConfig != "gb200" {
			t.Errorf("expected hw_config=gb200, got %v", got[0].HardwareConfig)
		}
		if got[0].SampleCount != 2 {
			t.Errorf("expected SampleCount=2, got %d", got[0].SampleCount)
		}
		if got[0].Mean < 10.9 || got[0].Mean > 11.1 {
			t.Errorf("expected Mean approximately 11.0, got %v", got[0].Mean)
		}

		// Select (gb200, fw-1.2) and (h100, fw-1.2). Expect 2 rows; (gb200, fw-1.3) excluded.
		gotTwo, err := store.GetMetricAggregatesForConfigs(t.Context(), []ConfigPair{
			{HardwareConfig: "gb200", SoftwareConfig: "firmware-1.2.0"},
			{HardwareConfig: "h100-8gpu", SoftwareConfig: "firmware-1.2.0"},
		})
		if err != nil {
			t.Fatalf("GetMetricAggregatesForConfigs two pairs: %v", err)
		}
		if len(gotTwo) != 2 {
			t.Fatalf("expected 2 rows when two pairs selected, got %d: %+v", len(gotTwo), gotTwo)
		}
		// Verify the (gb200, fw-1.3) tuple is NOT returned even though gb200 and
		// fw-1.3 both appear in the data, just not as the supplied tuple.
		for _, r := range gotTwo {
			if r.HardwareConfig != nil && r.SoftwareConfig != nil &&
				*r.HardwareConfig == "gb200" && *r.SoftwareConfig == "firmware-1.3.0" {
				t.Errorf("(gb200, firmware-1.3.0) returned but not requested: %+v", r)
			}
		}
	})

	t.Run("GetMetricAggregatesForConfigs_NoMinSampleFilter", func(t *testing.T) {
		truncate(t)
		// Single sample for (gb200, firmware-1.2.0). GetMetricAggregates filters
		// via HAVING >= minSamples; GetMetricAggregatesForConfigs must NOT filter,
		// so the row is returned.
		parentID := "single"
		childID := "single-c"
		sid := thresholdInsertBridgedSummary(t, pool, parentID, childID, baseTS)
		rid := thresholdInsertResult(t, pool, sid, "nccl_allreduce")
		v := 42.0
		thresholdInsertMetric(t, pool, sid, rid, "busbw", &v, "GB/s")
		thresholdInsertTag(t, pool, parentID, "hw_config:gb200")
		thresholdInsertTag(t, pool, parentID, "sw_config:firmware-1.2.0")

		got, err := store.GetMetricAggregatesForConfigs(t.Context(),
			[]ConfigPair{{HardwareConfig: "gb200", SoftwareConfig: "firmware-1.2.0"}})
		if err != nil {
			t.Fatalf("GetMetricAggregatesForConfigs: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 row even with single sample (no HAVING filter), got %d: %+v", len(got), got)
		}
		if got[0].SampleCount != 1 {
			t.Errorf("expected SampleCount=1, got %d", got[0].SampleCount)
		}
		// Locks the documented StdDev contract: SampleCount==1 means variance
		// is undefined, surfaced as 0.0 via COALESCE. Consumers must check
		// SampleCount before treating StdDev=0 as meaningful variance.
		if got[0].StdDev != 0 {
			t.Errorf("expected StdDev=0 for single-sample row (undefined variance), got %v", got[0].StdDev)
		}
	})

	t.Run("GetMetricAggregatesForConfigs_DeduplicatesInput", func(t *testing.T) {
		truncate(t)
		parentID := "dup"
		childID := "dup-c"
		sid := thresholdInsertBridgedSummary(t, pool, parentID, childID, baseTS)
		rid := thresholdInsertResult(t, pool, sid, "nccl_allreduce")
		v := 7.0
		thresholdInsertMetric(t, pool, sid, rid, "busbw", &v, "GB/s")
		thresholdInsertTag(t, pool, parentID, "hw_config:gb200")
		thresholdInsertTag(t, pool, parentID, "sw_config:firmware-1.2.0")

		// Same pair passed three times. Expect one row, not three.
		pair := ConfigPair{HardwareConfig: "gb200", SoftwareConfig: "firmware-1.2.0"}
		got, err := store.GetMetricAggregatesForConfigs(t.Context(), []ConfigPair{pair, pair, pair})
		if err != nil {
			t.Fatalf("GetMetricAggregatesForConfigs: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 row (duplicates collapsed), got %d: %+v", len(got), got)
		}
	})

	t.Run("GetMetricAggregatesForConfigs_NonExistentTupleReturnsEmpty", func(t *testing.T) {
		truncate(t)
		parentID := "ne"
		childID := "ne-c"
		sid := thresholdInsertBridgedSummary(t, pool, parentID, childID, baseTS)
		rid := thresholdInsertResult(t, pool, sid, "nccl_allreduce")
		v := 50.0
		thresholdInsertMetric(t, pool, sid, rid, "busbw", &v, "GB/s")
		thresholdInsertTag(t, pool, parentID, "hw_config:gb200")
		thresholdInsertTag(t, pool, parentID, "sw_config:firmware-1.2.0")

		// Pairs not seeded in DB → empty (not an error).
		got, err := store.GetMetricAggregatesForConfigs(t.Context(), []ConfigPair{
			{HardwareConfig: "gb200", SoftwareConfig: "firmware-1.5.0"},
			{HardwareConfig: "h100-8gpu", SoftwareConfig: "firmware-1.2.0"},
		})
		if err != nil {
			t.Fatalf("expected nil error for non-existent tuples, got %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected 0 rows for non-existent tuples, got %d: %+v", len(got), got)
		}
	})
}

// testConfigPairsTenantIsolation pins the tenant predicates in the
// GetAvailableConfigPairs join chain. run_ids and tag ids collide across
// tenants (legal under the compound PKs), so dropping a tenant condition
// pairs tenant B's hw tag with another tenant's sw tag.
func testConfigPairsTenantIsolation(t *testing.T, pool *pgxpool.Pool, store *Store) {
	if _, err := pool.Exec(t.Context(), `
		TRUNCATE screentest_run_tag, screentest_tags, screentest_runs
		RESTART IDENTITY CASCADE
	`); err != nil {
		t.Fatalf("truncate: %v", err)
	}

	tenantA, tenantB, tenantC := uuid.New(), uuid.New(), uuid.New()
	const sharedRunID = "iso-cfgpair-shared-run"

	// Tenant A: hw+sw config tags on the shared run.
	seedTenantRun(t, pool, tenantA, sharedRunID)
	seedTenantTag(t, pool, tenantA, 9001, "hw_config:h100-iso")
	seedTenantTag(t, pool, tenantA, 9002, "sw_config:cuda-iso")
	tagTenantRun(t, pool, tenantA, sharedRunID, 9001)
	tagTenantRun(t, pool, tenantA, sharedRunID, 9002)

	// Tenant B: a colliding run_id carrying only an hw_config tag whose id
	// also collides with A's. A pair for B can only form by crossing tenants
	// through the colliding run_id or tag id, so B must see none.
	seedTenantRun(t, pool, tenantB, sharedRunID)
	seedTenantTag(t, pool, tenantB, 9001, "hw_config:h100-b")
	tagTenantRun(t, pool, tenantB, sharedRunID, 9001)

	// Tenant C: an sw_config value at B's hw tag id — leaks in if the sw tag
	// lookup ignores tenant.
	seedTenantTag(t, pool, tenantC, 9001, "sw_config:cuda-c")

	pairsA, err := store.GetAvailableConfigPairs(ctxWithTenantUUID(tenantA))
	if err != nil {
		t.Fatalf("GetAvailableConfigPairs(A): %v", err)
	}
	if len(pairsA) != 1 || pairsA[0].HardwareConfig != "h100-iso" || pairsA[0].SoftwareConfig != "cuda-iso" {
		t.Errorf("tenant A: got %+v, want [{h100-iso cuda-iso}]", pairsA)
	}

	pairsB, err := store.GetAvailableConfigPairs(ctxWithTenantUUID(tenantB))
	if err != nil {
		t.Fatalf("GetAvailableConfigPairs(B): %v", err)
	}
	if len(pairsB) != 0 {
		t.Errorf("tenant B cross-tenant: got %+v, want 0 pairs", pairsB)
	}
}
