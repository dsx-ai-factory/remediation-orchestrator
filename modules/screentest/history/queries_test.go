// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestHistoryQueries(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)

	cleanup := func(t *testing.T) {
		t.Helper()
		for _, table := range []string{"screentest_history", "screentest_run_tag", "screentest_tags", "screentest_runs", "screentest_pipeline_resets", "slurm_nodes_reservations", "slurm_nodes", "slurm_reservations"} {
			_, err := pool.Exec(t.Context(), "DELETE FROM "+table)
			if err != nil {
				t.Fatalf("cleanup %s: %v", table, err)
			}
		}
	}

	t.Run("TestGetHistoryByHostnames", func(t *testing.T) {
		cleanup(t)
		ctx := t.Context()

		hostnames := []string{"node1", "node2", "node3"}
		for i, hostname := range hostnames {
			rec := &ScreenTestHistory{
				OccurredAt:      time.Now().UTC(),
				OrchestrationID: int64(i + 1),
				Hostname:        &hostname,

				TestKind:   "nccl_test",
				EventType:  EventTypeRunning,
				WorkflowID: "workflow-1",
				RunID:      "run-1",
			}
			if err := Insert(ctx, pool, rec); err != nil {
				t.Fatalf("Failed to insert test data: %v", err)
			}
		}

		results, err := GetHistoryByHostnames(ctx, pool, []string{"node1", "node2"})
		if err != nil {
			t.Fatalf("GetHistoryByHostnames failed: %v", err)
		}

		if len(results) != 2 {
			t.Errorf("Expected 2 results, got %d", len(results))
		}

		foundHostnames := make(map[string]bool)
		for _, rec := range results {
			if rec.Hostname != nil {
				foundHostnames[*rec.Hostname] = true
			}
		}

		if !foundHostnames["node1"] || !foundHostnames["node2"] {
			t.Error("Did not find expected hostnames in results")
		}
	})

	t.Run("TestGetRunningGroups", func(t *testing.T) {
		cleanup(t)
		ctx := t.Context()

		phaseNum := 1
		phaseName := "phase1"
		groups := []string{"group1", "group2", "group3"}

		for i, groupID := range groups {
			hostname := fmt.Sprintf("node-%s", groupID)
			rec := &ScreenTestHistory{
				OccurredAt:      time.Now().UTC(),
				OrchestrationID: 1,
				PhaseNumber:     &phaseNum,
				PhaseName:       &phaseName,
				GroupID:         &groupID,
				Hostname:        &hostname,

				TestKind:   "nccl_test",
				EventType:  EventTypeRunning,
				WorkflowID: "workflow-1",
				RunID:      "run-1",
			}
			if err := Insert(ctx, pool, rec); err != nil {
				t.Fatalf("Failed to insert test data: %v", err)
			}

			if i == 1 {
				rec.OccurredAt = time.Now().UTC().Add(time.Hour)
				rec.EventType = EventTypePassed
				if err := Insert(ctx, pool, rec); err != nil {
					t.Fatalf("Failed to insert test data: %v", err)
				}
			}
		}

		running, err := GetRunningGroups(ctx, pool, 1, &phaseNum)
		if err != nil {
			t.Fatalf("GetRunningGroups failed: %v", err)
		}

		if len(running) != 2 {
			t.Errorf("Expected 2 running groups, got %d", len(running))
		}

		for _, rec := range running {
			if rec.GroupID != nil && *rec.GroupID == "group2" {
				t.Error("group2 should not be in running groups")
			}

			if *rec.PhaseName != phaseName {
				t.Error("phase name should be set")
			}
		}
	})

	t.Run("TestGetGroupHosts", func(t *testing.T) {
		cleanup(t)
		ctx := t.Context()

		phaseNum := 1
		phaseName := "phase1"
		groupID := "test-group"
		orchestrationID := int64(12345)
		hosts := []string{"node-001", "node-002", "node-003"}

		for _, hostname := range hosts {
			h := hostname
			rec := &ScreenTestHistory{
				OccurredAt:      time.Now().UTC(),
				OrchestrationID: orchestrationID,
				PhaseNumber:     &phaseNum,
				PhaseName:       &phaseName,
				GroupID:         &groupID,
				Hostname:        &h,

				TestKind:   "nccl_test",
				EventType:  EventTypeRunning,
				WorkflowID: "workflow-1",
				RunID:      "run-1",
				Tags:       map[string]string{"node_count": "3"},
			}
			if err := Insert(ctx, pool, rec); err != nil {
				t.Fatalf("Failed to insert test data: %v", err)
			}
		}

		for _, hostname := range hosts {
			h := hostname
			rec := &ScreenTestHistory{
				OccurredAt:      time.Now().UTC().Add(time.Minute),
				OrchestrationID: orchestrationID,
				PhaseNumber:     &phaseNum,
				PhaseName:       &phaseName,
				GroupID:         &groupID,
				Hostname:        &h,

				TestKind:   "nccl_test",
				EventType:  EventTypePassed,
				WorkflowID: "workflow-1",
				RunID:      "run-1",
				Tags:       map[string]string{"node_count": "3", "error": ""},
			}
			if err := Insert(ctx, pool, rec); err != nil {
				t.Fatalf("Failed to insert test data: %v", err)
			}
		}

		records, err := GetGroupHosts(ctx, pool, orchestrationID, groupID)
		if err != nil {
			t.Fatalf("GetGroupHosts failed: %v", err)
		}

		// Should get 6 records (3 hosts × 2 events each)
		if len(records) != 6 {
			t.Errorf("Expected 6 records, got %d", len(records))
		}

		foundHosts := make(map[string]bool)
		for _, rec := range records {
			if rec.Hostname != nil {
				foundHosts[*rec.Hostname] = true
			}
		}

		for _, host := range hosts {
			if !foundHosts[host] {
				t.Errorf("Missing host %s in results", host)
			}
		}

		for _, rec := range records {
			if rec.Tags != nil {
				if count, ok := rec.Tags["node_count"]; ok {
					if count != "3" {
						t.Errorf("Expected node_count=3, got %s", count)
					}
				}
			}
		}
	})

	t.Run("TestGetRunningPhases", func(t *testing.T) {
		cleanup(t)
		ctx := t.Context()

		phases := []string{"phase1", "phase2", "phase3"}

		for i := 1; i <= 3; i++ {
			phaseNum := i
			phaseName := phases[i-1]
			eventType := EventTypeRunning
			if i == 2 {
				eventType = EventTypePassed // Phase 2 is completed
			}

			rec := &ScreenTestHistory{
				OccurredAt:      time.Now().UTC(),
				OrchestrationID: 1,
				PhaseNumber:     &phaseNum,
				PhaseName:       &phaseName,

				TestKind:   "nccl_test",
				EventType:  eventType,
				WorkflowID: "workflow-1",
				RunID:      "run-1",
			}
			if err := Insert(ctx, pool, rec); err != nil {
				t.Fatalf("Failed to insert test data: %v", err)
			}
		}

		running, err := GetRunningPhases(ctx, pool, 1)
		if err != nil {
			t.Fatalf("GetRunningPhases failed: %v", err)
		}

		if len(running) != 2 {
			t.Errorf("Expected 2 running phases, got %d", len(running))
		}

		expectedRunningPhases := []string{"phase1", "phase3"}

		for _, rec := range running {
			if rec.PhaseNumber != nil && *rec.PhaseNumber == 2 {
				t.Error("Phase 2 should not be in running phases")
			}

			if !slices.Contains(expectedRunningPhases, *rec.PhaseName) {
				t.Errorf("Phase %s should be in running phases", *rec.PhaseName)
			}
		}
	})

	t.Run("TestGetScreenTestStatusesByReservations", func(t *testing.T) {
		cleanup(t)
		ctx := t.Context()

		_, err := pool.Exec(ctx, `
		INSERT INTO slurm_reservations (name, cluster_id, start_time, end_time, flags)
		VALUES
			('oos_val_multirack_screen_reservation', 'test-cluster', NOW(), NOW() + interval '1 day', '{}'),
			('oos_val_singlenode_screen_reservation', 'test-cluster', NOW(), NOW() + interval '1 day', '{}')`)
		if err != nil {
			t.Fatalf("Failed to insert reservations: %v", err)
		}

		_, err = pool.Exec(ctx, `
		INSERT INTO slurm_nodes (node_id, cluster_id, scontrol_state)
		VALUES
			('node1', 'test-cluster', '{"idle"}'),
			('node2', 'test-cluster', '{"idle"}'),
			('node3', 'test-cluster', '{"idle"}'),
			('node4', 'test-cluster', '{"idle"}')`)
		if err != nil {
			t.Fatalf("Failed to insert nodes: %v", err)
		}

		_, err = pool.Exec(ctx, `
		INSERT INTO slurm_nodes_reservations (node_id, reservation_name, cluster_id)
		VALUES
			('node1', 'oos_val_multirack_screen_reservation', 'test-cluster'),
			('node2', 'oos_val_multirack_screen_reservation', 'test-cluster'),
			('node3', 'oos_val_singlenode_screen_reservation', 'test-cluster'),
			('node4', 'oos_val_singlenode_screen_reservation', 'test-cluster')`)
		if err != nil {
			t.Fatalf("Failed to insert reservation data: %v", err)
		}

		defaultTenantUUID := tenant.DefaultTenantUUID
		otherTenantUUID := uuid.MustParse("00000000-0000-0000-0000-000000000002")

		now := time.Now()
		testData := []struct {
			hostname  string
			testKind  string
			eventType EventType
		}{
			{"node1", "MRST", EventTypeRunning},
			{"node1", "SNST", EventTypePassed},
			{"node2", "MRST", EventTypeFailed},
			{"node3", "SNST", EventTypeRunning},
			{"node4", "SNST", EventTypePassed},
		}

		for i, td := range testData {
			rec := &ScreenTestHistory{
				OccurredAt:      now.Add(time.Duration(-len(testData)+i) * time.Minute),
				OrchestrationID: int64(i + 1),
				Hostname:        &td.hostname,
				EntityType:      EntityTypeGroup,
				TestKind:        td.testKind,
				EventType:       td.eventType,
				WorkflowID:      fmt.Sprintf("wf%d", i+1),
				RunID:           fmt.Sprintf("run%d", i+1),
			}
			if err = Insert(ctx, pool, rec); err != nil {
				t.Fatalf("Failed to insert test data: %v", err)
			}
		}

		// Insert a row for a different tenant to verify it is excluded.
		_, err = pool.Exec(ctx, `
			INSERT INTO screentest_history (tenant_uuid, occurred_at, orchestration_id, hostname, entity_type, test_kind, event_type, workflow_id, run_id, tags)
			VALUES ($1, $2, 99, 'node1', 'group', 'MRST', 'PASSED', 'wf-other', 'run-other', '{}')
		`, otherTenantUUID, now)
		if err != nil {
			t.Fatalf("Failed to insert other-tenant history data: %v", err)
		}

		// Insert other-tenant slurm fixtures that place node1 into the singlenode reservation.
		// This directly exercises the reservation_nodes CTE tenant scope: without the
		// tenant_uuid filter on slurm_nodes_reservations, node1 would appear in both
		// reservations and default-tenant MRST history for node1 could be attributed to
		// oos_val_singlenode_screen_reservation (wrong reservation, other tenant's membership).
		_, err = pool.Exec(ctx, `
			INSERT INTO slurm_reservations (tenant_uuid, name, cluster_id, start_time, end_time, flags)
			VALUES ($1, 'oos_val_singlenode_screen_reservation', 'other-cluster', NOW(), NOW() + interval '1 day', '{}')
		`, otherTenantUUID)
		if err != nil {
			t.Fatalf("Failed to insert other-tenant reservation: %v", err)
		}
		_, err = pool.Exec(ctx, `
			INSERT INTO slurm_nodes (tenant_uuid, node_id, cluster_id, scontrol_state)
			VALUES ($1, 'node1', 'other-cluster', '{"idle"}')
		`, otherTenantUUID)
		if err != nil {
			t.Fatalf("Failed to insert other-tenant node: %v", err)
		}
		_, err = pool.Exec(ctx, `
			INSERT INTO slurm_nodes_reservations (tenant_uuid, node_id, reservation_name, cluster_id)
			VALUES ($1, 'node1', 'oos_val_singlenode_screen_reservation', 'other-cluster')
		`, otherTenantUUID)
		if err != nil {
			t.Fatalf("Failed to insert other-tenant nodes_reservations: %v", err)
		}

		reservations := []string{
			"oos_val_multirack_screen_reservation",
			"oos_val_singlenode_screen_reservation",
		}

		ctxDefault := tenant.NewContext(ctx, &tenant.TenantContext{SelectedTenants: []uuid.UUID{defaultTenantUUID}})
		results, err := GetScreenTestStatusesByReservations(ctxDefault, pool, reservations)
		if err != nil {
			t.Fatalf("GetScreenTestStatusesByReservations failed: %v", err)
		}

		mrstResults := results["oos_val_multirack_screen_reservation"]
		if len(mrstResults) != 2 {
			t.Errorf("Expected 2 test kinds for MRST reservation, got %d", len(mrstResults))
		}

		var mrstStatus *ScreenTestStatusByReservation
		for i := range mrstResults {
			if mrstResults[i].TestKind == "MRST" {
				mrstStatus = &mrstResults[i]
				break
			}
		}
		if mrstStatus == nil {
			t.Fatal("MRST status not found")
		}
		if mrstStatus.RunningCount != 1 || mrstStatus.PassedCount != 0 || mrstStatus.FailedCount != 1 {
			t.Errorf("MRST counts incorrect: running=%d, passed=%d, failed=%d",
				mrstStatus.RunningCount, mrstStatus.PassedCount, mrstStatus.FailedCount)
		}

		// oos_val_singlenode_screen_reservation must have no MRST entries for the default tenant:
		// only node3 and node4 are members (both SNST only). The other tenant placed node1
		// (which has MRST history) into this reservation — if the CTE were unscoped, node1's
		// MRST data could bleed into this reservation's counts.
		for _, s := range results["oos_val_singlenode_screen_reservation"] {
			if s.TestKind == "MRST" {
				t.Errorf("MRST data from other tenant's node1 leaked into singlenode reservation: running=%d passed=%d failed=%d",
					s.RunningCount, s.PassedCount, s.FailedCount)
			}
		}

		// Empty reservation list returns empty map.
		emptyResults, err := GetScreenTestStatusesByReservations(ctxDefault, pool, []string{})
		if err != nil {
			t.Fatalf("Failed with empty reservations: %v", err)
		}
		if len(emptyResults) != 0 {
			t.Errorf("Expected empty results, got %d entries", len(emptyResults))
		}
	})

	t.Run("TestGetLatestHistoryEvents", func(t *testing.T) {
		cleanup(t)
		ctx := t.Context()

		// Set up screentest_runs with different script/workflow combinations
		now := time.Now().UTC()
		_, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, requested_by, created_at, updated_at)
		VALUES
			($1, 'wf-1', 'run-1', 'script-a', 'workflow-a', '{}', 1, 'test-user', $2, $2),
			($1, 'wf-2', 'run-2', 'script-a', 'workflow-a', '{}', 1, 'test-user', $2, $2),
			($1, 'wf-3', 'run-3', 'script-b', 'workflow-b', '{}', 1, 'test-user', $2, $2)
	`, tenant.DefaultTenantUUID, now)
		if err != nil {
			t.Fatalf("Failed to insert screentest_runs: %v", err)
		}

		// Set up tags
		_, err = pool.Exec(ctx, `
		INSERT INTO screentest_tags (tenant_uuid, id, value) VALUES ($1, 1, 'tag-1'), ($1, 2, 'tag-2'), ($1, 3, 'tag-3')
	`, tenant.DefaultTenantUUID)
		if err != nil {
			t.Fatalf("Failed to insert tags: %v", err)
		}

		// Link tags to runs
		_, err = pool.Exec(ctx, `
		INSERT INTO screentest_run_tag (tenant_uuid, run_id, tag_id) VALUES
			($1, 'run-1', 1), ($1, 'run-1', 2),
			($1, 'run-2', 3)
	`, tenant.DefaultTenantUUID)
		if err != nil {
			t.Fatalf("Failed to insert run tags: %v", err)
		}

		// Insert history events for testing
		testData := []struct {
			hostname        string
			runID           string
			orchestrationID int64
			eventType       EventType
			occurredAt      time.Time
		}{
			// node1: multiple events for run-1, latest should be PASSED
			{"node1", "run-1", 1, EventTypeRunning, now.Add(-2 * time.Hour)},
			{"node1", "run-1", 1, EventTypePassed, now.Add(-1 * time.Hour)},
			// node2: single event for run-1
			{"node2", "run-1", 1, EventTypeRunning, now.Add(-2 * time.Hour)},
			{"node2", "run-1", 1, EventTypeFailed, now.Add(-1 * time.Hour)},
			// node3: event for run-2 (same script/workflow, different tags)
			{"node3", "run-2", 2, EventTypeRunning, now.Add(-30 * time.Minute)},
			// node4: event for run-3 (different script/workflow)
			{"node4", "run-3", 3, EventTypeRunning, now.Add(-45 * time.Minute)},
			{"node4", "run-3", 3, EventTypePassed, now.Add(-30 * time.Minute)},
		}

		for _, td := range testData {
			hostname := td.hostname
			rec := &ScreenTestHistory{
				OccurredAt:      td.occurredAt,
				OrchestrationID: td.orchestrationID,
				Hostname:        &hostname,

				TestKind:   "nccl_test",
				EventType:  td.eventType,
				WorkflowID: "workflow-id",
				RunID:      td.runID,
			}
			if err := Insert(ctx, pool, rec); err != nil {
				t.Fatalf("Failed to insert test data: %v", err)
			}
		}

		t.Run("returns latest events for nodes without tags filter", func(t *testing.T) {
			results, err := GetLatestHistoryEvents(ctx, pool, "script-a", "workflow-a", []string{"node1", "node2", "node3"}, nil)
			if err != nil {
				t.Fatalf("GetLatestHistoryEvents failed: %v", err)
			}

			// Should return events for node1, node2, node3 (all associated with script-a/workflow-a)
			if len(results) != 3 {
				t.Errorf("Expected 3 results, got %d", len(results))
			}

			// node1 should have the latest event (PASSED, not RUNNING)
			if results["node1"] != nil && results["node1"].EventType != EventTypePassed {
				t.Errorf("Expected node1 latest event to be PASSED, got %s", results["node1"].EventType)
			}

			// node2 should have FAILED
			if results["node2"] != nil && results["node2"].EventType != EventTypeFailed {
				t.Errorf("Expected node2 event to be FAILED, got %s", results["node2"].EventType)
			}

			// node3 should have RUNNING
			if results["node3"] != nil && results["node3"].EventType != EventTypeRunning {
				t.Errorf("Expected node3 event to be RUNNING, got %s", results["node3"].EventType)
			}
		})

		t.Run("returns events filtered by tags", func(t *testing.T) {
			// Filter by tag-1 which is only on run-1 (node1, node2)
			results, err := GetLatestHistoryEvents(ctx, pool, "script-a", "workflow-a", []string{"node1", "node2", "node3"}, []string{"tag-1"})
			if err != nil {
				t.Fatalf("GetLatestHistoryEvents failed: %v", err)
			}

			// Should only return events for node1 and node2 (associated with run-1 which has tag-1)
			if len(results) != 2 {
				t.Errorf("Expected 2 results with tag filter, got %d", len(results))
			}

			// node1 should have PASSED and node2 should have FAILED
			if results["node1"] != nil && results["node1"].EventType != EventTypePassed {
				t.Errorf("Expected node1 latest event to be PASSED, got %s", results["node1"].EventType)
			}
			if results["node2"] != nil && results["node2"].EventType != EventTypeFailed {
				t.Errorf("Expected node2 event to be FAILED, got %s", results["node2"].EventType)
			}

			// node3 and node 4 should not be in results
			if results["node3"] != nil {
				t.Error("node3 should not be in results when filtering by tag-1")
			}
			if results["node4"] != nil {
				t.Error("node4 should not be in results when filtering by tag-1")
			}
		})

		t.Run("returns events filtered by multiple tags", func(t *testing.T) {
			// Filter by tag-1 OR tag-3 (run-1 has tag-1, run-2 has tag-3)
			results, err := GetLatestHistoryEvents(ctx, pool, "script-a", "workflow-a", []string{"node1", "node2", "node3"}, []string{"tag-1", "tag-3"})
			if err != nil {
				t.Fatalf("GetLatestHistoryEvents failed: %v", err)
			}

			// Should return events for all 3 nodes
			if len(results) != 3 {
				t.Errorf("Expected 3 results with multiple tag filter, got %d", len(results))
			}
		})

		t.Run("returns empty map for non-matching nodes", func(t *testing.T) {
			results, err := GetLatestHistoryEvents(ctx, pool, "script-a", "workflow-a", []string{"nonexistent-node"}, nil)
			if err != nil {
				t.Fatalf("GetLatestHistoryEvents failed: %v", err)
			}

			if len(results) != 0 {
				t.Errorf("Expected 0 results for non-matching nodes, got %d", len(results))
			}
		})

		t.Run("returns empty map for non-matching script/workflow", func(t *testing.T) {
			results, err := GetLatestHistoryEvents(ctx, pool, "nonexistent-script", "nonexistent-workflow", []string{"node1", "node2"}, nil)
			if err != nil {
				t.Fatalf("GetLatestHistoryEvents failed: %v", err)
			}

			if len(results) != 0 {
				t.Errorf("Expected 0 results for non-matching script/workflow, got %d", len(results))
			}
		})

		t.Run("returns latest event across multiple orchestrations for same node", func(t *testing.T) {
			cleanup(t)
			ctx := t.Context()
			now := time.Now().UTC()

			_, err := pool.Exec(ctx, `
				INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, requested_by, created_at, updated_at)
				VALUES
					($1, 'wf-old', 'run-old', 'script-x', 'workflow-x', '{}', 1, 'test-user', $2, $2),
					($1, 'wf-new', 'run-new', 'script-x', 'workflow-x', '{}', 1, 'test-user', $2, $2)
			`, tenant.DefaultTenantUUID, now)
			if err != nil {
				t.Fatalf("Failed to insert screentest_runs: %v", err)
			}

			hostname := "bug-node"

			// Older orchestration (id=1): FAILED 1 hour ago
			err = Insert(ctx, pool, &ScreenTestHistory{
				OccurredAt:      now.Add(-1 * time.Hour),
				OrchestrationID: 1,
				Hostname:        &hostname,

				TestKind:   "nccl_test",
				EventType:  EventTypeFailed,
				WorkflowID: "wf-old",
				RunID:      "run-old",
			})
			if err != nil {
				t.Fatalf("Failed to insert old orchestration event: %v", err)
			}

			// Newer orchestration (id=100): PASSED 10 minutes ago
			err = Insert(ctx, pool, &ScreenTestHistory{
				OccurredAt:      now.Add(-10 * time.Minute),
				OrchestrationID: 100,
				Hostname:        &hostname,

				TestKind:   "nccl_test",
				EventType:  EventTypePassed,
				WorkflowID: "wf-new",
				RunID:      "run-new",
			})
			if err != nil {
				t.Fatalf("Failed to insert new orchestration event: %v", err)
			}

			results, err := GetLatestHistoryEvents(ctx, pool, "script-x", "workflow-x", []string{"bug-node"}, nil)
			if err != nil {
				t.Fatalf("GetLatestHistoryEvents failed: %v", err)
			}

			if len(results) != 1 {
				t.Fatalf("Expected 1 result, got %d", len(results))
			}

			event := results["bug-node"]
			if event == nil {
				t.Fatal("Expected result for bug-node, got nil")
			}
			if event.EventType != EventTypePassed {
				t.Errorf("Expected latest event to be PASSED (from orchestration 100), got %s", event.EventType)
			}
			if event.OrchestrationID != 100 {
				t.Errorf("Expected orchestration_id=100, got %d", event.OrchestrationID)
			}
		})
	})

	t.Run("TestGetHistoryEventsByDatacenterNodeIDs", func(t *testing.T) {
		cleanup(t)
		ctx := t.Context()

		now := time.Now().UTC()
		dcnID := "SNODERESET1"
		hostname := "reset-node1"

		// The screen-test workflow that produces events is independent of the
		// pipeline that records resets. Use distinct names so the test verifies
		// the two scopes are wired separately.
		testScript := "screen_test.star"
		testEntrypoint := "mnst_phase_entrypoint"
		pipelineScriptA := "break_fix_a.star"
		pipelineEntrypointA := "break_fix_a_main"
		pipelineScriptB := "break_fix_b.star"
		pipelineEntrypointB := "break_fix_b_main"

		// Insert runs for the screen-test workflow (two orchestrations for the
		// node).
		_, err := pool.Exec(ctx, `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, requested_by, created_at, updated_at)
			VALUES
				($1, 'wf-1', 'run-1', $3, $4, '{}', 1, 'test-user', $2, $2),
				($1, 'wf-2', 'run-2', $3, $4, '{}', 1, 'test-user', $2, $2)
		`, tenant.DefaultTenantUUID, now, testScript, testEntrypoint)
		if err != nil {
			t.Fatalf("Failed to insert screentest_runs: %v", err)
		}

		// Pre-reset event (2h ago) and post-reset event (30m ago).
		for _, ev := range []*ScreenTestHistory{
			{
				OccurredAt:       now.Add(-2 * time.Hour),
				OrchestrationID:  1001,
				Hostname:         &hostname,
				DatacenterNodeID: &dcnID,

				TestKind:   "SNST",
				EventType:  EventTypePassed,
				WorkflowID: "wf-1",
				RunID:      "run-1",
			},
			{
				OccurredAt:       now.Add(-30 * time.Minute),
				OrchestrationID:  1002,
				Hostname:         &hostname,
				DatacenterNodeID: &dcnID,

				TestKind:   "SNST",
				EventType:  EventTypePassed,
				WorkflowID: "wf-2",
				RunID:      "run-2",
			},
		} {
			if insertErr := Insert(ctx, pool, ev); insertErr != nil {
				t.Fatalf("Failed to insert history event: %v", insertErr)
			}
		}

		tenantA := "00000000-0000-0000-0000-000000000001"
		tenantB := "00000000-0000-0000-0000-000000000002"
		ctxTenantA := tenant.NewContext(ctx, &tenant.TenantContext{SelectedTenants: []uuid.UUID{uuid.MustParse(tenantA)}})

		// Reset records scoped to pipeline A: tenant A 1h ago, tenant B 2h ago.
		// Tenant B's row exists only to verify the query does not pick up
		// another tenant's reset.
		_, err = pool.Exec(ctx, `
			INSERT INTO screentest_pipeline_resets (tenant_uuid, script_name, entrypoint_name, datacenter_node_id, created_by, reset_at)
			VALUES
				($1, $3, $4, $5, 'test', now() - interval '1 hour'),
				($2, $3, $4, $5, 'test', now() - interval '2 hour')
		`, tenantA, tenantB, pipelineScriptA, pipelineEntrypointA, dcnID)
		if err != nil {
			t.Fatalf("Failed to insert reset records: %v", err)
		}

		t.Run("without resets applied returns all orchestrations", func(t *testing.T) {
			results, err := GetHistoryEventsByDatacenterNodeIDs(ctxTenantA, pool, testScript, testEntrypoint, []string{dcnID}, nil, 0, false, "", "")
			if err != nil {
				t.Fatalf("GetHistoryEventsByDatacenterNodeIDs failed: %v", err)
			}
			if len(results[dcnID]) != 2 {
				t.Errorf("expected 2 orchestrations, got %d", len(results[dcnID]))
			}
		})

		t.Run("compact status returns latest status and run counts", func(t *testing.T) {
			compactDCNID := "SNODECOMPACT1"
			compactHostname := "compact-node1"
			_, err := pool.Exec(ctx, `
				INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, requested_by, created_at, updated_at)
				VALUES
					($1, 'compact-wf-1', 'compact-run-1', $3, $4, '{}', 1, 'test-user', $2, $2),
					($1, 'compact-wf-2', 'compact-run-2', $3, $4, '{}', 1, 'test-user', $2, $2),
					($1, 'compact-wf-3', 'compact-run-3', $3, $4, '{}', 1, 'test-user', $2, $2),
					($1, 'compact-wf-4', 'compact-run-4', $3, $4, '{}', 1, 'test-user', $2, $2),
					($1, 'compact-wf-5', 'compact-run-5', $3, $4, '{}', 1, 'test-user', $2, $2)
			`, tenant.DefaultTenantUUID, now, testScript, testEntrypoint)
			if err != nil {
				t.Fatalf("Failed to insert compact screentest_runs: %v", err)
			}

			compactEvents := []struct {
				orchestrationID int64
				workflowID      string
				runID           string
				eventType       EventType
				occurredAt      time.Time
			}{
				{2001, "compact-wf-1", "compact-run-1", EventTypeFailed, now.Add(-5 * time.Minute)},
				{2002, "compact-wf-2", "compact-run-2", EventTypeFailed, now.Add(-4 * time.Minute)},
				{2003, "compact-wf-3", "compact-run-3", EventTypeFailed, now.Add(-3 * time.Minute)},
				{2004, "compact-wf-4", "compact-run-4", EventTypeFailed, now.Add(-2 * time.Minute)},
				{2005, "compact-wf-5", "compact-run-5", EventTypePassed, now.Add(-1 * time.Minute)},
			}
			for _, ev := range compactEvents {
				if insertErr := Insert(ctx, pool, &ScreenTestHistory{
					OccurredAt:       ev.occurredAt,
					OrchestrationID:  ev.orchestrationID,
					Hostname:         &compactHostname,
					DatacenterNodeID: &compactDCNID,
					TestKind:         "SNST",
					EventType:        ev.eventType,
					WorkflowID:       ev.workflowID,
					RunID:            ev.runID,
				}); insertErr != nil {
					t.Fatalf("Failed to insert compact history event: %v", insertErr)
				}
			}

			results, err := GetScreenTestStatusesByDatacenterNodeIDs(ctxTenantA, pool, testScript, testEntrypoint, []string{compactDCNID}, nil, 0, false, "", "", nil, "")
			if err != nil {
				t.Fatalf("GetScreenTestStatusesByDatacenterNodeIDs failed: %v", err)
			}
			status := results[compactDCNID]
			if status == nil {
				t.Fatal("expected compact status for datacenter node")
			}
			if status.EventType != EventTypePassed {
				t.Errorf("event type = %s, want %s", status.EventType, EventTypePassed)
			}
			if status.NumberOfRuns != 5 {
				t.Errorf("number of runs = %d, want 5", status.NumberOfRuns)
			}
			if got := status.NumberOfRunsByEventType[string(EventTypePassed)]; got != 1 {
				t.Errorf("passed run count = %d, want 1", got)
			}
			if got := status.NumberOfRunsByEventType[string(EventTypeFailed)]; got != 4 {
				t.Errorf("failed run count = %d, want 4", got)
			}
		})

		t.Run("raw datacenter node events use id as latest tie breaker", func(t *testing.T) {
			tieDCNID := "SNODETIEBREAKER1"
			tieHostname := "tie-breaker-node1"
			tieOccurredAt := now.Add(-10 * time.Minute)
			_, err := pool.Exec(ctx, `
				INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, requested_by, created_at, updated_at)
				VALUES
					($1, 'tie-wf-1', 'tie-run-1', $3, $4, '{}', 1, 'test-user', $2, $2),
					($1, 'tie-wf-2', 'tie-run-2', $3, $4, '{}', 1, 'test-user', $2, $2)
			`, tenant.DefaultTenantUUID, now, testScript, testEntrypoint)
			if err != nil {
				t.Fatalf("Failed to insert tie-breaker screentest_runs: %v", err)
			}
			for _, ev := range []struct {
				orchestrationID int64
				workflowID      string
				runID           string
				eventType       EventType
			}{
				{2101, "tie-wf-1", "tie-run-1", EventTypeFailed},
				{2102, "tie-wf-2", "tie-run-2", EventTypePassed},
			} {
				if insertErr := Insert(ctx, pool, &ScreenTestHistory{
					OccurredAt:       tieOccurredAt,
					OrchestrationID:  ev.orchestrationID,
					Hostname:         &tieHostname,
					DatacenterNodeID: &tieDCNID,
					TestKind:         "SNST",
					EventType:        ev.eventType,
					WorkflowID:       ev.workflowID,
					RunID:            ev.runID,
				}); insertErr != nil {
					t.Fatalf("Failed to insert tie-breaker history event: %v", insertErr)
				}
			}

			results, err := GetHistoryEventsByDatacenterNodeIDs(ctxTenantA, pool, testScript, testEntrypoint, []string{tieDCNID}, nil, 0, false, "", "")
			if err != nil {
				t.Fatalf("GetHistoryEventsByDatacenterNodeIDs failed: %v", err)
			}
			if len(results[tieDCNID]) != 2 {
				t.Fatalf("event count = %d, want 2", len(results[tieDCNID]))
			}
			if got := results[tieDCNID][0].EventType; got != EventTypePassed {
				t.Errorf("latest tied event type = %s, want %s", got, EventTypePassed)
			}
		})

		t.Run("compact status activity handles high-volume histories", func(t *testing.T) {
			const highVolumeRunCount = 2500

			highVolumeDCNID := "SNODEHIGHVOLUME1"
			highVolumeHostname := "high-volume-node1"
			_, err := pool.Exec(ctx, `
				INSERT INTO screentest_runs (
					tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection,
					max_parallel_tests, requested_by, created_at, updated_at
				)
				SELECT
					$1,
					'hv-wf-' || g,
					'hv-run-' || g,
					$2,
					$3,
					'{}',
					1,
					'test-user',
					$4::timestamptz - (g * interval '1 second'),
					$4::timestamptz - (g * interval '1 second')
				FROM generate_series(1, $5) AS g
			`, tenant.DefaultTenantUUID, testScript, testEntrypoint, now, highVolumeRunCount)
			if err != nil {
				t.Fatalf("Failed to insert high-volume screentest_runs: %v", err)
			}

			_, err = pool.Exec(ctx, `
				INSERT INTO screentest_history (
					tenant_uuid, occurred_at, orchestration_id, hostname, datacenter_node_id,
					entity_type, test_kind, event_type, workflow_id, run_id, tags
				)
				SELECT
					$1,
					$2::timestamptz - (g * interval '1 second'),
					300000 + g,
					$3,
					$4,
					'orchestration'::screentest_entity_type,
					'SNST',
					'PASSED'::screentest_event_type,
					'hv-wf-' || g,
					'hv-run-' || g,
					'{}'::jsonb
				FROM generate_series(1, $5) AS g
			`, tenant.DefaultTenantUUID, now, highVolumeHostname, highVolumeDCNID, highVolumeRunCount)
			if err != nil {
				t.Fatalf("Failed to insert high-volume screentest_history: %v", err)
			}

			// Analyze after the bulk inserts to speed up the tests by making sure
			// they can use the available indexes.
			if _, err = pool.Exec(ctx, "ANALYZE screentest_history, screentest_runs"); err != nil {
				t.Fatalf("Failed to analyze high-volume screentest tables: %v", err)
			}

			activityResult, err := NewHistoryActivities(pool, nil).GetScreenTestStatusesByDatacenterNodeIDs(ctx, GetScreenTestStatusesByDatacenterNodeIDsArgs{
				ScriptName:        testScript,
				WorkflowName:      testEntrypoint,
				DatacenterNodeIDs: []string{highVolumeDCNID},
			})
			if err != nil {
				t.Fatalf("GetScreenTestStatusesByDatacenterNodeIDs activity failed: %v", err)
			}
			if len(activityResult.Statuses) != 1 {
				t.Fatalf("status count = %d, want 1 compact status", len(activityResult.Statuses))
			}
			status := activityResult.Statuses[highVolumeDCNID]
			if status == nil {
				t.Fatal("expected compact status for high-volume datacenter node")
			}
			if status.NumberOfRuns != highVolumeRunCount {
				t.Errorf("number of runs = %d, want %d", status.NumberOfRuns, highVolumeRunCount)
			}
			if got := status.NumberOfRunsByEventType[string(EventTypePassed)]; got != highVolumeRunCount {
				t.Errorf("passed run count = %d, want %d", got, highVolumeRunCount)
			}
		})

		t.Run("with resets applied for pipeline A excludes pre-reset events", func(t *testing.T) {
			results, err := GetHistoryEventsByDatacenterNodeIDs(ctxTenantA, pool, testScript, testEntrypoint, []string{dcnID}, nil, 0, true, pipelineScriptA, pipelineEntrypointA)
			if err != nil {
				t.Fatalf("GetHistoryEventsByDatacenterNodeIDs failed: %v", err)
			}
			if len(results[dcnID]) != 1 {
				t.Errorf("expected 1 orchestration, got %d", len(results[dcnID]))
			} else if results[dcnID][0].OrchestrationID != 1002 {
				t.Errorf("expected orchestration_id=1002, got %d", results[dcnID][0].OrchestrationID)
			}
		})

		t.Run("reset on pipeline A does not affect events queried under pipeline B", func(t *testing.T) {
			// No reset row exists for pipeline B, so applyResets=true must
			// behave as if no reset is in effect: both events visible.
			results, err := GetHistoryEventsByDatacenterNodeIDs(ctxTenantA, pool, testScript, testEntrypoint, []string{dcnID}, nil, 0, true, pipelineScriptB, pipelineEntrypointB)
			if err != nil {
				t.Fatalf("GetHistoryEventsByDatacenterNodeIDs failed: %v", err)
			}
			if len(results[dcnID]) != 2 {
				t.Errorf("expected 2 orchestrations under pipeline B, got %d", len(results[dcnID]))
			}
		})

		t.Run("reset under another tenant does not affect this tenant", func(t *testing.T) {
			// Insert a tenant-C-only reset for pipeline A 30 min ago. Querying
			// as tenant A must still cut at tenant A's 1h-ago reset, not
			// tenant C's later one.
			tenantC := "00000000-0000-0000-0000-000000000003"
			if _, insertErr := pool.Exec(ctx, `
				INSERT INTO screentest_pipeline_resets (tenant_uuid, script_name, entrypoint_name, datacenter_node_id, created_by, reset_at)
				VALUES ($1, $2, $3, $4, 'test', now() - interval '30 minutes')
			`, tenantC, pipelineScriptA, pipelineEntrypointA, dcnID); insertErr != nil {
				t.Fatalf("Failed to insert tenant C reset: %v", insertErr)
			}
			results, err := GetHistoryEventsByDatacenterNodeIDs(ctxTenantA, pool, testScript, testEntrypoint, []string{dcnID}, nil, 0, true, pipelineScriptA, pipelineEntrypointA)
			if err != nil {
				t.Fatalf("GetHistoryEventsByDatacenterNodeIDs failed: %v", err)
			}
			// Tenant A's cutoff is 1h ago: pre-reset event at 2h is excluded,
			// post-reset event at 30m is included. Tenant C's 30m-ago reset
			// must not bump tenant A's cutoff forward past 30m, which would
			// drop the 30m post-reset event.
			if len(results[dcnID]) != 1 {
				t.Errorf("expected 1 orchestration for tenant A, got %d", len(results[dcnID]))
			} else if results[dcnID][0].OrchestrationID != 1002 {
				t.Errorf("expected orchestration_id=1002, got %d", results[dcnID][0].OrchestrationID)
			}
		})

		t.Run("applyResets with no reset row for tenant returns all events", func(t *testing.T) {
			// A tenant with no reset row should see the same events with
			// applyResets=true as with applyResets=false: the LEFT JOIN finds
			// no reset row for the tenant, COALESCE falls to -infinity, and
			// the cutoff filter is a no-op.
			//
			// Insert events for tenantNoResets so they're visible under the now-enforced
			// tenant_uuid filter. Use orchestration IDs distinct from tenantA's to avoid
			// FK conflicts.
			tenantNoResetsStr := "00000000-0000-0000-0000-0000000000ff"
			tenantNoResetsUUID := uuid.MustParse(tenantNoResetsStr)
			ctxNoResets := tenant.NewContext(ctx, &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantNoResetsUUID}})
			// screentest_runs PK is (tenant_uuid, run_id), so we can reuse the same run IDs
			// for this tenant. The query joins screentest_runs with r2.tenant_uuid = @tenant_uuid,
			// so runs must exist under this tenant.
			if _, seedErr := pool.Exec(ctx, `
				INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, requested_by, created_at, updated_at)
				VALUES
					($1, 'wf-1', 'run-1', $2, $3, '{}', 1, 'test-user', $4, $4),
					($1, 'wf-2', 'run-2', $2, $3, '{}', 1, 'test-user', $4, $4)
			`, tenantNoResetsUUID, testScript, testEntrypoint, now); seedErr != nil {
				t.Fatalf("Failed to insert screentest_runs for tenantNoResets: %v", seedErr)
			}
			for _, ev := range []*ScreenTestHistory{
				{
					OccurredAt: now.Add(-2 * time.Hour), OrchestrationID: 2001,
					Hostname: &hostname, DatacenterNodeID: &dcnID,
					TestKind: "SNST", EventType: EventTypePassed,
					WorkflowID: "wf-1", RunID: "run-1",
				},
				{
					OccurredAt: now.Add(-30 * time.Minute), OrchestrationID: 2002,
					Hostname: &hostname, DatacenterNodeID: &dcnID,
					TestKind: "SNST", EventType: EventTypePassed,
					WorkflowID: "wf-2", RunID: "run-2",
				},
			} {
				if insertErr := Insert(ctxNoResets, pool, ev); insertErr != nil {
					t.Fatalf("Failed to insert event for tenantNoResets: %v", insertErr)
				}
			}
			results, err := GetHistoryEventsByDatacenterNodeIDs(ctxNoResets, pool, testScript, testEntrypoint, []string{dcnID}, nil, 0, true, pipelineScriptA, pipelineEntrypointA)
			if err != nil {
				t.Fatalf("GetHistoryEventsByDatacenterNodeIDs failed: %v", err)
			}
			if len(results[dcnID]) != 2 {
				t.Errorf("expected 2 orchestrations for tenant with no reset row, got %d", len(results[dcnID]))
			}
		})

		t.Run("applyResets without pipeline_script/pipeline_entrypoint errors", func(t *testing.T) {
			_, err := GetHistoryEventsByDatacenterNodeIDs(ctxTenantA, pool, testScript, testEntrypoint, []string{dcnID}, nil, 0, true, "", "")
			if err == nil {
				t.Error("expected error when applyResets=true without pipeline_script/pipeline_entrypoint")
			}
		})

		t.Run("results are ordered newest-first per datacenter_node_id", func(t *testing.T) {
			results, err := GetHistoryEventsByDatacenterNodeIDs(ctxTenantA, pool, testScript, testEntrypoint, []string{dcnID}, nil, 0, false, "", "")
			if err != nil {
				t.Fatalf("GetHistoryEventsByDatacenterNodeIDs failed: %v", err)
			}
			events := results[dcnID]
			if len(events) < 2 {
				t.Fatalf("expected at least 2 events, got %d", len(events))
			}
			for i := 1; i < len(events); i++ {
				if events[i].OccurredAt.After(events[i-1].OccurredAt) {
					t.Errorf("events not newest-first: index %d (%v) is newer than index %d (%v)",
						i, events[i].OccurredAt, i-1, events[i-1].OccurredAt)
				}
			}
		})
	})

	t.Run("TestApplyResets_TestScopedCutoffIsWorkflowSpecific", func(t *testing.T) {
		cleanup(t)
		ctx := t.Context()
		now := time.Now().UTC()

		const (
			tenantA        = "00000000-0000-0000-0000-000000000001"
			dcnID          = "SNODETESTRESET1"
			hostname       = "test-reset-node1"
			testScript     = "example_screen_test.star"
			workflowA      = "screen_test_multi_rack_screen_test" // createEntrypointName form
			workflowB      = "screen_test_snst_phase"
			pipelineScript = "e2e_touchless_pipeline.star"
			pipelineEntry  = "pipeline_main_live"
		)
		ctxTenantA := tenant.NewContext(ctx, &tenant.TenantContext{SelectedTenants: []uuid.UUID{uuid.MustParse(tenantA)}})

		// One run per test workflow (same script, different entrypoint), each with a PASSED event 2h ago.
		if _, err := pool.Exec(ctx, `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, requested_by, created_at, updated_at)
			VALUES
				($5, 'twf-a', 'trun-a', $2, $3, '{}', 1, 'test-user', $1, $1),
				($5, 'twf-b', 'trun-b', $2, $4, '{}', 1, 'test-user', $1, $1)
		`, now, testScript, workflowA, workflowB, uuid.MustParse(tenantA)); err != nil {
			t.Fatalf("insert screentest_runs: %v", err)
		}
		hn := hostname
		dn := dcnID
		for _, ev := range []*ScreenTestHistory{
			{OccurredAt: now.Add(-2 * time.Hour), OrchestrationID: 3001, Hostname: &hn, DatacenterNodeID: &dn, TestKind: "MRST", EventType: EventTypePassed, WorkflowID: "twf-a", RunID: "trun-a"},
			{OccurredAt: now.Add(-2 * time.Hour), OrchestrationID: 3002, Hostname: &hn, DatacenterNodeID: &dn, TestKind: "SNST", EventType: EventTypePassed, WorkflowID: "twf-b", RunID: "trun-b"},
		} {
			if err := Insert(ctx, pool, ev); err != nil {
				t.Fatalf("insert history event: %v", err)
			}
		}

		// A cutoff scoped to workflow A only, dated 1h ago (after the events).
		if _, err := pool.Exec(ctx, `
			INSERT INTO screentest_pipeline_resets
				(tenant_uuid, script_name, entrypoint_name, datacenter_node_id, created_by, reset_at, test_script_name, test_workflow_name)
			VALUES ($1, $2, $3, $4, 'test', now() - interval '1 hour', $5, $6)
		`, tenantA, pipelineScript, pipelineEntry, dcnID, testScript, workflowA); err != nil {
			t.Fatalf("insert test-scoped reset: %v", err)
		}

		// Workflow A: its PASSED event predates the test-scoped cutoff -> dropped.
		statusesA, err := GetScreenTestStatusesByDatacenterNodeIDs(ctxTenantA, pool, testScript, workflowA, []string{dcnID}, nil, 0, true, pipelineScript, pipelineEntry, nil, "")
		if err != nil {
			t.Fatalf("get statuses A: %v", err)
		}
		if _, ok := statusesA[dcnID]; ok {
			t.Fatalf("workflow A status should be dropped by its test-scoped cutoff, got %+v", statusesA[dcnID])
		}

		// Workflow B: the cutoff is not for B, so B's PASSED event survives.
		statusesB, err := GetScreenTestStatusesByDatacenterNodeIDs(ctxTenantA, pool, testScript, workflowB, []string{dcnID}, nil, 0, true, pipelineScript, pipelineEntry, nil, "")
		if err != nil {
			t.Fatalf("get statuses B: %v", err)
		}
		if statusesB[dcnID] == nil || statusesB[dcnID].EventType != EventTypePassed {
			t.Fatalf("workflow B PASSED status should survive the workflow-A cutoff, got %+v", statusesB[dcnID])
		}
	})

	t.Run("TestGetAllHistoryEvents", func(t *testing.T) {
		cleanup(t)
		ctx := t.Context()

		now := time.Now().UTC()
		_, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, requested_by, created_at, updated_at)
		VALUES
			($1, 'wf-1', 'run-1', 'script-a', 'workflow-a', '{}', 1, 'test-user', $2, $2),
			($1, 'wf-2', 'run-2', 'script-a', 'workflow-a', '{}', 1, 'test-user', $2, $2),
			($1, 'wf-3', 'run-3', 'script-b', 'workflow-b', '{}', 1, 'test-user', $2, $2)
	`, tenant.DefaultTenantUUID, now)
		if err != nil {
			t.Fatalf("Failed to insert screentest_runs: %v", err)
		}

		_, err = pool.Exec(ctx, `
		INSERT INTO screentest_tags (tenant_uuid, id, value) VALUES ($1, 1, 'tag-1'), ($1, 2, 'tag-2'), ($1, 3, 'tag-3')
	`, tenant.DefaultTenantUUID)
		if err != nil {
			t.Fatalf("Failed to insert tags: %v", err)
		}

		_, err = pool.Exec(ctx, `
		INSERT INTO screentest_run_tag (tenant_uuid, run_id, tag_id) VALUES
			($1, 'run-1', 1), ($1, 'run-1', 2),
			($1, 'run-2', 3)
	`, tenant.DefaultTenantUUID)
		if err != nil {
			t.Fatalf("Failed to insert run tags: %v", err)
		}

		testData := []struct {
			hostname        string
			runID           string
			orchestrationID int64
			eventType       EventType
			occurredAt      time.Time
		}{
			{"node1", "run-1", 1, EventTypeRunning, now.Add(-2 * time.Hour)},
			{"node1", "run-1", 1, EventTypePassed, now.Add(-1 * time.Hour)},
			{"node2", "run-1", 1, EventTypeRunning, now.Add(-2 * time.Hour)},
			{"node2", "run-1", 1, EventTypeFailed, now.Add(-1 * time.Hour)},
			{"node3", "run-2", 2, EventTypeRunning, now.Add(-30 * time.Minute)},
			{"node4", "run-3", 3, EventTypeRunning, now.Add(-45 * time.Minute)},
			{"node4", "run-3", 3, EventTypePassed, now.Add(-30 * time.Minute)},
		}

		for _, td := range testData {
			rec := &ScreenTestHistory{
				OccurredAt:      td.occurredAt,
				OrchestrationID: td.orchestrationID,
				Hostname:        &td.hostname,

				TestKind:   "nccl_test",
				EventType:  td.eventType,
				WorkflowID: "workflow-id",
				RunID:      td.runID,
			}
			if err := Insert(ctx, pool, rec); err != nil {
				t.Fatalf("Failed to insert test data: %v", err)
			}
		}

		t.Run("returns one event per distinct orchestration_id per node for script/workflow", func(t *testing.T) {
			results, err := GetAllHistoryEvents(ctx, pool, "script-a", "workflow-a", []string{"node1", "node2", "node3"}, nil)
			if err != nil {
				t.Fatalf("GetAllHistoryEvents failed: %v", err)
			}
			if len(results) != 3 {
				t.Errorf("Expected 3 hostnames, got %d", len(results))
			}
			// Each node has one orchestration in script-a/workflow-a; we get latest event per orchestration
			if len(results["node1"]) != 1 {
				t.Errorf("Expected node1 to have 1 event, got %d", len(results["node1"]))
			} else if results["node1"][0].EventType != EventTypePassed {
				t.Errorf("Expected node1 event to be PASSED, got %s", results["node1"][0].EventType)
			}
			if len(results["node2"]) != 1 {
				t.Errorf("Expected node2 to have 1 event, got %d", len(results["node2"]))
			} else if results["node2"][0].EventType != EventTypeFailed {
				t.Errorf("Expected node2 event to be FAILED, got %s", results["node2"][0].EventType)
			}
			if len(results["node3"]) != 1 {
				t.Errorf("Expected node3 to have 1 event, got %d", len(results["node3"]))
			} else if results["node3"][0].EventType != EventTypeRunning {
				t.Errorf("Expected node3 event to be RUNNING, got %s", results["node3"][0].EventType)
			}
		})

		t.Run("returns events filtered by tags", func(t *testing.T) {
			results, err := GetAllHistoryEvents(ctx, pool, "script-a", "workflow-a", []string{"node1", "node2", "node3"}, []string{"tag-1"})
			if err != nil {
				t.Fatalf("GetAllHistoryEvents failed: %v", err)
			}
			if len(results) != 2 {
				t.Errorf("Expected 2 hostnames with tag-1 filter, got %d", len(results))
			}
			if _, ok := results["node3"]; ok {
				t.Error("node3 should not be in results when filtering by tag-1")
			}
			if _, ok := results["node4"]; ok {
				t.Error("node4 should not be in results when filtering by tag-1")
			}
		})

		t.Run("multi-tag filter is OR (union of tag matches)", func(t *testing.T) {
			// Fixture: run-1 (tag-1, tag-2) covers node1 + node2; run-2 (tag-3)
			// covers node3. Querying with [tag-1, tag-3] must return all three
			// nodes — a run matching either tag in the list is included. If the
			// filter were AND, no single run carries both tag-1 and tag-3, so
			// the result would be empty.
			results, err := GetAllHistoryEvents(ctx, pool, "script-a", "workflow-a", []string{"node1", "node2", "node3"}, []string{"tag-1", "tag-3"})
			if err != nil {
				t.Fatalf("GetAllHistoryEvents failed: %v", err)
			}
			if len(results) != 3 {
				t.Errorf("Expected 3 hostnames for OR of tag-1 and tag-3, got %d (results=%v)", len(results), results)
			}
			for _, node := range []string{"node1", "node2", "node3"} {
				if _, ok := results[node]; !ok {
					t.Errorf("Expected %s in results for tags=[tag-1, tag-3]", node)
				}
			}
		})

		t.Run("multi-tag filter ignores tags that match no runs", func(t *testing.T) {
			// A non-matching tag alongside a matching one must not filter out
			// the matching runs — confirms a stray tag in the query list does
			// not narrow the result set.
			results, err := GetAllHistoryEvents(ctx, pool, "script-a", "workflow-a", []string{"node1", "node2", "node3"}, []string{"tag-1", "nonexistent-tag"})
			if err != nil {
				t.Fatalf("GetAllHistoryEvents failed: %v", err)
			}
			if len(results) != 2 {
				t.Errorf("Expected 2 hostnames for [tag-1, nonexistent-tag], got %d", len(results))
			}
			if _, ok := results["node3"]; ok {
				t.Error("node3 should not be in results (no overlap with [tag-1, nonexistent-tag])")
			}
		})

		t.Run("returns events for all workflows when script and workflow empty", func(t *testing.T) {
			results, err := GetAllHistoryEvents(ctx, pool, "", "", []string{"node1", "node2", "node3", "node4"}, nil)
			if err != nil {
				t.Fatalf("GetAllHistoryEvents failed: %v", err)
			}
			if len(results) != 4 {
				t.Errorf("Expected 4 hostnames for all workflows, got %d", len(results))
			}
			if len(results["node4"]) != 1 {
				t.Errorf("Expected node4 to have 1 event, got %d", len(results["node4"]))
			} else if results["node4"][0].EventType != EventTypePassed {
				t.Errorf("Expected node4 event to be PASSED, got %s", results["node4"][0].EventType)
			}
		})

		t.Run("returns multiple events per hostname when multiple orchestrations", func(t *testing.T) {
			_, err := pool.Exec(ctx, `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, requested_by, created_at, updated_at)
			VALUES ($1, 'wf-1b', 'run-1b', 'script-a', 'workflow-a', '{}', 1, 'test-user', $2, $2)
		`, tenant.DefaultTenantUUID, now)
			if err != nil {
				t.Fatalf("Failed to insert extra run: %v", err)
			}
			hn := "node1"
			rec := &ScreenTestHistory{
				OccurredAt:      now.Add(-3 * time.Hour),
				OrchestrationID: 10,
				Hostname:        &hn,

				TestKind:   "nccl_test",
				EventType:  EventTypeFailed,
				WorkflowID: "wf-1b",
				RunID:      "run-1b",
			}
			if err = Insert(ctx, pool, rec); err != nil {
				t.Fatalf("Failed to insert: %v", err)
			}

			results, err := GetAllHistoryEvents(ctx, pool, "script-a", "workflow-a", []string{"node1"}, nil)
			if err != nil {
				t.Fatalf("GetAllHistoryEvents failed: %v", err)
			}
			if len(results["node1"]) != 2 {
				t.Errorf("Expected node1 to have 2 events (two distinct orchestration_ids), got %d", len(results["node1"]))
			}
		})

		t.Run("returns empty map for non-matching nodes", func(t *testing.T) {
			results, err := GetAllHistoryEvents(ctx, pool, "script-a", "workflow-a", []string{"nonexistent-node"}, nil)
			if err != nil {
				t.Fatalf("GetAllHistoryEvents failed: %v", err)
			}
			if len(results) != 0 {
				t.Errorf("Expected 0 results for non-matching nodes, got %d", len(results))
			}
		})

		t.Run("returns empty map for non-matching script/workflow", func(t *testing.T) {
			results, err := GetAllHistoryEvents(ctx, pool, "nonexistent-script", "nonexistent-workflow", []string{"node1", "node2"}, nil)
			if err != nil {
				t.Fatalf("GetAllHistoryEvents failed: %v", err)
			}
			if len(results) != 0 {
				t.Errorf("Expected 0 results for non-matching script/workflow, got %d", len(results))
			}
		})
	})

	t.Run("TestGetLatestHistoryEventsByRun", func(t *testing.T) {
		cleanup(t)
		ctx := t.Context()
		now := time.Now().UTC()

		err := Insert(ctx, pool, &ScreenTestHistory{
			OccurredAt:      now.Add(-10 * time.Minute),
			OrchestrationID: 10,

			TestKind:   "snst_phase",
			EventType:  EventTypeRunning,
			WorkflowID: "target-workflow",
			RunID:      "target-run",
		})
		if err != nil {
			t.Fatalf("Failed to insert orchestration event: %v", err)
		}

		node1 := "node1"
		node2 := "node2"
		node3 := "node3"
		phaseNumber := 1
		group1 := "group-1"
		group2 := "group-2"
		group3 := "group-3"
		otherGroup := "other-group"
		events := []*ScreenTestHistory{
			{
				OccurredAt:      now.Add(-9500 * time.Millisecond),
				OrchestrationID: 10,
				PhaseNumber:     &phaseNumber,

				TestKind:   "snst_phase",
				EventType:  EventTypeRunning,
				WorkflowID: "phase-workflow-1",
				RunID:      "phase-run-1",
			},
			{
				OccurredAt:      now.Add(-9 * time.Minute),
				OrchestrationID: 10,
				PhaseNumber:     &phaseNumber,
				GroupID:         &group1,
				Hostname:        &node1,

				TestKind:   "snst_phase",
				EventType:  EventTypeRunning,
				WorkflowID: "child-workflow-1",
				RunID:      "child-run-1",
			},
			{
				OccurredAt:      now.Add(-8 * time.Minute),
				OrchestrationID: 10,
				PhaseNumber:     &phaseNumber,
				GroupID:         &group1,
				Hostname:        &node1,

				TestKind:   "snst_phase",
				EventType:  EventTypePassed,
				WorkflowID: "child-workflow-1",
				RunID:      "child-run-1",
			},
			{
				OccurredAt:      now.Add(-7 * time.Minute),
				OrchestrationID: 10,
				PhaseNumber:     &phaseNumber,
				GroupID:         &group2,
				Hostname:        &node2,

				TestKind:   "snst_phase",
				EventType:  EventTypeFailed,
				WorkflowID: "child-workflow-2",
				RunID:      "child-run-2",
			},
			{
				OccurredAt:      now.Add(-6 * time.Minute),
				OrchestrationID: 10,
				PhaseNumber:     &phaseNumber,
				GroupID:         &group3,
				Hostname:        &node3,

				TestKind:   "snst_phase",
				EventType:  EventTypePassed,
				WorkflowID: "child-workflow-3",
				RunID:      "child-run-3",
			},
			{
				OccurredAt:      now,
				OrchestrationID: 11,
				PhaseNumber:     &phaseNumber,
				GroupID:         &otherGroup,
				Hostname:        &node1,

				TestKind:   "snst_phase",
				EventType:  EventTypeFailed,
				WorkflowID: "other-workflow",
				RunID:      "other-run",
			},
		}
		for _, event := range events {
			insertErr := Insert(ctx, pool, event)
			if insertErr != nil {
				t.Fatalf("Failed to insert node event: %v", insertErr)
			}
		}

		results, err := GetLatestHistoryEventsByRun(ctx, pool, "target-run")
		if err != nil {
			t.Fatalf("GetLatestHistoryEventsByRun failed: %v", err)
		}

		if len(results) != 3 {
			t.Fatalf("Expected 3 results, got %d", len(results))
		}
		if results["node1"] == nil || results["node1"].EventType != EventTypePassed {
			t.Fatalf("Expected node1 latest target-run event to be PASSED, got %#v", results["node1"])
		}
		if results["node2"] == nil || results["node2"].EventType != EventTypeFailed {
			t.Fatalf("Expected node2 latest target-run event to be FAILED, got %#v", results["node2"])
		}
		if results["node3"] == nil || results["node3"].EventType != EventTypePassed {
			t.Fatalf("Expected node3 from the same run to be included, got %#v", results["node3"])
		}

		for _, childRunID := range []string{"phase-run-1", "child-run-1"} {
			childRunResults, err := GetLatestHistoryEventsByRun(ctx, pool, childRunID)
			if err != nil {
				t.Fatalf("GetLatestHistoryEventsByRun with child run %q failed: %v", childRunID, err)
			}
			if len(childRunResults) != 0 {
				t.Fatalf("Expected child run ID %q to return no orchestration results, got %#v", childRunID, childRunResults)
			}
		}
	})
}

