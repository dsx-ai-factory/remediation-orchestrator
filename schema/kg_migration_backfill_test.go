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
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/tern/v2/migrate"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema"
	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestMigrateTo160_RepairsDefaultKnowledgeGraphTenantUUID(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 159)
	seedLegacyKnowledgeGraphFacts(t, pool)

	schematest.MigrateTo(t, pool, 160)

	assertKnowledgeGraphCounts(t, pool, 2, 2)
	assertKnowledgeGraphTenantUUIDs(t, pool, tenant.DefaultTenantUUID.String())
	assertKnowledgeGraphTenantSchema(t, pool)
}

func TestMigrateTo160_RepairsExplicitNullKnowledgeGraphTenantUUID(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 159)
	seedLegacyKnowledgeGraphFacts(t, pool)
	_, err := pool.Exec(t.Context(), `
		ALTER TABLE knowledgegraph_facts ADD COLUMN tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
		UPDATE knowledgegraph_facts
		SET tenant_uuid = NULL
		WHERE system = 'slurm'
	`)
	if err != nil {
		t.Fatalf("seed explicit null knowledge graph tenant UUID: %v", err)
	}

	var nullTenantUUIDs int
	if err := pool.QueryRow(t.Context(), `
		SELECT COUNT(*)
		FROM knowledgegraph_facts
		WHERE tenant_uuid IS NULL
	`).Scan(&nullTenantUUIDs); err != nil {
		t.Fatalf("count explicit null knowledge graph tenant UUIDs: %v", err)
	}
	if nullTenantUUIDs != 1 {
		t.Fatalf("explicit null knowledge graph tenant UUID count = %d, want 1", nullTenantUUIDs)
	}

	schematest.MigrateTo(t, pool, 160)

	assertKnowledgeGraphCounts(t, pool, 2, 2)
	assertKnowledgeGraphTenantUUIDs(t, pool, tenant.DefaultTenantUUID.String())
	assertKnowledgeGraphTenantSchema(t, pool)
}

func TestMigrateTo160_DoesNotInferTenantFromNodeHistory(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 159)
	seedLegacyKnowledgeGraphFacts(t, pool)
	_, err := pool.Exec(t.Context(), `
		INSERT INTO node_history (tenant_uuid, hostname, workflow_id, event_type)
		VALUES (@tenant_uuid::uuid, @hostname, @workflow_id, 'SEEN')
	`, pgx.NamedArgs{
		"tenant_uuid": schematest.TestTenantUUID,
		"hostname":    "slurm-host",
		"workflow_id": "producer-evidence-workflow",
	})
	if err != nil {
		t.Fatalf("seed node_history tenant evidence: %v", err)
	}

	schematest.MigrateTo(t, pool, 160)

	assertKnowledgeGraphCounts(t, pool, 2, 2)
	assertKnowledgeGraphTenantUUIDs(t, pool, tenant.DefaultTenantUUID.String())
	assertKnowledgeGraphTenantSchema(t, pool)
}

func TestMigrateTo166_AddsNotValidTenantUUIDCheckForLightweight160(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 159)
	seedLegacyKnowledgeGraphFacts(t, pool)
	seedLightweightKnowledgeGraphTenantMigrationState(t, pool)
	schematest.MigrateTo(t, pool, 164)
	seedNullableKnowledgeGraphTenantUUID(t, pool)

	schematest.MigrateTo(t, pool, 166)

	assertKnowledgeGraphCounts(t, pool, 2, 2)
	assertTenantUUIDColumn(t, pool, "knowledgegraph_facts", false, true)
	assertKnowledgeGraphTenantIndex(t, pool)
	assertKnowledgeGraphConstraintColumns(t, pool, "system,system_key,valid_at")
	assertKnowledgeGraphTenantNotNullCheckNotValid(t, pool)

	_, err := pool.Exec(t.Context(), `
		INSERT INTO knowledgegraph_facts (tenant_uuid, system, system_key)
		VALUES (NULL, 'inventory', 'new-null-tenant-row')
	`)
	if err == nil {
		t.Fatal("inserted explicit NULL tenant_uuid after migration 166, want check constraint failure")
	}
	if !strings.Contains(err.Error(), "knowledgegraph_facts_tenant_uuid_not_null") {
		t.Fatalf("insert explicit NULL tenant_uuid failed with %v, want tenant UUID check failure", err)
	}
}

