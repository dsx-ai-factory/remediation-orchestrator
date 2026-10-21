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
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

// Verifies migration 232: the sniff dispatcher event log and coverage snapshot
// tables, their CHECK and FK constraints, the indexes, and a clean
// down-migration round trip.
func TestMigrateTo232_AddsSniffCoverageTables(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	schematest.MigrateTo(t, pool, 232)

	t.Run("column and constraint shape", func(t *testing.T) {
		assertTenantUUIDColumn(t, pool, "screentest_sniff_dispatcher_events", true, false)
		assertTenantUUIDColumn(t, pool, "screentest_sniff_node_test_state", true, false)

		for _, tc := range []struct {
			table      string
			constraint string
		}{
			{"screentest_sniff_dispatcher_events", "screentest_sniff_dispatcher_events_pkey"},
			{"screentest_sniff_dispatcher_events", "screentest_sniff_dispatcher_events_event_type_check"},
			{"screentest_sniff_dispatcher_events", "screentest_sniff_dispatcher_events_scope_check"},
			{"screentest_sniff_node_test_state", "screentest_sniff_node_test_state_pkey"},
			{"screentest_sniff_node_test_state", "screentest_sniff_node_test_state_disposition_check"},
			{"screentest_sniff_node_test_state", "screentest_sniff_node_test_state_latest_verdict_check"},
			{"screentest_sniff_node_test_state", "screentest_sniff_node_test_state_verdict_pair_check"},
			{"screentest_sniff_node_test_state", "screentest_sniff_node_test_state_last_event_id_fkey"},
		} {
			exists, validated := schematest.QueryConstraint(t, pool, tc.table, tc.constraint)
			if !exists || !validated {
				t.Errorf("constraint %s: exists=%t validated=%t, want both true", tc.constraint, exists, validated)
			}
		}

		assertScreentestIndexExists(t, pool, "idx_screentest_sniff_dispatcher_events_node_timeline")
		assertScreentestIndexColumns(t, pool, "idx_screentest_sniff_dispatcher_events_node_timeline",
			"tenant_uuid, hostname, occurred_at DESC")
		assertScreentestIndexExists(t, pool, "idx_screentest_sniff_dispatcher_events_timeline")
		assertScreentestIndexColumns(t, pool, "idx_screentest_sniff_dispatcher_events_timeline",
			"tenant_uuid, occurred_at DESC")
		assertScreentestIndexExists(t, pool, "idx_screentest_sniff_node_test_state_last_event")
		assertScreentestIndexColumns(t, pool, "idx_screentest_sniff_node_test_state_last_event",
			"tenant_uuid, last_event_id")
		assertScreentestIndexExists(t, pool, "idx_screentest_sniff_node_test_state_by_test")
		assertScreentestIndexColumns(t, pool, "idx_screentest_sniff_node_test_state_by_test",
			"tenant_uuid, test_name")
	})

	insertEvent := func(t *testing.T, eventType string, hostname, testName *string) (int64, error) {
		t.Helper()
		var id int64
		err := pool.QueryRow(t.Context(), `
			INSERT INTO screentest_sniff_dispatcher_events
				(tenant_uuid, occurred_at, workflow_id, run_id, hostname, test_name, event_type)
			VALUES (@tenant_uuid, now(), 'wf-1', 'run-1', @hostname, @test_name, @event_type)
			RETURNING id`,
			pgx.NamedArgs{
				"tenant_uuid": schematest.TestTenantUUID, "hostname": hostname,
				"test_name": testName, "event_type": eventType,
			}).Scan(&id)
		return id, err
	}
	insertState := func(t *testing.T, tenantUUID, disposition, verdict string, verdictAt bool, lastEventID *int64) error {
		t.Helper()
		var verdictArg *string
		if verdict != "" {
			verdictArg = &verdict
		}
		verdictAtExpr := "NULL"
		if verdictAt {
			verdictAtExpr = "now()"
		}
		_, err := pool.Exec(t.Context(), `
			INSERT INTO screentest_sniff_node_test_state
				(tenant_uuid, hostname, test_name, disposition,
				 bucket, latest_verdict, latest_verdict_at, last_event_id)
			VALUES (@tenant_uuid, 'node-1', 'sniff_nccl', @disposition,
			        'fresh_pass', @verdict, `+verdictAtExpr+`, @last_event_id)`,
			pgx.NamedArgs{
				"tenant_uuid": tenantUUID, "disposition": disposition,
				"verdict": verdictArg, "last_event_id": lastEventID,
			})
		return err
	}
	cleanupState := func(t *testing.T) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `DELETE FROM screentest_sniff_node_test_state`); err != nil {
			t.Fatalf("cleanup state table: %v", err)
		}
	}
	assertPgError := func(t *testing.T, err error, code, what string) {
		t.Helper()
		var pgErr *pgconn.PgError
		if err == nil || !errors.As(err, &pgErr) || pgErr.Code != code {
			t.Errorf("%s: got %v, want SQLSTATE %s", what, err, code)
		}
	}
	const checkViolation, fkViolation = "23514", "23503"

	hostname, testName := "node-1", "sniff_nccl"

	t.Run("event scope and vocabulary constraints", func(t *testing.T) {
		if _, err := insertEvent(t, "LAUNCHED", &hostname, &testName); err != nil {
			t.Errorf("valid node-scoped event rejected: %v", err)
		}
		if _, err := insertEvent(t, "TICK_SUMMARY", nil, nil); err != nil {
			t.Errorf("valid tick-scoped event rejected: %v", err)
		}
		if _, err := insertEvent(t, "DISPOSITION_CHANGED", &hostname, &testName); err != nil {
			t.Errorf("valid disposition change event rejected: %v", err)
		}
		// Both directions of the scope check, including the mixed shapes a
		// plain equality between the two sides would let through.
		_, err := insertEvent(t, "TICK_SUMMARY", &hostname, &testName)
		assertPgError(t, err, checkViolation, "TICK_SUMMARY with a node and test")
		_, err = insertEvent(t, "TICK_SUMMARY", &hostname, nil)
		assertPgError(t, err, checkViolation, "TICK_SUMMARY with a node")
		_, err = insertEvent(t, "LAUNCHED", nil, nil)
		assertPgError(t, err, checkViolation, "node-scoped event without a node or test")
		_, err = insertEvent(t, "LAUNCHED", &hostname, nil)
		assertPgError(t, err, checkViolation, "node-scoped event without a test")
		_, err = insertEvent(t, "LAUNCHED", nil, &testName)
		assertPgError(t, err, checkViolation, "node-scoped event without a node")
		_, err = insertEvent(t, "DRAINED", &hostname, &testName)
		assertPgError(t, err, checkViolation, "unknown event type")
		// Dropped from the vocabulary in review. Staying in flight is not a
		// transition, a cap decline is a fleet condition counted on the tick
		// summary, and a one-directional "became ineligible" gave way to
		// DISPOSITION_CHANGED, which records the return to eligible as well.
		for _, retired := range []string{"SKIPPED_IN_FLIGHT", "EMIT_DECLINED", "BECAME_INELIGIBLE"} {
			_, err = insertEvent(t, retired, &hostname, &testName)
			assertPgError(t, err, checkViolation, "retired event type "+retired)
		}
	})

	t.Run("state constraints", func(t *testing.T) {
		eventID, err := insertEvent(t, "LAUNCHED", &hostname, &testName)
		if err != nil {
			t.Fatalf("seed event: %v", err)
		}

		if err = insertState(t, schematest.TestTenantUUID, "eligible", "PASSED", true, &eventID); err != nil {
			t.Errorf("valid state row rejected: %v", err)
		}
		cleanupState(t)
		// No datacenter node id is the normal shape for a node the registry
		// does not know; the insert helper never sets one.
		if err = insertState(t, schematest.TestTenantUUID, "not-in-registry", "", false, nil); err != nil {
			t.Errorf("state row without datacenter_node_id rejected: %v", err)
		}
		cleanupState(t)
		if err = insertState(t, schematest.TestTenantUUID, "reserved", "", false, nil); err != nil {
			t.Errorf("reserved disposition rejected: %v", err)
		}
		cleanupState(t)

		assertPgError(t, insertState(t, schematest.TestTenantUUID, "on-vacation", "", false, nil), checkViolation, "unknown disposition")
		assertPgError(t, insertState(t, schematest.TestTenantUUID, "eligible", "PASSED", false, nil), checkViolation, "verdict without timestamp")
		assertPgError(t, insertState(t, schematest.TestTenantUUID, "eligible", "", true, nil), checkViolation, "timestamp without verdict")
		assertPgError(t, insertState(t, schematest.TestTenantUUID, "eligible", "UNKNOWN", true, nil), checkViolation, "non-verdict in latest_verdict")

		danglingEventID := eventID + 100_000
		assertPgError(t, insertState(t, schematest.TestTenantUUID, "eligible", "", false, &danglingEventID), fkViolation, "dangling last_event_id")

		// The FK is compound so a snapshot row cannot point at another
		// tenant's event, which is what makes the tenant scoping hold.
		const wrongTenant = "00000000-0000-0000-0000-00000000000b"
		assertPgError(t, insertState(t, wrongTenant, "eligible", "", false, &eventID), fkViolation, "cross-tenant last_event_id")
	})

	t.Run("deleting an event detaches but keeps the state row", func(t *testing.T) {
		cleanupState(t)
		eventID, err := insertEvent(t, "LAUNCHED", &hostname, &testName)
		if err != nil {
			t.Fatalf("seed event: %v", err)
		}
		if err = insertState(t, schematest.TestTenantUUID, "eligible", "", false, &eventID); err != nil {
			t.Fatalf("seed state: %v", err)
		}

		if _, err = pool.Exec(t.Context(), `
			DELETE FROM screentest_sniff_dispatcher_events WHERE id = @id
		`, pgx.NamedArgs{"id": eventID}); err != nil {
			t.Fatalf("delete referenced event: %v", err)
		}

		var lastEventID *int64
		var tenantUUID string
		if err = pool.QueryRow(t.Context(), `
			SELECT last_event_id, tenant_uuid::text FROM screentest_sniff_node_test_state
			WHERE hostname = 'node-1' AND test_name = 'sniff_nccl'
		`).Scan(&lastEventID, &tenantUUID); err != nil {
			t.Fatalf("state row missing after event delete: %v", err)
		}
		if lastEventID != nil {
			t.Errorf("last_event_id = %d after event delete, want NULL", *lastEventID)
		}
		if tenantUUID != schematest.TestTenantUUID {
			t.Errorf("tenant_uuid = %s after event delete, want %s untouched", tenantUUID, schematest.TestTenantUUID)
		}
	})

	t.Run("down migration drops both tables and up recreates them", func(t *testing.T) {
		schematest.MigrateTo(t, pool, 231)
		for _, table := range []string{"screentest_sniff_dispatcher_events", "screentest_sniff_node_test_state"} {
			assertSniffRelationMissing(t, pool, table)
		}

		schematest.MigrateTo(t, pool, 232)
		if _, err := insertEvent(t, "LAUNCHED", &hostname, &testName); err != nil {
			t.Errorf("insert after round trip rejected: %v", err)
		}
	})
}

func assertSniffRelationMissing(t *testing.T, pool *pgxpool.Pool, relationName string) {
	t.Helper()
	var exists bool
	if err := pool.QueryRow(t.Context(), `
		SELECT to_regclass(@relation_name) IS NOT NULL
	`, pgx.NamedArgs{"relation_name": relationName}).Scan(&exists); err != nil {
		t.Fatalf("query %s existence: %v", relationName, err)
	}
	if exists {
		t.Fatalf("expected relation %s to be dropped", relationName)
	}
}
