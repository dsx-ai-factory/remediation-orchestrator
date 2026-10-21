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
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

const dynamicThresholdsActiveLookup = "idx_threshold_active_lookup"

// Migration 180 tenant-scopes screentest_dynamic_thresholds. Seeds an existing
// row before migrating to exercise the backfill + row-preservation path (not
// just an empty-table rebuild), then asserts the compound PK and the widened
// per-tenant unique.
func TestMigrateTo180_TenantScopesDynamicThresholds(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	schematest.MigrateTo(t, pool, 179)
	assertScreentestIndexColumns(t, pool, dynamicThresholdsActiveLookup, "test_name, metric_name, hardware_config, software_config")

	if _, err := pool.Exec(t.Context(), `
		INSERT INTO screentest_dynamic_thresholds (test_name, metric_name, active, generated_at, created_by)
		VALUES (@test_name, @metric_name, TRUE, NOW(), 'migration-test')`,
		pgx.NamedArgs{"test_name": "nccl", "metric_name": "busbw"}); err != nil {
		t.Fatalf("seed pre-180 threshold: %v", err)
	}

	schematest.MigrateTo(t, pool, 180)

	assertScreentestIndexColumns(t, pool, dynamicThresholdsActiveLookup, "tenant_uuid, test_name, metric_name, hardware_config, software_config")

	var pkDef string
	if err := pool.QueryRow(t.Context(), `
		SELECT pg_get_constraintdef(oid)
		FROM pg_constraint
		WHERE conrelid = 'screentest_dynamic_thresholds'::regclass AND contype = 'p'
	`).Scan(&pkDef); err != nil {
		t.Fatalf("query primary key: %v", err)
	}
	if !strings.Contains(pkDef, "(tenant_uuid, id)") {
		t.Errorf("PK = %q, want compound (tenant_uuid, id)", pkDef)
	}

	// The pre-existing row is preserved and backfilled to the default tenant,
	// and the new column is NOT NULL.
	var (
		gotTenant   string
		notNullable string
	)
	if err := pool.QueryRow(t.Context(), `
		SELECT dt.tenant_uuid::text, c.is_nullable
		FROM screentest_dynamic_thresholds dt
		JOIN information_schema.columns c
		  ON c.table_name = 'screentest_dynamic_thresholds' AND c.column_name = 'tenant_uuid'
		WHERE dt.test_name = @test_name`,
		pgx.NamedArgs{"test_name": "nccl"}).Scan(&gotTenant, &notNullable); err != nil {
		t.Fatalf("read backfilled row: %v", err)
	}
	if gotTenant != tenant.DefaultTenantUUID.String() {
		t.Errorf("backfilled tenant_uuid = %s, want default %s", gotTenant, tenant.DefaultTenantUUID)
	}
	if notNullable != "NO" {
		t.Errorf("tenant_uuid is_nullable = %q, want NO", notNullable)
	}
}

// Migration 180 down restores the pre-tenant schema and preserves existing rows.
func TestMigrateTo180_DownRestoresNonTenantSchema(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	schematest.MigrateTo(t, pool, 180)
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO screentest_dynamic_thresholds (test_name, metric_name, active, generated_at, created_by)
		VALUES (@test_name, @metric_name, TRUE, NOW(), 'migration-test')`,
		pgx.NamedArgs{"test_name": "nccl", "metric_name": "busbw"}); err != nil {
		t.Fatalf("seed threshold: %v", err)
	}

	schematest.MigrateTo(t, pool, 179)

	assertScreentestIndexColumns(t, pool, dynamicThresholdsActiveLookup, "test_name, metric_name, hardware_config, software_config")

	var pkDef string
	if err := pool.QueryRow(t.Context(), `
		SELECT pg_get_constraintdef(oid)
		FROM pg_constraint
		WHERE conrelid = 'screentest_dynamic_thresholds'::regclass AND contype = 'p'
	`).Scan(&pkDef); err != nil {
		t.Fatalf("query primary key: %v", err)
	}
	if !strings.Contains(pkDef, "(id)") || strings.Contains(pkDef, "tenant_uuid") {
		t.Errorf("PK = %q, want plain (id)", pkDef)
	}

	var count int
	var tenantColExists bool
	if err := pool.QueryRow(t.Context(), `
		SELECT
			(SELECT COUNT(*) FROM screentest_dynamic_thresholds),
			EXISTS (
				SELECT 1 FROM pg_attribute
				WHERE attrelid = 'screentest_dynamic_thresholds'::regclass
				  AND attname = 'tenant_uuid' AND NOT attisdropped
			)
	`).Scan(&count, &tenantColExists); err != nil {
		t.Fatalf("query post-down state: %v", err)
	}
	if count != 1 {
		t.Errorf("row count after down = %d, want 1 (rows must survive rollback)", count)
	}
	if tenantColExists {
		t.Error("tenant_uuid still exists after 180 down, want column removed")
	}
}
