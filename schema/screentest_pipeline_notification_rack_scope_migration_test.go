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

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestMigrateTo231DefaultsExistingPipelineNotificationsToDomainScope(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 223)

	_, err := pool.Exec(t.Context(), `
		INSERT INTO screentest_pipeline_notification_state (
			tenant_uuid, channel, script_name, entrypoint_name, notification_key,
			payload_hash, pipeline_run_id, domain_name
		) VALUES (
			@tenant_uuid, 'channel', 'script', 'entrypoint', 'legacy-domain',
			'legacy-hash', 1, 'domain-a'
		)
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID})
	if err != nil {
		t.Fatalf("seed legacy pipeline notification: %v", err)
	}

	schematest.MigrateTo(t, pool, 231)
	assertMigrationVersion(t, pool, 231)
	assertScreentestIndexColumns(
		t,
		pool,
		"idx_screentest_pipeline_notification_state_topology_scope",
		"tenant_uuid, domain_name, rack_name",
	)
	assertIndexMissing(t, pool, "idx_screentest_pipeline_notification_state_topology_scope_new")
	assertIndexMissing(t, pool, "idx_screentest_pipeline_notification_state_domain")

	var legacyRackName string
	if queryErr := pool.QueryRow(t.Context(), `
		SELECT rack_name
		FROM screentest_pipeline_notification_state
		WHERE notification_key = 'legacy-domain'
	`).Scan(&legacyRackName); queryErr != nil {
		t.Fatalf("query migrated legacy notification scope: %v", queryErr)
	}
	if legacyRackName != "" {
		t.Fatalf("legacy notification rack_name = %q, want domain-scope empty value", legacyRackName)
	}

	var defaultRackName string
	err = pool.QueryRow(t.Context(), `
		INSERT INTO screentest_pipeline_notification_state (
			tenant_uuid, channel, script_name, entrypoint_name, notification_key,
			payload_hash, pipeline_run_id, domain_name
		) VALUES (
			@tenant_uuid, 'channel', 'script', 'entrypoint', 'new-domain',
			'new-domain-hash', 2, 'domain-a'
		)
		RETURNING rack_name
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID}).Scan(&defaultRackName)
	if err != nil {
		t.Fatalf("insert domain notification using rack default: %v", err)
	}
	if defaultRackName != "" {
		t.Fatalf("new domain notification rack_name = %q, want empty value", defaultRackName)
	}

	_, err = pool.Exec(t.Context(), `
		INSERT INTO screentest_pipeline_notification_state (
			tenant_uuid, channel, script_name, entrypoint_name, notification_key,
			payload_hash, pipeline_run_id, domain_name, rack_name
		) VALUES (
			@tenant_uuid, 'channel', 'script', 'entrypoint', 'rack-a',
			'rack-hash', 3, 'domain-a', 'rack-a'
		)
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID})
	if err != nil {
		t.Fatalf("insert rack notification: %v", err)
	}

	_, err = pool.Exec(t.Context(), `
		INSERT INTO screentest_pipeline_notification_state (
			tenant_uuid, channel, script_name, entrypoint_name, notification_key,
			payload_hash, pipeline_run_id, domain_name, rack_name
		) VALUES (
			@tenant_uuid, 'channel', 'script', 'entrypoint', 'orphan-rack',
			'orphan-hash', 4, '', 'rack-a'
		)
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID})
	if err == nil {
		t.Fatal("inserted rack notification without a parent domain")
	}

	var primaryKeyColumns string
	if queryErr := pool.QueryRow(t.Context(), `
		SELECT string_agg(attribute.attname, ',' ORDER BY constraint_key.ordinality)
		FROM pg_constraint constraint_definition
		JOIN unnest(constraint_definition.conkey) WITH ORDINALITY AS constraint_key(attnum, ordinality)
			ON TRUE
		JOIN pg_attribute attribute
			ON attribute.attrelid = constraint_definition.conrelid
			AND attribute.attnum = constraint_key.attnum
		WHERE constraint_definition.conrelid = 'screentest_pipeline_notification_state'::regclass
			AND constraint_definition.contype = 'p'
		GROUP BY constraint_definition.oid
	`).Scan(&primaryKeyColumns); queryErr != nil {
		t.Fatalf("query pipeline notification primary key: %v", queryErr)
	}
	const wantPrimaryKeyColumns = "tenant_uuid,channel,script_name,entrypoint_name,notification_key"
	if primaryKeyColumns != wantPrimaryKeyColumns {
		t.Fatalf("pipeline notification primary key = %q, want %q", primaryKeyColumns, wantPrimaryKeyColumns)
	}

	schematest.MigrateTo(t, pool, 223)
	assertIndexMissing(t, pool, "idx_screentest_pipeline_notification_state_topology_scope")
	assertIndexMissing(t, pool, "idx_screentest_pipeline_notification_state_topology_scope_new")
	assertIndexMissing(t, pool, "idx_screentest_pipeline_notification_state_domain_new")
	assertScreentestIndexColumns(
		t,
		pool,
		"idx_screentest_pipeline_notification_state_domain",
		"tenant_uuid, domain_name",
	)
	var rackColumnExists bool
	if queryErr := pool.QueryRow(t.Context(), `
		SELECT EXISTS (
			SELECT 1
			FROM information_schema.columns
			WHERE table_schema = 'public'
				AND table_name = 'screentest_pipeline_notification_state'
				AND column_name = 'rack_name'
		)
	`).Scan(&rackColumnExists); queryErr != nil {
		t.Fatalf("query rack_name after down migration: %v", queryErr)
	}
	if rackColumnExists {
		t.Fatal("rack_name exists after down migration")
	}
}