func TestMigrateTo167_RepairsExistingNullTenantUUIDsFromLightweight160(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 159)
	seedLegacyKnowledgeGraphFacts(t, pool)
	seedLightweightKnowledgeGraphTenantMigrationState(t, pool)
	schematest.MigrateTo(t, pool, 164)
	seedNullableKnowledgeGraphTenantUUID(t, pool)

	schematest.MigrateTo(t, pool, 167)

	assertKnowledgeGraphCounts(t, pool, 2, 2)
	assertKnowledgeGraphTenantUUIDs(t, pool, tenant.DefaultTenantUUID.String())
	assertTenantUUIDColumn(t, pool, "knowledgegraph_facts", false, true)
	assertKnowledgeGraphTenantIndex(t, pool)
	assertKnowledgeGraphConstraintColumns(t, pool, "system,system_key,valid_at")
	assertKnowledgeGraphTenantNotNullCheckNotValid(t, pool)
}

func TestMigrateTo168_RepairsNullableTenantUUIDFromLightweight160(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 159)
	seedLegacyKnowledgeGraphFacts(t, pool)
	seedLightweightKnowledgeGraphTenantMigrationState(t, pool)
	schematest.MigrateTo(t, pool, 164)
	seedNullableKnowledgeGraphTenantUUID(t, pool)

	schematest.MigrateTo(t, pool, 168)

	assertKnowledgeGraphCounts(t, pool, 2, 2)
	assertKnowledgeGraphTenantUUIDs(t, pool, tenant.DefaultTenantUUID.String())
	assertKnowledgeGraphTenantColumnAndIndex(t, pool)
	assertKnowledgeGraphConstraintColumns(t, pool, "system,system_key,valid_at")
	assertConstraintMissing(t, pool, "knowledgegraph_facts", "knowledgegraph_facts_tenant_uuid_not_null")
}

func TestMigrateTo160_AllowsTenantScopedKnowledgeGraphRanges(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 160)

	seedTenantKnowledgeGraphFact(t, pool, tenant.DefaultTenantUUID.String(), "slurm", "shared-node", "default-hostname")
	seedTenantKnowledgeGraphFact(t, pool, schematest.TestTenantUUID, "slurm", "shared-node", "tenant-hostname")

	_, err := pool.Exec(t.Context(), `
		INSERT INTO knowledgegraph_facts (tenant_uuid, system, system_key)
		VALUES (@tenant_uuid::uuid, @system, @system_key)
	`, pgx.NamedArgs{
		"tenant_uuid": tenant.DefaultTenantUUID.String(),
		"system":      "slurm",
		"system_key":  "shared-node",
	})
	if err == nil {
		t.Fatal("same-tenant overlapping knowledge graph fact succeeded, want no_overlapping_ranges failure")
	}
	if !strings.Contains(err.Error(), "no_overlapping_ranges") {
		t.Fatalf("same-tenant overlapping knowledge graph fact failed with %v, want no_overlapping_ranges failure", err)
	}

	assertKnowledgeGraphTenantSchema(t, pool)
}

