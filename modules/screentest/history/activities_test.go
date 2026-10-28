// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func TestEvidenceReadArgsRetainLegacyPayload(t *testing.T) {
	const statusPayload = `{"ScriptName":"","WorkflowName":"","DatacenterNodeIDs":null,"Tags":null,"Lookback":0,"ApplyResets":false,"PipelineScriptName":"","PipelineEntrypointName":"","VerdictEventTypes":null}`
	const participantsPayload = `{"ScriptName":"","WorkflowName":"","Tags":null,"PipelineScriptName":"","PipelineEntrypointName":""}`
	for _, tc := range []struct {
		name string
		args any
		want string
	}{
		{"status without phase", GetScreenTestStatusesByDatacenterNodeIDsArgs{}, statusPayload},
		{"participants without phase", GetRunParticipantsArgs{}, participantsPayload},
	} {
		t.Run(tc.name, func(t *testing.T) {
			encoded, err := json.Marshal(tc.args)
			if err != nil {
				t.Fatalf("encode activity args: %v", err)
			}
			if string(encoded) != tc.want {
				t.Errorf("activity payload = %s, want legacy payload %s", encoded, tc.want)
			}
		})
	}
}

func TestHistoryActivities(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	defer pool.Close()

	activities := NewHistoryActivities(pool, nil)

	t.Run("TestRecordEvent", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "DELETE FROM screentest_history")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		args := RecordEventArgs{
			OrchestrationID: 12345,
			PhaseNumber:     intPtr(1),
			GroupID:         stringPtr("test-group"),
			Hostname:        stringPtr("test-host"),

			TestKind:  "test-kind",
			EventType: EventTypeRunning,
			Tags: map[string]string{
				"key1": "value1",
				"key2": "value2",
			},
		}

		result, err := activities.RecordEvent(t.Context(), args)
		if err != nil {
			t.Fatalf("RecordEvent failed: %v", err)
		}

		if !result.Success {
			t.Error("Expected success to be true")
		}

		if result.ID == 0 {
			t.Error("Expected ID to be set")
		}

		records, err := GetHistoryByHostnames(t.Context(), pool, []string{"test-host"})
		if err != nil {
			t.Fatalf("Failed to query records: %v", err)
		}

		if len(records) != 1 {
			t.Errorf("Expected 1 record, got %d", len(records))
		}

		if len(records) > 0 {
			record := records[0]
			if record.OrchestrationID != args.OrchestrationID {
				t.Errorf("Expected orchestration ID %d, got %d", args.OrchestrationID, record.OrchestrationID)
			}
			if *record.Hostname != *args.Hostname {
				t.Errorf("Expected hostname %s, got %s", *args.Hostname, *record.Hostname)
			}
			if record.Tags["key1"] != "value1" {
				t.Errorf("Expected tag key1=value1, got %s", record.Tags["key1"])
			}
		}
	})

	t.Run("TestRecordEvent_WithoutWorkflowInfo", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "DELETE FROM screentest_history")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		args := RecordEventArgs{
			OrchestrationID: 77777,

			TestKind:  "test-kind",
			EventType: EventTypeRunning,
		}

		result, err := activities.RecordEvent(t.Context(), args)
		if err != nil {
			t.Fatalf("RecordEvent failed: %v", err)
		}

		if !result.Success {
			t.Error("Expected success to be true")
		}

		query := `SELECT workflow_id, run_id FROM screentest_history WHERE id = $1`
		var recordedWorkflowID, recordedRunID string
		err = pool.QueryRow(t.Context(), query, result.ID).Scan(&recordedWorkflowID, &recordedRunID)
		if err != nil {
			t.Fatalf("Failed to query record: %v", err)
		}

		if recordedWorkflowID != "" {
			t.Errorf("Expected empty workflow_id, got %s", recordedWorkflowID)
		}

		if recordedRunID != "" {
			t.Errorf("Expected empty run_id, got %s", recordedRunID)
		}
	})

	t.Run("TestRecordEventForWorkflow_WithOverrideWorkflowIDAndRunID", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "DELETE FROM screentest_history")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		workflowID := "test-workflow-id"
		runID := "test-run-id"
		args := RecordEventArgs{
			OrchestrationID: 77777,

			TestKind:  "test-kind",
			EventType: EventTypeRunning,
		}

		result, err := activities.RecordEventForWorkflow(t.Context(), RecordEventForWorkflowArgs{
			RecordEventArgs: args,
			WorkflowID:      workflowID,
			RunID:           runID,
		})
		if err != nil {
			t.Fatalf("RecordEvent failed: %v", err)
		}

		if !result.Success {
			t.Error("Expected success to be true")
		}

		query := `SELECT workflow_id, run_id FROM screentest_history WHERE id = $1`
		var recordedWorkflowID, recordedRunID string
		err = pool.QueryRow(t.Context(), query, result.ID).Scan(&recordedWorkflowID, &recordedRunID)
		if err != nil {
			t.Fatalf("Failed to query record: %v", err)
		}

		if recordedWorkflowID != workflowID {
			t.Errorf("Expected workflow_id %s, got %s", workflowID, recordedWorkflowID)
		}

		if recordedRunID != runID {
			t.Errorf("Expected run_id %s, got %s", runID, recordedRunID)
		}
	})

	t.Run("TestBatchRecordEvent", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "DELETE FROM screentest_history")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		orchestrationID := int64(67890)
		phaseNum := 1

		for testName, testCase := range map[string]struct {
			hosts      []string
			groupID    string
			workflowID string
			runID      string
		}{
			"normal": {
				hosts:   []string{"host1", "host2", "host3"},
				groupID: "batch-group",
			},
			"with-workflow-id": {
				hosts:      []string{"host4", "host5", "host6"},
				groupID:    "batch-group-2",
				workflowID: "test-workflow-id",
			},
			"with-run-id": {
				hosts:   []string{"host7", "host8", "host9"},
				groupID: "batch-group-3",
				runID:   "test-run-id",
			},
			"with-workflow-id-and-run-id": {
				hosts:      []string{"host10", "host11", "host12"},
				groupID:    "batch-group-4",
				workflowID: "test-workflow-id",
				runID:      "test-run-id",
			},
		} {
			t.Run(testName, func(t *testing.T) {
				var events []RecordEventArgs
				for _, host := range testCase.hosts {
					h := host // capture loop variable
					event := RecordEventArgs{
						OrchestrationID: orchestrationID,
						PhaseNumber:     &phaseNum,
						GroupID:         &testCase.groupID,
						Hostname:        &h,

						TestKind:  "batch-test",
						EventType: EventTypeRunning,
						Tags: map[string]string{
							"node_count": "3",
						},
					}
					events = append(events, event)
				}

				var result *RecordEventResult
				var err error
				if testCase.workflowID != "" || testCase.runID != "" {
					args := BatchRecordEventForWorkflowArgs{
						BatchRecordEventArgs: BatchRecordEventArgs{
							Events: events,
						},
						WorkflowID: testCase.workflowID,
						RunID:      testCase.runID,
					}
					result, err = activities.BatchRecordEventForWorkflow(t.Context(), args)
					if err != nil {
						t.Fatalf("BatchRecordEventForWorkflow failed: %v", err)
					}
				} else {
					args := BatchRecordEventArgs{
						Events: events,
					}
					result, err = activities.BatchRecordEvent(t.Context(), args)
					if err != nil {
						t.Fatalf("BatchRecordEvent failed: %v", err)
					}
				}

				if !result.Success {
					t.Error("Expected success to be true")
				}

				records, err := GetGroupHosts(t.Context(), pool, orchestrationID, testCase.groupID)
				if err != nil {
					t.Fatalf("Failed to query records: %v", err)
				}

				if len(records) != len(testCase.hosts) {
					t.Errorf("Expected %d records, got %d", len(testCase.hosts), len(records))
				}

				foundHosts := make(map[string]bool)
				for _, record := range records {
					if record.Hostname != nil {
						foundHosts[*record.Hostname] = true
						if record.Tags["node_count"] != "3" {
							t.Errorf("Expected node_count=3, got %s", record.Tags["node_count"])
						}

						if testCase.workflowID != "" {
							if record.WorkflowID != testCase.workflowID {
								t.Errorf("Expected workflow_id %s, got %s", testCase.workflowID, record.WorkflowID)
							}
						} else {
							if record.WorkflowID != "" {
								t.Errorf("Expected workflow_id to be empty, got %s", record.WorkflowID)
							}
						}

						if testCase.runID != "" {
							if record.RunID != testCase.runID {
								t.Errorf("Expected run_id %s, got %s", testCase.runID, record.RunID)
							}
						} else {
							if record.RunID != "" {
								t.Errorf("Expected run_id to be empty, got %s", record.RunID)
							}
						}
					}
				}

				for _, host := range testCase.hosts {
					if !foundHosts[host] {
						t.Errorf("Missing record for host %s", host)
					}
				}
			})
		}
	})

	t.Run("TestBatchRecordEvent_EmptyEvents", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "DELETE FROM screentest_history")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		args := BatchRecordEventArgs{
			Events: []RecordEventArgs{},
		}

		result, err := activities.BatchRecordEvent(t.Context(), args)
		if err != nil {
			t.Fatalf("BatchRecordEvent failed: %v", err)
		}

		if !result.Success {
			t.Error("Expected success to be true for empty batch")
		}
	})

	t.Run("TestBatchRecordEvent_TransactionRollback", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "DELETE FROM screentest_history")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		orchestrationID := int64(99999)
		events := []RecordEventArgs{
			{
				OrchestrationID: orchestrationID,
				PhaseNumber:     intPtr(1),
				GroupID:         stringPtr("group1"),
				Hostname:        stringPtr("host1"),

				TestKind:  "test",
				EventType: EventTypeRunning,
			},
			{
				// This one should fail validation - group without phase
				OrchestrationID: orchestrationID,
				PhaseNumber:     nil,
				GroupID:         stringPtr("group2"),
				Hostname:        stringPtr("host2"),

				TestKind:  "test",
				EventType: EventTypeRunning,
			},
		}

		args := BatchRecordEventArgs{
			Events: events,
		}

		_, err = activities.BatchRecordEvent(t.Context(), args)
		if err == nil {
			t.Fatal("Expected BatchRecordEvent to fail due to validation")
		}

		query := `SELECT COUNT(*) FROM screentest_history WHERE orchestration_id = $1`
		var count int
		err = pool.QueryRow(t.Context(), query, orchestrationID).Scan(&count)
		if err != nil {
			t.Fatalf("Failed to count records: %v", err)
		}

		if count != 0 {
			t.Errorf("Expected 0 records after rollback, got %d", count)
		}
	})

	t.Run("TestBatchRecordEvent_MixedEventTypes", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "DELETE FROM screentest_history")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		orchestrationID := int64(88888)
		phaseNum := 1
		groupID := "mixed-group"

		events := []RecordEventArgs{
			{
				// Orchestration event
				OrchestrationID: orchestrationID,

				TestKind:  "mixed-test",
				EventType: EventTypeRunning,
			},
			{
				// Phase event
				OrchestrationID: orchestrationID,
				PhaseNumber:     &phaseNum,

				TestKind:  "mixed-test",
				EventType: EventTypeRunning,
			},
			{
				// Group event
				OrchestrationID: orchestrationID,
				PhaseNumber:     &phaseNum,
				GroupID:         &groupID,
				Hostname:        stringPtr("host1"),

				TestKind:  "mixed-test",
				EventType: EventTypeRunning,
			},
		}

		args := BatchRecordEventArgs{
			Events: events,
		}

		result, err := activities.BatchRecordEvent(t.Context(), args)
		if err != nil {
			t.Fatalf("BatchRecordEvent failed: %v", err)
		}

		if !result.Success {
			t.Error("Expected success to be true")
		}

		// Verify all records were inserted with correct entity types
		query := `SELECT entity_type, phase_number, group_id, hostname
		          FROM screentest_history
		          WHERE orchestration_id = $1
		          ORDER BY id`

		rows, err := pool.Query(t.Context(), query, orchestrationID)
		if err != nil {
			t.Fatalf("Failed to query records: %v", err)
		}
		defer rows.Close()

		expectedTypes := []struct {
			entityType  EntityType
			hasPhase    bool
			hasGroup    bool
			hasHostname bool
		}{
			{EntityTypeOrchestration, false, false, false},
			{EntityTypePhase, true, false, false},
			{EntityTypeGroup, true, true, true},
		}

		i := 0
		for rows.Next() {
			var entityType EntityType
			var phaseNumber *int
			var groupID, hostname *string

			err := rows.Scan(&entityType, &phaseNumber, &groupID, &hostname)
			if err != nil {
				t.Fatalf("Failed to scan row: %v", err)
			}

			if i >= len(expectedTypes) {
				t.Errorf("More rows than expected")
				break
			}

			expected := expectedTypes[i]
			if entityType != expected.entityType {
				t.Errorf("Row %d: expected entity_type %v, got %v", i, expected.entityType, entityType)
			}

			if expected.hasPhase != (phaseNumber != nil) {
				t.Errorf("Row %d: expected phase_number to be %v", i, expected.hasPhase)
			}

			if expected.hasGroup != (groupID != nil) {
				t.Errorf("Row %d: expected group_id to be %v", i, expected.hasGroup)
			}

			if expected.hasHostname != (hostname != nil) {
				t.Errorf("Row %d: expected hostname to be %v", i, expected.hasHostname)
			}

			i++
		}

		if i != len(expectedTypes) {
			t.Errorf("Expected %d rows, got %d", len(expectedTypes), i)
		}
	})

	// TestBatchRecordEvent_LargeBatch tests that large batches use COPY protocol
	t.Run("TestBatchRecordEvent_LargeBatch", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "DELETE FROM screentest_history")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		orchestrationID := int64(777777)
		phaseNum := 1
		phaseName := "bulk-insert-phase"
		groupID := "large-batch-group"
		workflowID := "test-workflow-id"
		runID := "test-run-id"

		// Create a large batch that should trigger COPY protocol (>100 records)
		const numHosts = 150
		var events []RecordEventArgs
		expectedHosts := make([]string, numHosts)

		for i := 0; i < numHosts; i++ {
			host := fmt.Sprintf("host-%03d", i)
			expectedHosts[i] = host
			events = append(events, RecordEventArgs{
				OrchestrationID: orchestrationID,
				PhaseNumber:     &phaseNum,
				PhaseName:       &phaseName,
				GroupID:         &groupID,
				Hostname:        &host,

				TestKind:  "bulk-test",
				EventType: EventTypeRunning,
				Tags: map[string]string{
					"batch_size": fmt.Sprintf("%d", numHosts),
					"test_type":  "copy_protocol",
				},
			})
		}

		args := BatchRecordEventArgs{
			Events: events,
		}

		// Record the batch
		startTime := time.Now()
		result, err := activities.BatchRecordEventForWorkflow(t.Context(), BatchRecordEventForWorkflowArgs{
			BatchRecordEventArgs: args,
			WorkflowID:           workflowID,
			RunID:                runID,
		})
		duration := time.Since(startTime)

		if err != nil {
			t.Fatalf("BatchRecordEvent failed: %v", err)
		}

		if !result.Success {
			t.Error("Expected success to be true")
		}

		// Verify all records were inserted
		records, err := GetGroupHosts(t.Context(), pool, orchestrationID, groupID)
		if err != nil {
			t.Fatalf("Failed to query records: %v", err)
		}

		if len(records) != numHosts {
			t.Errorf("Expected %d records, got %d", numHosts, len(records))
		}

		// Verify data integrity
		foundHosts := make(map[string]bool)
		for _, record := range records {
			if record.Hostname != nil {
				foundHosts[*record.Hostname] = true

				// Check phase_name is preserved
				if record.PhaseName == nil {
					t.Errorf("PhaseName is nil for host %s", *record.Hostname)
				} else if *record.PhaseName != phaseName {
					t.Errorf("Expected PhaseName=%s, got %s", phaseName, *record.PhaseName)
				}

				// Check tags were preserved
				if record.Tags["batch_size"] != fmt.Sprintf("%d", numHosts) {
					t.Errorf("Expected batch_size=%d, got %s", numHosts, record.Tags["batch_size"])
				}
				if record.Tags["test_type"] != "copy_protocol" {
					t.Errorf("Expected test_type=copy_protocol, got %s", record.Tags["test_type"])
				}

				// Check other fields
				if record.TestKind != "bulk-test" {
					t.Errorf("Expected TestKind=bulk-test, got %s", record.TestKind)
				}
				if record.EventType != EventTypeRunning {
					t.Errorf("Expected EventType=Running, got %s", record.EventType)
				}
				if record.WorkflowID != workflowID {
					t.Errorf("Expected WorkflowID=%s, got %s", workflowID, record.WorkflowID)
				}
				if record.RunID != runID {
					t.Errorf("Expected RunID=%s, got %s", runID, record.RunID)
				}
			}
		}

		// Verify all hosts were inserted
		for _, host := range expectedHosts {
			if !foundHosts[host] {
				t.Errorf("Missing record for host %s", host)
			}
		}

		t.Logf("Successfully inserted %d records in %v", numHosts, duration)
	})

	// TestBatchRecordEvent_ThresholdBehavior tests the boundary between transaction and COPY methods
	t.Run("TestBatchRecordEvent_ThresholdBehavior", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "DELETE FROM screentest_history")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		tests := []struct {
			name      string
			numEvents int
			method    string // expected method based on threshold
		}{
			{"small batch", 50, "transaction"},
			{"threshold minus one", 99, "transaction"},
			{"exactly threshold", 100, "copy"},
			{"large batch", 200, "copy"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				orchestrationID := int64(888000 + tt.numEvents)
				phaseNum := 1
				groupID := fmt.Sprintf("threshold-test-%d", tt.numEvents)

				var events []RecordEventArgs
				for i := 0; i < tt.numEvents; i++ {
					host := fmt.Sprintf("host-%d-%03d", tt.numEvents, i)
					events = append(events, RecordEventArgs{
						OrchestrationID: orchestrationID,
						PhaseNumber:     &phaseNum,
						GroupID:         &groupID,
						Hostname:        &host,

						TestKind:  "threshold-test",
						EventType: EventTypePassed,
						Tags: map[string]string{
							"expected_method": tt.method,
						},
					})
				}

				args := BatchRecordEventArgs{Events: events}

				result, err := activities.BatchRecordEvent(t.Context(), args)
				if err != nil {
					t.Fatalf("BatchRecordEvent failed: %v", err)
				}

				if !result.Success {
					t.Error("Expected success to be true")
				}

				// Verify correct number of records
				records, err := GetGroupHosts(t.Context(), pool, orchestrationID, groupID)
				if err != nil {
					t.Fatalf("Failed to query records: %v", err)
				}

				if len(records) != tt.numEvents {
					t.Errorf("Expected %d records, got %d", tt.numEvents, len(records))
				}
			})
		}
	})

	// TestBatchRecordEvent_CopyWithNilTags tests COPY protocol handles nil tags correctly
	t.Run("TestBatchRecordEvent_CopyWithNilTags", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "DELETE FROM screentest_history")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		orchestrationID := int64(999999)

		// Create batch with some nil tags and some populated tags
		events := make([]RecordEventArgs, 120) // Over threshold to trigger COPY
		for i := 0; i < 120; i++ {
			host := fmt.Sprintf("nil-tag-host-%03d", i)
			event := RecordEventArgs{
				OrchestrationID: orchestrationID,
				PhaseNumber:     intPtr(1),
				GroupID:         stringPtr("nil-tag-group"),
				Hostname:        &host,

				TestKind:  "nil-tag-test",
				EventType: EventTypeFailed,
			}

			// Only add tags to every other event
			if i%2 == 0 {
				event.Tags = map[string]string{
					"index": fmt.Sprintf("%d", i),
				}
			}
			// else tags remain nil

			events[i] = event
		}

		args := BatchRecordEventArgs{Events: events}

		result, err := activities.BatchRecordEvent(t.Context(), args)
		if err != nil {
			t.Fatalf("BatchRecordEvent failed: %v", err)
		}

		if !result.Success {
			t.Error("Expected success to be true")
		}

		// Verify records
		records, err := GetGroupHosts(t.Context(), pool, orchestrationID, "nil-tag-group")
		if err != nil {
			t.Fatalf("Failed to query records: %v", err)
		}

		if len(records) != 120 {
			t.Errorf("Expected 120 records, got %d", len(records))
		}

		// Verify tags handling
		for _, record := range records {
			if record.Hostname == nil {
				continue
			}

			// Extract index from hostname
			var index int
			fmt.Sscanf(*record.Hostname, "nil-tag-host-%d", &index)

			if index%2 == 0 {
				// Should have tags
				if record.Tags == nil || record.Tags["index"] != fmt.Sprintf("%d", index) {
					t.Errorf("Expected tags for even index %d, got %v", index, record.Tags)
				}
			} else {
				// Should have empty map (not nil)
				if record.Tags == nil {
					t.Errorf("Expected empty map for odd index %d, got nil", index)
				} else if len(record.Tags) != 0 {
					t.Errorf("Expected empty phase for odd index %d, got %v", index, record.Tags)
				}
			}
		}
	})
}
