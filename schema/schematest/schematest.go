// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package schematest holds database helpers for schema migration tests.
package schematest

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema"
)

// TestTenantUUID is the tenant the seed helpers write under.
const TestTenantUUID = "00000000-0000-0000-0000-000000000002"

// MigrateTo migrates the database behind pool to version and fails the test on error.
func MigrateTo(t *testing.T, pool *pgxpool.Pool, version int32) {
	t.Helper()
	if err := schema.MigrateTo(t.Context(), slogt.New(t), pool.Config().ConnString(), version); err != nil {
		t.Fatalf("migrate to version %d: %v", version, err)
	}
}

// QueryConstraint reports whether constraintName exists on tableName and whether it is validated.
func QueryConstraint(t *testing.T, pool *pgxpool.Pool, tableName, constraintName string) (bool, bool) {
	t.Helper()
	var exists bool
	var validated bool
	if err := pool.QueryRow(t.Context(), `
		SELECT EXISTS (
			SELECT 1
			FROM pg_constraint
			WHERE conrelid = @table_name::regclass
			  AND conname = @constraint_name
		),
		COALESCE((
			SELECT convalidated
			FROM pg_constraint
			WHERE conrelid = @table_name::regclass
			  AND conname = @constraint_name
		), false)
	`, pgx.NamedArgs{
		"table_name":      tableName,
		"constraint_name": constraintName,
	}).Scan(&exists, &validated); err != nil {
		t.Fatalf("query %s: %v", constraintName, err)
	}
	return exists, validated
}

// SeedHistoryParentFailure seeds a run/summary/result/failure chain under
// TestTenantUUID and returns the failure ID.
func SeedHistoryParentFailure(t *testing.T, pool *pgxpool.Pool, runID string) int64 {
	t.Helper()
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
		pgx.NamedArgs{"tenant_uuid": TestTenantUUID, "workflow_id": "wf-" + runID, "run_id": runID}); err != nil {
		t.Fatalf("seed run: %v", err)
	}
	var summaryID, resultID, failureID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_summaries (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
		VALUES (@tenant_uuid, @run_id, now(), '1.0.2', 'SNST', 's3://test/r.json', false) RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": TestTenantUUID, "run_id": runID}).Scan(&summaryID); err != nil {
		t.Fatalf("seed summary: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
		VALUES (@tenant_uuid, @summary_id, 'nccl', '', 'FAILED') RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": TestTenantUUID, "summary_id": summaryID}).Scan(&resultID); err != nil {
		t.Fatalf("seed result: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_test_failures (tenant_uuid, result_id, test_name, error_message)
		VALUES (@tenant_uuid, @result_id, 'nccl', 'boom') RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": TestTenantUUID, "result_id": resultID}).Scan(&failureID); err != nil {
		t.Fatalf("seed failure: %v", err)
	}
	return failureID
}