func TestMigrateTo160_DownRestoresTenantBlindKnowledgeGraphSchema(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 159)
	seedLegacyKnowledgeGraphFacts(t, pool)
	schematest.MigrateTo(t, pool, 160)

	schematest.MigrateTo(t, pool, 159)

	assertKnowledgeGraphCounts(t, pool, 2, 2)
	var tenantColumnExists bool
	if err := pool.QueryRow(t.Context(), `
		SELECT EXISTS (
			SELECT 1
			FROM pg_attribute
			WHERE attrelid = 'knowledgegraph_facts'::regclass
			  AND attname = 'tenant_uuid'
			  AND NOT attisdropped
		)
	`).Scan(&tenantColumnExists); err != nil {
		t.Fatalf("query knowledge graph tenant_uuid column existence: %v", err)
	}
	if tenantColumnExists {
		t.Fatal("knowledgegraph_facts.tenant_uuid exists after migration 160 down, want column removed")
	}

	assertIndexMissing(t, pool, "idx_kg_facts_tenant_system_key")
	assertKnowledgeGraphConstraintColumns(t, pool, "system,system_key,valid_at")
}

func TestMigrateTo160_DownFailsSafelyForTenantScopedKnowledgeGraphRanges(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 160)
	seedTenantKnowledgeGraphFact(t, pool, tenant.DefaultTenantUUID.String(), "slurm", "shared-node", "default-hostname")
	seedTenantKnowledgeGraphFact(t, pool, schematest.TestTenantUUID, "slurm", "shared-node", "tenant-hostname")

	err := schema.MigrateTo(t.Context(), slogt.New(t), pool.Config().ConnString(), 159)
	if err == nil {
		t.Fatal("migration 160 down succeeded with tenant-scoped overlapping knowledge graph facts, want failure")
	}
	if !strings.Contains(err.Error(), "no_overlapping_ranges") {
		t.Fatalf("migration 160 down failed with %v, want no_overlapping_ranges failure", err)
	}

	assertMigrationVersion(t, pool, 160)
	assertKnowledgeGraphCounts(t, pool, 2, 2)
	assertKnowledgeGraphTenantSchema(t, pool)
}

func TestMigrate_PreservesDefaultKnowledgeGraphFromFull160(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 159)
	seedLegacyKnowledgeGraphFacts(t, pool)
	schematest.MigrateTo(t, pool, 160)
	seedTenantKnowledgeGraphFact(t, pool, tenant.DefaultTenantUUID.String(), "slurm", "default-node", "default-hostname")

	schematest.MigrateTo(t, pool, 168)

	assertKnowledgeGraphCounts(t, pool, 3, 3)
	assertKnowledgeGraphTenantUUIDs(t, pool, tenant.DefaultTenantUUID.String())
	assertKnowledgeGraphTenantSchema(t, pool)
	assertConstraintMissing(t, pool, "knowledgegraph_facts", "knowledgegraph_facts_tenant_uuid_not_null")
}

func TestMigrateTo166_DownDropsTransientTenantUUIDCheck(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 159)
	seedLegacyKnowledgeGraphFacts(t, pool)
	seedLightweightKnowledgeGraphTenantMigrationState(t, pool)
	schematest.MigrateTo(t, pool, 164)
	seedNullableKnowledgeGraphTenantUUID(t, pool)
	schematest.MigrateTo(t, pool, 166)

	schematest.MigrateTo(t, pool, 165)

	assertMigrationVersion(t, pool, 165)
	assertKnowledgeGraphCounts(t, pool, 2, 2)
	assertTenantUUIDColumn(t, pool, "knowledgegraph_facts", false, true)
	assertKnowledgeGraphTenantIndex(t, pool)
	assertKnowledgeGraphConstraintColumns(t, pool, "system,system_key,valid_at")
	assertConstraintMissing(t, pool, "knowledgegraph_facts", "knowledgegraph_facts_tenant_uuid_not_null")
}