func TestHistoryQueries_TenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)

	tenantA, tenantB := uuid.New(), uuid.New()
	ctxA := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantA}})
	ctxB := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantB}})

	cleanup := func(t *testing.T) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), "DELETE FROM screentest_history"); err != nil {
			t.Fatalf("cleanup screentest_history: %v", err)
		}
	}

	// seedHistory inserts one screentest_history row. Tenant is resolved from ctx.
	seedHistory := func(t *testing.T, ctx context.Context, orchID int64, eventType EventType, workflowID, runID string, phaseNum *int, groupID *string, hostname *string) {
		t.Helper()
		if err := Insert(ctx, pool, &ScreenTestHistory{
			OrchestrationID: orchID,
			EventType:       eventType,
			WorkflowID:      workflowID,
			RunID:           runID,
			TestKind:        "SNST",
			PhaseNumber:     phaseNum,
			GroupID:         groupID,
			Hostname:        hostname,
		}); err != nil {
			t.Fatalf("seedHistory: %v", err)
		}
	}

	t.Run("GetRunningOrchestrations", func(t *testing.T) {
		cleanup(t)
		seedHistory(t, ctxA, 1, "RUNNING", "wf-a", "run-a", nil, nil, nil)
		seedHistory(t, ctxB, 2, "RUNNING", "wf-b", "run-b", nil, nil, nil)

		got, err := GetRunningOrchestrations(ctxA, pool)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 || got[0].WorkflowID != "wf-a" {
			t.Errorf("got %d rows (workflow_ids: %v), want 1 row wf-a", len(got), func() []string {
				var ids []string
				for _, r := range got {
					ids = append(ids, r.WorkflowID)
				}
				return ids
			}())
		}
	})

	t.Run("GetRunningGroups", func(t *testing.T) {
		cleanup(t)
		const orchID = 100
		phaseNum := 1
		seedHistory(t, ctxA, orchID, "RUNNING", "wf-a", "run-a", &phaseNum, strptr("group-a"), strptr("host-a"))
		seedHistory(t, ctxB, orchID, "RUNNING", "wf-b", "run-b", &phaseNum, strptr("group-b"), strptr("host-b"))

		got, err := GetRunningGroups(ctxA, pool, orchID, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 || got[0].GroupID == nil || *got[0].GroupID != "group-a" {
			t.Errorf("got %d rows, want 1 row with group-a", len(got))
		}
	})

	t.Run("GetGroupHosts", func(t *testing.T) {
		cleanup(t)
		const orchID = 200
		phaseNum := 1
		seedHistory(t, ctxA, orchID, "RUNNING", "wf-a", "run-a", &phaseNum, strptr("grp"), strptr("host-a"))
		seedHistory(t, ctxB, orchID, "RUNNING", "wf-b", "run-b", &phaseNum, strptr("grp"), strptr("host-b"))

		got, err := GetGroupHosts(ctxA, pool, orchID, "grp")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 || got[0].Hostname == nil || *got[0].Hostname != "host-a" {
			t.Errorf("got %d rows, want 1 row with host-a", len(got))
		}
	})

	t.Run("GetRunningPhases", func(t *testing.T) {
		cleanup(t)
		const orchID = 300
		phaseNum := 1
		seedHistory(t, ctxA, orchID, "RUNNING", "wf-a", "run-a", &phaseNum, nil, nil)
		seedHistory(t, ctxB, orchID, "RUNNING", "wf-b", "run-b", &phaseNum, nil, nil)

		got, err := GetRunningPhases(ctxA, pool, orchID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 || got[0].WorkflowID != "wf-a" {
			t.Errorf("got %d rows, want 1 row with wf-a", len(got))
		}
	})

	t.Run("GetHistoryByHostnames", func(t *testing.T) {
		cleanup(t)
		phaseNum := 1
		seedHistory(t, ctxA, 400, "PASSED", "wf-a", "run-a", &phaseNum, strptr("grp-a"), strptr("shared-host"))
		seedHistory(t, ctxB, 401, "PASSED", "wf-b", "run-b", &phaseNum, strptr("grp-b"), strptr("shared-host"))

		got, err := GetHistoryByHostnames(ctxA, pool, []string{"shared-host"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 || got[0].WorkflowID != "wf-a" {
			t.Errorf("got %d rows, want 1 row with wf-a", len(got))
		}
	})

	t.Run("CalculateDuration", func(t *testing.T) {
		cleanup(t)
		const orchID = 500
		now := time.Now().UTC()
		// tenantA: RUNNING 2m ago → PASSED now (duration ~2m)
		for _, rec := range []*ScreenTestHistory{
			{OrchestrationID: orchID, EventType: "RUNNING", WorkflowID: "wf-a", RunID: "run-a", TestKind: "SNST", OccurredAt: now.Add(-2 * time.Minute)},
			{OrchestrationID: orchID, EventType: "PASSED", WorkflowID: "wf-a", RunID: "run-a", TestKind: "SNST", OccurredAt: now},
		} {
			if err := Insert(ctxA, pool, rec); err != nil {
				t.Fatalf("seed tenantA: %v", err)
			}
		}
		// tenantB: same orch_id but RUNNING 10m ago → PASSED 5m ago (duration ~5m)
		for _, rec := range []*ScreenTestHistory{
			{OrchestrationID: orchID, EventType: "RUNNING", WorkflowID: "wf-b", RunID: "run-b", TestKind: "SNST", OccurredAt: now.Add(-10 * time.Minute)},
			{OrchestrationID: orchID, EventType: "PASSED", WorkflowID: "wf-b", RunID: "run-b", TestKind: "SNST", OccurredAt: now.Add(-5 * time.Minute)},
		} {
			if err := Insert(ctxB, pool, rec); err != nil {
				t.Fatalf("seed tenantB: %v", err)
			}
		}

		dur, err := CalculateDuration(ctxA, pool, orchID, nil, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// tenantA's duration should be ~2m; tenantB's ~5m. If cross-tenant bleed
		// occurred the RUNNING event selected could be tenantB's (10m ago).
		if dur > 3*time.Minute {
			t.Errorf("duration %v > 3m — likely picked up tenantB's events", dur)
		}
	})

	t.Run("GetLatestHistoryEventsByRun", func(t *testing.T) {
		cleanup(t)
		const sharedRunID = "run-iso-by-run"
		const orchA, orchB = int64(600), int64(601)
		phaseNum := 1

		// tenantA: orchestration row (no phaseNumber/groupID → entity_type='orchestration')
		// so the CTE in GetLatestHistoryEventsByRun can resolve orchA.
		if err := Insert(ctxA, pool, &ScreenTestHistory{
			OrchestrationID: orchA,
			EventType:       EventTypePassed,
			WorkflowID:      "wf-a",
			RunID:           sharedRunID,
			TestKind:        "SNST",
		}); err != nil {
			t.Fatalf("seed tenantA orch: %v", err)
		}
		// tenantA: host-level row under orchA
		if err := Insert(ctxA, pool, &ScreenTestHistory{
			OrchestrationID: orchA,
			EventType:       EventTypePassed,
			WorkflowID:      "wf-a",
			RunID:           sharedRunID,
			TestKind:        "SNST",
			Hostname:        strptr("host-a"),
			PhaseNumber:     &phaseNum,
			GroupID:         strptr("grp-a"),
		}); err != nil {
			t.Fatalf("seed tenantA host: %v", err)
		}

		// tenantB: same run_id, different orch_id
		if err := Insert(ctxB, pool, &ScreenTestHistory{
			OrchestrationID: orchB,
			EventType:       EventTypePassed,
			WorkflowID:      "wf-b",
			RunID:           sharedRunID,
			TestKind:        "SNST",
		}); err != nil {
			t.Fatalf("seed tenantB orch: %v", err)
		}
		if err := Insert(ctxB, pool, &ScreenTestHistory{
			OrchestrationID: orchB,
			EventType:       EventTypePassed,
			WorkflowID:      "wf-b",
			RunID:           sharedRunID,
			TestKind:        "SNST",
			Hostname:        strptr("host-b"),
			PhaseNumber:     &phaseNum,
			GroupID:         strptr("grp-b"),
		}); err != nil {
			t.Fatalf("seed tenantB host: %v", err)
		}

		got, err := GetLatestHistoryEventsByRun(ctxA, pool, sharedRunID)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 {
			t.Errorf("got %d entries, want 1", len(got))
		}
		if _, ok := got["host-a"]; !ok {
			t.Errorf("host-a missing from result")
		}
		if _, ok := got["host-b"]; ok {
			t.Errorf("host-b from tenantB leaked into tenantA result")
		}
	})

	t.Run("GetLatestHistoryEvents", func(t *testing.T) {
		cleanup(t)
		now := time.Now().UTC()
		const sharedHostname = "iso-shared-node"

		// screentest_runs must exist per-tenant for the workflow subquery join.
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, requested_by, created_at, updated_at)
			VALUES ($1, 'wf-iso-a', 'run-iso-helper-a', 'iso-script', 'iso-entrypoint', '{}', 1, 'tester', $2, $2)
		`, tenantA, now); err != nil {
			t.Fatalf("seed screentest_runs tenantA: %v", err)
		}
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, requested_by, created_at, updated_at)
			VALUES ($1, 'wf-iso-b', 'run-iso-helper-b', 'iso-script', 'iso-entrypoint', '{}', 1, 'tester', $2, $2)
		`, tenantB, now); err != nil {
			t.Fatalf("seed screentest_runs tenantB: %v", err)
		}
		t.Cleanup(func() {
			pool.Exec(t.Context(), "DELETE FROM screentest_runs WHERE run_id IN ('run-iso-helper-a', 'run-iso-helper-b')")
		})

		// Both tenants have a history row for the same hostname.
		// tenantA → PASSED, tenantB → FAILED; querying as tenantA must return only PASSED.
		if err := Insert(ctxA, pool, &ScreenTestHistory{
			OrchestrationID: 700,
			EventType:       EventTypePassed,
			WorkflowID:      "wf-iso-a",
			RunID:           "run-iso-helper-a",
			TestKind:        "SNST",
			Hostname:        strptr(sharedHostname),
		}); err != nil {
			t.Fatalf("seed history tenantA: %v", err)
		}
		if err := Insert(ctxB, pool, &ScreenTestHistory{
			OrchestrationID: 701,
			EventType:       EventTypeFailed,
			WorkflowID:      "wf-iso-b",
			RunID:           "run-iso-helper-b",
			TestKind:        "SNST",
			Hostname:        strptr(sharedHostname),
		}); err != nil {
			t.Fatalf("seed history tenantB: %v", err)
		}

		got, err := GetLatestHistoryEvents(ctxA, pool, "iso-script", "iso-entrypoint", []string{sharedHostname}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 {
			t.Errorf("got %d entries, want 1", len(got))
		}
		ev, ok := got[sharedHostname]
		if !ok {
			t.Errorf("%q missing from result", sharedHostname)
		} else if ev.EventType != EventTypePassed {
			t.Errorf("got event_type %s, want PASSED (tenantB FAILED leaked)", ev.EventType)
		}
	})
}

func strptr(s string) *string { return &s }

func ctxForHistoryTenant(tenantUUID uuid.UUID) context.Context {
	return tenant.NewContext(context.Background(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}})
}

// seedRun inserts a screentest_runs row. run_id is only unique per tenant
// (compound PK), so tests can seed the same run_id under two tenants.
func seedRun(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, runID, script, entrypoint string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES ($1, $2, $3, $4, $5, '{}', 1)`, tenantUUID, "wf-"+runID, runID, script, entrypoint); err != nil {
		t.Fatalf("seed run %s: %v", runID, err)
	}
}

// seedTag inserts a screentest_tags row with an explicit id. Tag ids are only
// unique per tenant (compound PK), so explicit ids let tests force the
// cross-tenant id collisions that BIGSERIAL would never produce on its own.
func seedTag(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, tagID int64, value string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO screentest_tags (tenant_uuid, id, value) VALUES ($1, $2, $3)`, tenantUUID, tagID, value); err != nil {
		t.Fatalf("seed tag %s: %v", value, err)
	}
}

// tagRun attaches an existing tag to an existing run.
func tagRun(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, runID string, tagID int64) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO screentest_run_tag (tenant_uuid, run_id, tag_id) VALUES ($1, $2, $3)`, tenantUUID, runID, tagID); err != nil {
		t.Fatalf("tag run %s with %d: %v", runID, tagID, err)
	}
}

// TestGetScreenTestStatusesByDatacenterNodeIDs_VerdictEventTypes confirms the
// verdict fields reflect the latest event of one of verdictEventTypes even
// when a later no-verdict event is the node's overall latest, and that the
// raw event_type/occurred_at fields are unaffected.
func TestGetScreenTestStatusesByDatacenterNodeIDs_VerdictEventTypes(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := ctxForHistoryTenant(tenantUUID)

	const dcnID = "S999EVT0000001"
	const script, entrypoint = "sniff_nccl.star", "screen_test_sniff_nccl_validator"
	base := time.Now().UTC().Truncate(time.Microsecond).Add(-10 * time.Hour)

	seed := func(runID string, orchID int64, et EventType, at time.Time) {
		t.Helper()
		seedRun(t, pool, tenantUUID, runID, script, entrypoint)
		if err := Insert(ctx, pool, &ScreenTestHistory{
			OrchestrationID:  orchID,
			OccurredAt:       at,
			EventType:        et,
			WorkflowID:       "wf-" + runID,
			RunID:            runID,
			TestKind:         "SNST",
			DatacenterNodeID: strptr(dcnID),
		}); err != nil {
			t.Fatalf("seed %s: %v", runID, err)
		}
	}

	// A verdict, then a later no-verdict event that would otherwise win.
	seed("evt-pass", 8001, EventTypePassed, base)
	seed("evt-skip", 8002, EventTypeSkipped, base.Add(time.Hour))

	noVerdict, err := GetScreenTestStatusesByDatacenterNodeIDs(ctx, pool, script, entrypoint, []string{dcnID}, nil, 0, false, "", "", nil, "")
	if err != nil {
		t.Fatalf("no verdict types requested: %v", err)
	}
	if got := noVerdict[dcnID].EventType; got != EventTypeSkipped {
		t.Errorf("latest event_type = %q, want %q", got, EventTypeSkipped)
	}
	if got := noVerdict[dcnID].VerdictEventType; got != "" {
		t.Errorf("verdict_event_type = %q, want empty when verdictEventTypes is nil", got)
	}

	withVerdict, err := GetScreenTestStatusesByDatacenterNodeIDs(ctx, pool, script, entrypoint, []string{dcnID}, nil, 0, false, "", "",
		[]string{string(EventTypePassed), string(EventTypeFailed)}, "")
	if err != nil {
		t.Fatalf("with verdict types: %v", err)
	}
	if got := withVerdict[dcnID].EventType; got != EventTypeSkipped {
		t.Errorf("latest event_type = %q, want %q (unaffected by verdictEventTypes)", got, EventTypeSkipped)
	}
	if got := withVerdict[dcnID].VerdictEventType; got != EventTypePassed {
		t.Errorf("verdict_event_type = %q, want %q", got, EventTypePassed)
	}
	if got := withVerdict[dcnID].VerdictOccurredAt; !got.Equal(base) {
		t.Errorf("verdict_occurred_at = %v, want %v", got, base)
	}
}

// TestGetScreenTestStatusesByDatacenterNodeIDs_VerdictRespectsLookback
// confirms the verdict fields and the lookback window compose: a verdict
// older than the window still does not surface, and the node is absent
// entirely since it has no event of any kind within the window.
func TestGetScreenTestStatusesByDatacenterNodeIDs_VerdictRespectsLookback(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := ctxForHistoryTenant(tenantUUID)

	const dcnID = "S999EVT0000002"
	const script, entrypoint = "sniff_nccl.star", "screen_test_sniff_nccl_validator"

	// The only event is older than the lookback window; the read must return
	// nothing rather than reaching past it. The dispatcher reads an absent
	// verdict as "no attempt on record", which its ladder already maps to
	// overdue -- the same answer a verdict that old would produce.
	seedRun(t, pool, tenantUUID, "evt-old", script, entrypoint)
	if err := Insert(ctx, pool, &ScreenTestHistory{
		OrchestrationID:  8003,
		OccurredAt:       time.Now().UTC().Add(-200 * time.Hour),
		EventType:        EventTypePassed,
		WorkflowID:       "wf-evt-old",
		RunID:            "evt-old",
		TestKind:         "SNST",
		DatacenterNodeID: strptr(dcnID),
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	got, err := GetScreenTestStatusesByDatacenterNodeIDs(ctx, pool, script, entrypoint, []string{dcnID}, nil, 168*time.Hour, false, "", "",
		[]string{string(EventTypePassed), string(EventTypeFailed)}, "")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if _, present := got[dcnID]; present {
		t.Errorf("got a status for an event older than the lookback: %+v", got[dcnID])
	}
}

// TestGetScreenTestStatusesByDatacenterNodeIDs_MultiPhaseDetected confirms a
// node whose orchestration spans more than one phase errors out instead of
// silently returning a verdict that could be missing an earlier phase's real
// verdict. See the multiPhaseDetected doc on GetScreenTestStatusesByDatacenterNodeIDs.
func TestGetScreenTestStatusesByDatacenterNodeIDs_MultiPhaseDetected(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := ctxForHistoryTenant(tenantUUID)

	const dcnID = "S999EVT0000003"
	const script, entrypoint = "sniff_nccl.star", "screen_test_sniff_nccl_validator"
	groupID := "group-1"
	base := time.Now().UTC().Add(-10 * time.Hour)

	seedRun(t, pool, tenantUUID, "evt-phase", script, entrypoint)
	phase1, phase2 := 1, 2
	insertPhaseEvent := func(phase int, et EventType, at time.Time) {
		t.Helper()
		if err := Insert(ctx, pool, &ScreenTestHistory{
			OrchestrationID:  9001,
			PhaseNumber:      &phase,
			GroupID:          &groupID,
			OccurredAt:       at,
			EventType:        et,
			WorkflowID:       "wf-evt-phase",
			RunID:            "evt-phase",
			TestKind:         "SNST",
			DatacenterNodeID: strptr(dcnID),
		}); err != nil {
			t.Fatalf("seed phase %d: %v", phase, err)
		}
	}
	// Phase 1 passes, then the same orchestration moves on to phase 2 -- a
	// sieve/multi-phase convergence run, which this compact read cannot
	// correctly summarize.
	insertPhaseEvent(phase1, EventTypePassed, base)
	insertPhaseEvent(phase2, EventTypeRunning, base.Add(time.Hour))

	_, err := GetScreenTestStatusesByDatacenterNodeIDs(ctx, pool, script, entrypoint, []string{dcnID}, nil, 0, false, "", "",
		[]string{string(EventTypePassed), string(EventTypeFailed)}, "")
	if err == nil {
		t.Fatal("expected an error for a multi-phase orchestration when a verdict was requested, got nil")
	}

	// A caller that never asked for a verdict is unaffected by the hazard: the
	// raw event_type/occurred_at fields are correct regardless of phase mixing,
	// so this must not fail just because the node's history happens to be
	// multi-phase.
	got, err := GetScreenTestStatusesByDatacenterNodeIDs(ctx, pool, script, entrypoint, []string{dcnID}, nil, 0, false, "", "", nil, "")
	if err != nil {
		t.Fatalf("unfiltered read on a multi-phase orchestration should not error: %v", err)
	}
	if got := got[dcnID].EventType; got != EventTypeRunning {
		t.Errorf("latest event_type = %q, want %q", got, EventTypeRunning)
	}
}

// TestGetHistoryEventsByDatacenterNodeIDs_TagTenantIsolation pins the tenant
// predicates in the tag subquery. run_ids and tag ids collide across tenants
// (legal under the compound PKs), so dropping a tag-chain tenant condition
// surfaces tenant B's untagged or decoy event and fails the exact-match
// assertions below.
func TestGetHistoryEventsByDatacenterNodeIDs_TagTenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)

	tenantA, tenantB, tenantC := uuid.New(), uuid.New(), uuid.New()
	const dcnID = "S999TAG0000001"
	const tagVal = "iso-tag"
	const sharedRunID = "dcn-iso-shared-run"

	seedEvent := func(tenantUUID uuid.UUID, runID string, orchID int64) {
		t.Helper()
		if err := Insert(ctxForHistoryTenant(tenantUUID), pool, &ScreenTestHistory{
			OrchestrationID:  orchID,
			EventType:        EventTypePassed,
			WorkflowID:       "wf-" + runID,
			RunID:            runID,
			TestKind:         "SNST",
			DatacenterNodeID: strptr(dcnID),
		}); err != nil {
			t.Fatalf("seed history %s: %v", runID, err)
		}
	}

	// Tenant A: the shared run_id, tagged.
	seedRun(t, pool, tenantA, sharedRunID, "test.star", "test_fn")
	seedTag(t, pool, tenantA, 9001, tagVal)
	tagRun(t, pool, tenantA, sharedRunID, 9001)
	seedEvent(tenantA, sharedRunID, 9001)

	// Tenant B: same run_id and same tag id/value as A, but the shared run is
	// NOT tagged under B — its event must stay hidden even though tenant A
	// tagged the colliding run_id.
	seedRun(t, pool, tenantB, sharedRunID, "test.star", "test_fn")
	seedTag(t, pool, tenantB, 9001, tagVal)
	seedEvent(tenantB, sharedRunID, 9002)

	// Tenant B: its own tagged run — the only event B may see.
	seedRun(t, pool, tenantB, "dcn-iso-tagged-b", "test.star", "test_fn")
	tagRun(t, pool, tenantB, "dcn-iso-tagged-b", 9001)
	seedEvent(tenantB, "dcn-iso-tagged-b", 9003)

	// Tenant B: a decoy run tagged with a different value whose tag id
	// collides with tenant C's tagVal row — leaks in if the tag-value lookup
	// ignores tenant.
	seedRun(t, pool, tenantB, "dcn-iso-decoy-b", "test.star", "test_fn")
	seedTag(t, pool, tenantB, 9002, "decoy-b")
	tagRun(t, pool, tenantB, "dcn-iso-decoy-b", 9002)
	seedEvent(tenantB, "dcn-iso-decoy-b", 9004)
	seedTag(t, pool, tenantC, 9002, tagVal)

	gotA, err := GetHistoryEventsByDatacenterNodeIDs(ctxForHistoryTenant(tenantA), pool, "", "", []string{dcnID}, []string{tagVal}, 0, false, "", "")
	if err != nil {
		t.Fatalf("GetHistoryEventsByDatacenterNodeIDs(A): %v", err)
	}
	if events := gotA[dcnID]; len(events) != 1 || events[0].RunID != sharedRunID {
		t.Errorf("tenant A: got %+v, want exactly its own %s event", events, sharedRunID)
	}

	gotB, err := GetHistoryEventsByDatacenterNodeIDs(ctxForHistoryTenant(tenantB), pool, "", "", []string{dcnID}, []string{tagVal}, 0, false, "", "")
	if err != nil {
		t.Fatalf("GetHistoryEventsByDatacenterNodeIDs(B): %v", err)
	}
	if events := gotB[dcnID]; len(events) != 1 || events[0].RunID != "dcn-iso-tagged-b" {
		t.Errorf("tenant B: got %+v, want exactly its own dcn-iso-tagged-b event", events)
	}
}

// TestGetAllHistoryEvents_TagTenantIsolation mirrors the shape above for the
// hostname-keyed helper, including the script/entrypoint filter path.
func TestGetAllHistoryEvents_TagTenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)

	tenantA, tenantB, tenantC := uuid.New(), uuid.New(), uuid.New()
	const hostname = "iso-tag-node"
	const tagVal = "iso-helper-tag"
	const sharedRunID = "helper-iso-shared-run"

	seedEvent := func(tenantUUID uuid.UUID, runID string, orchID int64) {
		t.Helper()
		if err := Insert(ctxForHistoryTenant(tenantUUID), pool, &ScreenTestHistory{
			OrchestrationID: orchID,
			EventType:       EventTypePassed,
			WorkflowID:      "wf-" + runID,
			RunID:           runID,
			TestKind:        "SNST",
			Hostname:        strptr(hostname),
		}); err != nil {
			t.Fatalf("seed history %s: %v", runID, err)
		}
	}

	// Tenant A: the shared run_id, tagged.
	seedRun(t, pool, tenantA, sharedRunID, "iso.star", "iso_fn")
	seedTag(t, pool, tenantA, 9101, tagVal)
	tagRun(t, pool, tenantA, sharedRunID, 9101)
	seedEvent(tenantA, sharedRunID, 9101)

	// Tenant B: colliding run_id and tag id/value, but the run is NOT tagged
	// under B.
	seedRun(t, pool, tenantB, sharedRunID, "iso.star", "iso_fn")
	seedTag(t, pool, tenantB, 9101, tagVal)
	seedEvent(tenantB, sharedRunID, 9102)

	// Tenant B: its own tagged run — the only event B may see.
	seedRun(t, pool, tenantB, "helper-iso-tagged-b", "iso.star", "iso_fn")
	tagRun(t, pool, tenantB, "helper-iso-tagged-b", 9101)
	seedEvent(tenantB, "helper-iso-tagged-b", 9103)

	// Tenant B: decoy run whose tag id collides with tenant C's tagVal row.
	seedRun(t, pool, tenantB, "helper-iso-decoy-b", "iso.star", "iso_fn")
	seedTag(t, pool, tenantB, 9102, "decoy-helper-b")
	tagRun(t, pool, tenantB, "helper-iso-decoy-b", 9102)
	seedEvent(tenantB, "helper-iso-decoy-b", 9104)
	seedTag(t, pool, tenantC, 9102, tagVal)

	gotA, err := GetAllHistoryEvents(ctxForHistoryTenant(tenantA), pool, "iso.star", "iso_fn", []string{hostname}, []string{tagVal})
	if err != nil {
		t.Fatalf("GetAllHistoryEvents(A): %v", err)
	}
	if events := gotA[hostname]; len(events) != 1 || events[0].RunID != sharedRunID {
		t.Errorf("tenant A: got %+v, want exactly its own %s event", events, sharedRunID)
	}

	gotB, err := GetAllHistoryEvents(ctxForHistoryTenant(tenantB), pool, "iso.star", "iso_fn", []string{hostname}, []string{tagVal})
	if err != nil {
		t.Fatalf("GetAllHistoryEvents(B): %v", err)
	}
	if events := gotB[hostname]; len(events) != 1 || events[0].RunID != "helper-iso-tagged-b" {
		t.Errorf("tenant B: got %+v, want exactly its own helper-iso-tagged-b event", events)
	}
}

func TestHistoryQueryTagFilters(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantA, tenantB, tenantC := uuid.New(), uuid.New(), uuid.New()
	ctx := ctxForHistoryTenant(tenantA)
	now := time.Now().UTC().Truncate(time.Second)
	const hostname, nodeID = "tag-filter-node", "dcn-tag-filter-node"
	for _, tenantUUID := range []uuid.UUID{tenantA, tenantB} {
		seedTag(t, pool, tenantUUID, 9201, "alpha")
		seedTag(t, pool, tenantUUID, 9202, "beta")
	}
	seedTag(t, pool, tenantA, 9203, "other")
	// The same tag ID must not borrow its value from another tenant.
	seedTag(t, pool, tenantC, 9203, "alpha")

	fixtures := []struct {
		tenantUUID uuid.UUID
		name       string
		orchID     int64
		tagIDs     []int64
	}{
		{tenantA, "both", 1, []int64{9201, 9202, 9203}},
		{tenantA, "alpha", 2, []int64{9201}},
		{tenantA, "beta", 3, []int64{9202}},
		{tenantA, "untagged", 4, nil},
		{tenantA, "other", 5, []int64{9203}},
		// Colliding run IDs and orchestration IDs must not transfer tags to A.
		{tenantB, "untagged", 40, []int64{9201, 9202}},
		{tenantB, "foreign", 5, []int64{9201, 9202}},
	}
	childEvents := make(map[string]*ScreenTestHistory)
	for i, fixture := range fixtures {
		fixtureCtx := ctxForHistoryTenant(fixture.tenantUUID)
		rootRunID, childRunID := fixture.name+"-root", fixture.name+"-child"
		seedRun(t, pool, fixture.tenantUUID, rootRunID, "sequence.star", "sequence")
		seedRun(t, pool, fixture.tenantUUID, childRunID, "test.star", "snst")
		for _, tagID := range fixture.tagIDs {
			tagRun(t, pool, fixture.tenantUUID, rootRunID, tagID)
		}
		occurredAt := now.Add(time.Duration(i) * time.Minute)
		// Multiple root events must not inflate the number of matched tags.
		for _, eventType := range []EventType{EventTypeRunning, EventTypePassed} {
			if err := Insert(fixtureCtx, pool, &ScreenTestHistory{
				OccurredAt: occurredAt.Add(-time.Second), OrchestrationID: fixture.orchID,
				TestKind: "sequence", EventType: eventType,
				WorkflowID: "wf-" + rootRunID, RunID: rootRunID,
			}); err != nil {
				t.Fatalf("insert root history: %v", err)
			}
		}
		phaseNumber := 1
		child := &ScreenTestHistory{
			OccurredAt: occurredAt, OrchestrationID: fixture.orchID,
			Hostname: strptr(hostname), DatacenterNodeID: strptr(nodeID),
			PhaseNumber: &phaseNumber, PhaseName: strptr("SNST"),
			TestKind: "screen_test_snst_phase", EventType: EventTypeFailed,
			WorkflowID: "wf-" + childRunID, RunID: childRunID,
		}
		if fixture.name == "both" {
			child.EventType = EventTypePassed
		}
		// Only the root carries tags; filtering still needs to reach its child.
		if err := Insert(fixtureCtx, pool, child); err != nil {
			t.Fatalf("insert child history: %v", err)
		}
		if fixture.tenantUUID == tenantA {
			childEvents[childRunID] = child
		}
	}

	allRuns := []string{"other-child", "untagged-child", "beta-child", "alpha-child", "both-child"}
	for _, tt := range []struct {
		name              string
		tags              []string
		excludedTagGroups [][]string
		wantRuns          []string
	}{
		{"include_all_tags", []string{"alpha", "beta"}, nil, []string{"both-child"}},
		{"include_alpha", []string{"alpha"}, nil, []string{"alpha-child", "both-child"}},
		{"include_beta", []string{"beta"}, nil, []string{"beta-child", "both-child"}},
		{"include_missing_tag", []string{"alpha", "missing"}, nil, nil},
		{"exclude_any_tag", nil, [][]string{{"alpha"}, {"beta"}}, []string{"other-child", "untagged-child"}},
		{"exclude_alpha", nil, [][]string{{"alpha"}}, []string{"other-child", "untagged-child", "beta-child"}},
		{"exclude_missing_tag", nil, [][]string{{"missing"}}, allRuns},
		{"include_empty_tags", nil, nil, allRuns},
		{"exclude_empty_groups", nil, [][]string{}, allRuns},
		{"exclude_complete_group", nil, [][]string{{"alpha", "beta"}}, []string{"other-child", "untagged-child", "beta-child", "alpha-child"}},
		{"exclude_union_of_groups", nil, [][]string{{"alpha", "beta"}, {"other"}}, []string{"untagged-child", "beta-child", "alpha-child"}},
		{"include_and_exclude", []string{"alpha"}, [][]string{{"beta"}}, []string{"alpha-child"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			options := HistoryQueryOptions{Tags: tt.tags, ExcludedTagGroups: tt.excludedTagGroups}
			perRun, err := GetLatestStatusesPerRun(ctx, pool, []string{nodeID}, options)
			if err != nil {
				t.Fatalf("GetLatestStatusesPerRun: %v", err)
			}
			var gotRuns []string
			for _, status := range perRun {
				gotRuns = append(gotRuns, status.RunID)
			}
			if !slices.Equal(gotRuns, tt.wantRuns) {
				t.Errorf("runs = %v, want %v", gotRuns, tt.wantRuns)
			}

			latest, err := GetLatestStatusesPerTestKind(ctx, pool, []string{nodeID}, options)
			if err != nil {
				t.Fatalf("GetLatestStatusesPerTestKind: %v", err)
			}
			activities, err := GetHostnameLastActivities(ctx, pool, options)
			if err != nil {
				t.Fatalf("GetHostnameLastActivities: %v", err)
			}
			if len(tt.wantRuns) == 0 {
				if len(latest) != 0 || len(activities) != 0 {
					t.Errorf("want no matching history, got latest=%+v, activities=%+v", latest, activities)
				}
				return
			}
			// Tag filtering must precede both latest-result selection and MAX(time).
			want := childEvents[tt.wantRuns[0]]
			if len(latest) != 1 {
				t.Fatalf("got %d latest statuses, want 1", len(latest))
			}
			if latest[0].EventType != want.EventType || !latest[0].OccurredAt.Equal(want.OccurredAt) {
				t.Errorf("latest = %+v, want %s at %s", *latest[0], want.EventType, want.OccurredAt)
			}
			if len(activities) != 1 || activities[0].Hostname != hostname || !activities[0].LastActivity.Equal(want.OccurredAt) {
				t.Errorf("activities = %+v, want %s at %s", activities, hostname, want.OccurredAt)
			}
		})
	}
}

func TestHistoryQueryOptionsRejectsEmptyTagGroup(t *testing.T) {
	options := HistoryQueryOptions{ExcludedTagGroups: [][]string{{"alpha"}, {}}}
	if err := validateHistoryQueryOptions(options); err == nil {
		t.Fatal("empty excluded tag group accepted, want validation error")
	}
}

func TestGetLatestStatusesPerTestKind(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := t.Context()

	defaultTenantUUID := tenant.DefaultTenantUUID
	otherTenantUUID := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	ctxDefault := tenant.NewContext(ctx, &tenant.TenantContext{SelectedTenants: []uuid.UUID{defaultTenantUUID}})
	ctxOther := tenant.NewContext(ctx, &tenant.TenantContext{SelectedTenants: []uuid.UUID{otherTenantUUID}})

	now := time.Now().UTC().Truncate(time.Second)

	// node1 SNST failed first, then passed: latest must win.
	insertLatestStatusHistory(t, pool, ctxDefault, "node1", "screen_test_snst_phase", "", EventTypeFailed, now.Add(-2*time.Hour), 1)
	insertLatestStatusHistory(t, pool, ctxDefault, "node1", "screen_test_snst_phase", "", EventTypePassed, now.Add(-time.Hour), 2)
	insertLatestStatusHistory(t, pool, ctxDefault, "node1", "screen_test_mnst_phase", "", EventTypeFailed, now.Add(-30*time.Minute), 3)
	insertLatestStatusHistory(t, pool, ctxDefault, "node2", "screen_test_snst_phase", "", EventTypePassed, now.Add(-3*time.Hour), 4)
	// Not requested below; must not leak into results.
	insertLatestStatusHistory(t, pool, ctxDefault, "node3", "screen_test_snst_phase", "", EventTypeFailed, now, 5)
	// Same hostname, different tenant; must not leak into the default tenant's view.
	insertLatestStatusHistory(t, pool, ctxOther, "node1", "screen_test_snst_phase", "", EventTypeFailed, now, 6)
	// The later insert must break an occurred_at tie deterministically.
	tieTime := now.Add(-10 * time.Minute)
	insertLatestStatusHistory(t, pool, ctxDefault, "node-tie", "screen_test_snst_phase", "", EventTypePassed, tieTime, 7)
	insertLatestStatusHistory(t, pool, ctxDefault, "node-tie", "screen_test_snst_phase", "", EventTypeFailed, tieTime, 8)
	// Sequence phases share a test kind but must produce separate rows.
	insertLatestStatusHistory(t, pool, ctxDefault, "node-seq", "screen_test_screentest_sequence", "SNST", EventTypePassed, now.Add(-5*time.Minute), 20)
	insertLatestStatusHistory(t, pool, ctxDefault, "node-seq", "screen_test_screentest_sequence", "MNST", EventTypeFailed, now.Add(-4*time.Minute), 21)
	// node-swap: the hostname's history spans two physical nodes. The old
	// hardware's failure belongs to dcn-node-swap-old and must not surface
	// when querying the replacement node's DCN ID.
	oldNodeID := "dcn-node-swap-old"
	swapHostname := "node-swap"
	if err := Insert(ctxDefault, pool, &ScreenTestHistory{
		OccurredAt:       now.Add(-6 * time.Hour),
		OrchestrationID:  30,
		Hostname:         &swapHostname,
		DatacenterNodeID: &oldNodeID,
		TestKind:         "screen_test_snst_phase",
		EventType:        EventTypeFailed,
		WorkflowID:       "wf-node-swap-old",
		RunID:            "run-30",
	}); err != nil {
		t.Fatalf("insert history record: %v", err)
	}
	insertLatestStatusHistory(t, pool, ctxDefault, "node-swap", "screen_test_mnst_phase", "", EventTypePassed, now.Add(-time.Hour), 31)

	statuses, err := GetLatestStatusesPerTestKind(ctxDefault, pool, []string{"dcn-node1", "dcn-node2", "dcn-node-tie", "dcn-node-seq", "dcn-node-swap", "dcn-node-without-history"}, HistoryQueryOptions{})
	if err != nil {
		t.Fatalf("GetLatestStatusesPerTestKind failed: %v", err)
	}

	type key struct{ nodeID, testKind, phaseName string }
	got := make(map[key]*ScreenTestHistory, len(statuses))
	for _, s := range statuses {
		if s.DatacenterNodeID == nil || s.PhaseName == nil {
			t.Fatalf("status key fields not populated: %+v", s)
		}
		got[key{*s.DatacenterNodeID, s.TestKind, *s.PhaseName}] = s
	}
	want := map[key]EventType{
		{"dcn-node1", "screen_test_snst_phase", ""}:                 EventTypePassed,
		{"dcn-node1", "screen_test_mnst_phase", ""}:                 EventTypeFailed,
		{"dcn-node2", "screen_test_snst_phase", ""}:                 EventTypePassed,
		{"dcn-node-tie", "screen_test_snst_phase", ""}:              EventTypeFailed,
		{"dcn-node-seq", "screen_test_screentest_sequence", "SNST"}: EventTypePassed,
		{"dcn-node-seq", "screen_test_screentest_sequence", "MNST"}: EventTypeFailed,
		{"dcn-node-swap", "screen_test_mnst_phase", ""}:             EventTypePassed,
	}
	if len(statuses) != len(want) {
		t.Fatalf("got %d status rows, want %d: %v", len(statuses), len(want), statuses)
	}
	for k, wantEventType := range want {
		if status := got[k]; status == nil || status.EventType != wantEventType {
			t.Errorf("%+v: got %+v, want %s", k, status, wantEventType)
		}
	}
	if status := got[key{"dcn-node1", "screen_test_snst_phase", ""}]; status != nil && !status.OccurredAt.Equal(now.Add(-time.Hour)) {
		t.Errorf("node1 snst: got occurred_at %v, want %v", status.OccurredAt, now.Add(-time.Hour))
	}

	empty, err := GetLatestStatusesPerTestKind(ctxDefault, pool, nil, HistoryQueryOptions{})
	if err != nil {
		t.Fatalf("GetLatestStatusesPerTestKind with no node IDs failed: %v", err)
	}
	if len(empty) != 0 {
		t.Errorf("expected no rows for empty node ID list, got %d", len(empty))
	}
}

func TestGetLatestStatusesPerTestKindHonorsFullResets(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenant.DefaultTenantUUID}})
	now := time.Now().UTC().Truncate(time.Second)
	resetAt := now.Add(-time.Hour)
	otherTenantUUID := uuid.MustParse("00000000-0000-0000-0000-000000000002")

	const (
		pipelineScript     = "pipeline.star"
		pipelineEntrypoint = "pipeline_main"
		resetNode          = "full-reset-node"
		controlNode        = "full-reset-control"
	)

	// Full resets do not require test identity, so even legacy history rows
	// without matching screentest_runs records must be cut off.
	insertLatestStatusHistory(t, pool, ctx, resetNode, "pre_reset", "", EventTypeFailed, now.Add(-2*time.Hour), 300)
	insertLatestStatusHistory(t, pool, ctx, resetNode, "at_reset", "", EventTypePassed, resetAt, 301)
	insertLatestStatusHistory(t, pool, ctx, resetNode, "post_reset", "", EventTypePassed, now.Add(-30*time.Minute), 302)
	insertLatestStatusHistory(t, pool, ctx, controlNode, "pre_reset", "", EventTypePassed, now.Add(-2*time.Hour), 303)

	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_pipeline_resets
			(tenant_uuid, script_name, entrypoint_name, datacenter_node_id, created_by, reset_at)
		VALUES
			(@tenant_uuid, @script_name, @entrypoint_name, @reset_node_id, 'test', @reset_at),
			(@tenant_uuid, 'other-pipeline.star', @entrypoint_name, @control_node_id, 'test', @reset_at),
			(@other_tenant_uuid, @script_name, @entrypoint_name, @control_node_id, 'test', @reset_at)`,
		pgx.NamedArgs{
			"tenant_uuid":       tenant.DefaultTenantUUID,
			"other_tenant_uuid": otherTenantUUID,
			"script_name":       pipelineScript,
			"entrypoint_name":   pipelineEntrypoint,
			"reset_node_id":     "dcn-" + resetNode,
			"control_node_id":   "dcn-" + controlNode,
			"reset_at":          resetAt,
		}); err != nil {
		t.Fatalf("insert full resets: %v", err)
	}

	statuses, err := GetLatestStatusesPerTestKind(
		ctx,
		pool,
		[]string{"dcn-" + resetNode, "dcn-" + controlNode},
		HistoryQueryOptions{
			ApplyResets: true,
			ResetScopes: []PipelineResetScope{{
				PipelineScriptName:     pipelineScript,
				PipelineEntrypointName: pipelineEntrypoint,
			}},
		},
	)
	if err != nil {
		t.Fatalf("GetLatestStatusesPerTestKind failed: %v", err)
	}

	type statusKey struct{ nodeID, testKind string }
	got := make(map[statusKey]*ScreenTestHistory, len(statuses))
	for _, status := range statuses {
		got[statusKey{nodeID: *status.DatacenterNodeID, testKind: status.TestKind}] = status
	}
	want := map[statusKey]EventType{
		{nodeID: "dcn-" + resetNode, testKind: "at_reset"}:    EventTypePassed,
		{nodeID: "dcn-" + resetNode, testKind: "post_reset"}:  EventTypePassed,
		{nodeID: "dcn-" + controlNode, testKind: "pre_reset"}: EventTypePassed,
	}
	if len(got) != len(want) {
		t.Fatalf("got %d statuses, want %d: %+v", len(got), len(want), statuses)
	}
	for key, wantEventType := range want {
		if status := got[key]; status == nil || status.EventType != wantEventType {
			t.Errorf("%+v: got %+v, want %s", key, status, wantEventType)
		}
	}
}

