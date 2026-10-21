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
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema"
	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestMigrateTo190_AddsNonNullAgentTenantOwnership(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 188)
	insertLegacyAgentRun(t, pool, "legacy-workflow", "legacy-run")

	schematest.MigrateTo(t, pool, 190)

	var hasMissingValue bool
	var missingValue string
	if err := pool.QueryRow(t.Context(), `
		SELECT atthasmissing, COALESCE(attmissingval::text, '')
		FROM pg_attribute
		WHERE attrelid = 'agent_runs'::regclass
		  AND attname = 'tenant_uuid'
		  AND NOT attisdropped
	`).Scan(&hasMissingValue, &missingValue); err != nil {
		t.Fatalf("query agent tenant UUID missing value: %v", err)
	}
	if !hasMissingValue {
		t.Fatal("agent_runs.tenant_uuid atthasmissing = false, want true")
	}
	wantMissingValue := "{" + tenant.DefaultTenantUUID.String() + "}"
	if missingValue != wantMissingValue {
		t.Fatalf("agent_runs.tenant_uuid attmissingval = %q, want %q", missingValue, wantMissingValue)
	}

	assertAgentTenantSchema(t, pool)
	assertAgentRunTenantUUID(t, pool, "legacy-workflow", "legacy-run", tenant.DefaultTenantUUID.String())

	insertLegacyAgentRun(t, pool, "old-writer-workflow", "old-writer-run")
	assertAgentRunTenantUUID(t, pool, "old-writer-workflow", "old-writer-run", tenant.DefaultTenantUUID.String())

	insertNonDefaultTenantAgentRun(t, pool, "tenant-workflow", "tenant-run")
	assertAgentRunTenantUUID(t, pool, "tenant-workflow", "tenant-run", schematest.TestTenantUUID)

	_, err := pool.Exec(t.Context(), `
		INSERT INTO agent_runs (
			tenant_uuid, workflow_id, run_id, initial_prompt, status, started_at, indexed_by_version
		) VALUES (
			NULL, 'null-workflow', 'null-run', 'null prompt', 'RUNNING', NOW(), 1
		)
	`)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23502" || pgErr.TableName != "agent_runs" || pgErr.ColumnName != "tenant_uuid" {
		t.Fatalf("insert agent run with NULL tenant_uuid failed with %v, want agent_runs.tenant_uuid NOT NULL violation", err)
	}
}

func TestMigrateTo190_DownRestoresAgentTenantlessSchema(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 188)
	insertLegacyAgentRun(t, pool, "legacy-workflow", "legacy-run")
	schematest.MigrateTo(t, pool, 190)

	schematest.MigrateTo(t, pool, 188)

	assertMigrationVersion(t, pool, 188)
	var tenantColumnExists bool
	var runCount int
	if err := pool.QueryRow(t.Context(), `
		SELECT
			EXISTS (
				SELECT 1
				FROM pg_attribute
				WHERE attrelid = 'agent_runs'::regclass
				  AND attname = 'tenant_uuid'
				  AND NOT attisdropped
			),
			(
				SELECT COUNT(*)
				FROM agent_runs
				WHERE workflow_id = 'legacy-workflow'
				  AND run_id = 'legacy-run'
			)
	`).Scan(&tenantColumnExists, &runCount); err != nil {
		t.Fatalf("query rolled-back agent tenant schema: %v", err)
	}
	if tenantColumnExists {
		t.Fatal("agent_runs.tenant_uuid exists after migration 190 down")
	}
	if runCount != 1 {
		t.Fatalf("legacy agent run count after migration 190 down = %d, want 1", runCount)
	}

	schematest.MigrateTo(t, pool, 190)

	assertMigrationVersion(t, pool, 190)
	assertAgentTenantSchema(t, pool)
	assertAgentRunTenantUUID(t, pool, "legacy-workflow", "legacy-run", tenant.DefaultTenantUUID.String())
}

func TestMigrateTo191_AddsAgentTenantRunIndex(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 190)
	insertLegacyAgentRun(t, pool, "legacy-workflow", "legacy-run")

	insertNonDefaultTenantAgentRun(t, pool, "tenant-workflow", "tenant-run")

	schematest.MigrateTo(t, pool, 191)

	assertMigrationVersion(t, pool, 191)
	assertAgentTenantRunIndex(t, pool)
	assertUniqueConstraintColumns(t, pool, "agent_runs", "agent_runs_workflow_id_run_id_key", "workflow_id,run_id")

	schematest.MigrateTo(t, pool, 190)

	assertMigrationVersion(t, pool, 190)
	assertIndexMissing(t, pool, "agent_runs_tenant_workflow_run_key")
	assertAgentTenantSchema(t, pool)
	assertAgentRunTenantUUID(t, pool, "legacy-workflow", "legacy-run", tenant.DefaultTenantUUID.String())
	assertAgentRunTenantUUID(t, pool, "tenant-workflow", "tenant-run", schematest.TestTenantUUID)

	schematest.MigrateTo(t, pool, 191)

	assertMigrationVersion(t, pool, 191)
	assertAgentTenantRunIndex(t, pool)
}

