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

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestMigrateTo211BackfillsNotificationsAndRepairsConcurrentIndexes(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 210)

	_, err := pool.Exec(t.Context(), `
		INSERT INTO screentest_pipeline_notification_state (
			tenant_uuid, channel, script_name, entrypoint_name, notification_key,
			payload_hash, node_hostnames, pipeline_run_id, updated_at
		) VALUES
			(@tenant_uuid, 'channel', 'script', 'entrypoint', 'active',
				'active-hash', ARRAY['node-1'], 1, NOW() - INTERVAL '2 hours'),
			(@tenant_uuid, 'channel', 'script', 'entrypoint', 'cleared',
				'cleared-hash', ARRAY[]::TEXT[], 2, NOW() - INTERVAL '1 hour')
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID})
	if err != nil {
		t.Fatalf("seed legacy pipeline notifications: %v", err)
	}

	var relationFileNodeBefore uint32
	if queryErr := pool.QueryRow(t.Context(), `
		SELECT pg_relation_filenode('screentest_pipeline_notification_state'::regclass)
	`).Scan(&relationFileNodeBefore); queryErr != nil {
		t.Fatalf("query notification table relfilenode before migration: %v", queryErr)
	}

	// A failed CREATE INDEX CONCURRENTLY leaves an invalid same-name index.
	// Reproduce that partial migration state so migration 211 must converge.
	_, err = pool.Exec(t.Context(), `
		ALTER TABLE screentest_pipeline_notification_state
			ADD COLUMN domain_name TEXT NOT NULL DEFAULT ''
	`)
	if err != nil {
		t.Fatalf("seed partial notification migration columns: %v", err)
	}
	createInvalidNotificationIndex(t, pool, "idx_screentest_pipeline_notification_state_domain_new")

	schematest.MigrateTo(t, pool, 211)

	assertMigrationVersion(t, pool, 211)
	assertScreentestIndexColumns(
		t,
		pool,
		"idx_screentest_pipeline_notification_state_domain",
		"tenant_uuid, domain_name",
	)
	assertIndexMissing(t, pool, "idx_screentest_pipeline_notification_state_domain_new")

	var relationFileNodeAfter uint32
	if queryErr := pool.QueryRow(t.Context(), `
		SELECT pg_relation_filenode('screentest_pipeline_notification_state'::regclass)
	`).Scan(&relationFileNodeAfter); queryErr != nil {
		t.Fatalf("query notification table relfilenode after migration: %v", queryErr)
	}
	if relationFileNodeAfter != relationFileNodeBefore {
		t.Fatalf(
			"notification table relfilenode changed from %d to %d; migration rewrote the table",
			relationFileNodeBefore,
			relationFileNodeAfter,
		)
	}

	rows, err := pool.Query(t.Context(), `
		SELECT notification_key, state_changed_at = updated_at,
			cleared_at IS NULL, cleared_at = updated_at
		FROM screentest_pipeline_notification_state
		ORDER BY notification_key
	`)
	if err != nil {
		t.Fatalf("query migrated pipeline notifications: %v", err)
	}
	defer rows.Close()
	type migratedNotification struct {
		notificationKey        string
		stateChangedBackfilled bool
		clearedAtNull          bool
		clearedAtBackfilled    *bool
	}
	var notifications []migratedNotification
	for rows.Next() {
		var notification migratedNotification
		if scanErr := rows.Scan(
			&notification.notificationKey,
			&notification.stateChangedBackfilled,
			&notification.clearedAtNull,
			&notification.clearedAtBackfilled,
		); scanErr != nil {
			t.Fatalf("scan migrated pipeline notification: %v", scanErr)
		}
		notifications = append(notifications, notification)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		t.Fatalf("iterate migrated pipeline notifications: %v", rowsErr)
	}
	if len(notifications) != 2 {
		t.Fatalf("migrated notification count = %d, want 2", len(notifications))
	}
	for _, notification := range notifications {
		if !notification.stateChangedBackfilled {
			t.Fatalf("%s notification state_changed_at was not backfilled", notification.notificationKey)
		}
	}
	if notifications[0].notificationKey != "active" || !notifications[0].clearedAtNull {
		t.Fatalf("active notification cleared state = %+v, want uncleared", notifications[0])
	}
	if notifications[1].notificationKey != "cleared" ||
		notifications[1].clearedAtBackfilled == nil ||
		!*notifications[1].clearedAtBackfilled {
		t.Fatalf("cleared notification state = %+v, want cleared_at backfilled", notifications[1])
	}

	var insertedStatus string
	var insertedDomainName string
	var insertedStateChangedAt bool
	err = pool.QueryRow(t.Context(), `
		INSERT INTO screentest_pipeline_notification_state (
			tenant_uuid, channel, script_name, entrypoint_name, notification_key,
			payload_hash, pipeline_run_id
		) VALUES (
			@tenant_uuid, 'channel', 'script', 'entrypoint', 'new',
			'new-hash', 3
		)
		RETURNING status, domain_name, state_changed_at IS NOT NULL
	`, pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID}).Scan(
		&insertedStatus,
		&insertedDomainName,
		&insertedStateChangedAt,
	)
	if err != nil {
		t.Fatalf("insert notification using migrated detail defaults: %v", err)
	}
	if insertedStatus != "NEEDS_ACTION" || insertedDomainName != "" || !insertedStateChangedAt {
		t.Fatalf(
			"new notification defaults = status %q, domain %q, state timestamp %t",
			insertedStatus,
			insertedDomainName,
			insertedStateChangedAt,
		)
	}
}

func createInvalidNotificationIndex(t *testing.T, pool *pgxpool.Pool, indexName string) {
	t.Helper()
	_, err := pool.Exec(t.Context(), "CREATE INDEX CONCURRENTLY "+indexName+
		" ON screentest_pipeline_notification_state ((1 / (pipeline_run_id - pipeline_run_id)))")
	if err == nil {
		t.Fatalf("created invalid notification index %s, want division-by-zero failure", indexName)
	}
}