func TestGetLatestStatusesPerTestKindHonorsTargetedResets(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenant.DefaultTenantUUID}})
	now := time.Now().UTC().Truncate(time.Second)

	const (
		pipelineScript     = "pipeline.star"
		pipelineEntrypoint = "pipeline_main"
		sequenceScript     = "sequence.star"
		sequenceWorkflow   = "sequence_workflow"
		targetTestScript   = "screen_tests.star"
		targetWorkflow     = "target_test"
		otherWorkflow      = "other_test"
		hostname           = "target-reset-node"
		nodeID             = "dcn-target-reset-node"
		testKind           = "screen_test_sequence"
		phaseName          = "SNST"
	)

	insertPhaseStatus := func(orchestrationID int64, rootRunID, childRunID, childWorkflow string, eventType EventType, occurredAt time.Time) {
		t.Helper()
		seedRun(t, pool, tenant.DefaultTenantUUID, rootRunID, sequenceScript, sequenceWorkflow)
		seedRun(t, pool, tenant.DefaultTenantUUID, childRunID, targetTestScript, childWorkflow)
		if err := Insert(ctx, pool, &ScreenTestHistory{
			OccurredAt:      occurredAt,
			OrchestrationID: orchestrationID,
			TestKind:        testKind,
			EventType:       eventType,
			WorkflowID:      "wf-" + rootRunID,
			RunID:           rootRunID,
		}); err != nil {
			t.Fatalf("insert root history identity: %v", err)
		}
		phase := phaseName
		if err := Insert(ctx, pool, &ScreenTestHistory{
			OccurredAt:       occurredAt,
			OrchestrationID:  orchestrationID,
			PhaseName:        &phase,
			Hostname:         strptr(hostname),
			DatacenterNodeID: strptr(nodeID),
			TestKind:         testKind,
			EventType:        eventType,
			WorkflowID:       "child-wf-" + childRunID,
			RunID:            childRunID,
		}); err != nil {
			t.Fatalf("insert node history status: %v", err)
		}
	}

	// Both attempts share the sequence identity, but only the newer attempt's
	// child test matches the targeted reset.
	insertPhaseStatus(400, "root-other", "child-other", otherWorkflow, EventTypePassed, now.Add(-2*time.Hour))
	insertPhaseStatus(401, "root-target-pre", "child-target-pre", targetWorkflow, EventTypeFailed, now.Add(-90*time.Minute))

	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_pipeline_resets
			(tenant_uuid, script_name, entrypoint_name, datacenter_node_id, created_by, reset_at,
			 test_script_name, test_workflow_name)
		VALUES
			(@tenant_uuid, @pipeline_script, @pipeline_entrypoint, @node_id, 'test', @reset_at,
			 @test_script, @target_workflow)`,
		pgx.NamedArgs{
			"tenant_uuid":         tenant.DefaultTenantUUID,
			"pipeline_script":     pipelineScript,
			"pipeline_entrypoint": pipelineEntrypoint,
			"node_id":             nodeID,
			"reset_at":            now.Add(-time.Hour),
			"test_script":         targetTestScript,
			"target_workflow":     targetWorkflow,
		}); err != nil {
		t.Fatalf("insert targeted reset: %v", err)
	}

	options := HistoryQueryOptions{
		ApplyResets: true,
		ResetScopes: []PipelineResetScope{{
			PipelineScriptName:     pipelineScript,
			PipelineEntrypointName: pipelineEntrypoint,
		}},
	}
	statuses, err := GetLatestStatusesPerTestKind(ctx, pool, []string{nodeID}, options)
	if err != nil {
		t.Fatalf("GetLatestStatusesPerTestKind failed: %v", err)
	}
	if len(statuses) != 1 || statuses[0].EventType != EventTypePassed || !statuses[0].OccurredAt.Equal(now.Add(-2*time.Hour)) {
		t.Fatalf("statuses = %+v, want unrelated older pass after targeted reset", statuses)
	}

	insertPhaseStatus(402, "root-target-post", "child-target-post", targetWorkflow, EventTypeFailed, now.Add(-30*time.Minute))
	statuses, err = GetLatestStatusesPerTestKind(ctx, pool, []string{nodeID}, options)
	if err != nil {
		t.Fatalf("GetLatestStatusesPerTestKind after post-reset status failed: %v", err)
	}
	if len(statuses) != 1 || statuses[0].EventType != EventTypeFailed || !statuses[0].OccurredAt.Equal(now.Add(-30*time.Minute)) {
		t.Fatalf("statuses = %+v, want post-reset target failure", statuses)
	}
}

func TestGetLatestStatusesPerTestKindValidatesResetScope(t *testing.T) {
	tests := []HistoryQueryOptions{
		{ApplyResets: true},
		{ApplyResets: true, ResetScopes: []PipelineResetScope{{PipelineEntrypointName: "pipeline_main"}}},
		{ApplyResets: true, ResetScopes: []PipelineResetScope{{PipelineScriptName: "pipeline.star"}}},
	}
	for _, options := range tests {
		if _, err := GetLatestStatusesPerTestKind(t.Context(), nil, nil, options); err == nil {
			t.Errorf("GetLatestStatusesPerTestKind(%+v) succeeded, want reset scope validation error", options)
		}
	}
}

func TestGetLatestStatusesPerTestKindNormalizesStaleRunning(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	defaultTenantUUID := tenant.DefaultTenantUUID
	otherTenantUUID := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{defaultTenantUUID}})
	now := time.Now().UTC().Truncate(time.Second)

	tests := []struct {
		name, temporalStatus string
		temporalTenant       uuid.UUID
		want                 EventType
	}{
		{name: "running", temporalStatus: "RUNNING", temporalTenant: defaultTenantUUID, want: EventTypeRunning},
		{name: "continued as new", temporalStatus: "CONTINUED_AS_NEW", temporalTenant: defaultTenantUUID, want: EventTypeRunning},
		{name: "completed", temporalStatus: "COMPLETED", temporalTenant: defaultTenantUUID, want: EventTypeUnknown},
		{name: "failed", temporalStatus: "FAILED", temporalTenant: defaultTenantUUID, want: EventTypeUnknown},
		{name: "terminated", temporalStatus: "TERMINATED", temporalTenant: defaultTenantUUID, want: EventTypeUnknown},
		{name: "canceled", temporalStatus: "CANCELED", temporalTenant: defaultTenantUUID, want: EventTypeUnknown},
		{name: "timed out", temporalStatus: "TIMED_OUT", temporalTenant: defaultTenantUUID, want: EventTypeUnknown},
		{name: "missing temporal row", want: EventTypeUnknown},
		{name: "other tenant temporal row", temporalStatus: "RUNNING", temporalTenant: otherTenantUUID, want: EventTypeUnknown},
	}

	nodeIDs := make([]string, 0, len(tests))
	for i, test := range tests {
		hostname := fmt.Sprintf("status-node-%d", i)
		nodeIDs = append(nodeIDs, "dcn-"+hostname)
		event := insertLatestStatusHistory(t, pool, ctx, hostname, "screen_test_snst_phase", "", EventTypeRunning, now, int64(100+i))
		if test.temporalStatus != "" {
			insertTemporalRunStatus(t, pool, test.temporalTenant, event.WorkflowID, event.RunID, test.temporalStatus)
		}
	}

	statuses, err := GetLatestStatusesPerTestKind(ctx, pool, nodeIDs, HistoryQueryOptions{})
	if err != nil {
		t.Fatalf("GetLatestStatusesPerTestKind failed: %v", err)
	}
	gotByNodeID := make(map[string]EventType, len(statuses))
	for _, status := range statuses {
		gotByNodeID[*status.DatacenterNodeID] = status.EventType
	}
	if len(gotByNodeID) != len(tests) {
		t.Fatalf("got %d statuses, want %d: %+v", len(gotByNodeID), len(tests), statuses)
	}
	for i, test := range tests {
		nodeID := fmt.Sprintf("dcn-status-node-%d", i)
		if got := gotByNodeID[nodeID]; got != test.want {
			t.Errorf("%s: got %s, want %s", test.name, got, test.want)
		}
	}
}

func TestGetLatestStatusesPerRun(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := t.Context()

	defaultTenantUUID := tenant.DefaultTenantUUID
	otherTenantUUID := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	ctxDefault := tenant.NewContext(ctx, &tenant.TenantContext{SelectedTenants: []uuid.UUID{defaultTenantUUID}})
	ctxOther := tenant.NewContext(ctx, &tenant.TenantContext{SelectedTenants: []uuid.UUID{otherTenantUUID}})

	now := time.Now().UTC().Truncate(time.Second)

	// node1 SNST failed in one run, then passed in another: both runs must
	// surface, newest first.
	insertLatestStatusHistory(t, pool, ctxDefault, "node1", "screen_test_snst_phase", "", EventTypeFailed, now.Add(-2*time.Hour), 1)
	insertLatestStatusHistory(t, pool, ctxDefault, "node1", "screen_test_snst_phase", "", EventTypePassed, now.Add(-time.Hour), 2)
	insertLatestStatusHistory(t, pool, ctxDefault, "node1", "screen_test_mnst_phase", "", EventTypeFailed, now.Add(-30*time.Minute), 3)
	insertLatestStatusHistory(t, pool, ctxDefault, "node2", "screen_test_snst_phase", "", EventTypePassed, now.Add(-3*time.Hour), 4)
	// Not requested below; must not leak into results.
	insertLatestStatusHistory(t, pool, ctxDefault, "node3", "screen_test_snst_phase", "", EventTypeFailed, now, 5)
	// Same hostname, different tenant; must not leak into the default tenant's view.
	insertLatestStatusHistory(t, pool, ctxOther, "node1", "screen_test_snst_phase", "", EventTypeFailed, now, 6)
	// Two events within ONE run (same orchestration id, so same workflow and
	// run id) sharing occurred_at: the run must collapse to a single row and
	// the later insert must win the tie.
	tieTime := now.Add(-10 * time.Minute)
	insertLatestStatusHistory(t, pool, ctxDefault, "node-tie", "screen_test_snst_phase", "", EventTypePassed, tieTime, 7)
	insertLatestStatusHistory(t, pool, ctxDefault, "node-tie", "screen_test_snst_phase", "", EventTypeFailed, tieTime, 7)
	// Sequence phases share a test kind but must produce separate rows.
	insertLatestStatusHistory(t, pool, ctxDefault, "node-seq", "screen_test_screentest_sequence", "SNST", EventTypePassed, now.Add(-5*time.Minute), 20)
	insertLatestStatusHistory(t, pool, ctxDefault, "node-seq", "screen_test_screentest_sequence", "MNST", EventTypeFailed, now.Add(-4*time.Minute), 21)
	// node-swap: the hostname's history spans two physical nodes. The old
	// hardware's failure belongs to dcn-node-swap-old and must not surface
	// when querying the replacement node's DCN ID.
	oldNodeID := "dcn-node-swap-old"
	swapHostname := "node-swap"
	if err := Insert(ctxDefault, pool, &ScreenTestHistory{
		OccurredAt:       now.Add(-6 * time.Hour),
		OrchestrationID:  30,
		Hostname:         &swapHostname,
		DatacenterNodeID: &oldNodeID,
		TestKind:         "screen_test_snst_phase",
		EventType:        EventTypeFailed,
		WorkflowID:       "wf-node-swap-old",
		RunID:            "run-30",
	}); err != nil {
		t.Fatalf("insert history record: %v", err)
	}
	insertLatestStatusHistory(t, pool, ctxDefault, "node-swap", "screen_test_mnst_phase", "", EventTypePassed, now.Add(-time.Hour), 31)

	statuses, err := GetLatestStatusesPerRun(ctxDefault, pool, []string{"dcn-node1", "dcn-node2", "dcn-node-tie", "dcn-node-seq", "dcn-node-swap", "dcn-node-without-history"}, HistoryQueryOptions{})
	if err != nil {
		t.Fatalf("GetLatestStatusesPerRun failed: %v", err)
	}

	type key struct{ nodeID, testKind, phaseName, runID string }
	got := make(map[key]*ScreenTestHistory, len(statuses))
	for _, s := range statuses {
		if s.DatacenterNodeID == nil || s.PhaseName == nil {
			t.Fatalf("status key fields not populated: %+v", s)
		}
		got[key{*s.DatacenterNodeID, s.TestKind, *s.PhaseName, s.RunID}] = s
	}
	want := map[key]EventType{
		{"dcn-node1", "screen_test_snst_phase", "", "run-1"}:                  EventTypeFailed,
		{"dcn-node1", "screen_test_snst_phase", "", "run-2"}:                  EventTypePassed,
		{"dcn-node1", "screen_test_mnst_phase", "", "run-3"}:                  EventTypeFailed,
		{"dcn-node2", "screen_test_snst_phase", "", "run-4"}:                  EventTypePassed,
		{"dcn-node-tie", "screen_test_snst_phase", "", "run-7"}:               EventTypeFailed,
		{"dcn-node-seq", "screen_test_screentest_sequence", "SNST", "run-20"}: EventTypePassed,
		{"dcn-node-seq", "screen_test_screentest_sequence", "MNST", "run-21"}: EventTypeFailed,
		{"dcn-node-swap", "screen_test_mnst_phase", "", "run-31"}:             EventTypePassed,
	}
	if len(statuses) != len(want) {
		t.Fatalf("got %d status rows, want %d: %v", len(statuses), len(want), statuses)
	}
	for k, wantEventType := range want {
		if status := got[k]; status == nil || status.EventType != wantEventType {
			t.Errorf("%+v: got %+v, want %s", k, status, wantEventType)
		}
	}
	if status := got[key{"dcn-node1", "screen_test_snst_phase", "", "run-2"}]; status != nil && !status.OccurredAt.Equal(now.Add(-time.Hour)) {
		t.Errorf("node1 snst run-2: got occurred_at %v, want %v", status.OccurredAt, now.Add(-time.Hour))
	}

	// Within a (node, test kind, phase) group, rows come back newest-first.
	var node1SNSTRuns []string
	for _, s := range statuses {
		if *s.DatacenterNodeID == "dcn-node1" && s.TestKind == "screen_test_snst_phase" {
			node1SNSTRuns = append(node1SNSTRuns, s.RunID)
		}
	}
	if len(node1SNSTRuns) != 2 || node1SNSTRuns[0] != "run-2" || node1SNSTRuns[1] != "run-1" {
		t.Errorf("node1 snst runs = %v, want [run-2 run-1] (newest first)", node1SNSTRuns)
	}

	empty, err := GetLatestStatusesPerRun(ctxDefault, pool, nil, HistoryQueryOptions{})
	if err != nil {
		t.Fatalf("GetLatestStatusesPerRun with no node IDs failed: %v", err)
	}
	if len(empty) != 0 {
		t.Errorf("expected no rows for empty node ID list, got %d", len(empty))
	}
}

func TestGetLatestStatusesPerRunHonorsFullResets(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenant.DefaultTenantUUID}})
	now := time.Now().UTC().Truncate(time.Second)
	resetAt := now.Add(-time.Hour)

	const (
		hostname           = "per-run-reset-node"
		nodeID             = "dcn-per-run-reset-node"
		pipelineScript     = "pipeline.star"
		pipelineEntrypoint = "pipeline_main"
	)

	insertLatestStatusHistory(t, pool, ctx, hostname, "screen_test_snst_phase", "", EventTypeFailed, now.Add(-2*time.Hour), 500)
	insertLatestStatusHistory(t, pool, ctx, hostname, "screen_test_snst_phase", "", EventTypePassed, now.Add(-30*time.Minute), 501)

	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_pipeline_resets
			(tenant_uuid, script_name, entrypoint_name, datacenter_node_id, created_by, reset_at)
		VALUES
			(@tenant_uuid, @script_name, @entrypoint_name, @node_id, 'test', @reset_at)`,
		pgx.NamedArgs{
			"tenant_uuid":     tenant.DefaultTenantUUID,
			"script_name":     pipelineScript,
			"entrypoint_name": pipelineEntrypoint,
			"node_id":         nodeID,
			"reset_at":        resetAt,
		}); err != nil {
		t.Fatalf("insert pipeline reset: %v", err)
	}

	statuses, err := GetLatestStatusesPerRun(ctx, pool, []string{nodeID}, HistoryQueryOptions{
		ApplyResets: true,
		ResetScopes: []PipelineResetScope{{
			PipelineScriptName:     pipelineScript,
			PipelineEntrypointName: pipelineEntrypoint,
		}},
	})
	if err != nil {
		t.Fatalf("GetLatestStatusesPerRun failed: %v", err)
	}
	if len(statuses) != 1 || statuses[0].RunID != "run-501" {
		t.Fatalf("reset-aware statuses = %+v, want only the post-reset run", statuses)
	}

	allStatuses, err := GetLatestStatusesPerRun(ctx, pool, []string{nodeID}, HistoryQueryOptions{})
	if err != nil {
		t.Fatalf("GetLatestStatusesPerRun failed: %v", err)
	}
	if len(allStatuses) != 2 {
		t.Fatalf("unfiltered statuses = %+v, want both runs", allStatuses)
	}
}

