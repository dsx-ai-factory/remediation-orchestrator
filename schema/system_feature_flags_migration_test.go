// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package schema_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func TestMigrateTo258NormalizesMaintenanceModeWithoutChangingValue(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 257)

	tenantUUID := uuid.New()
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO tenants (uuid, id, status)
		VALUES (@tenant_uuid, 'system-feature-flag-migration-test', 'active')`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO boolean_feature_flags (
			tenant_uuid, flag_name, flag_value, updated_by, is_system, description
		) VALUES (
			@tenant_uuid, 'maintenance_mode', true, 'test-user', false, 'custom description'
		)`, pgx.NamedArgs{"tenant_uuid": tenantUUID}); err != nil {
		t.Fatalf("seed maintenance_mode feature flag: %v", err)
	}

	schematest.MigrateTo(t, pool, 258)

	flag := readMaintenanceModeFlag(t, pool, tenantUUID)
	if !flag.FlagValue {
		t.Error("migration disabled maintenance_mode")
	}
	if flag.UpdatedBy != "test-user" {
		t.Errorf("migration changed updated_by to %q", flag.UpdatedBy)
	}
	if !flag.IsSystem {
		t.Error("migration did not mark maintenance_mode as a system flag")
	}
	if flag.Description != "Pauses SSH commands on all nodes in the system." {
		t.Errorf("got description %q", flag.Description)
	}
}

func TestMigrateTo258InsertsMaintenanceModeForExistingTenants(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 257)

	tenantUUID := uuid.New()
	deletedTenantUUID := uuid.New()
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO tenants (uuid, id, status, deleted_at)
		VALUES
			(@tenant_uuid, 'system-feature-flag-insert-test', 'active', NULL),
			(@deleted_tenant_uuid, 'system-feature-flag-deleted-test', 'active', now())`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "deleted_tenant_uuid": deletedTenantUUID},
	); err != nil {
		t.Fatalf("seed tenants: %v", err)
	}

	schematest.MigrateTo(t, pool, 258)

	flag := readMaintenanceModeFlag(t, pool, tenantUUID)
	if flag.FlagValue {
		t.Error("migration enabled maintenance_mode")
	}
	if flag.UpdatedBy != "system" {
		t.Errorf("got updated_by %q", flag.UpdatedBy)
	}
	if !flag.IsSystem {
		t.Error("migration did not mark maintenance_mode as a system flag")
	}
	if flag.Description != "Pauses SSH commands on all nodes in the system." {
		t.Errorf("got description %q", flag.Description)
	}

	rows, err := pool.Query(t.Context(), `
		SELECT count(*)
		FROM boolean_feature_flags
		WHERE tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": deletedTenantUUID},
	)
	if err != nil {
		t.Fatalf("query deleted tenant feature flags: %v", err)
	}
	deletedTenantFlags, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[int])
	if err != nil {
		t.Fatalf("count deleted tenant feature flags: %v", err)
	}
	if deletedTenantFlags != 0 {
		t.Errorf("migration created %d feature flags for a deleted tenant", deletedTenantFlags)
	}
}

func readMaintenanceModeFlag(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID) featureFlagRow {
	t.Helper()
	rows, err := pool.Query(t.Context(), `
		SELECT flag_value, updated_by, is_system, description
		FROM boolean_feature_flags
		WHERE tenant_uuid = @tenant_uuid
		  AND flag_name = 'maintenance_mode'
		  AND deleted_at IS NULL`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	)
	if err != nil {
		t.Fatalf("query maintenance_mode feature flag: %v", err)
	}
	flag, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[featureFlagRow])
	if err != nil {
		t.Fatalf("read maintenance_mode feature flag: %v", err)
	}
	return flag
}

type featureFlagRow struct {
	FlagValue   bool   `db:"flag_value"`
	UpdatedBy   string `db:"updated_by"`
	IsSystem    bool   `db:"is_system"`
	Description string `db:"description"`
}