func TestMigrateTo168_DownIsIrreversible(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 159)
	seedLegacyKnowledgeGraphFacts(t, pool)
	seedLightweightKnowledgeGraphTenantMigrationState(t, pool)
	schematest.MigrateTo(t, pool, 164)
	seedNullableKnowledgeGraphTenantUUID(t, pool)
	schematest.MigrateTo(t, pool, 168)

	err := schema.MigrateTo(t.Context(), slogt.New(t), pool.Config().ConnString(), 167)
	var irreversibleErr migrate.IrreversibleMigrationError
	if !errors.As(err, &irreversibleErr) {
		t.Fatalf("migration 168 down returned %v, want migrate.IrreversibleMigrationError", err)
	}

	assertMigrationVersion(t, pool, 168)
	assertKnowledgeGraphTenantColumnAndIndex(t, pool)
	assertKnowledgeGraphConstraintColumns(t, pool, "system,system_key,valid_at")
}

func seedLegacyKnowledgeGraphFacts(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(t.Context(), `
		WITH inserted AS (
			INSERT INTO knowledgegraph_facts (system, system_key)
			VALUES
				('slurm', 'shared-node'),
				('inventory', 'shared-node')
			RETURNING fact_id, system
		)
		INSERT INTO knowledgegraph_properties (fact_id, prop_type, prop_value)
		SELECT fact_id, 'hostname', system || '-host'
		FROM inserted
	`)
	if err != nil {
		t.Fatalf("seed legacy knowledge graph facts: %v", err)
	}
}

func seedLightweightKnowledgeGraphTenantMigrationState(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(t.Context(), `
		ALTER TABLE knowledgegraph_facts ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
		ALTER TABLE knowledgegraph_facts ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
		CREATE INDEX IF NOT EXISTS idx_kg_facts_tenant_system_key
			ON knowledgegraph_facts (tenant_uuid, system, system_key);
		UPDATE db_version SET version = 160;
	`)
	if err != nil {
		t.Fatalf("seed lightweight knowledge graph tenant migration state: %v", err)
	}
}

func seedNullableKnowledgeGraphTenantUUID(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	tag, err := pool.Exec(t.Context(), `
		UPDATE knowledgegraph_facts
		SET tenant_uuid = NULL
		WHERE system = 'slurm'
	`)
	if err != nil {
		t.Fatalf("seed nullable knowledge graph tenant UUID: %v", err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatalf("nullable knowledge graph tenant UUID rows affected = %d, want 1", tag.RowsAffected())
	}
}

func assertKnowledgeGraphTenantSchema(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	assertKnowledgeGraphTenantColumnAndIndex(t, pool)
	assertKnowledgeGraphConstraintColumns(t, pool, "tenant_uuid,system,system_key,valid_at")
}

func assertKnowledgeGraphTenantColumnAndIndex(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	assertTenantUUIDColumn(t, pool, "knowledgegraph_facts", true, true)
	assertKnowledgeGraphTenantIndex(t, pool)
}

func assertKnowledgeGraphTenantIndex(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var tenantIndexValid bool
	err := pool.QueryRow(t.Context(), `
		SELECT COALESCE((
			SELECT i.indisvalid
			FROM pg_index i
			JOIN pg_class c ON c.oid = i.indexrelid
			WHERE c.relname = 'idx_kg_facts_tenant_system_key'
		), false)
	`).Scan(&tenantIndexValid)
	if err != nil {
		t.Fatalf("query knowledge graph tenant index: %v", err)
	}
	if !tenantIndexValid {
		t.Fatal("idx_kg_facts_tenant_system_key valid = false, want true")
	}
}

func assertKnowledgeGraphTenantNotNullCheckNotValid(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	exists, validated := schematest.QueryConstraint(t, pool, "knowledgegraph_facts", "knowledgegraph_facts_tenant_uuid_not_null")
	if !exists {
		t.Fatal("knowledgegraph_facts_tenant_uuid_not_null missing")
	}
	if validated {
		t.Fatal("knowledgegraph_facts_tenant_uuid_not_null convalidated = true, want false")
	}
}

func assertKnowledgeGraphConstraintColumns(t *testing.T, pool *pgxpool.Pool, wantColumns string) {
	t.Helper()
	var definition string
	var columns string
	var deferrable bool
	var initiallyDeferred bool
	err := pool.QueryRow(t.Context(), `
		SELECT
			pg_get_constraintdef(c.oid),
			string_agg(a.attname, ',' ORDER BY constraint_key.ordinality),
			c.condeferrable,
			c.condeferred
		FROM pg_constraint c
		JOIN unnest(c.conkey) WITH ORDINALITY AS constraint_key(attnum, ordinality)
		  ON true
		JOIN pg_attribute a
		  ON a.attrelid = c.conrelid
		 AND a.attnum = constraint_key.attnum
		WHERE c.conrelid = 'knowledgegraph_facts'::regclass
		  AND c.conname = 'no_overlapping_ranges'
		GROUP BY c.oid, c.condeferrable, c.condeferred
	`).Scan(&definition, &columns, &deferrable, &initiallyDeferred)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			t.Fatal("no_overlapping_ranges constraint missing")
		}
		t.Fatalf("query knowledge graph tenant constraint: %v", err)
	}
	if columns != wantColumns {
		t.Fatalf("no_overlapping_ranges columns = %q, want %q; definition = %q", columns, wantColumns, definition)
	}
	if !deferrable || !initiallyDeferred {
		t.Fatalf("no_overlapping_ranges deferrable = %t, initially deferred = %t, want true/true; definition = %q", deferrable, initiallyDeferred, definition)
	}
}