func TestOrchestrationWorkflowIDs(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	defaultTenantUUID := tenant.DefaultTenantUUID
	otherTenantUUID := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	ctxDefault := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{defaultTenantUUID}})
	ctxOther := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{otherTenantUUID}})

	now := time.Now().UTC().Truncate(time.Second)
	insertOrch := func(tenantCtx context.Context, orchestrationID int64, eventType EventType, workflowID string, occurredAt time.Time) {
		t.Helper()
		if err := Insert(tenantCtx, pool, &ScreenTestHistory{
			OccurredAt:      occurredAt,
			OrchestrationID: orchestrationID,
			TestKind:        "screen_test_snst_phase",
			EventType:       eventType,
			WorkflowID:      workflowID,
			RunID:           "run-" + workflowID,
		}); err != nil {
			t.Fatalf("insert orchestration event: %v", err)
		}
	}

	// Orchestration 100 recorded two orchestration-level events; the newest
	// workflow_id wins.
	insertOrch(ctxDefault, 100, EventTypeRunning, "wf-orch-100-old", now.Add(-2*time.Hour))
	insertOrch(ctxDefault, 100, EventTypePassed, "wf-orch-100", now.Add(-time.Hour))
	// Orchestration 200: a single event.
	insertOrch(ctxDefault, 200, EventTypePassed, "wf-orch-200", now)
	// Orchestration 300 recorded only a node event, no orchestration-level one,
	// so it must be absent from the map (its runs link to nothing).
	insertLatestStatusHistory(t, pool, ctxDefault, "node-x", "screen_test_snst_phase", "", EventTypePassed, now, 300)
	// The same orchestration_id under another tenant must not leak.
	insertOrch(ctxOther, 100, EventTypePassed, "wf-orch-100-other", now)

	got, err := OrchestrationWorkflowIDs(ctxDefault, pool, []int64{100, 200, 300, 999})
	if err != nil {
		t.Fatalf("OrchestrationWorkflowIDs failed: %v", err)
	}
	want := map[int64]string{100: "wf-orch-100", 200: "wf-orch-200"}
	if len(got) != len(want) {
		t.Fatalf("got %d entries, want %d: %v", len(got), len(want), got)
	}
	for id, wf := range want {
		if got[id] != wf {
			t.Errorf("orchestration %d: got %q, want %q", id, got[id], wf)
		}
	}
	// Orchestrations without an orchestration-level event (300) and unknown ids
	// (999) are simply absent.
	if wf, ok := got[300]; ok {
		t.Errorf("orchestration 300 should be absent, got %q", wf)
	}

	empty, err := OrchestrationWorkflowIDs(ctxDefault, pool, nil)
	if err != nil {
		t.Fatalf("OrchestrationWorkflowIDs with no ids failed: %v", err)
	}
	if len(empty) != 0 {
		t.Errorf("expected empty map for no ids, got %d", len(empty))
	}
}

