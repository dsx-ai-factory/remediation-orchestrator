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

const classificationLockComment = "Temporal workflow RunID that holds the agent_running lock. NULL when state is not agent_running, or when the row predates claimer_run_id tracking. Same-RunID reclaim of agent_running is permitted (worker-crash orphan recovery within the same execution); cross-RunID hijack is refused."

func TestMigrateTo156_UsesPublicSafeLockComment(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 156)
	assertClassificationLockComment(t, pool)
}

func TestMigrateTo250_UpdatesAppliedLockCommentWithoutChangingRows(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 249)
	failureID := schematest.SeedHistoryParentFailure(t, pool, "comment-cleanup")
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO screentest_failure_classifications (tenant_uuid, failure_id, state, claimer_run_id, recovered_at)
		VALUES (@tenant_uuid, @failure_id, 'agent_running', 'run-a', '2026-01-01T00:00:00Z');
	`, pgx.NamedArgs{"tenant_uuid": schematest.TestTenantUUID, "failure_id": failureID}); err != nil {
		t.Fatalf("seed classification row: %v", err)
	}
	// A generic old comment models an already-applied history without publishing its wording.
	if _, err := pool.Exec(t.Context(), `
		COMMENT ON COLUMN screentest_failure_classifications.claimer_run_id IS
			'Legacy lock ownership description.';
	`); err != nil {
		t.Fatalf("set legacy column comment: %v", err)
	}
	before := classificationCommentSnapshot(t, pool)

	for _, version := range []int32{250, 249, 250, 250} {
		schematest.MigrateTo(t, pool, version)
		assertMigrationVersion(t, pool, version)
		assertClassificationLockComment(t, pool)
		if after := classificationCommentSnapshot(t, pool); after != before {
			t.Fatalf("migration to %d changed classification rows or other metadata", version)
		}
	}
}

func assertClassificationLockComment(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var got string
	if err := pool.QueryRow(t.Context(), `
		SELECT col_description(attrelid, attnum)
		FROM pg_attribute
		WHERE attrelid = 'screentest_failure_classifications'::regclass
		  AND attname = 'claimer_run_id'
		  AND NOT attisdropped
	`).Scan(&got); err != nil {
		t.Fatalf("query classification lock comment: %v", err)
	}
	if got != classificationLockComment {
		t.Fatalf("classification lock comment = %q, want %q", got, classificationLockComment)
	}
}

func classificationCommentSnapshot(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var snapshot string
	if err := pool.QueryRow(t.Context(), `
		SELECT jsonb_build_object(
			'rows', (
				SELECT jsonb_agg(to_jsonb(c) ORDER BY c.failure_id)
				FROM screentest_failure_classifications c
			),
			'columns', (
				SELECT jsonb_agg(jsonb_build_object(
					'name', a.attname,
					'type', format_type(a.atttypid, a.atttypmod),
					'not_null', a.attnotnull,
					'default', pg_get_expr(d.adbin, d.adrelid),
					'comment', CASE WHEN a.attname <> 'claimer_run_id'
						THEN col_description(a.attrelid, a.attnum) END
				) ORDER BY a.attnum)
				FROM pg_attribute a
				LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
				WHERE a.attrelid = 'screentest_failure_classifications'::regclass
				  AND a.attnum > 0 AND NOT a.attisdropped
			)
		)::text
	`).Scan(&snapshot); err != nil {
		t.Fatalf("snapshot classification rows and metadata: %v", err)
	}
	return snapshot
}