func seedTenantKnowledgeGraphFact(t *testing.T, pool *pgxpool.Pool, tenantUUID, system, systemKey, hostname string) {
	t.Helper()
	_, err := pool.Exec(t.Context(), `
		WITH inserted AS (
			INSERT INTO knowledgegraph_facts (tenant_uuid, system, system_key)
			VALUES
				(@tenant_uuid::uuid, @system, @system_key)
			RETURNING fact_id
		)
		INSERT INTO knowledgegraph_properties (fact_id, prop_type, prop_value)
		SELECT fact_id, 'hostname', @hostname
		FROM inserted
	`, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"system":      system,
		"system_key":  systemKey,
		"hostname":    hostname,
	})
	if err != nil {
		t.Fatalf("seed tenant knowledge graph fact: %v", err)
	}
}

func assertKnowledgeGraphTenantUUIDs(t *testing.T, pool *pgxpool.Pool, want string) {
	t.Helper()
	rows, err := pool.Query(t.Context(), `
		SELECT fact_id, tenant_uuid::text
		FROM knowledgegraph_facts
		ORDER BY fact_id
	`)
	if err != nil {
		t.Fatalf("query knowledge graph tenant UUIDs: %v", err)
	}
	defer rows.Close()

	count := 0
	for rows.Next() {
		var factID int64
		var tenantUUID string
		if err := rows.Scan(&factID, &tenantUUID); err != nil {
			t.Fatalf("scan knowledge graph tenant UUID: %v", err)
		}
		count++
		if tenantUUID != want {
			t.Errorf("fact %d tenant_uuid = %s, want %s", factID, tenantUUID, want)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate knowledge graph tenant UUIDs: %v", err)
	}
	if count == 0 {
		t.Fatal("knowledge graph facts: got 0 rows, want at least 1")
	}
}

func assertKnowledgeGraphCounts(t *testing.T, pool *pgxpool.Pool, wantFacts, wantProperties int) {
	t.Helper()
	var gotFacts int
	var gotProperties int
	if err := pool.QueryRow(t.Context(), `
		SELECT
			(SELECT COUNT(*) FROM knowledgegraph_facts),
			(SELECT COUNT(*) FROM knowledgegraph_properties)
	`).Scan(&gotFacts, &gotProperties); err != nil {
		t.Fatalf("count knowledge graph rows: %v", err)
	}
	if gotFacts != wantFacts {
		t.Fatalf("knowledgegraph_facts row count = %d, want %d", gotFacts, wantFacts)
	}
	if gotProperties != wantProperties {
		t.Fatalf("knowledgegraph_properties row count = %d, want %d", gotProperties, wantProperties)
	}
}