func TestGetLatestStatusesPerRunNormalizesStaleRunning(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	defaultTenantUUID := tenant.DefaultTenantUUID
	otherTenantUUID := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{defaultTenantUUID}})
	now := time.Now().UTC().Truncate(time.Second)

	tests := []struct {
		name, temporalStatus string
		temporalTenant       uuid.UUID
		want                 EventType
	}{
		{name: "running", temporalStatus: "RUNNING", temporalTenant: defaultTenantUUID, want: EventTypeRunning},
		{name: "continued as new", temporalStatus: "CONTINUED_AS_NEW", temporalTenant: defaultTenantUUID, want: EventTypeRunning},
		{name: "completed", temporalStatus: "COMPLETED", temporalTenant: defaultTenantUUID, want: EventTypeUnknown},
		{name: "failed", temporalStatus: "FAILED", temporalTenant: defaultTenantUUID, want: EventTypeUnknown},
		{name: "terminated", temporalStatus: "TERMINATED", temporalTenant: defaultTenantUUID, want: EventTypeUnknown},
		{name: "canceled", temporalStatus: "CANCELED", temporalTenant: defaultTenantUUID, want: EventTypeUnknown},
		{name: "timed out", temporalStatus: "TIMED_OUT", temporalTenant: defaultTenantUUID, want: EventTypeUnknown},
		{name: "missing temporal row", want: EventTypeUnknown},
		{name: "other tenant temporal row", temporalStatus: "RUNNING", temporalTenant: otherTenantUUID, want: EventTypeUnknown},
	}

	nodeIDs := make([]string, 0, len(tests))
	for i, test := range tests {
		hostname := fmt.Sprintf("status-node-%d", i)
		nodeIDs = append(nodeIDs, "dcn-"+hostname)
		event := insertLatestStatusHistory(t, pool, ctx, hostname, "screen_test_snst_phase", "", EventTypeRunning, now, int64(100+i))
		if test.temporalStatus != "" {
			insertTemporalRunStatus(t, pool, test.temporalTenant, event.WorkflowID, event.RunID, test.temporalStatus)
		}
	}

	statuses, err := GetLatestStatusesPerRun(ctx, pool, nodeIDs, HistoryQueryOptions{})
	if err != nil {
		t.Fatalf("GetLatestStatusesPerRun failed: %v", err)
	}
	gotByNodeID := make(map[string]EventType, len(statuses))
	for _, status := range statuses {
		gotByNodeID[*status.DatacenterNodeID] = status.EventType
	}
	if len(gotByNodeID) != len(tests) {
		t.Fatalf("got %d statuses, want %d: %+v", len(gotByNodeID), len(tests), statuses)
	}
	for i, test := range tests {
		nodeID := fmt.Sprintf("dcn-status-node-%d", i)
		if got := gotByNodeID[nodeID]; got != test.want {
			t.Errorf("%s: got %s, want %s", test.name, got, test.want)
		}
	}
}

