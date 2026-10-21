// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package schema_test

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

// TestMigrateTo241_FoldsStoredHostnames is the only remaining coverage of the
// legacy qualified row. The app-level fixtures fold on write to match
// production, so none of them can construct one.
func TestMigrateTo241_FoldsStoredHostnames(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 240)

	resultID := seedFoldParentResult(t, pool, "run-fold-241")

	nodes := []string{
		"node-a.example-cluster-1", "node-b", "node-c.sub.example-cluster-1",
		"node-d.example-cluster-1 \u2192 node-e.example-cluster-1",
	}
	for _, h := range nodes {
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO screentest_run_results_nodes (tenant_uuid, result_id, hostname, host_status)
			VALUES (@tenant_uuid, @result_id, @hostname, 'FAILED')`,
			pgx.NamedArgs{"tenant_uuid": schematest.TestTenantUUID, "result_id": resultID, "hostname": h}); err != nil {
			t.Fatalf("seed node %q: %v", h, err)
		}
	}

	metrics := []any{"node-a.example-cluster-1", "node-b", nil, "node-a.example-cluster-1 → node-b.example-cluster-1"}
	for i, h := range metrics {
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO screentest_run_result_metrics (tenant_uuid, summary_id, result_id, hostname, metric_name, value_text, value_type)
			SELECT @tenant_uuid, r.summary_id, @result_id, @hostname, @metric_name, '1', 'number'
			  FROM screentest_run_results r
			 WHERE r.id = @result_id AND r.tenant_uuid = @tenant_uuid`,
			pgx.NamedArgs{
				"tenant_uuid": schematest.TestTenantUUID,
				"result_id":   resultID,
				"hostname":    h,
				"metric_name": "m" + string(rune('0'+i)),
			}); err != nil {
			t.Fatalf("seed metric %d: %v", i, err)
		}
	}

	schematest.MigrateTo(t, pool, 241)

	assertFoldedColumn(t, pool, "nodes", nodeHostnamesQuery, resultID,
		[]string{"node-a", "node-b", "node-c", "node-d.example-cluster-1 \u2192 node-e.example-cluster-1"})
	assertFoldedColumn(t, pool, "metrics", metricHostKeysQuery, resultID,
		[]string{"<null>", "node-a", "node-a.example-cluster-1 → node-b.example-cluster-1", "node-b"})

	// Re-running must be a no-op: the predicate is false once the rows are folded.
	schematest.MigrateTo(t, pool, 240)
	schematest.MigrateTo(t, pool, 241)
	assertFoldedColumn(t, pool, "nodes", nodeHostnamesQuery, resultID,
		[]string{"node-a", "node-b", "node-c", "node-d.example-cluster-1 \u2192 node-e.example-cluster-1"})
}

const (
	nodeHostnamesQuery = `SELECT COALESCE(hostname, '<null>') FROM screentest_run_results_nodes
		 WHERE tenant_uuid = @tenant_uuid AND result_id = @result_id ORDER BY 1`
	metricHostKeysQuery = `SELECT COALESCE(hostname, '<null>') FROM screentest_run_result_metrics
		 WHERE tenant_uuid = @tenant_uuid AND result_id = @result_id ORDER BY 1`
)

func assertFoldedColumn(t *testing.T, pool *pgxpool.Pool, label, query string, resultID int64, want []string) {
	t.Helper()
	rows, err := pool.Query(t.Context(), query,
		pgx.NamedArgs{"tenant_uuid": schematest.TestTenantUUID, "result_id": resultID})
	if err != nil {
		t.Fatalf("query %s: %v", label, err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("collect %s: %v", label, err)
	}
	if len(got) != len(want) {
		t.Fatalf("%s: got %v, want %v", label, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s: got %v, want %v", label, got, want)
			return
		}
	}
}

func seedFoldParentResult(t *testing.T, pool *pgxpool.Pool, runID string) int64 {
	t.Helper()
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
		pgx.NamedArgs{"tenant_uuid": schematest.TestTenantUUID, "workflow_id": "wf-" + runID, "run_id": runID}); err != nil {
		t.Fatalf("seed run: %v", err)
	}
	var summaryID, resultID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_summaries (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
		VALUES (@tenant_uuid, @run_id, now(), '2.1.0', 'MNST', 's3://test/r.json', false) RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": schematest.TestTenantUUID, "run_id": runID}).Scan(&summaryID); err != nil {
		t.Fatalf("seed summary: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
		VALUES (@tenant_uuid, @summary_id, 'nccl', '', 'FAILED') RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": schematest.TestTenantUUID, "summary_id": summaryID}).Scan(&resultID); err != nil {
		t.Fatalf("seed result: %v", err)
	}
	return resultID
}