func TestMigrateTo191_RebuildsExistingAgentTenantRunIndex(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, pool *pgxpool.Pool)
	}{
		{
			name: "valid",
			prepare: func(t *testing.T, pool *pgxpool.Pool) {
				t.Helper()
				_, err := pool.Exec(t.Context(), `
					CREATE UNIQUE INDEX CONCURRENTLY agent_runs_tenant_workflow_run_key
						ON agent_runs (tenant_uuid, workflow_id, run_id)
				`)
				if err != nil {
					t.Fatalf("create valid same-name agent tenant run index: %v", err)
				}
			},
		},
		{
			name: "invalid",
			prepare: func(t *testing.T, pool *pgxpool.Pool) {
				t.Helper()
				_, err := pool.Exec(t.Context(), `
					CREATE UNIQUE INDEX CONCURRENTLY agent_runs_tenant_workflow_run_key
						ON agent_runs ((1 / (id - id)))
				`)
				if err == nil {
					t.Fatal("created invalid same-name agent tenant run index, want division-by-zero failure")
				}

				var valid bool
				if err := pool.QueryRow(t.Context(), `
					SELECT i.indisvalid
					FROM pg_index i
					JOIN pg_class index_class ON index_class.oid = i.indexrelid
					JOIN pg_namespace index_namespace ON index_namespace.oid = index_class.relnamespace
					WHERE index_namespace.nspname = 'public'
					  AND index_class.relname = 'agent_runs_tenant_workflow_run_key'
				`).Scan(&valid); err != nil {
					t.Fatalf("query invalid same-name agent tenant run index: %v", err)
				}
				if valid {
					t.Fatal("invalid same-name agent tenant run index indisvalid = true, want false")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool := dbtest.NewMaestroTestDBNoMigrate(t)
			schematest.MigrateTo(t, pool, 190)
			insertLegacyAgentRun(t, pool, "legacy-workflow", "legacy-run")
			tt.prepare(t, pool)

			schematest.MigrateTo(t, pool, 191)

			assertMigrationVersion(t, pool, 191)
			assertAgentTenantRunIndex(t, pool)
		})
	}
}

func TestMigrateTo210_DropsGlobalAgentRunUniqueness(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 209)

	assertUniqueConstraintColumns(t, pool, "agent_runs", "agent_runs_workflow_id_run_id_key", "workflow_id,run_id")
	assertAgentTenantRunIndex(t, pool)

	schematest.MigrateTo(t, pool, 210)

	assertMigrationVersion(t, pool, 210)
	assertConstraintMissing(t, pool, "agent_runs", "agent_runs_workflow_id_run_id_key")
	assertAgentTenantRunIndex(t, pool)

	schematest.MigrateTo(t, pool, 209)

	assertMigrationVersion(t, pool, 209)
	assertUniqueConstraintColumns(t, pool, "agent_runs", "agent_runs_workflow_id_run_id_key", "workflow_id,run_id")
	assertAgentTenantRunIndex(t, pool)

	schematest.MigrateTo(t, pool, 210)

	assertMigrationVersion(t, pool, 210)
	assertConstraintMissing(t, pool, "agent_runs", "agent_runs_workflow_id_run_id_key")
	assertAgentTenantRunIndex(t, pool)
}