func insertLatestStatusHistory(t *testing.T, pool *pgxpool.Pool, tenantCtx context.Context, hostname, testKind, phaseName string, eventType EventType, occurredAt time.Time, orchestrationID int64) *ScreenTestHistory {
	t.Helper()
	nodeID := "dcn-" + hostname
	event := &ScreenTestHistory{
		OccurredAt:       occurredAt,
		OrchestrationID:  orchestrationID,
		Hostname:         &hostname,
		DatacenterNodeID: &nodeID,
		TestKind:         testKind,
		EventType:        eventType,
		WorkflowID:       fmt.Sprintf("wf-%s-%s", hostname, testKind),
		RunID:            fmt.Sprintf("run-%d", orchestrationID),
	}
	if phaseName != "" {
		event.PhaseName = &phaseName
	}
	if err := Insert(tenantCtx, pool, event); err != nil {
		t.Fatalf("insert history record: %v", err)
	}
	return event
}

func insertTemporalRunStatus(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, workflowID, runID, status string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO temporal_runs (tenant_uuid, workflow_id, run_id, workflow_type, status, started_at)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test_workflow', @status, NOW())`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "workflow_id": workflowID, "run_id": runID, "status": status}); err != nil {
		t.Fatalf("insert temporal run %s/%s: %v", workflowID, runID, err)
	}
}

