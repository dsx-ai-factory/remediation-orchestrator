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
	"errors"
	"maps"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
)

// Verifies migration 228: constraints, CHECK vocabulary, NOT NULLs, the
// timeline index, cascade, and a clean down-migration.
func TestMigrateTo228_AddsClassificationCorrectionHistory(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	migrateSchemaTo(t, pool, 228)

	t.Run("column and constraint shape", func(t *testing.T) {
		assertTenantUUIDColumn(t, pool, "screentest_classification_correction_history", true, false)

		for _, name := range []string{
			"screentest_correction_history_pkey",
			"screentest_correction_history_operator_category_check",
			"screentest_correction_history_source_check",
			"screentest_correction_history_failure_id_fkey",
		} {
			exists, validated := queryConstraint(t, pool, "screentest_classification_correction_history", name)
			if !exists || !validated {
				t.Errorf("constraint %s: exists=%t validated=%t, want both true", name, exists, validated)
			}
		}

		// Name existence alone would accept wrong columns or delete action.
		for _, tc := range []struct {
			constraint string
			want       []string
		}{
			{"screentest_correction_history_pkey", []string{
				"PRIMARY KEY (tenant_uuid, id)",
			}},
			{"screentest_correction_history_failure_id_fkey", []string{
				"FOREIGN KEY (tenant_uuid, failure_id)",
				"REFERENCES screentest_test_failures(tenant_uuid, id)",
				"ON DELETE CASCADE",
			}},
		} {
			var def string
			if err := pool.QueryRow(t.Context(), `
				SELECT pg_get_constraintdef(oid)
				FROM pg_constraint
				WHERE conrelid = 'screentest_classification_correction_history'::regclass
				  AND conname = @constraint_name
			`, pgx.NamedArgs{"constraint_name": tc.constraint}).Scan(&def); err != nil {
				t.Fatalf("query %s definition: %v", tc.constraint, err)
			}
			for _, want := range tc.want {
				if !strings.Contains(def, want) {
					t.Errorf("%s definition = %q, missing %q", tc.constraint, def, want)
				}
			}
		}

		assertScreentestIndexExists(t, pool, "idx_screentest_correction_history_failure_timeline")
		assertScreentestIndexColumns(t, pool, "idx_screentest_correction_history_failure_timeline",
			"tenant_uuid, failure_id, corrected_at, id")

		// The two category CHECKs must stay in lockstep: both inserts run in
		// one statement, so a vocabulary migration that misses either table
		// rejects every write of the new value.
		categoryVocabulary := func(t *testing.T, table string) map[string]bool {
			t.Helper()
			var def string
			if err := pool.QueryRow(t.Context(), `
				SELECT pg_get_constraintdef(oid)
				FROM pg_constraint
				WHERE conrelid = @table::regclass
				  AND contype = 'c'
				  AND pg_get_constraintdef(oid) LIKE '%operator_category%'
			`, pgx.NamedArgs{"table": table}).Scan(&def); err != nil {
				t.Fatalf("query %s category CHECK: %v", table, err)
			}
			vocab := map[string]bool{}
			for _, m := range regexp.MustCompile(`'([A-Z]+)'::text`).FindAllStringSubmatch(def, -1) {
				vocab[m[1]] = true
			}
			// An empty set would make the equality below vacuous.
			if len(vocab) == 0 {
				t.Fatalf("no vocabulary extracted from %s CHECK: %q", table, def)
			}
			return vocab
		}
		historyVocab := categoryVocabulary(t, "screentest_classification_correction_history")
		projectionVocab := categoryVocabulary(t, "screentest_classification_corrections")
		if !maps.Equal(historyVocab, projectionVocab) {
			t.Errorf("category vocabularies differ: history=%v projection=%v", historyVocab, projectionVocab)
		}
	})

	failureID := seedHistoryParentFailure(t, pool, "run-hist")

	insertEvent := func(t *testing.T, category, source string) error {
		t.Helper()
		_, err := pool.Exec(t.Context(), `
			INSERT INTO screentest_classification_correction_history
				(tenant_uuid, failure_id, operator_category, source, corrected_by, corrected_at)
			VALUES (@tenant_uuid, @failure_id, @category, @source, 'op-a', now())`,
			pgx.NamedArgs{
				"tenant_uuid": testTenantUUID, "failure_id": failureID,
				"category": category, "source": source,
			})
		return err
	}

	t.Run("vocabulary and nullability", func(t *testing.T) {
		for _, category := range []string{"GPU", "NETWORK", "MEMORY", "HEALTH", "INFRASTRUCTURE", "SOFTWARE", "UNKNOWN"} {
			for _, source := range []string{"direct", "override"} {
				if err := insertEvent(t, category, source); err != nil {
					t.Errorf("legal insert %s/%s rejected: %v", category, source, err)
				}
			}
		}
		for _, tc := range []struct{ name, category, source string }{
			{"unknown category", "HARDWARE", "direct"},
			{"lowercase category", "gpu", "direct"},
			{"legacy api source label", "GPU", "api"},
			{"unknown source", "GPU", "ui"},
		} {
			if err := insertEvent(t, tc.category, tc.source); err == nil {
				t.Errorf("%s: insert succeeded, want CHECK violation", tc.name)
			}
		}
		// The FK ignores NULL failure_id; only NOT NULL rejects it.
		for _, tc := range []struct{ name, sql string }{
			{"NULL failure_id", `INSERT INTO screentest_classification_correction_history
				(tenant_uuid, failure_id, operator_category, source, corrected_by, corrected_at)
				VALUES (@tenant_uuid, NULL, 'GPU', 'direct', 'op-a', now())`},
			{"NULL operator_category", `INSERT INTO screentest_classification_correction_history
				(tenant_uuid, failure_id, operator_category, source, corrected_by, corrected_at)
				VALUES (@tenant_uuid, @failure_id, NULL, 'direct', 'op-a', now())`},
			{"NULL source", `INSERT INTO screentest_classification_correction_history
				(tenant_uuid, failure_id, operator_category, source, corrected_by, corrected_at)
				VALUES (@tenant_uuid, @failure_id, 'GPU', NULL, 'op-a', now())`},
			{"NULL corrected_at", `INSERT INTO screentest_classification_correction_history
				(tenant_uuid, failure_id, operator_category, source, corrected_by, corrected_at)
				VALUES (@tenant_uuid, @failure_id, 'GPU', 'direct', 'op-a', NULL)`},
		} {
			if _, err := pool.Exec(t.Context(), tc.sql,
				pgx.NamedArgs{"tenant_uuid": testTenantUUID, "failure_id": failureID}); err == nil {
				t.Errorf("%s: insert succeeded, want NOT NULL violation", tc.name)
			}
		}
		// NULL corrected_by is legal: it means the author is unknown.
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO screentest_classification_correction_history
				(tenant_uuid, failure_id, operator_category, source, corrected_by, corrected_at)
			VALUES (@tenant_uuid, @failure_id, 'GPU', 'direct', NULL, now())`,
			pgx.NamedArgs{"tenant_uuid": testTenantUUID, "failure_id": failureID}); err != nil {
			t.Errorf("NULL corrected_by rejected: %v", err)
		}
		var projectionNullable string
		if err := pool.QueryRow(t.Context(), `
			SELECT is_nullable FROM information_schema.columns
			WHERE table_name = 'screentest_classification_corrections' AND column_name = 'corrected_by'
		`).Scan(&projectionNullable); err != nil {
			t.Fatalf("query projection corrected_by nullability: %v", err)
		}
		if projectionNullable != "YES" {
			t.Errorf("projection corrected_by is_nullable = %q, want YES (both tables share unknown-author semantics)", projectionNullable)
		}
	})

	t.Run("cross-tenant insert rejected", func(t *testing.T) {
		// Pin the FK violation code so an unrelated error can't pass for it.
		const wrongTenant = "00000000-0000-0000-0000-00000000000b"
		if wrongTenant == testTenantUUID {
			t.Fatal("wrong-tenant probe equals testTenantUUID; pick a different probe value")
		}
		_, err := pool.Exec(t.Context(), `
			INSERT INTO screentest_classification_correction_history
				(tenant_uuid, failure_id, operator_category, source, corrected_by, corrected_at)
			VALUES (@wrong_tenant_uuid, @failure_id, 'GPU', 'direct', 'op-b', now())`,
			pgx.NamedArgs{"wrong_tenant_uuid": wrongTenant, "failure_id": failureID})
		var pgErr *pgconn.PgError
		if err == nil || !errors.As(err, &pgErr) || pgErr.Code != "23503" {
			t.Errorf("wrong-tenant insert error = %v, want foreign_key_violation (23503)", err)
		}
	})

	t.Run("parent delete cascades history", func(t *testing.T) {
		if _, err := pool.Exec(t.Context(), `DELETE FROM screentest_test_failures WHERE tenant_uuid = @tenant_uuid AND id = @id`,
			pgx.NamedArgs{"tenant_uuid": testTenantUUID, "id": failureID}); err != nil {
			t.Fatalf("delete parent failure: %v", err)
		}
		var events int
		if err := pool.QueryRow(t.Context(), `
			SELECT count(*) FROM screentest_classification_correction_history
			WHERE tenant_uuid = @tenant_uuid`, pgx.NamedArgs{"tenant_uuid": testTenantUUID}).Scan(&events); err != nil {
			t.Fatalf("count events: %v", err)
		}
		if events != 0 {
			t.Errorf("events after parent delete = %d, want 0 (cascade)", events)
		}
	})

	// Downgrading with a NULL-author projection row must backfill, not fail:
	// SET NOT NULL alone would abort with 23502.
	downFailureID := seedHistoryParentFailure(t, pool, "run-hist-down")
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO screentest_classification_corrections
			(tenant_uuid, failure_id, operator_category, corrected_by)
		VALUES (@tenant_uuid, @failure_id, 'GPU', NULL)`,
		pgx.NamedArgs{"tenant_uuid": testTenantUUID, "failure_id": downFailureID}); err != nil {
		t.Fatalf("seed NULL-author correction: %v", err)
	}

	migrateSchemaTo(t, pool, 227)

	var downCorrectedBy string
	if err := pool.QueryRow(t.Context(), `
		SELECT corrected_by FROM screentest_classification_corrections
		WHERE tenant_uuid = @tenant_uuid AND failure_id = @id`,
		pgx.NamedArgs{"tenant_uuid": testTenantUUID, "id": downFailureID}).Scan(&downCorrectedBy); err != nil {
		t.Fatalf("read backfilled corrected_by: %v", err)
	}
	if downCorrectedBy != "unknown-user" {
		t.Errorf("downgraded corrected_by = %q, want the pre-228 placeholder", downCorrectedBy)
	}
	var tableExists bool
	if err := pool.QueryRow(t.Context(), `
		SELECT EXISTS (SELECT 1 FROM pg_class WHERE relname = 'screentest_classification_correction_history' AND relkind = 'r')
	`).Scan(&tableExists); err != nil {
		t.Fatalf("query table existence: %v", err)
	}
	if tableExists {
		t.Fatal("history table still exists after down-migration to 227")
	}
}

// seedHistoryParentFailure seeds a run/summary/result/failure chain under
// testTenantUUID.
func seedHistoryParentFailure(t *testing.T, pool *pgxpool.Pool, runID string) int64 {
	t.Helper()
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
		pgx.NamedArgs{"tenant_uuid": testTenantUUID, "workflow_id": "wf-" + runID, "run_id": runID}); err != nil {
		t.Fatalf("seed run: %v", err)
	}
	var summaryID, resultID, failureID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_summaries (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
		VALUES (@tenant_uuid, @run_id, now(), '1.0.2', 'SNST', 's3://test/r.json', false) RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": testTenantUUID, "run_id": runID}).Scan(&summaryID); err != nil {
		t.Fatalf("seed summary: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
		VALUES (@tenant_uuid, @summary_id, 'nccl', '', 'FAILED') RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": testTenantUUID, "summary_id": summaryID}).Scan(&resultID); err != nil {
		t.Fatalf("seed result: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_test_failures (tenant_uuid, result_id, test_name, error_message)
		VALUES (@tenant_uuid, @result_id, 'nccl', 'boom') RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": testTenantUUID, "result_id": resultID}).Scan(&failureID); err != nil {
		t.Fatalf("seed failure: %v", err)
	}
	return failureID
}
