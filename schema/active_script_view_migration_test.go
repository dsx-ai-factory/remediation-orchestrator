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

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema"
	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func TestActiveScriptViewSelectsLegacyThenActiveRelease(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 216)
	tenantUUID := insertReleaseStorageTenant(t, pool, "active-view")

	if _, err := pool.Exec(t.Context(), `
		INSERT INTO scripts (tenant_uuid, name, contents, created_at)
		VALUES
			(@tenant_uuid, 'shared.star', 'old legacy', '2025-01-01T00:00:00Z'),
			(@tenant_uuid, 'shared.star', 'new legacy', '2025-01-02T00:00:00Z'),
			(@tenant_uuid, 'legacy-only.star', 'legacy only', '2025-01-02T00:00:00Z')`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	); err != nil {
		t.Fatalf("insert legacy scripts: %v", err)
	}

	releaseID := insertScriptRelease(t, pool, tenantUUID, 1)
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO scripts (tenant_uuid, script_release_id, name, contents)
		VALUES
			(@tenant_uuid, @release_id, 'shared.star', 'release contents'),
			(@tenant_uuid, @release_id, 'release-only.star', 'release only')`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "release_id": releaseID},
	); err != nil {
		t.Fatalf("insert release scripts: %v", err)
	}

	schematest.MigrateTo(t, pool, 217)
	assertVisibleScripts(t, pool, tenantUUID, map[string]string{
		"legacy-only.star": "legacy only",
		"shared.star":      "new legacy",
	})

	if _, err := pool.Exec(t.Context(), `
		UPDATE tenants
		SET script_generation = 1, active_script_release_id = @release_id
		WHERE uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "release_id": releaseID},
	); err != nil {
		t.Fatalf("activate release: %v", err)
	}
	assertVisibleScripts(t, pool, tenantUUID, map[string]string{
		"release-only.star": "release only",
		"shared.star":       "release contents",
	})
}

func TestActiveScriptViewExcludesDeletedTenants(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 217)

	legacyTenantUUID := insertReleaseStorageTenant(t, pool, "deleted-legacy-view")
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO scripts (tenant_uuid, name, contents)
		VALUES (@tenant_uuid, 'legacy.star', 'legacy contents')`,
		pgx.NamedArgs{"tenant_uuid": legacyTenantUUID},
	); err != nil {
		t.Fatalf("insert legacy script: %v", err)
	}

	releaseTenantUUID := insertReleaseStorageTenant(t, pool, "deleted-release-view")
	releaseID := insertScriptRelease(t, pool, releaseTenantUUID, 1)
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO scripts (tenant_uuid, script_release_id, name, contents)
		VALUES (@tenant_uuid, @release_id, 'release.star', 'release contents')`,
		pgx.NamedArgs{"tenant_uuid": releaseTenantUUID, "release_id": releaseID},
	); err != nil {
		t.Fatalf("insert release script: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `
		UPDATE tenants
		SET script_generation = 1, active_script_release_id = @release_id
		WHERE uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": releaseTenantUUID, "release_id": releaseID},
	); err != nil {
		t.Fatalf("activate release: %v", err)
	}

	assertVisibleScripts(t, pool, legacyTenantUUID, map[string]string{"legacy.star": "legacy contents"})
	assertVisibleScripts(t, pool, releaseTenantUUID, map[string]string{"release.star": "release contents"})

	if _, err := pool.Exec(t.Context(), `
		UPDATE tenants
		SET deleted_at = NOW()
		WHERE uuid = @legacy_tenant_uuid OR uuid = @release_tenant_uuid`,
		pgx.NamedArgs{
			"legacy_tenant_uuid":  legacyTenantUUID,
			"release_tenant_uuid": releaseTenantUUID,
		},
	); err != nil {
		t.Fatalf("delete tenants: %v", err)
	}

	assertVisibleScripts(t, pool, legacyTenantUUID, map[string]string{})
	assertVisibleScripts(t, pool, releaseTenantUUID, map[string]string{})
}

func TestActiveScriptViewMustPrecedeActivation(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 216)
	tenantUUID := insertReleaseStorageTenant(t, pool, "active-view-guard")
	releaseID := insertScriptRelease(t, pool, tenantUUID, 1)
	if _, err := pool.Exec(t.Context(), `
		UPDATE tenants
		SET script_generation = 1, active_script_release_id = @release_id
		WHERE uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "release_id": releaseID},
	); err != nil {
		t.Fatalf("activate release fixture: %v", err)
	}

	err := schema.MigrateTo(t.Context(), slogt.New(t), pool.Config().ConnString(), 217)
	if !hasScriptReleaseSQLState(err, "55000") {
		t.Fatalf("migration error = %v, want SQLSTATE 55000", err)
	}
	assertMigrationVersion(t, pool, 216)
}

func TestActiveScriptViewCannotBeRemovedAfterReleaseStorageIsUsed(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 217)
	tenantUUID := insertReleaseStorageTenant(t, pool, "active-view-down-guard")
	insertScriptRelease(t, pool, tenantUUID, 1)

	err := schema.MigrateTo(t.Context(), slogt.New(t), pool.Config().ConnString(), 216)
	if !hasScriptReleaseSQLState(err, "55000") {
		t.Fatalf("down migration error = %v, want SQLSTATE 55000", err)
	}
	assertMigrationVersion(t, pool, 217)
}

func assertVisibleScripts(
	t *testing.T,
	database *pgxpool.Pool,
	tenantUUID uuid.UUID,
	want map[string]string,
) {
	t.Helper()
	rows, err := database.Query(t.Context(), `
		SELECT name, contents
		FROM tenant_visible_scripts
		WHERE tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	)
	if err != nil {
		t.Fatalf("query visible scripts: %v", err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowToMap)
	if err != nil {
		t.Fatalf("collect visible scripts: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("visible scripts = %v, want %v", got, want)
	}
	for _, row := range got {
		name := row["name"].(string)
		if contents, ok := want[name]; !ok || contents != row["contents"] {
			t.Fatalf("visible script = %v, want %v", row, want)
		}
	}
}