func TestPhaseNameScopesDispatchEvidence(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantA, tenantB := uuid.New(), uuid.New()
	ctx := ctxForHistoryTenant(tenantA)
	const (
		script             = "dispatch.star"
		workflow           = "dispatch_validator"
		pipelineScript     = "pipeline.star"
		pipelineEntrypoint = "pipeline_main"
		pipelineTag        = "pipeline:primary"
		otherPipelineTag   = "pipeline:other"
		suiteA             = "Custom smoke:1"
		suiteB             = "full"
	)
	base := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	for _, tenantUUID := range []uuid.UUID{tenantA, tenantB} {
		for i, value := range []string{pipelineTag, otherPipelineTag} {
			seedTag(t, pool, tenantUUID, int64(i+1), value)
		}
	}
	seed := func(tenantUUID uuid.UUID, runID string, orchestrationID int64, hostname string, eventType EventType, minute int, phaseName string, tagIDs ...int64) {
		t.Helper()
		seedRun(t, pool, tenantUUID, runID, script, workflow)
		for _, tagID := range tagIDs {
			tagRun(t, pool, tenantUUID, runID, tagID)
		}
		var recordedPhase *string
		if phaseName != "" {
			recordedPhase = strptr(phaseName)
		}
		if err := Insert(ctxForHistoryTenant(tenantUUID), pool, &ScreenTestHistory{
			OrchestrationID:  orchestrationID,
			OccurredAt:       base.Add(time.Duration(minute) * time.Minute),
			Hostname:         strptr(hostname),
			DatacenterNodeID: strptr("registry-" + hostname),
			EventType:        eventType,
			WorkflowID:       "wf-" + runID,
			RunID:            runID,
			TestKind:         "test",
			PhaseName:        recordedPhase,
		}); err != nil {
			t.Fatalf("seed %s: %v", runID, err)
		}
	}
	seed(tenantA, "suite-a-canceled", 101, "shared", EventTypeCanceled, 0, suiteA, 1)
	seed(tenantA, "suite-a-passed", 102, "shared", EventTypePassed, 1, suiteA, 1)
	seed(tenantA, "suite-b-failed", 103, "shared", EventTypeFailed, 2, suiteB, 1)
	seed(tenantA, "other-pipeline", 104, "shared", EventTypeFailed, 3, suiteA, 2)
	seed(tenantA, "missing-pipeline", 105, "shared", EventTypeFailed, 4, suiteA)
	seed(tenantA, "legacy", 106, "shared", EventTypeFailed, 5, "", 1)
	seed(tenantA, "suite-a-only", 107, "a-only", EventTypePassed, 1, suiteA, 1)
	seed(tenantA, "suite-b-only", 108, "b-only", EventTypePassed, 2, suiteB, 1)
	// Colliding run, orchestration and tag IDs must never borrow another tenant's tags.
	seed(tenantA, "foreign-tags", 109, "foreign-only", EventTypeFailed, 6, "", 1)
	seed(tenantB, "foreign-tags", 109, "foreign-only", EventTypeFailed, 7, suiteA, 1)
	seed(tenantB, "suite-a-passed", 102, "shared", EventTypeFailed, 8, suiteA, 1)

	tests := []struct {
		name              string
		tags              []string
		phaseName         string
		hostnames         []string
		sharedEvent       EventType
		sharedMinute      int
		sharedRuns        int
		sharedEventCounts map[string]int
	}{
		{
			name: "phase intersects the any-of source filter",
			tags: []string{pipelineTag, "unmatched-tag"}, phaseName: suiteA,
			hostnames: []string{"a-only", "shared"}, sharedEvent: EventTypePassed, sharedMinute: 1,
			sharedRuns: 2, sharedEventCounts: map[string]int{string(EventTypeCanceled): 1, string(EventTypePassed): 1},
		},
		{
			name: "suite b cannot replace suite a",
			tags: []string{pipelineTag}, phaseName: suiteB,
			hostnames: []string{"b-only", "shared"}, sharedEvent: EventTypeFailed, sharedMinute: 2,
			sharedRuns: 1, sharedEventCounts: map[string]int{string(EventTypeFailed): 1},
		},
		{
			name:      "phase also filters without source tags",
			phaseName: suiteA,
			hostnames: []string{"a-only", "shared"}, sharedEvent: EventTypeFailed, sharedMinute: 4,
			sharedRuns: 4, sharedEventCounts: map[string]int{string(EventTypeCanceled): 1, string(EventTypePassed): 1, string(EventTypeFailed): 2},
		},
		{
			name: "a missing phase excludes the run",
			tags: []string{pipelineTag}, phaseName: "missing-phase",
		},
		{
			name: "phase matching is case sensitive",
			tags: []string{pipelineTag}, phaseName: strings.ToLower(suiteA),
		},
		{
			name: "phase is a bound value, not SQL",
			tags: []string{pipelineTag}, phaseName: "' OR TRUE --",
		},
		{
			name: "either source can supply the selected phase",
			tags: []string{pipelineTag, otherPipelineTag}, phaseName: suiteA,
			hostnames: []string{"a-only", "shared"}, sharedEvent: EventTypeFailed, sharedMinute: 3,
			sharedRuns: 3, sharedEventCounts: map[string]int{string(EventTypeCanceled): 1, string(EventTypePassed): 1, string(EventTypeFailed): 1},
		},
		{
			name:      "without a phase filter legacy any-of selection is retained",
			tags:      []string{pipelineTag, "unmatched-tag"},
			hostnames: []string{"a-only", "b-only", "foreign-only", "shared"}, sharedEvent: EventTypeFailed, sharedMinute: 5,
			sharedRuns: 4, sharedEventCounts: map[string]int{string(EventTypeCanceled): 1, string(EventTypePassed): 1, string(EventTypeFailed): 2},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nodeIDs := []string{"registry-shared", "registry-a-only", "registry-b-only", "registry-foreign-only"}
			statuses, err := GetScreenTestStatusesByDatacenterNodeIDs(ctx, pool, script, workflow,
				nodeIDs, tc.tags, 0, true, pipelineScript, pipelineEntrypoint,
				[]string{string(EventTypePassed), string(EventTypeFailed)}, tc.phaseName)
			if err != nil {
				t.Fatalf("read status: %v", err)
			}
			if len(statuses) != len(tc.hostnames) {
				t.Errorf("got %d status nodes, want %d: %v", len(statuses), len(tc.hostnames), statuses)
			}
			for _, hostname := range tc.hostnames {
				if statuses["registry-"+hostname] == nil {
					t.Errorf("missing status for %s", hostname)
				}
			}
			if shared := statuses["registry-shared"]; shared != nil {
				if shared.EventType != tc.sharedEvent || shared.VerdictEventType != tc.sharedEvent || shared.NumberOfRuns != tc.sharedRuns ||
					!shared.OccurredAt.Equal(base.Add(time.Duration(tc.sharedMinute)*time.Minute)) || !maps.Equal(shared.NumberOfRunsByEventType, tc.sharedEventCounts) {
					t.Errorf("shared status = %+v, want latest %s at minute %d, %d runs with counts %v", shared, tc.sharedEvent, tc.sharedMinute, tc.sharedRuns, tc.sharedEventCounts)
				}
			}
			participants, err := GetRunParticipants(ctx, pool, script, workflow, tc.tags, pipelineScript, pipelineEntrypoint, tc.phaseName)
			if err != nil {
				t.Fatalf("read participants: %v", err)
			}
			gotHostnames := make([]string, 0, len(participants))
			for _, participant := range participants {
				gotHostnames = append(gotHostnames, participant.Hostname)
				if participant.Hostname == "shared" && !participant.LastEventAt.Equal(base.Add(time.Duration(tc.sharedMinute)*time.Minute)) {
					t.Errorf("shared participant time = %v, want minute %d", participant.LastEventAt, tc.sharedMinute)
				}
			}
			if !slices.Equal(gotHostnames, tc.hostnames) {
				t.Errorf("participants = %v, want %v", gotHostnames, tc.hostnames)
			}
		})
	}
	activities := NewHistoryActivities(pool, nil)
	statusResult, err := activities.GetScreenTestStatusesByDatacenterNodeIDs(ctx, GetScreenTestStatusesByDatacenterNodeIDsArgs{
		ScriptName: script, WorkflowName: workflow, DatacenterNodeIDs: []string{"registry-shared"},
		Tags: []string{pipelineTag}, PhaseName: suiteA,
	})
	if err != nil {
		t.Fatalf("status activity: %v", err)
	}
	if got := statusResult.Statuses["registry-shared"]; got == nil || got.EventType != EventTypePassed || got.NumberOfRuns != 2 {
		t.Errorf("status activity = %+v, want suite a passed with two runs", got)
	}
	participantsResult, err := activities.GetRunParticipants(ctx, GetRunParticipantsArgs{
		ScriptName: script, WorkflowName: workflow, Tags: []string{pipelineTag}, PhaseName: suiteA,
		PipelineScriptName: pipelineScript, PipelineEntrypointName: pipelineEntrypoint,
	})
	if err != nil {
		t.Fatalf("participants activity: %v", err)
	}
	if got := participantsResult.Participants; len(got) != 2 || got[0].Hostname != "a-only" || got[1].Hostname != "shared" {
		t.Errorf("participants activity = %+v, want a-only and shared", got)
	}
}

