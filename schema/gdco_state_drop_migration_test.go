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

func TestMigrateTo246_DropsGDCOStateSchemaAndRestoresFromKV(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	migrateSchemaTo(t, pool, 245)

	_, err := pool.Exec(t.Context(), `
		INSERT INTO kv_stores (tenant_uuid, collection, key, value)
		VALUES
			(@tenant_uuid, @status_collection, @jira_key, to_jsonb(@status::text)),
			(@tenant_uuid, @device_collection, @device_key, to_jsonb(@gdco_id::text))
	`, pgx.NamedArgs{
		"tenant_uuid":       tenant.DefaultTenantUUID,
		"status_collection": "gdco_synced_status",
		"jira_key":          "QUEUE-1",
		"status":            "Active",
		"device_collection": "gdco_device_tracking",
		"device_key":        "QUEUE-1/node-1",
		"gdco_id":           "1001",
	})
	if err != nil {
		t.Fatalf("seed generic KV state: %v", err)
	}

	assertGDCOStateSchemaExists(t, pool, true)
	migrateSchemaTo(t, pool, 246)
	assertGDCOStateSchemaExists(t, pool, false)
	assertGDCOStateKVValue(t, pool, "gdco_synced_status", "QUEUE-1", "Active")
	assertGDCOStateKVValue(t, pool, "gdco_device_tracking", "QUEUE-1/node-1", "1001")

	migrateSchemaTo(t, pool, 245)
	assertGDCOStateSchemaExists(t, pool, true)

	var status string
	if queryErr := pool.QueryRow(t.Context(), `
		SELECT status
		FROM gdco_synced_status
		WHERE jira_key = @jira_key
	`, pgx.NamedArgs{"jira_key": "QUEUE-1"}).Scan(&status); queryErr != nil {
		t.Fatalf("query restored sync status: %v", queryErr)
	}
	if status != "Active" {
		t.Fatalf("restored sync status = %q, want Active", status)
	}

	var gdcoID string
	if queryErr := pool.QueryRow(t.Context(), `
		SELECT gdco_id
		FROM gdco_device_tracking
		WHERE jira_key = @jira_key AND hostname = @hostname
	`, pgx.NamedArgs{"jira_key": "QUEUE-1", "hostname": "node-1"}).Scan(&gdcoID); queryErr != nil {
		t.Fatalf("query restored device mapping: %v", queryErr)
	}
	if gdcoID != "1001" {
		t.Fatalf("restored GDCO ID = %q, want 1001", gdcoID)
	}

	_, err = pool.Exec(t.Context(), `
		UPDATE gdco_synced_status
		SET status = @status
		WHERE jira_key = @jira_key
	`, pgx.NamedArgs{"status": "Resolved", "jira_key": "QUEUE-1"})
	if err != nil {
		t.Fatalf("update restored sync status: %v", err)
	}

	_, err = pool.Exec(t.Context(), `
		UPDATE gdco_device_tracking
		SET gdco_id = @gdco_id
		WHERE jira_key = @jira_key AND hostname = @hostname
	`, pgx.NamedArgs{"gdco_id": "1002", "jira_key": "QUEUE-1", "hostname": "node-1"})
	if err != nil {
		t.Fatalf("update restored device mapping: %v", err)
	}
	assertGDCOStateKVValue(t, pool, "gdco_synced_status", "QUEUE-1", "Resolved")
	assertGDCOStateKVValue(t, pool, "gdco_device_tracking", "QUEUE-1/node-1", "1002")
}

func assertGDCOStateSchemaExists(t *testing.T, pool *pgxpool.Pool, want bool) {
	t.Helper()

	for _, relationName := range []string{
		"public.gdco_synced_status",
		"public.gdco_device_tracking",
	} {
		var exists bool
		if err := pool.QueryRow(t.Context(), `
			SELECT to_regclass(@name) IS NOT NULL
		`, pgx.NamedArgs{"name": relationName}).Scan(&exists); err != nil {
			t.Fatalf("query relation %s: %v", relationName, err)
		}
		if exists != want {
			t.Fatalf("relation %s exists = %t, want %t", relationName, exists, want)
		}
	}

	for _, functionName := range []string{
		"public.gdco_synced_status_to_kv()",
		"public.gdco_device_tracking_to_kv()",
	} {
		var exists bool
		if err := pool.QueryRow(t.Context(), `
			SELECT to_regprocedure(@name) IS NOT NULL
		`, pgx.NamedArgs{"name": functionName}).Scan(&exists); err != nil {
			t.Fatalf("query function %s: %v", functionName, err)
		}
		if exists != want {
			t.Fatalf("function %s exists = %t, want %t", functionName, exists, want)
		}
	}

	for _, triggerName := range []string{
		"gdco_synced_status_to_kv",
		"gdco_device_tracking_to_kv",
	} {
		var exists bool
		if err := pool.QueryRow(t.Context(), `
			SELECT EXISTS (
				SELECT 1
				FROM pg_trigger
				WHERE tgname = @name
				  AND NOT tgisinternal
			)
		`, pgx.NamedArgs{"name": triggerName}).Scan(&exists); err != nil {
			t.Fatalf("query trigger %s: %v", triggerName, err)
		}
		if exists != want {
			t.Fatalf("trigger %s exists = %t, want %t", triggerName, exists, want)
		}
	}
}