func TestMigrateTo210_DownFailsSafelyAfterTenantIdentitiesDiverge(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 210)
	insertLegacyAgentRun(t, pool, "shared-workflow", "shared-run")
	insertNonDefaultTenantAgentRun(t, pool, "shared-workflow", "shared-run")

	snapshotRows := func() string {
		t.Helper()
		var rows string
		if err := pool.QueryRow(t.Context(), `
			SELECT COALESCE(jsonb_agg(to_jsonb(r) ORDER BY r.tenant_uuid)::text, '[]')
			FROM agent_runs r
			WHERE r.workflow_id = 'shared-workflow'
			  AND r.run_id = 'shared-run'
		`).Scan(&rows); err != nil {
			t.Fatalf("snapshot tenant-divergent Agent runs: %v", err)
		}
		return rows
	}

	beforeRows := snapshotRows()
	err := schema.MigrateTo(t.Context(), slogt.New(t), pool.Config().ConnString(), 209)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" || pgErr.TableName != "agent_runs" || pgErr.ConstraintName != "agent_runs_workflow_id_run_id_key" {
		t.Fatalf("migration 210 down failed with %v, want agent_runs_workflow_id_run_id_key unique violation", err)
	}

	assertMigrationVersion(t, pool, 210)
	if afterRows := snapshotRows(); afterRows != beforeRows {
		t.Fatal("migration 210 down failure changed tenant-divergent Agent runs")
	}
	assertConstraintMissing(t, pool, "agent_runs", "agent_runs_workflow_id_run_id_key")
	assertAgentTenantRunIndex(t, pool)
}

const (
	wantFailureIndexDef = "CREATE INDEX idx_agent_runs_debug_metadata_failure_id ON public.agent_runs USING btree (tenant_uuid, ((debug_metadata ->> 'failure_id'::text))) WHERE (debug_metadata ? 'failure_id'::text)"
	wantSummaryIndexDef = "CREATE INDEX idx_agent_runs_debug_metadata_summary_id ON public.agent_runs USING btree (tenant_uuid, ((debug_metadata ->> 'summary_id'::text))) WHERE (debug_metadata ? 'summary_id'::text)"
)

func TestMigrateTo212_AddsDebugMetadataIndexes(t *testing.T) {
	// debug_metadata is arbitrary caller-supplied JSONB, so the index must build
	// over values that are not integers and keep accepting them afterwards.
	hostileDebugMetadata := []string{
		`{"failure_id": 42}`,
		`{"failure_id": "not-a-number"}`,
		`{"failure_id": 42.5}`,
		`{"failure_id": {"nested": 1}}`,
		`{"summary_id": "also-not-a-number"}`,
	}

	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 211)
	assertIndexMissing(t, pool, "idx_agent_runs_debug_metadata_failure_id")
	assertIndexMissing(t, pool, "idx_agent_runs_debug_metadata_summary_id")
	for i, meta := range hostileDebugMetadata {
		insertAgentRunWithDebugMetadata(t, pool, fmt.Sprintf("pre-migrate-%d", i), meta)
	}

	schematest.MigrateTo(t, pool, 212)

	for i, meta := range hostileDebugMetadata {
		insertAgentRunWithDebugMetadata(t, pool, fmt.Sprintf("post-migrate-%d", i), meta)
	}

	assertMigrationVersion(t, pool, 212)
	assertAgentDebugMetadataIndex(t, pool, "idx_agent_runs_debug_metadata_failure_id", wantFailureIndexDef)
	assertAgentDebugMetadataIndex(t, pool, "idx_agent_runs_debug_metadata_summary_id", wantSummaryIndexDef)
}

func TestMigrateTo212_DownDropsDebugMetadataIndexes(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 212)

	schematest.MigrateTo(t, pool, 211)

	assertMigrationVersion(t, pool, 211)
	assertIndexMissing(t, pool, "idx_agent_runs_debug_metadata_failure_id")
	assertIndexMissing(t, pool, "idx_agent_runs_debug_metadata_summary_id")

	schematest.MigrateTo(t, pool, 212)

	assertMigrationVersion(t, pool, 212)
	assertAgentDebugMetadataIndex(t, pool, "idx_agent_runs_debug_metadata_failure_id", wantFailureIndexDef)
	assertAgentDebugMetadataIndex(t, pool, "idx_agent_runs_debug_metadata_summary_id", wantSummaryIndexDef)
}

func insertAgentRunWithDebugMetadata(t *testing.T, pool *pgxpool.Pool, runID, debugMetadata string) {
	t.Helper()
	_, err := pool.Exec(t.Context(), `
		INSERT INTO agent_runs (
			workflow_id, run_id, initial_prompt, debug_metadata, status, started_at, indexed_by_version
		) VALUES (
			'classification-workflow', @run_id, 'prompt', @debug_metadata::jsonb, 'RUNNING', NOW(), 1
		)
	`, pgx.NamedArgs{
		"run_id":         runID,
		"debug_metadata": debugMetadata,
	})
	if err != nil {
		t.Fatalf("insert agent run %s with debug_metadata %s: %v", runID, debugMetadata, err)
	}
}