// TestGetRunParticipants pins the participation read the pipeline uses to
// nominate nodes no placement still holds: per-hostname latest-event
// collapse, host-row-only shape, tag gating through the run chain, and the
// reset-epoch cutoffs that keep disowned runs from nominating a node back in.
func TestGetRunParticipants(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := ctxForHistoryTenant(tenantUUID)

	const (
		testScript         = "screen_test.star"
		testWorkflow       = "screen_test_mnst"
		pipelineScript     = "touchless.star"
		pipelineEntrypoint = "touchless_main"
		taggedRunID        = "rp-tagged-run"
		untaggedRunID      = "rp-untagged-run"
		tagValue           = "rp-hwconfig"
	)

	// timestamps are pinned so the assertions can name exact rows; microsecond
	// rounding survives the timestamptz round-trip
	now := time.Now().UTC().Round(time.Microsecond)
	preReset := now.Add(-3 * time.Hour)
	resetAt := now.Add(-2 * time.Hour)
	postReset := now.Add(-1 * time.Hour)
	newest := now.Add(-30 * time.Minute)

	seedRun(t, pool, tenantUUID, taggedRunID, testScript, testWorkflow)
	seedRun(t, pool, tenantUUID, untaggedRunID, testScript, testWorkflow)
	seedTag(t, pool, tenantUUID, 7001, tagValue)
	tagRun(t, pool, tenantUUID, taggedRunID, 7001)

	seedEvent := func(orchID int64, runID string, hostname, nodeID *string, group string, occurredAt time.Time) {
		t.Helper()
		record := &ScreenTestHistory{
			OccurredAt:       occurredAt,
			OrchestrationID:  orchID,
			Hostname:         hostname,
			DatacenterNodeID: nodeID,
			TestKind:         "MNST",
			EventType:        EventTypePassed,
			WorkflowID:       "wf-" + runID,
			RunID:            runID,
		}
		if group != "" {
			record.PhaseNumber = intPtr(1)
			record.GroupID = &group
		}
		if err := Insert(ctx, pool, record); err != nil {
			t.Fatalf("insert history event: %v", err)
		}
	}
	seedReset := func(nodeID string, resetAt time.Time, testScriptName, testWorkflowName string) {
		t.Helper()
		var ts, tw *string
		if testScriptName != "" {
			ts, tw = &testScriptName, &testWorkflowName
		}
		if _, err := pool.Exec(context.Background(), `
			INSERT INTO screentest_pipeline_resets
				(tenant_uuid, script_name, entrypoint_name, datacenter_node_id, created_by, reset_at, test_script_name, test_workflow_name)
			VALUES ($1, $2, $3, $4, 'tester', $5, $6, $7)`,
			tenantUUID, pipelineScript, pipelineEntrypoint, nodeID, resetAt, ts, tw); err != nil {
			t.Fatalf("insert reset for %s: %v", nodeID, err)
		}
	}

	// rp-latest: never reset (the -infinity coalesce path); two events so
	// the collapse must pick the newest row's time
	seedEvent(1, taggedRunID, strptr("rp-latest"), strptr("S-RP-LATEST"), "group-old", preReset)
	seedEvent(1, taggedRunID, strptr("rp-latest"), strptr("S-RP-LATEST"), "group-new", newest)

	// rp-nullid: the newest row carries no datacenter id (an event shape
	// that omits it) while an older row does — the id must still surface,
	// while the time comes from the newest row regardless
	seedEvent(1, taggedRunID, strptr("rp-nullid"), strptr("S-RP-NULLID"), "group-old", preReset)
	seedEvent(1, taggedRunID, strptr("rp-nullid"), nil, "group-new", newest)

	// group-entity and empty-hostname rows carry no per-host participation
	seedEvent(1, taggedRunID, nil, nil, "group-entity", newest)
	seedEvent(1, taggedRunID, strptr(""), strptr("S-RP-BLANK"), "", newest)

	// rp-untagged participates only through the untagged run
	seedEvent(2, untaggedRunID, strptr("rp-untagged"), strptr("S-RP-UNTAGGED"), "", newest)

	// rp-reset: participation predates its pipeline-wide cutoff, but a newer
	// event re-nominates it. rp-gone has nothing after its cutoff
	seedEvent(3, taggedRunID, strptr("rp-reset"), strptr("S-RP-RESET"), "", preReset)
	seedEvent(4, taggedRunID, strptr("rp-reset"), strptr("S-RP-RESET"), "", postReset)
	seedReset("S-RP-RESET", resetAt, "", "")
	seedEvent(5, taggedRunID, strptr("rp-gone"), strptr("S-RP-GONE"), "", preReset)
	seedReset("S-RP-GONE", resetAt, "", "")

	// test-scoped cutoffs: one names this test and hides, one names another
	// test and must not
	seedEvent(6, taggedRunID, strptr("rp-scoped"), strptr("S-RP-SCOPED"), "", preReset)
	seedReset("S-RP-SCOPED", resetAt, testScript, testWorkflow)
	seedEvent(7, taggedRunID, strptr("rp-otherscope"), strptr("S-RP-OTHERSCOPE"), "", preReset)
	seedReset("S-RP-OTHERSCOPE", resetAt, "other_test.star", "other_test_main")

	read := func(tags []string) map[string]RunParticipant {
		t.Helper()
		participants, err := GetRunParticipants(ctx, pool, testScript, testWorkflow, tags, pipelineScript, pipelineEntrypoint, "")
		if err != nil {
			t.Fatalf("GetRunParticipants: %v", err)
		}
		byHostname := make(map[string]RunParticipant, len(participants))
		for _, participant := range participants {
			if _, dup := byHostname[participant.Hostname]; dup {
				t.Errorf("hostname %s appears twice; one hostname has one latest participation", participant.Hostname)
			}
			byHostname[participant.Hostname] = participant
		}
		return byHostname
	}
	assertHostnames := func(got map[string]RunParticipant, want []string) {
		t.Helper()
		gotNames := make([]string, 0, len(got))
		for hostname := range got {
			gotNames = append(gotNames, hostname)
		}
		slices.Sort(gotNames)
		slices.Sort(want)
		if !slices.Equal(gotNames, want) {
			t.Errorf("participants = %v, want %v", gotNames, want)
		}
	}

	t.Run("empty pipeline scope is refused", func(t *testing.T) {
		if _, err := GetRunParticipants(ctx, pool, testScript, testWorkflow, nil, "", "", ""); err == nil {
			t.Fatal("GetRunParticipants with empty pipeline scope succeeded, want refusal: without a scope the reset-epoch join keys to nothing and disowned runs read back in")
		}
	})

	t.Run("empty test names are refused", func(t *testing.T) {
		if _, err := GetRunParticipants(ctx, pool, "", "", nil, pipelineScript, pipelineEntrypoint, ""); err == nil {
			t.Fatal("GetRunParticipants with empty test names succeeded, want refusal: the shared filter's match-all branch combined with the fleet scope would nominate every node any test touched")
		}
	})

	t.Run("empty node ids without the fleet function match nothing", func(t *testing.T) {
		filterSQL, args, err := buildHistoryEventsFilterForNodes(ctx, testScript, testWorkflow, nil, nil, 0, true, pipelineScript, pipelineEntrypoint, nil, "")
		if err != nil {
			t.Fatalf("build filter with empty ids: %v", err)
		}
		var count int
		if err = pool.QueryRow(ctx, "SELECT COUNT(*) "+filterSQL, args).Scan(&count); err != nil {
			t.Fatalf("count with empty ids: %v", err)
		}
		if count != 0 {
			t.Errorf("empty ids matched %d rows, want 0: the fleet shape must be asked for by name", count)
		}

		filterSQL, args, err = buildFleetHistoryEventsFilter(ctx, testScript, testWorkflow, nil, 0, true, pipelineScript, pipelineEntrypoint, "")
		if err != nil {
			t.Fatalf("build fleet filter: %v", err)
		}
		if err = pool.QueryRow(ctx, "SELECT COUNT(*) "+filterSQL, args).Scan(&count); err != nil {
			t.Fatalf("count with fleet filter: %v", err)
		}
		if count == 0 {
			t.Error("fleet filter matched no rows, want the seeded events")
		}
	})

	t.Run("untagged read applies reset epochs and row-shape filters", func(t *testing.T) {
		got := read(nil)
		assertHostnames(got, []string{"rp-latest", "rp-nullid", "rp-untagged", "rp-reset", "rp-otherscope"})

		latest := got["rp-latest"]
		if !latest.LastEventAt.Equal(newest) {
			t.Errorf("rp-latest last event at = %s, want %s from the newest event", latest.LastEventAt, newest)
		}
		if latest.DatacenterNodeID != "S-RP-LATEST" {
			t.Errorf("rp-latest datacenter node id = %q, want %q", latest.DatacenterNodeID, "S-RP-LATEST")
		}
		if reNominated := got["rp-reset"]; !reNominated.LastEventAt.Equal(postReset) {
			t.Errorf("rp-reset last event at = %s, want %s: only the post-reset event may nominate", reNominated.LastEventAt, postReset)
		}
		// the newest row's own datacenter id is NULL; the id must still come
		// from the older row that has one, while the time stays the newest
		// row's own — a NULL id on the newest row must not drop the
		// participant
		nullID := got["rp-nullid"]
		if nullID.DatacenterNodeID != "S-RP-NULLID" {
			t.Errorf("rp-nullid datacenter node id = %q, want %q carried forward from the older row", nullID.DatacenterNodeID, "S-RP-NULLID")
		}
		if !nullID.LastEventAt.Equal(newest) {
			t.Errorf("rp-nullid last event at = %s, want %s from the newest event", nullID.LastEventAt, newest)
		}
	})

	t.Run("tags restrict participation to tagged runs", func(t *testing.T) {
		got := read([]string{tagValue})
		assertHostnames(got, []string{"rp-latest", "rp-nullid", "rp-reset", "rp-otherscope"})
	})
}

// The reset agreement pin: one seeded pipeline-wide reset must disown the
// same node from all three evidence reads the touchless tick composes — the
// per-test status read, the run-participants read, and the recorded-story
// read — because a tick that sees the reset through one read and not another
// judges one world through two epochs
func TestPipelineResetDisownsAllThreeEvidenceReads(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := ctxForHistoryTenant(tenantUUID)

	const (
		testScript         = "screen_test.star"
		testWorkflow       = "screen_test_mnst"
		pipelineScript     = "touchless.star"
		pipelineEntrypoint = "touchless_main"
		runID              = "agree-run"
	)
	scope := pipeline.PipelineScope{ScriptName: pipelineScript, EntrypointName: pipelineEntrypoint}
	now := time.Now().UTC().Round(time.Microsecond)
	// the cutoff sits in the future so it also postdates the projection
	// rows' DB-side created_at clock, not just the seeded occurred_at times
	resetAt := now.Add(30 * time.Minute)

	seedRun(t, pool, tenantUUID, runID, testScript, testWorkflow)
	for i, node := range []string{"agree-reset", "agree-kept"} {
		hostname := node
		nodeID := "S-" + strings.ToUpper(node)
		record := &ScreenTestHistory{
			OccurredAt:       now.Add(-2 * time.Hour),
			OrchestrationID:  int64(9100 + i),
			Hostname:         &hostname,
			DatacenterNodeID: &nodeID,
			TestKind:         "MNST",
			EventType:        EventTypeFailed,
			WorkflowID:       "wf-" + runID,
			RunID:            runID,
		}
		if err := Insert(ctx, pool, record); err != nil {
			t.Fatalf("insert history event for %s: %v", node, err)
		}
	}

	var scriptWorkflowRunID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO script_workflow_runs (
			tenant_uuid, workflow_id, run_id, script_name, script_sha256,
			started_at, status, indexed_by_version
		)
		VALUES (@tenant_uuid, 'wf-agree', 'run-agree', 'touchless_pipeline.star', 'sha', NOW(), 'COMPLETED', 1)
		RETURNING id
	`, pgx.NamedArgs{"tenant_uuid": tenantUUID}).Scan(&scriptWorkflowRunID); err != nil {
		t.Fatalf("insert script_workflow_runs: %v", err)
	}
	pipelineRun, err := pipeline.GetOrCreatePipelineRun(ctx, pool, pipeline.GetOrCreatePipelineRunArgs{
		ScriptWorkflowRunID: scriptWorkflowRunID,
		Scope:               scope,
	})
	if err != nil {
		t.Fatalf("GetOrCreatePipelineRun: %v", err)
	}
	for _, nodeID := range []string{"S-AGREE-RESET", "S-AGREE-KEPT"} {
		hostname := nodeID
		if _, _, applyErr := pipeline.ApplyNodeTransition(ctx, pool,
			pipeline.NodeTransitionArgs{
				PipelineRunID:    pipelineRun.ID,
				DatacenterNodeID: nodeID,
				Hostname:         &hostname,
				TransitionType:   pipeline.NodeTransitionPhaseFailed,
				Phase:            pipeline.PhaseMNST,
				ReasonCode:       pipeline.ReasonCodeNone,
			},
			pipeline.NodeStateArgs{
				DatacenterNodeID:   nodeID,
				Hostname:           &hostname,
				CurrentPhase:       pipeline.PhaseMNST,
				CurrentPhaseStatus: pipeline.PhaseStatusFailed,
				NextStep:           pipeline.PhaseMNST,
			}); applyErr != nil {
			t.Fatalf("ApplyNodeTransition for %s: %v", nodeID, applyErr)
		}
	}

	// the one seeded reset: pipeline-wide (test-NULL), naming only agree-reset
	if _, resetErr := pool.Exec(context.Background(), `
		INSERT INTO screentest_pipeline_resets
			(tenant_uuid, script_name, entrypoint_name, datacenter_node_id, created_by, reset_at)
		VALUES (@tenant_uuid, @script_name, @entrypoint_name, 'S-AGREE-RESET', 'tester', @reset_at)`,
		pgx.NamedArgs{
			"tenant_uuid":     tenantUUID,
			"script_name":     pipelineScript,
			"entrypoint_name": pipelineEntrypoint,
			"reset_at":        resetAt,
		}); resetErr != nil {
		t.Fatalf("insert reset: %v", resetErr)
	}

	statuses, err := GetLatestStatusesPerTestKind(ctx, pool,
		[]string{"S-AGREE-RESET", "S-AGREE-KEPT"},
		HistoryQueryOptions{ApplyResets: true, ResetScopes: []PipelineResetScope{{
			PipelineScriptName:     pipelineScript,
			PipelineEntrypointName: pipelineEntrypoint,
		}}})
	if err != nil {
		t.Fatalf("GetLatestStatusesPerTestKind: %v", err)
	}
	statusNodes := make([]string, 0, len(statuses))
	for _, status := range statuses {
		statusNodes = append(statusNodes, *status.DatacenterNodeID)
	}
	if fmt.Sprint(statusNodes) != "[S-AGREE-KEPT]" {
		t.Errorf("status read kept %v, want only the un-reset node", statusNodes)
	}

	participants, err := GetRunParticipants(ctx, pool, testScript, testWorkflow, nil, pipelineScript, pipelineEntrypoint, "")
	if err != nil {
		t.Fatalf("GetRunParticipants: %v", err)
	}
	participantNodes := make([]string, 0, len(participants))
	for _, participant := range participants {
		participantNodes = append(participantNodes, participant.Hostname)
	}
	if fmt.Sprint(participantNodes) != "[agree-kept]" {
		t.Errorf("participants read kept %v, want only the un-reset node", participantNodes)
	}

	stories, err := pipeline.GetNodeLastTransitions(ctx, pool, pipeline.GetNodeLastTransitionsArgs{
		Scope:             scope,
		DatacenterNodeIDs: []string{"S-AGREE-RESET", "S-AGREE-KEPT"},
		ApplyResets:       true,
	})
	if err != nil {
		t.Fatalf("GetNodeLastTransitions: %v", err)
	}
	storyNodes := make([]string, 0, len(stories))
	for _, story := range stories {
		storyNodes = append(storyNodes, story.DatacenterNodeID)
	}
	if fmt.Sprint(storyNodes) != "[S-AGREE-KEPT]" {
		t.Errorf("story read kept %v, want only the un-reset node", storyNodes)
	}
}

// Two suites can dispatch the same validator. A reset that names one suite's phase must
// disown that suite's history alone, and a read that names no phase must not see it, since
// it cannot tell which suite the cutoff meant.
func TestSuiteResetDisownsOnlyThatSuitesHistory(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := ctxForHistoryTenant(tenantUUID)
	const (
		script             = "dispatch.star"
		workflow           = "dispatch_validator"
		pipelineScript     = "pipeline.star"
		pipelineEntrypoint = "pipeline_main"
		nodeID             = "registry-suite-node"
		resetSuite         = "gpu_burn"
		keptSuite          = "nccl"
	)
	base := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	for i, suite := range []string{resetSuite, keptSuite} {
		runID := "run-" + suite
		seedRun(t, pool, tenantUUID, runID, script, workflow)
		if err := Insert(ctx, pool, &ScreenTestHistory{
			OrchestrationID:  int64(9300 + i),
			OccurredAt:       base.Add(time.Duration(i) * time.Minute),
			Hostname:         strptr("suite-node"),
			DatacenterNodeID: strptr(nodeID),
			EventType:        EventTypeFailed,
			WorkflowID:       "wf-" + runID,
			RunID:            runID,
			TestKind:         "test",
			PhaseName:        strptr(suite),
		}); err != nil {
			t.Fatalf("seed %s: %v", suite, err)
		}
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_pipeline_resets
			(tenant_uuid, script_name, entrypoint_name, datacenter_node_id, created_by, reset_at,
			 test_script_name, test_workflow_name, suite_name)
		VALUES (@tenant_uuid, @pipeline_script, @pipeline_entrypoint, @node_id, 'tester', @reset_at,
			@script, @workflow, @suite_name)`,
		pgx.NamedArgs{
			"tenant_uuid":         tenantUUID,
			"pipeline_script":     pipelineScript,
			"pipeline_entrypoint": pipelineEntrypoint,
			"node_id":             nodeID,
			"reset_at":            base.Add(30 * time.Minute),
			"script":              script,
			"workflow":            workflow,
			"suite_name":          resetSuite,
		}); err != nil {
		t.Fatalf("insert suite reset: %v", err)
	}

	for _, tc := range []struct {
		phaseName string
		wantRuns  int
	}{
		{phaseName: resetSuite, wantRuns: 0},
		{phaseName: keptSuite, wantRuns: 1},
		{phaseName: "", wantRuns: 2},
	} {
		statuses, err := GetScreenTestStatusesByDatacenterNodeIDs(ctx, pool, script, workflow, []string{nodeID}, nil, 0, true,
			pipelineScript, pipelineEntrypoint, nil, tc.phaseName)
		if err != nil {
			t.Fatalf("get_status at phase %q: %v", tc.phaseName, err)
		}
		gotRuns := 0
		if status := statuses[nodeID]; status != nil {
			gotRuns = status.NumberOfRuns
		}
		if gotRuns != tc.wantRuns {
			t.Errorf("get_status at phase %q counted %d runs, want %d", tc.phaseName, gotRuns, tc.wantRuns)
		}
	}

	latest, err := GetLatestStatusesPerRun(ctx, pool, []string{nodeID}, HistoryQueryOptions{
		ApplyResets: true,
		ResetScopes: []PipelineResetScope{{PipelineScriptName: pipelineScript, PipelineEntrypointName: pipelineEntrypoint}},
	})
	if err != nil {
		t.Fatalf("GetLatestStatusesPerRun: %v", err)
	}
	if len(latest) != 1 || latest[0].PhaseName == nil || *latest[0].PhaseName != keptSuite {
		t.Errorf("latest per run = %+v, want only the %s run", latest, keptSuite)
	}
}
