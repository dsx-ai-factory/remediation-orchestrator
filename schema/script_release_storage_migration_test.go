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
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema"
	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func TestMigrateTo215AddsScriptReleaseStorage(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 214)

	tenantA := insertReleaseStorageTenant(t, pool, "storage-a")
	tenantB := insertReleaseStorageTenant(t, pool, "storage-b")
	var legacyScriptID uuid.UUID
	if err := pool.QueryRow(t.Context(), `
		INSERT INTO scripts (tenant_uuid, name, contents)
		VALUES (@tenant_uuid, 'legacy.star', 'legacy contents')
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenantA},
	).Scan(&legacyScriptID); err != nil {
		t.Fatalf("insert legacy script: %v", err)
	}

	schematest.MigrateTo(t, pool, 215)
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO scripts (tenant_uuid, name, contents)
		VALUES
			(@tenant_a, 'legacy.star', 'legacy contents'),
			(@tenant_b, 'other.star', 'legacy contents')`,
		pgx.NamedArgs{"tenant_a": tenantA, "tenant_b": tenantB},
	); err != nil {
		t.Fatalf("insert duplicate legacy contents after migration: %v", err)
	}

	var activeReleaseID *uuid.UUID
	var generation int64
	if err := pool.QueryRow(t.Context(), `
		SELECT active_script_release_id, script_generation
		FROM tenants
		WHERE uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantA},
	).Scan(&activeReleaseID, &generation); err != nil {
		t.Fatalf("read tenant script state: %v", err)
	}
	if activeReleaseID != nil || generation != 0 {
		t.Fatalf("tenant state = (%v, %d), want inactive generation 0", activeReleaseID, generation)
	}

	var legacyReleaseID *uuid.UUID
	if err := pool.QueryRow(t.Context(), `
		SELECT script_release_id FROM scripts WHERE id = @script_id`,
		pgx.NamedArgs{"script_id": legacyScriptID},
	).Scan(&legacyReleaseID); err != nil {
		t.Fatalf("read legacy release membership: %v", err)
	}
	if legacyReleaseID != nil {
		t.Fatalf("legacy script release ID = %s, want NULL", *legacyReleaseID)
	}

	releaseA := insertScriptRelease(t, pool, tenantA, 1)
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO scripts (tenant_uuid, script_release_id, name, contents)
		VALUES (@tenant_uuid, @release_id, 'release.star', 'release contents')`,
		pgx.NamedArgs{"tenant_uuid": tenantB, "release_id": releaseA},
	); !hasScriptReleaseSQLState(err, "23503") {
		t.Fatalf("cross-tenant script release error = %v, want foreign key violation", err)
	}

	if _, err := pool.Exec(t.Context(), `
		UPDATE tenants
		SET script_generation = 1,
		    active_script_release_id = @release_id
		WHERE uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantA, "release_id": releaseA},
	); err != nil {
		t.Fatalf("activate matching release: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `
		UPDATE tenants SET script_generation = 2 WHERE uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantA},
	); !hasScriptReleaseSQLState(err, "23503") {
		t.Fatalf("mismatched generation error = %v, want foreign key violation", err)
	}
	if _, err := pool.Exec(t.Context(), `
		UPDATE tenants
		SET script_generation = 1,
		    active_script_release_id = @release_id
		WHERE uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantB, "release_id": releaseA},
	); !hasScriptReleaseSQLState(err, "23503") {
		t.Fatalf("cross-tenant active release error = %v, want foreign key violation", err)
	}

	for _, actor := range []struct {
		name    string
		issuer  string
		subject string
	}{
		{name: "issuer", issuer: "   ", subject: "subject"},
		{name: "subject", issuer: "issuer", subject: "   "},
	} {
		t.Run("rejects blank "+actor.name, func(t *testing.T) {
			if _, err := pool.Exec(t.Context(), `
				INSERT INTO script_releases (
					tenant_uuid, generation, bundle_digest, script_runtime_digest,
					manifest, actor_issuer, actor_subject
				)
				VALUES (@tenant_uuid, 2, @digest, @digest, '{}'::jsonb, @issuer, @subject)`,
				pgx.NamedArgs{
					"tenant_uuid": tenantA,
					"digest":      bytes.Repeat([]byte{0x22}, 32),
					"issuer":      actor.issuer,
					"subject":     actor.subject,
				},
			); !hasScriptReleaseSQLState(err, "23514") {
				t.Fatalf("blank %s error = %v, want check violation", actor.name, err)
			}
		})
	}
}

func TestMigrateFrom215RevertsBeforeReleaseStorageIsUsed(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 215)
	schematest.MigrateTo(t, pool, 214)

	assertScriptReleaseRelationMissing(t, pool, "script_releases")
	assertScriptReleaseColumnMissing(t, pool, "tenants", "active_script_release_id")
	assertScriptReleaseColumnMissing(t, pool, "tenants", "script_generation")
	assertScriptReleaseColumnMissing(t, pool, "scripts", "script_release_id")
}

func TestMigrateFrom215RefusesToDiscardReleaseData(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 215)
	tenantUUID := insertReleaseStorageTenant(t, pool, "storage-down-guard")
	insertScriptRelease(t, pool, tenantUUID, 1)

	err := schema.MigrateTo(t.Context(), slogt.New(t), pool.Config().ConnString(), 214)
	if !hasScriptReleaseSQLState(err, "55000") {
		t.Fatalf("down migration error = %v, want SQLSTATE 55000", err)
	}
	assertMigrationVersion(t, pool, 215)
}

type scriptReleaseExecer interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

type scriptReleaseQueryExecer interface {
	scriptReleaseExecer
	QueryRow(context.Context, string, ...any) pgx.Row
}

func insertReleaseStorageTenant(t *testing.T, database scriptReleaseExecer, publicID string) uuid.UUID {
	t.Helper()
	tenantUUID := uuid.New()
	if _, err := database.Exec(t.Context(), `
		INSERT INTO tenants (uuid, id, status)
		VALUES (@tenant_uuid, @public_id, 'active')`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "public_id": publicID},
	); err != nil {
		t.Fatalf("insert tenant %q: %v", publicID, err)
	}
	return tenantUUID
}

func insertScriptRelease(
	t *testing.T,
	database scriptReleaseQueryExecer,
	tenantUUID uuid.UUID,
	generation int64,
) uuid.UUID {
	t.Helper()
	var releaseID uuid.UUID
	if err := database.QueryRow(t.Context(), `
		INSERT INTO script_releases (
			tenant_uuid, generation, bundle_digest, script_runtime_digest,
			manifest, actor_issuer, actor_subject, origin
		)
		VALUES (
			@tenant_uuid, @generation, @bundle_digest, @script_runtime_digest,
			'{"schema_version":1}'::jsonb, 'https://issuer.example',
			'deployment-client', '{"delivery_kind":"push"}'::jsonb
		)
		RETURNING id`,
		pgx.NamedArgs{
			"tenant_uuid":           tenantUUID,
			"generation":            generation,
			"bundle_digest":         bytes.Repeat([]byte{0x11}, 32),
			"script_runtime_digest": bytes.Repeat([]byte{0x12}, 32),
		},
	).Scan(&releaseID); err != nil {
		t.Fatalf("insert release: %v", err)
	}
	return releaseID
}

func assertScriptReleaseRelationMissing(t *testing.T, database scriptReleaseQueryExecer, relationName string) {
	t.Helper()
	var exists bool
	if err := database.QueryRow(t.Context(), `
		SELECT to_regclass(@relation_name) IS NOT NULL`,
		pgx.NamedArgs{"relation_name": relationName},
	).Scan(&exists); err != nil {
		t.Fatalf("query relation %q: %v", relationName, err)
	}
	if exists {
		t.Fatalf("relation %q exists, want missing", relationName)
	}
}

func assertScriptReleaseColumnMissing(
	t *testing.T,
	database scriptReleaseQueryExecer,
	tableName string,
	columnName string,
) {
	t.Helper()
	var exists bool
	if err := database.QueryRow(t.Context(), `
		SELECT EXISTS (
			SELECT 1
			FROM information_schema.columns
			WHERE table_schema = 'public'
			  AND table_name = @table_name
			  AND column_name = @column_name
		)`,
		pgx.NamedArgs{"table_name": tableName, "column_name": columnName},
	).Scan(&exists); err != nil {
		t.Fatalf("query %s.%s: %v", tableName, columnName, err)
	}
	if exists {
		t.Fatalf("column %s.%s exists, want missing", tableName, columnName)
	}
}

func hasScriptReleaseSQLState(err error, code string) bool {
	var postgresError *pgconn.PgError
	return errors.As(err, &postgresError) && postgresError.Code == code
}
