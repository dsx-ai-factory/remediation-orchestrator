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

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

func TestMigrateTo219_MigratesAndMirrorsGDCOState(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	migrateSchemaTo(t, pool, 218)

	_, err := pool.Exec(t.Context(), `
		INSERT INTO gdco_synced_status (jira_key, status)
		VALUES ('QUEUE-1', 'Active');

		INSERT INTO gdco_device_tracking (jira_key, hostname, gdco_id)
		VALUES ('QUEUE-1', 'node-1', '1001');
	`)
	if err != nil {
		t.Fatalf("seed legacy GDCO state: %v", err)
	}

	migrateSchemaTo(t, pool, 219)

	assertGDCOStateKVValue(t, pool, "gdco_synced_status", "QUEUE-1", "Active")
	assertGDCOStateKVValue(t, pool, "gdco_device_tracking", "QUEUE-1/node-1", "1001")

	_, err = pool.Exec(t.Context(), `
		UPDATE gdco_synced_status
		SET status = 'Resolved'
		WHERE jira_key = 'QUEUE-1';

		UPDATE gdco_device_tracking
		SET gdco_id = '1002'
		WHERE jira_key = 'QUEUE-1' AND hostname = 'node-1';

		INSERT INTO gdco_device_tracking (jira_key, hostname, gdco_id)
		VALUES ('QUEUE-2', 'node-2', '2001');
	`)
	if err != nil {
		t.Fatalf("update legacy GDCO state after migration: %v", err)
	}

	assertGDCOStateKVValue(t, pool, "gdco_synced_status", "QUEUE-1", "Resolved")
	assertGDCOStateKVValue(t, pool, "gdco_device_tracking", "QUEUE-1/node-1", "1002")
	assertGDCOStateKVValue(t, pool, "gdco_device_tracking", "QUEUE-2/node-2", "2001")

	migrateSchemaTo(t, pool, 218)

	_, err = pool.Exec(t.Context(), `
		UPDATE gdco_synced_status
		SET status = 'Closed'
		WHERE jira_key = 'QUEUE-1';

		UPDATE gdco_device_tracking
		SET gdco_id = '1003'
		WHERE jira_key = 'QUEUE-1' AND hostname = 'node-1';
	`)
	if err != nil {
		t.Fatalf("update legacy GDCO state after down migration: %v", err)
	}
	assertGDCOStateKVValue(t, pool, "gdco_synced_status", "QUEUE-1", "Resolved")
	assertGDCOStateKVValue(t, pool, "gdco_device_tracking", "QUEUE-1/node-1", "1002")
	assertTriggerMissing(t, pool, "gdco_synced_status_to_kv")
	assertTriggerMissing(t, pool, "gdco_device_tracking_to_kv")

	migrateSchemaTo(t, pool, 219)

	assertGDCOStateKVValue(t, pool, "gdco_synced_status", "QUEUE-1", "Closed")
	assertGDCOStateKVValue(t, pool, "gdco_device_tracking", "QUEUE-1/node-1", "1003")
}

func assertGDCOStateKVValue(t *testing.T, pool *pgxpool.Pool, collection, key, want string) {
	t.Helper()

	var got string
	err := pool.QueryRow(t.Context(), `
		SELECT value #>> '{}'
		FROM kv_stores
		WHERE tenant_uuid = @tenant_uuid
		  AND collection = @collection
		  AND key = @key
	`, pgx.NamedArgs{
		"tenant_uuid": tenant.DefaultTenantUUID,
		"collection":  collection,
		"key":         key,
	}).Scan(&got)
	if err != nil {
		t.Fatalf("query kv value %s/%s: %v", collection, key, err)
	}
	if got != want {
		t.Fatalf("kv value %s/%s = %q, want %q", collection, key, got, want)
	}
}

func assertTriggerMissing(t *testing.T, pool *pgxpool.Pool, name string) {
	t.Helper()

	var exists bool
	err := pool.QueryRow(t.Context(), `
		SELECT EXISTS (
			SELECT 1
			FROM pg_trigger
			WHERE tgname = @name
			  AND NOT tgisinternal
		)
	`, pgx.NamedArgs{"name": name}).Scan(&exists)
	if err != nil {
		t.Fatalf("query trigger %s: %v", name, err)
	}
	if exists {
		t.Fatalf("trigger %s exists after down migration", name)
	}
}
