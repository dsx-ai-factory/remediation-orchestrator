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

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func TestMaestroAgentSessionsMigrationIsTenantScopedAndReversible(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 244)

	firstTenant := uuid.New()
	secondTenant := uuid.New()
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO tenants (uuid, id, status) VALUES
			(@first_tenant, 'first-test-tenant', 'active'),
			(@second_tenant, 'second-test-tenant', 'active')
	`, pgx.NamedArgs{
		"first_tenant":  firstTenant,
		"second_tenant": secondTenant,
	}); err != nil {
		t.Fatalf("seed tenants: %v", err)
	}

	schematest.MigrateTo(t, pool, 245)
	for _, tenantUUID := range []uuid.UUID{firstTenant, secondTenant} {
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO maestro_agent_sessions (
				tenant_uuid,
				site_id,
				agent_instance_id,
				session_id,
				owner_replica,
				session_generation,
				lease_expires_at
			) VALUES (
				@tenant_uuid,
				'shared-site-name',
				'test-agent',
				@session_id,
				'test-replica',
				1,
				NOW() + INTERVAL '1 minute'
			)
		`, pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"session_id":  uuid.New(),
		}); err != nil {
			t.Fatalf("insert tenant-scoped session: %v", err)
		}
	}

	schematest.MigrateTo(t, pool, 244)
	var tableName *string
	if err := pool.QueryRow(t.Context(), `
		SELECT to_regclass('public.maestro_agent_sessions')::text
	`).Scan(&tableName); err != nil {
		t.Fatalf("query rolled-back table: %v", err)
	}
	if tableName != nil {
		t.Fatalf("rolled-back table = %q, want absent", *tableName)
	}
}