func assertAgentDebugMetadataIndex(t *testing.T, pool *pgxpool.Pool, indexName, wantDefinition string) {
	t.Helper()
	var valid bool
	var definition string
	if err := pool.QueryRow(t.Context(), `
		SELECT i.indisvalid, pg_get_indexdef(i.indexrelid, 0, false)
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		WHERE c.relname = @index_name
	`, pgx.NamedArgs{"index_name": indexName}).Scan(&valid, &definition); err != nil {
		t.Fatalf("query %s: %v", indexName, err)
	}
	if !valid {
		t.Fatalf("%s indisvalid = false, want true", indexName)
	}
	if definition != wantDefinition {
		t.Fatalf("%s definition =\n  %q\nwant\n  %q", indexName, definition, wantDefinition)
	}
}

func insertLegacyAgentRun(t *testing.T, pool *pgxpool.Pool, workflowID, runID string) {
	t.Helper()
	_, err := pool.Exec(t.Context(), `
		INSERT INTO agent_runs (
			workflow_id, run_id, initial_prompt, status, started_at, indexed_by_version
		) VALUES (
			@workflow_id, @run_id, 'legacy prompt', 'RUNNING', NOW(), 1
		)
	`, pgx.NamedArgs{
		"workflow_id": workflowID,
		"run_id":      runID,
	})
	if err != nil {
		t.Fatalf("insert legacy agent run: %v", err)
	}
}

func insertNonDefaultTenantAgentRun(t *testing.T, pool *pgxpool.Pool, workflowID, runID string) {
	t.Helper()
	_, err := pool.Exec(t.Context(), `
		INSERT INTO agent_runs (
			tenant_uuid, workflow_id, run_id, initial_prompt, status, started_at, indexed_by_version
		) VALUES (
			@tenant_uuid, @workflow_id, @run_id, 'tenant prompt', 'RUNNING', NOW(), 1
		)
	`, pgx.NamedArgs{
		"tenant_uuid": schematest.TestTenantUUID,
		"workflow_id": workflowID,
		"run_id":      runID,
	})
	if err != nil {
		t.Fatalf("insert tenant agent run %s/%s: %v", workflowID, runID, err)
	}
}

func assertAgentTenantSchema(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	assertTenantUUIDColumn(t, pool, "agent_runs", true, true)
	assertConstraintMissing(t, pool, "agent_runs", "agent_runs_tenant_uuid_not_null")
}

func assertAgentRunTenantUUID(t *testing.T, pool *pgxpool.Pool, workflowID, runID, want string) {
	t.Helper()
	var got string
	if err := pool.QueryRow(t.Context(), `
		SELECT tenant_uuid::text
		FROM agent_runs
		WHERE workflow_id = @workflow_id
		  AND run_id = @run_id
	`, pgx.NamedArgs{
		"workflow_id": workflowID,
		"run_id":      runID,
	}).Scan(&got); err != nil {
		t.Fatalf("query agent run tenant UUID: %v", err)
	}
	if got != want {
		t.Fatalf("agent run %s/%s tenant_uuid = %q, want %q", workflowID, runID, got, want)
	}
}

func assertAgentTenantRunIndex(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var valid bool
	var ready bool
	var definition string
	var constraintOwned bool
	if err := pool.QueryRow(t.Context(), `
		SELECT
			i.indisvalid,
			i.indisready,
			pg_get_indexdef(i.indexrelid, 0, false),
			EXISTS (
				SELECT 1
				FROM pg_constraint c
				WHERE c.conindid = i.indexrelid
			)
		FROM pg_index i
		WHERE i.indexrelid = 'public.agent_runs_tenant_workflow_run_key'::regclass
	`).Scan(
		&valid,
		&ready,
		&definition,
		&constraintOwned,
	); err != nil {
		t.Fatalf("query agent tenant run index: %v", err)
	}
	if !valid {
		t.Fatal("agent_runs_tenant_workflow_run_key indisvalid = false, want true")
	}
	if !ready {
		t.Fatal("agent_runs_tenant_workflow_run_key indisready = false, want true")
	}
	const wantDefinition = "CREATE UNIQUE INDEX agent_runs_tenant_workflow_run_key ON public.agent_runs USING btree (tenant_uuid, workflow_id, run_id)"
	if definition != wantDefinition {
		t.Fatalf("agent_runs_tenant_workflow_run_key definition = %q, want %q", definition, wantDefinition)
	}
	if constraintOwned {
		t.Fatal("agent_runs_tenant_workflow_run_key is owned by a constraint, want standalone index")
	}
}
