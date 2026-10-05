// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package history

import (
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

func NewModuleForTest(t *testing.T) (*Module, error) {
	return NewModule(
		&ModuleConfig{},
		"http://localhost:4444/",
		dbtest.NewMaestroTestDB(t),
		worker.NewMockWorker(),
		slogt.New(t),
	)
}

// newModuleWithoutDB returns a Module with no database connection.
// Use for tests that only exercise in-memory logic (check* methods, etc.).
func newModuleWithoutDB(t *testing.T) *Module {
	return &Module{
		config: &ModuleConfig{},
		logger: slogt.New(t),
	}
}

func TestHistory_Query(t *testing.T) {
	ctx := t.Context()
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatalf("couldn't instantiate module: %v", err)
	}

	// Insert test data
	baseTime := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
	err = mod.BatchInsert(ctx, []*NodeHistory{
		// node-001 assigned to engineer
		{
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			EventType:  ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "initial_state"},
		},
		{
			CreatedAt:  baseTime.Add(1 * time.Hour),
			OccurredAt: baseTime.Add(1 * time.Hour),
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			EventType:  DIAGNOSED,
			Tags:       map[string]string{"reason": "disk_failure"},
		},
		{
			CreatedAt:  baseTime.Add(2 * time.Hour),
			OccurredAt: baseTime.Add(2 * time.Hour),
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			EventType:  ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"reason": "automation failure"},
		},
		// node-002 entered breakfix multiple times
		{
			CreatedAt:  baseTime.Add(3 * time.Hour),
			OccurredAt: baseTime.Add(3 * time.Hour),
			Hostname:   "node-002",
			WorkflowID: "workflow-001",
			EventType:  ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "initial_state"},
		},
		{
			CreatedAt:  baseTime.Add(3*time.Hour + 30*time.Minute),
			OccurredAt: baseTime.Add(3*time.Hour + 30*time.Minute),
			Hostname:   "node-002",
			WorkflowID: "workflow-001",
			EventType:  EXITED_BREAKFIX,
		},
		{
			CreatedAt:  baseTime.Add(5 * time.Hour),
			OccurredAt: baseTime.Add(5 * time.Hour),
			Hostname:   "node-002",
			WorkflowID: "workflow-001",
			EventType:  ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "initial_state"},
		},
		{
			CreatedAt:  baseTime.Add(5*time.Hour + 45*time.Minute),
			OccurredAt: baseTime.Add(5*time.Hour + 45*time.Minute),
			Hostname:   "node-002",
			WorkflowID: "workflow-001",
			EventType:  EXITED_BREAKFIX,
		},
	})
	if err != nil {
		t.Fatalf("failed to insert tesst data: %v", err)
	}

	// Test cases
	tests := []struct {
		name           string
		filter         QueryConditions
		wantTotalItems int
		wantRowCount   int
		validateRows   func(t *testing.T, rows []*NodeHistory) // Function to validate the returned rows
		expectErr      bool
	}{
		{
			name: "default query",
			filter: QueryConditions{
				Limit: 100,
			},
			wantTotalItems: 7, // 7 events in total
			wantRowCount:   7,
		},
		{
			name: "query by hostname",
			filter: QueryConditions{
				Limit:    10,
				Hostname: "node-002",
			},
			wantTotalItems: 4, // 4 events for node-002
			wantRowCount:   4,
			validateRows: func(t *testing.T, rows []*NodeHistory) {
				for _, event := range rows {
					if event.Hostname != "node-002" {
						t.Errorf("Expected node-002, got %v", event.Hostname)
					}
				}
			},
		},
		{
			name: "filter by time range",
			filter: QueryConditions{
				Limit:    10,
				FromTime: baseTime.Add(2*time.Hour + 5*time.Minute),
				ToTime:   baseTime.Add(5 * time.Hour), // only 2 events for node-002 are in the time range
			},
			wantTotalItems: 2,
			wantRowCount:   2,
			validateRows: func(t *testing.T, rows []*NodeHistory) {
				event := rows[0]
				if event.Hostname != "node-002" {
					t.Errorf("Expected node-002, got %v", event.Hostname)
				}
			},
		},
		{
			name: "invalid time range",
			filter: QueryConditions{
				Limit:    10,
				FromTime: baseTime.Add(4 * time.Hour),
				ToTime:   baseTime,
			},
			wantTotalItems: 0,
			wantRowCount:   0,
			expectErr:      true,
		},
		{
			name: "filter by tag",
			filter: QueryConditions{
				Limit: 10,
				Tags:  map[string]string{"reason": "disk_failure"},
			},
			wantTotalItems: 1, // Only one event with reason: disk_failure
			wantRowCount:   1,
			validateRows: func(t *testing.T, rows []*NodeHistory) {
				if len(rows) != 1 {
					t.Fatalf("expected 1 row, got %d", len(rows))
				}
				if rows[0].Tags["reason"] != "disk_failure" {
					t.Errorf("expected tag reason=disk_failure, got %v", rows[0].Tags["reason"])
				}
			},
		},
		{
			name: "filter by tag with invalid key",
			filter: QueryConditions{
				Limit: 10,
				Tags:  map[string]string{"reason-invalid": "disk_failure"},
			},
			expectErr: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			total, events, err := mod.Query(ctx, test.filter)
			if test.expectErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !test.expectErr && err != nil {
				t.Fatalf("expected no error, got %v", err)
			}
			// assert the events are correct
			if total != test.wantTotalItems {
				for _, event := range events {
					t.Logf("event: %+v", event)
				}
				t.Fatalf("expected total of %d events, got %d", test.wantTotalItems, total)
			}
			if len(events) != test.wantRowCount {
				t.Fatalf("expected %d events returned, got %d", test.wantRowCount, len(events))
			}
			if test.validateRows != nil {
				test.validateRows(t, events)
			}
		})
	}
}

func TestHistory_ExitedNodesEvents(t *testing.T) {
	ctx := t.Context()
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatalf("couldn't instantiate module: %v", err)
	}

	// Insert test data
	baseTime := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
	err = mod.BatchInsert(ctx, []*NodeHistory{
		// node-001 assigned to engineer and exited breakfix
		{
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			EventType:  ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "initial_state"},
		},
		{
			CreatedAt:  baseTime.Add(1 * time.Hour),
			OccurredAt: baseTime.Add(1 * time.Hour),
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			EventType:  ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"reason": "automation failure", "status": "OPEN", "ticket": "OPS-99"},
		},
		{
			CreatedAt:  baseTime.Add(2 * time.Hour),
			OccurredAt: baseTime,
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			EventType:  ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"reason": "initial_state", "status": "CLOSED", "ticket": "OPS-99"},
		},
		{
			CreatedAt:  baseTime.Add(3 * time.Hour),
			OccurredAt: baseTime.Add(3 * time.Hour),
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			EventType:  EXITED_BREAKFIX,
		},
		// node-002 remediated by automation
		{
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			Hostname:   "node-002",
			WorkflowID: "workflow-002",
			EventType:  ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "initial_state"},
		},
		{
			CreatedAt:  baseTime.Add(37 * time.Minute),
			OccurredAt: baseTime.Add(37 * time.Minute),
			Hostname:   "node-002",
			WorkflowID: "workflow-002",
			EventType:  VALIDATION,
		},
		{
			CreatedAt:  baseTime.Add(37 * time.Minute),
			OccurredAt: baseTime.Add(37 * time.Minute),
			Hostname:   "node-002",
			WorkflowID: "workflow-002",
			EventType:  EXITED_BREAKFIX,
			Tags:       map[string]string{"reason": "health check passed"},
		},
		// node-003 still in breakfix
		{
			CreatedAt:  baseTime.Add(30 * time.Minute),
			OccurredAt: baseTime.Add(30 * time.Minute),
			Hostname:   "node-003",
			WorkflowID: "workflow-003",
			EventType:  ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "gpu failure"},
		},
		// unseen events should not be returned
		{
			CreatedAt:  baseTime.Add(10 * time.Minute),
			OccurredAt: baseTime.Add(10 * time.Minute),
			Hostname:   "node-004",
			WorkflowID: "workflow-004",
			EventType:  UNSEEN,
		},
	})
	if err != nil {
		t.Fatalf("failed to insert tesst data: %v", err)
	}

	// Test cases
	tests := []struct {
		name           string
		filter         QueryConditions
		wantTotalItems int
		wantRowCount   int
		validateRows   func(t *testing.T, rows []*NodeHistory) // Function to validate the returned rows
		expectErr      bool
	}{
		{
			name: "default query",
			filter: QueryConditions{
				Limit: 100,
			},
			wantTotalItems: 7,
			wantRowCount:   7,
		},
		{
			name: "limit",
			filter: QueryConditions{
				Limit: 1,
			},
			wantTotalItems: 7,
			wantRowCount:   1,
			validateRows: func(t *testing.T, rows []*NodeHistory) {
				if len(rows) == 0 {
					t.Fatal("not event returned")
				}
				firstRow := rows[0]
				if firstRow.Hostname != "node-001" {
					t.Errorf("Expected node-001, got %v", firstRow.Hostname)
				}
				if firstRow.EventType != EXITED_BREAKFIX {
					t.Errorf("Expected EXITED_BREAKFIX, got %v", firstRow.EventType)
				}
			},
		},
		{
			name: "time range",
			filter: QueryConditions{
				Limit:    100,
				FromTime: baseTime.Add(-1 * time.Minute),
				ToTime:   baseTime.Add(1 * time.Hour),
			},
			wantTotalItems: 3,
			wantRowCount:   3,
			validateRows: func(t *testing.T, rows []*NodeHistory) {
				if len(rows) == 0 {
					t.Fatal("not event returned")
				}
				// only node-002 events are returned
				for _, event := range rows {
					if event.Hostname != "node-002" {
						t.Errorf("Expected node-002, got %v", event.Hostname)
					}
				}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			total, events, err := mod.ExitedNodesEvents(ctx, test.filter)
			if test.expectErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !test.expectErr && err != nil {
				t.Fatalf("expected no error, got %v", err)
			}
			if total != test.wantTotalItems {
				t.Errorf("expected total of %d events, got %d", test.wantTotalItems, total)
			}
			if len(events) != test.wantRowCount {
				t.Errorf("expected %d events returned, got %d", test.wantRowCount, len(events))
			}
			if test.validateRows != nil {
				test.validateRows(t, events)
			}
		})
	}
}

func TestHistory_BrokenNodes(t *testing.T) {
	ctx := t.Context()
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatalf("couldn't instantiate module: %v", err)
	}

	// Insert test data
	baseTime := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
	err = mod.BatchInsert(ctx, []*NodeHistory{
		// cluster-001, node-001 assigned to engineer
		// This will be breakfix_id 1
		{
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			ClusterID:  "cluster-001",
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			EventType:  ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "initial_state"},
		},
		{
			CreatedAt:  baseTime.Add(1 * time.Hour),
			OccurredAt: baseTime.Add(1 * time.Hour),
			ClusterID:  "cluster-001",
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			EventType:  DIAGNOSED,
			Tags:       map[string]string{"reason": "disk_failure"},
		},
		{
			CreatedAt:  baseTime.Add(2 * time.Hour),
			OccurredAt: baseTime.Add(2 * time.Hour),
			ClusterID:  "cluster-001",
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			EventType:  ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"reason": "automation failure"},
		},
		// cluster-001, node-002 entered breakfix multiple times, but exited
		// These will be breakfix_id 2 and 3
		{
			CreatedAt:  baseTime.Add(3 * time.Hour),
			OccurredAt: baseTime.Add(3 * time.Hour),
			ClusterID:  "cluster-001",
			Hostname:   "node-002",
			WorkflowID: "workflow-001",
			EventType:  ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "initial_state"},
		},
		{
			CreatedAt:  baseTime.Add(3*time.Hour + 30*time.Minute),
			OccurredAt: baseTime.Add(3*time.Hour + 30*time.Minute),
			ClusterID:  "cluster-001",
			Hostname:   "node-002",
			WorkflowID: "workflow-001",
			EventType:  EXITED_BREAKFIX,
		},
		{
			CreatedAt:  baseTime.Add(5 * time.Hour),
			OccurredAt: baseTime.Add(5 * time.Hour),
			ClusterID:  "cluster-001",
			Hostname:   "node-002",
			WorkflowID: "workflow-001",
			EventType:  ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "initial_state"},
		},
		{
			CreatedAt:  baseTime.Add(5*time.Hour + 45*time.Minute),
			OccurredAt: baseTime.Add(5*time.Hour + 45*time.Minute),
			ClusterID:  "cluster-001",
			Hostname:   "node-002",
			WorkflowID: "workflow-001",
			EventType:  EXITED_BREAKFIX,
		},
		// cluster-001, node-003 assigned to operator
		// This will be breakfix_id 4
		{
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			ClusterID:  "cluster-001",
			Hostname:   "node-003",
			WorkflowID: "workflow-001",
			EventType:  ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "initial_state"},
		},
		{
			CreatedAt:  baseTime.Add(1 * time.Hour),
			OccurredAt: baseTime.Add(1 * time.Hour),
			ClusterID:  "cluster-001",
			Hostname:   "node-003",
			WorkflowID: "workflow-001",
			EventType:  DIAGNOSED,
			Tags:       map[string]string{"reason": "disk_failure"},
		},
		{
			CreatedAt:  baseTime.Add(2 * time.Hour),
			OccurredAt: baseTime.Add(2 * time.Hour),
			ClusterID:  "cluster-001",
			Hostname:   "node-003",
			WorkflowID: "workflow-001",
			EventType:  ASSIGNED_TO_OPERATOR,
			Tags:       map[string]string{"reason": "bad disk"},
		},
		// cluster-002, node-001 assigned to engineer
		// This will be breakfix_id 5
		{
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			ClusterID:  "cluster-002",
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			EventType:  ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "initial_state"},
		},
		{
			CreatedAt:  baseTime.Add(1 * time.Hour),
			OccurredAt: baseTime.Add(1 * time.Hour),
			ClusterID:  "cluster-002",
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			EventType:  DIAGNOSED,
			Tags:       map[string]string{"reason": "disk_failure"},
		},
		{
			CreatedAt:  baseTime.Add(2 * time.Hour),
			OccurredAt: baseTime.Add(2 * time.Hour),
			ClusterID:  "cluster-002",
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			EventType:  ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"reason": "automation failure"},
		},
	})
	if err != nil {
		t.Fatalf("failed to insert tesst data: %v", err)
	}

	brokenNodeHistory, err := mod.BrokenNodes(ctx)
	if err != nil {
		t.Fatalf("failed to get broken nodes: %v", err)
	}
	if len(brokenNodeHistory) != 3 {
		t.Fatalf("expected 3 records, got %d", len(brokenNodeHistory))
	}
	if brokenNodeHistory[1][0].ClusterID != "cluster-001" || brokenNodeHistory[1][0].Hostname != "node-001" {
		t.Fatalf("expected cluster-001 node-001 in breakfix 1")
	}
	if brokenNodeHistory[4][0].ClusterID != "cluster-001" || brokenNodeHistory[4][0].Hostname != "node-003" {
		t.Fatalf("expected cluster-001, node-003 in breakfix 4")
	}
	if brokenNodeHistory[5][0].ClusterID != "cluster-002" || brokenNodeHistory[5][0].Hostname != "node-001" {
		t.Fatalf("expected cluster-002, node-001 in breakfix 5")
	}
}

// Helper function to filter issues by type
func filterIssuesByType(issues []IntegrityIssue, issueType string) []*IntegrityIssue {
	var filtered []*IntegrityIssue
	for i, issue := range issues {
		if issue.Type == issueType {
			filtered = append(filtered, &issues[i])
		}
	}
	return filtered
}

func TestHistory_IntegrityChecks(t *testing.T) {
	t.Parallel()
	baseTime := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)

	t.Run("ExitedBreakfixWithOpenTicket", func(t *testing.T) {
		t.Parallel()
		mod := newModuleWithoutDB(t)

		t.Run("breakfix_with_open_ticket", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
				},
				{
					ID:         2,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-12345", "resolved": "false"},
				},
				{
					ID:         3,
					OccurredAt: baseTime.Add(2 * time.Hour),
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  EXITED_BREAKFIX,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
				},
			}

			issues := mod.checkExitedBreakfixWithOpenTicket(records)
			if len(issues) != 1 {
				t.Fatalf("expected 1 issue, got %d", len(issues))
			}

			issue := issues[0]
			if issue.Type != "exited_breakfix_with_open_ticket" {
				t.Errorf("expected issue type 'exited_breakfix_with_open_ticket', got %s", issue.Type)
			}
			if issue.BreakfixID != 100 {
				t.Errorf("expected breakfix ID 100, got %d", issue.BreakfixID)
			}
			if issue.Details["ticket"] != "OPS-12345" {
				t.Errorf("expected ticket 'OPS-12345', got %s", issue.Details["ticket"])
			}
			if issue.Details["resolved"] != "false" {
				t.Errorf("expected resolved 'false', got %s", issue.Details["resolved"])
			}
		})

		t.Run("breakfix_with_closed_ticket", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-002",
					WorkflowID: "wf-002",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 200,
					ClusterID:  "test-cluster",
				},
				{
					ID:         2,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-002",
					WorkflowID: "wf-002",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 200,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-67890", "resolved": "false", "status": "OPEN"},
				},
				{
					ID:         3,
					OccurredAt: baseTime.Add(2 * time.Hour),
					Hostname:   "node-002",
					WorkflowID: "wf-002",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 200,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-67890", "resolved": "true", "status": "CLOSED"},
				},
				{
					ID:         4,
					OccurredAt: baseTime.Add(3 * time.Hour),
					Hostname:   "node-002",
					WorkflowID: "wf-002",
					EventType:  EXITED_BREAKFIX,
					BreakfixID: 200,
					ClusterID:  "test-cluster",
				},
			}

			issues := mod.checkExitedBreakfixWithOpenTicket(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for closed ticket, got %d", len(issues))
			}
		})

		t.Run("complex_multiple_tickets_with_overlapping_windows", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-complex",
					WorkflowID: "wf-complex",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 500,
					ClusterID:  "test-cluster",
				},
				// First ticket: Opens at T+30min, stays open throughout
				{
					ID:         2,
					OccurredAt: baseTime.Add(30 * time.Minute),
					Hostname:   "node-complex",
					WorkflowID: "wf-complex",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 500,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-OPEN-1", "resolved": "false", "status": "OPEN", "reason": "gpu_temp"},
				},
				// Second ticket: Opens at T+1h, closed at T+2h
				{
					ID:         3,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-complex",
					WorkflowID: "wf-complex",
					EventType:  ASSIGNED_TO_OPERATOR,
					BreakfixID: 500,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-TEMP", "resolved": "false", "status": "OPEN", "reason": "cooling_check"},
				},
				{
					ID:         4,
					OccurredAt: baseTime.Add(2 * time.Hour),
					Hostname:   "node-complex",
					WorkflowID: "wf-complex",
					EventType:  ASSIGNED_TO_OPERATOR,
					BreakfixID: 500,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-TEMP", "resolved": "true", "status": "CLOSED", "reason": "cooling_fixed"},
				},
				// Third ticket: Opens at T+2.5h, closed at T+3h, reopened at T+4h
				{
					ID:         5,
					OccurredAt: baseTime.Add(2*time.Hour + 30*time.Minute),
					Hostname:   "node-complex",
					WorkflowID: "wf-complex",
					EventType:  ASSIGNED_TO_PROVIDER,
					BreakfixID: 500,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "PROV-CYCLE", "resolved": "false", "status": "OPEN", "reason": "hardware_replacement"},
				},
				{
					ID:         6,
					OccurredAt: baseTime.Add(3 * time.Hour),
					Hostname:   "node-complex",
					WorkflowID: "wf-complex",
					EventType:  ASSIGNED_TO_PROVIDER,
					BreakfixID: 500,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "PROV-CYCLE", "resolved": "true", "status": "CLOSED", "reason": "hardware_replaced"},
				},
				{
					ID:         7,
					OccurredAt: baseTime.Add(4 * time.Hour),
					Hostname:   "node-complex",
					WorkflowID: "wf-complex",
					EventType:  ASSIGNED_TO_PROVIDER,
					BreakfixID: 500,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "PROV-CYCLE", "resolved": "false", "status": "REOPENED", "reason": "hardware_failed_again"},
				},
				// Fourth ticket: Opens at T+4.5h, stays open
				{
					ID:         8,
					OccurredAt: baseTime.Add(4*time.Hour + 30*time.Minute),
					Hostname:   "node-complex",
					WorkflowID: "wf-complex",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 500,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-OPEN-2", "resolved": "false", "status": "OPEN", "reason": "investigation_needed"},
				},
				// Exit at T+5h - should have 3 open tickets: OPS-OPEN-1, PROV-CYCLE (reopened), OPS-OPEN-2
				{
					ID:         9,
					OccurredAt: baseTime.Add(5 * time.Hour),
					Hostname:   "node-complex",
					WorkflowID: "wf-complex",
					EventType:  EXITED_BREAKFIX,
					BreakfixID: 500,
					ClusterID:  "test-cluster",
				},
			}

			issues := mod.checkExitedBreakfixWithOpenTicket(records)
			if len(issues) != 3 {
				t.Fatalf("expected 3 issues for complex overlapping tickets, got %d", len(issues))
			}

			// Check that we have the expected open tickets
			openTickets := make(map[string]bool)
			for _, issue := range issues {
				openTickets[issue.Details["ticket"]] = true
			}

			expectedOpenTickets := []string{"OPS-OPEN-1", "PROV-CYCLE", "OPS-OPEN-2"}
			for _, ticket := range expectedOpenTickets {
				if !openTickets[ticket] {
					t.Errorf("expected to find open ticket %s", ticket)
				}
			}

			// Verify each ticket has the correct final state
			for _, issue := range issues {
				ticket := issue.Details["ticket"]
				switch ticket {
				case "OPS-OPEN-1":
					if issue.Details["event_type"] != ASSIGNED_TO_ENGINEER {
						t.Errorf("expected OPS-OPEN-1 to be ASSIGNED_TO_ENGINEER, got %s", issue.Details["event_type"])
					}
					if issue.Details["resolved"] != "false" {
						t.Errorf("expected OPS-OPEN-1 to be unresolved, got %s", issue.Details["resolved"])
					}
				case "PROV-CYCLE":
					if issue.Details["event_type"] != ASSIGNED_TO_PROVIDER {
						t.Errorf("expected PROV-CYCLE to be ASSIGNED_TO_PROVIDER, got %s", issue.Details["event_type"])
					}
					if issue.Details["resolved"] != "false" {
						t.Errorf("expected PROV-CYCLE to be unresolved (reopened), got %s", issue.Details["resolved"])
					}
				case "OPS-OPEN-2":
					if issue.Details["event_type"] != ASSIGNED_TO_ENGINEER {
						t.Errorf("expected OPS-OPEN-2 to be ASSIGNED_TO_ENGINEER, got %s", issue.Details["event_type"])
					}
					if issue.Details["resolved"] != "false" {
						t.Errorf("expected OPS-OPEN-2 to be unresolved, got %s", issue.Details["resolved"])
					}
				}
			}
		})

		t.Run("multiple_assignments_same_ticket_different_outcomes", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-multi",
					WorkflowID: "wf-multi",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 600,
					ClusterID:  "test-cluster",
				},
				// Same ticket assigned to different teams over time
				{
					ID:         2,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-multi",
					WorkflowID: "wf-multi",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 600,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-SHARED", "resolved": "false", "status": "OPEN", "reason": "initial_triage"},
				},
				{
					ID:         3,
					OccurredAt: baseTime.Add(2 * time.Hour),
					Hostname:   "node-multi",
					WorkflowID: "wf-multi",
					EventType:  ASSIGNED_TO_OPERATOR,
					BreakfixID: 600,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-SHARED", "resolved": "false", "status": "ASSIGNED_TO_OPERATOR", "reason": "escalated"},
				},
				{
					ID:         4,
					OccurredAt: baseTime.Add(3 * time.Hour),
					Hostname:   "node-multi",
					WorkflowID: "wf-multi",
					EventType:  ASSIGNED_TO_PROVIDER,
					BreakfixID: 600,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-SHARED", "resolved": "true", "status": "CLOSED", "reason": "hardware_replaced"},
				},
				// Different ticket opened after first one closed
				{
					ID:         5,
					OccurredAt: baseTime.Add(4 * time.Hour),
					Hostname:   "node-multi",
					WorkflowID: "wf-multi",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 600,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-FOLLOW-UP", "resolved": "false", "status": "OPEN", "reason": "post_replacement_test"},
				},
				{
					ID:         6,
					OccurredAt: baseTime.Add(5 * time.Hour),
					Hostname:   "node-multi",
					WorkflowID: "wf-multi",
					EventType:  EXITED_BREAKFIX,
					BreakfixID: 600,
					ClusterID:  "test-cluster",
				},
			}

			issues := mod.checkExitedBreakfixWithOpenTicket(records)
			if len(issues) != 1 {
				t.Fatalf("expected 1 issue for follow-up ticket, got %d", len(issues))
			}

			issue := issues[0]
			if issue.Details["ticket"] != "OPS-FOLLOW-UP" {
				t.Errorf("expected open ticket 'OPS-FOLLOW-UP', got %s", issue.Details["ticket"])
			}
			if issue.Details["resolved"] != "false" {
				t.Errorf("expected follow-up ticket to be unresolved, got %s", issue.Details["resolved"])
			}
		})

		t.Run("ticket_state_changes_across_time_boundaries", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-boundary",
					WorkflowID: "wf-boundary",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 700,
					ClusterID:  "test-cluster",
				},
				// Ticket opened just before a major time boundary
				{
					ID:         2,
					OccurredAt: baseTime.Add(23*time.Hour + 59*time.Minute),
					Hostname:   "node-boundary",
					WorkflowID: "wf-boundary",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 700,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-BOUNDARY", "resolved": "false", "status": "OPEN", "reason": "end_of_day"},
				},
				// Ticket closed just after the boundary
				{
					ID:         3,
					OccurredAt: baseTime.Add(24*time.Hour + 1*time.Minute),
					Hostname:   "node-boundary",
					WorkflowID: "wf-boundary",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 700,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-BOUNDARY", "resolved": "true", "status": "CLOSED", "reason": "start_of_day"},
				},
				// Exit much later - ticket should be considered closed
				{
					ID:         4,
					OccurredAt: baseTime.Add(25 * time.Hour),
					Hostname:   "node-boundary",
					WorkflowID: "wf-boundary",
					EventType:  EXITED_BREAKFIX,
					BreakfixID: 700,
					ClusterID:  "test-cluster",
				},
			}

			issues := mod.checkExitedBreakfixWithOpenTicket(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for ticket closed before exit, got %d", len(issues))
			}
		})

		t.Run("breakfix_not_exited", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-003",
					WorkflowID: "wf-003",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 300,
					ClusterID:  "test-cluster",
				},
				{
					ID:         2,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-003",
					WorkflowID: "wf-003",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 300,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-11111", "resolved": "false"},
				},
				// No EXITED_BREAKFIX event
			}

			issues := mod.checkExitedBreakfixWithOpenTicket(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for active breakfix, got %d", len(issues))
			}
		})
	})

	t.Run("EmptyTicketNumbers", func(t *testing.T) {
		t.Parallel()
		mod := newModuleWithoutDB(t)

		t.Run("assignment_with_empty_ticket", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "", "resolved": "false"},
				},
			}

			issues := mod.checkEmptyTicketNumbers(records)
			if len(issues) != 1 {
				t.Fatalf("expected 1 issue for empty ticket number, got %d", len(issues))
			}

			issue := issues[0]
			if issue.Type != "empty_ticket_number" {
				t.Errorf("expected issue type 'empty_ticket_number', got %s", issue.Type)
			}
			if issue.Severity != "warning" {
				t.Errorf("expected severity 'warning', got %s", issue.Severity)
			}
			if issue.Details["event_type"] != ASSIGNED_TO_ENGINEER {
				t.Errorf("expected event_type '%s', got %s", ASSIGNED_TO_ENGINEER, issue.Details["event_type"])
			}
		})

		t.Run("assignment_with_missing_ticket_tag", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         2,
					OccurredAt: baseTime,
					Hostname:   "node-002",
					WorkflowID: "wf-002",
					EventType:  ASSIGNED_TO_OPERATOR,
					BreakfixID: 200,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"resolved": "false"}, // No ticket tag at all
				},
			}

			issues := mod.checkEmptyTicketNumbers(records)
			if len(issues) != 1 {
				t.Fatalf("expected 1 issue for missing ticket tag, got %d", len(issues))
			}

			issue := issues[0]
			if issue.Type != "empty_ticket_number" {
				t.Errorf("expected issue type 'empty_ticket_number', got %s", issue.Type)
			}
			if issue.Details["event_type"] != ASSIGNED_TO_OPERATOR {
				t.Errorf("expected event_type '%s', got %s", ASSIGNED_TO_OPERATOR, issue.Details["event_type"])
			}
		})

		t.Run("assignment_with_valid_ticket", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         3,
					OccurredAt: baseTime,
					Hostname:   "node-003",
					WorkflowID: "wf-003",
					EventType:  ASSIGNED_TO_PROVIDER,
					BreakfixID: 300,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-12345", "resolved": "false"},
				},
			}

			issues := mod.checkEmptyTicketNumbers(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for valid ticket, got %d", len(issues))
			}
		})

		t.Run("non_assignment_events_ignored", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         4,
					OccurredAt: baseTime,
					Hostname:   "node-004",
					WorkflowID: "wf-004",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 400,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{}, // No ticket tag
				},
				{
					ID:         5,
					OccurredAt: baseTime,
					Hostname:   "node-005",
					WorkflowID: "wf-005",
					EventType:  DIAGNOSED,
					BreakfixID: 500,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{}, // No ticket tag
				},
			}

			issues := mod.checkEmptyTicketNumbers(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for non-assignment events, got %d", len(issues))
			}
		})
	})

	t.Run("MissingOrInvalidResolvedTags", func(t *testing.T) {
		t.Parallel()
		mod := newModuleWithoutDB(t)

		t.Run("assignment_with_missing_resolved_tag", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"reason": "failure", "ticket": "OPS-12345", "status": "OPEN"}, // No resolved tag
				},
			}

			issues := mod.checkMissingRequiredTags(records)
			// Should have 1 issue for missing resolved tag
			resolvedIssues := filterIssuesByType(issues, "missing_required_tag")
			if len(resolvedIssues) != 1 {
				t.Fatalf("expected 1 issue for missing resolved tag, got %d", len(resolvedIssues))
			}

			issue := resolvedIssues[0]
			if issue.Details["missing_tag"] != "resolved" {
				t.Errorf("expected missing_tag 'resolved', got %s", issue.Details["missing_tag"])
			}
			if issue.Severity != "warning" {
				t.Errorf("expected severity 'warning', got %s", issue.Severity)
			}
			if issue.Details["actual_value"] != "" {
				t.Errorf("expected empty actual_value, got %s", issue.Details["actual_value"])
			}
		})

		t.Run("assignment_with_malformed_resolved_tag", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         2,
					OccurredAt: baseTime,
					Hostname:   "node-002",
					WorkflowID: "wf-002",
					EventType:  ASSIGNED_TO_OPERATOR,
					BreakfixID: 200,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"reason": "failure", "ticket": "OPS-67890", "status": "OPEN", "resolved": "maybe"}, // Invalid resolved value
				},
			}

			issues := mod.checkMissingRequiredTags(records)
			// Should have 1 issue for invalid tag value
			invalidTagIssues := filterIssuesByType(issues, "invalid_tag_value")
			if len(invalidTagIssues) != 1 {
				t.Fatalf("expected 1 issue for invalid tag value, got %d", len(invalidTagIssues))
			}

			issue := invalidTagIssues[0]
			if issue.Details["invalid_value"] != "maybe" {
				t.Errorf("expected invalid_value 'maybe', got %s", issue.Details["invalid_value"])
			}
			if issue.Details["invalid_tag"] != "resolved" {
				t.Errorf("expected invalid_tag 'resolved', got %s", issue.Details["invalid_tag"])
			}
		})

		t.Run("assignment_with_valid_resolved_tags", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         3,
					OccurredAt: baseTime,
					Hostname:   "node-003",
					WorkflowID: "wf-003",
					EventType:  ASSIGNED_TO_PROVIDER,
					BreakfixID: 300,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"reason": "failure", "ticket": "OPS-11111", "status": "OPEN", "resolved": "true"},
				},
				{
					ID:         4,
					OccurredAt: baseTime,
					Hostname:   "node-004",
					WorkflowID: "wf-004",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 400,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"reason": "failure", "ticket": "OPS-22222", "status": "OPEN", "resolved": "false"},
				},
			}

			issues := mod.checkMissingRequiredTags(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for valid resolved tags, got %d", len(issues))
			}
		})

		t.Run("empty_ticket_but_invalid_resolved", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         5,
					OccurredAt: baseTime,
					Hostname:   "node-005",
					WorkflowID: "wf-005",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 500,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"reason": "failure", "ticket": "", "status": "OPEN", "resolved": "maybe"}, // Empty ticket but invalid resolved value
				},
			}

			issues := mod.checkMissingRequiredTags(records)
			// Should have issues for empty ticket AND invalid resolved value (validation is now consistent)
			invalidTagIssues := filterIssuesByType(issues, "invalid_tag_value")
			if len(invalidTagIssues) != 1 {
				t.Fatalf("expected 1 issue for invalid tag value, got %d", len(invalidTagIssues))
			}

			// Also should have missing required tag issue for empty ticket
			missingTagIssues := filterIssuesByType(issues, "missing_required_tag")
			if len(missingTagIssues) != 1 {
				t.Fatalf("expected 1 issue for missing required tag, got %d", len(missingTagIssues))
			}
		})
	})

	t.Run("ZeroBreakfixIDs", func(t *testing.T) {
		t.Parallel()
		mod := newModuleWithoutDB(t)

		t.Run("records_with_zero_breakfix_id", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 0, // Zero breakfix ID
					ClusterID:  "test-cluster",
				},
				{
					ID:         2,
					OccurredAt: baseTime,
					Hostname:   "node-002",
					WorkflowID: "wf-002",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 0, // Zero breakfix ID
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-12345", "resolved": "false"},
				},
			}

			issues := mod.checkZeroBreakfixIDs(records)
			if len(issues) != 2 {
				t.Fatalf("expected 2 issues for zero breakfix IDs, got %d", len(issues))
			}

			for i, issue := range issues {
				if issue.Type != "zero_breakfix_id" {
					t.Errorf("issue[%d]: expected issue type 'zero_breakfix_id', got %s", i, issue.Type)
				}
				if issue.Severity != "error" {
					t.Errorf("issue[%d]: expected severity 'error', got %s", i, issue.Severity)
				}
				if issue.BreakfixID != 0 {
					t.Errorf("issue[%d]: expected BreakfixID 0, got %d", i, issue.BreakfixID)
				}
			}
		})

		t.Run("records_with_valid_breakfix_ids", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         3,
					OccurredAt: baseTime,
					Hostname:   "node-003",
					WorkflowID: "wf-003",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
				},
				{
					ID:         4,
					OccurredAt: baseTime,
					Hostname:   "node-004",
					WorkflowID: "wf-004",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 200,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-67890", "resolved": "false"},
				},
			}

			issues := mod.checkZeroBreakfixIDs(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for valid breakfix IDs, got %d", len(issues))
			}
		})

		t.Run("non_breakfix_events_with_zero_breakfix_id", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         5,
					OccurredAt: baseTime,
					Hostname:   "node-005",
					WorkflowID: "wf-005",
					EventType:  SEEN, // Non-breakfix event
					BreakfixID: 0,    // Zero breakfix ID is OK for non-breakfix events
					ClusterID:  "test-cluster",
				},
				{
					ID:         6,
					OccurredAt: baseTime,
					Hostname:   "node-006",
					WorkflowID: "wf-006",
					EventType:  UNSEEN, // Non-breakfix event
					BreakfixID: 0,      // Zero breakfix ID is OK for non-breakfix events
					ClusterID:  "test-cluster",
				},
				{
					ID:         7,
					OccurredAt: baseTime,
					Hostname:   "node-007",
					WorkflowID: "wf-007",
					EventType:  GPURTM_FAILURE_PREDICTED, // Non-breakfix event
					BreakfixID: 0,                        // Zero breakfix ID is OK for non-breakfix events
					ClusterID:  "test-cluster",
				},
			}

			issues := mod.checkZeroBreakfixIDs(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for non-breakfix events, got %d", len(issues))
			}
		})

		t.Run("quarantine_with_zero_breakfix_id", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "gpu-h100-0042",
					WorkflowID: "wf-001",
					EventType:  QUARANTINE,
					BreakfixID: 0, // QUARANTINE should have non-zero breakfix_id
					ClusterID:  "example-dc-cs-001",
				},
			}

			issues := mod.checkZeroBreakfixIDs(records)
			if len(issues) != 1 {
				t.Fatalf("expected 1 issue for QUARANTINE with zero breakfix_id, got %d", len(issues))
			}
			if issues[0].Details["event_type"] != QUARANTINE {
				t.Errorf("expected event_type=%s, got %s", QUARANTINE, issues[0].Details["event_type"])
			}
		})

		t.Run("quarantine_with_valid_breakfix_id", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "gpu-h100-0042",
					WorkflowID: "wf-001",
					EventType:  QUARANTINE,
					BreakfixID: 100, // Valid breakfix_id
					ClusterID:  "example-dc-cs-001",
				},
			}

			issues := mod.checkZeroBreakfixIDs(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for QUARANTINE with valid breakfix_id, got %d", len(issues))
			}
		})

		t.Run("repair_with_zero_breakfix_id", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "gpu-h100-0042",
					WorkflowID: "wf-001",
					EventType:  REPAIR,
					BreakfixID: 0, // REPAIR should have non-zero breakfix_id
					ClusterID:  "example-dc-cs-001",
				},
			}

			issues := mod.checkZeroBreakfixIDs(records)
			if len(issues) != 1 {
				t.Fatalf("expected 1 issue for REPAIR with zero breakfix_id, got %d", len(issues))
			}
			if issues[0].Details["event_type"] != REPAIR {
				t.Errorf("expected event_type=%s, got %s", REPAIR, issues[0].Details["event_type"])
			}
		})

		t.Run("repair_with_valid_breakfix_id", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "gpu-h100-0042",
					WorkflowID: "wf-001",
					EventType:  REPAIR,
					BreakfixID: 100, // Valid breakfix_id
					ClusterID:  "example-dc-cs-001",
				},
			}

			issues := mod.checkZeroBreakfixIDs(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for REPAIR with valid breakfix_id, got %d", len(issues))
			}
		})
	})

	t.Run("DuplicateBreakfixEntry", func(t *testing.T) {
		t.Parallel()
		mod := newModuleWithoutDB(t)

		t.Run("node_enters_breakfix_twice", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
				},
				{
					ID:         2,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-001",
					WorkflowID: "wf-002",
					EventType:  ENTERED_BREAKFIX, // Duplicate entry without exit!
					BreakfixID: 200,
					ClusterID:  "test-cluster",
				},
			}

			issues := mod.checkDuplicateBreakfixEntry(records)
			if len(issues) != 1 {
				t.Fatalf("expected 1 issue for duplicate breakfix entry, got %d", len(issues))
			}

			issue := issues[0]
			if issue.Type != "duplicate_breakfix_entry" {
				t.Errorf("expected issue type 'duplicate_breakfix_entry', got %s", issue.Type)
			}
			if issue.Severity != "error" {
				t.Errorf("expected severity 'error', got %s", issue.Severity)
			}
			if issue.Hostname != "node-001" {
				t.Errorf("expected hostname 'node-001', got %s", issue.Hostname)
			}
			if issue.BreakfixID != 200 {
				t.Errorf("expected breakfix ID 200 (duplicate), got %d", issue.BreakfixID)
			}
			if issue.Details["previous_breakfix_id"] != "100" {
				t.Errorf("expected previous_breakfix_id '100', got %s", issue.Details["previous_breakfix_id"])
			}
			if issue.Details["duplicate_breakfix_id"] != "200" {
				t.Errorf("expected duplicate_breakfix_id '200', got %s", issue.Details["duplicate_breakfix_id"])
			}
		})

		t.Run("proper_breakfix_workflow_no_issue", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-002",
					WorkflowID: "wf-001",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
				},
				{
					ID:         2,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-002",
					WorkflowID: "wf-001",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
				},
				{
					ID:         3,
					OccurredAt: baseTime.Add(2 * time.Hour),
					Hostname:   "node-002",
					WorkflowID: "wf-001",
					EventType:  EXITED_BREAKFIX,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
				},
				{
					ID:         4,
					OccurredAt: baseTime.Add(3 * time.Hour),
					Hostname:   "node-002",
					WorkflowID: "wf-002",
					EventType:  ENTERED_BREAKFIX, // Valid new entry after exit
					BreakfixID: 200,
					ClusterID:  "test-cluster",
				},
			}

			issues := mod.checkDuplicateBreakfixEntry(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for proper breakfix workflow, got %d", len(issues))
			}
		})

		t.Run("multiple_duplicate_entries", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-003",
					WorkflowID: "wf-001",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
				},
				{
					ID:         2,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-003",
					WorkflowID: "wf-002",
					EventType:  ENTERED_BREAKFIX, // First duplicate
					BreakfixID: 200,
					ClusterID:  "test-cluster",
				},
				{
					ID:         3,
					OccurredAt: baseTime.Add(2 * time.Hour),
					Hostname:   "node-003",
					WorkflowID: "wf-003",
					EventType:  ENTERED_BREAKFIX, // Second duplicate
					BreakfixID: 300,
					ClusterID:  "test-cluster",
				},
			}

			issues := mod.checkDuplicateBreakfixEntry(records)
			if len(issues) != 2 {
				t.Fatalf("expected 2 issues for multiple duplicate entries, got %d", len(issues))
			}

			// Check first duplicate
			if issues[0].Details["previous_breakfix_id"] != "100" {
				t.Errorf("expected first duplicate's previous_breakfix_id '100', got %s", issues[0].Details["previous_breakfix_id"])
			}
			if issues[0].Details["duplicate_breakfix_id"] != "200" {
				t.Errorf("expected first duplicate's breakfix_id '200', got %s", issues[0].Details["duplicate_breakfix_id"])
			}

			// Check second duplicate
			if issues[1].Details["previous_breakfix_id"] != "200" {
				t.Errorf("expected second duplicate's previous_breakfix_id '200', got %s", issues[1].Details["previous_breakfix_id"])
			}
			if issues[1].Details["duplicate_breakfix_id"] != "300" {
				t.Errorf("expected second duplicate's breakfix_id '300', got %s", issues[1].Details["duplicate_breakfix_id"])
			}
		})

		t.Run("different_nodes_no_cross_contamination", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				// Node 1 - has duplicate entry issue
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-004",
					WorkflowID: "wf-001",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
				},
				{
					ID:         2,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-004",
					WorkflowID: "wf-002",
					EventType:  ENTERED_BREAKFIX, // Duplicate for node-004
					BreakfixID: 200,
					ClusterID:  "test-cluster",
				},
				// Node 2 - proper workflow, no issue
				{
					ID:         3,
					OccurredAt: baseTime,
					Hostname:   "node-005",
					WorkflowID: "wf-003",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 300,
					ClusterID:  "test-cluster",
				},
				{
					ID:         4,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-005",
					WorkflowID: "wf-003",
					EventType:  EXITED_BREAKFIX,
					BreakfixID: 300,
					ClusterID:  "test-cluster",
				},
			}

			issues := mod.checkDuplicateBreakfixEntry(records)
			if len(issues) != 1 {
				t.Fatalf("expected 1 issue (only for node-004), got %d", len(issues))
			}

			issue := issues[0]
			if issue.Hostname != "node-004" {
				t.Errorf("expected issue for 'node-004', got %s", issue.Hostname)
			}
		})

		t.Run("non_chronological_records", func(t *testing.T) {
			t.Parallel()
			// Records provided in non-chronological order to test sorting
			records := []*NodeHistory{
				// Third event provided first (duplicate entry)
				{
					ID:         3,
					OccurredAt: baseTime.Add(2 * time.Hour), // Latest time
					Hostname:   "node-006",
					WorkflowID: "wf-003",
					EventType:  ENTERED_BREAKFIX, // This should be flagged as duplicate
					BreakfixID: 300,
					ClusterID:  "test-cluster",
				},
				// First event provided second
				{
					ID:         1,
					OccurredAt: baseTime, // Earliest time
					Hostname:   "node-006",
					WorkflowID: "wf-001",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
				},
				// Second event provided last (middle time)
				{
					ID:         2,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-006",
					WorkflowID: "wf-002",
					EventType:  ASSIGNED_TO_ENGINEER, // Non-breakfix event
					BreakfixID: 100,
					ClusterID:  "test-cluster",
				},
			}

			issues := mod.checkDuplicateBreakfixEntry(records)
			if len(issues) != 1 {
				t.Fatalf("expected 1 issue for duplicate entry (despite non-chronological input), got %d", len(issues))
			}

			issue := issues[0]
			if issue.Details["duplicate_breakfix_id"] != "300" {
				t.Errorf("expected duplicate_breakfix_id '300', got %s", issue.Details["duplicate_breakfix_id"])
			}
		})

		t.Run("zero_breakfix_id_ignored", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-007",
					WorkflowID: "wf-001",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 0, // Zero breakfix ID should be ignored
					ClusterID:  "test-cluster",
				},
				{
					ID:         2,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-007",
					WorkflowID: "wf-002",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 0, // Another zero breakfix ID
					ClusterID:  "test-cluster",
				},
			}

			issues := mod.checkDuplicateBreakfixEntry(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for zero breakfix IDs (should be ignored), got %d", len(issues))
			}
		})

		t.Run("only_non_breakfix_events", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-008",
					WorkflowID: "wf-001",
					EventType:  ASSIGNED_TO_ENGINEER, // Not a breakfix event
					BreakfixID: 100,
					ClusterID:  "test-cluster",
				},
				{
					ID:         2,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-008",
					WorkflowID: "wf-001",
					EventType:  DIAGNOSED, // Not a breakfix event
					BreakfixID: 100,
					ClusterID:  "test-cluster",
				},
			}

			issues := mod.checkDuplicateBreakfixEntry(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for non-breakfix events, got %d", len(issues))
			}
		})

		t.Run("empty_records", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{}

			issues := mod.checkDuplicateBreakfixEntry(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for empty records, got %d", len(issues))
			}
		})
	})

	t.Run("OrphanedRecords", func(t *testing.T) {
		t.Parallel()
		mod := newModuleWithoutDB(t)

		t.Run("orphaned_records_detected", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				// Valid breakfix with ENTERED_BREAKFIX
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"reason": "initial_state"},
				},
				{
					ID:         2,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  DIAGNOSED,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"component": "GPU"},
				},
				// Orphaned records without ENTERED_BREAKFIX
				{
					ID:         3,
					OccurredAt: baseTime.Add(2 * time.Hour),
					Hostname:   "node-002",
					WorkflowID: "wf-002",
					EventType:  DIAGNOSED,
					BreakfixID: 200,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"component": "CPU"},
				},
				{
					ID:         4,
					OccurredAt: baseTime.Add(3 * time.Hour),
					Hostname:   "node-002",
					WorkflowID: "wf-002",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 200,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"reason": "failure", "ticket": "OPS-12345", "status": "OPEN", "resolved": "false"},
				},
				{
					ID:         5,
					OccurredAt: baseTime.Add(4 * time.Hour),
					Hostname:   "node-002",
					WorkflowID: "wf-002",
					EventType:  EXITED_BREAKFIX,
					BreakfixID: 200,
					ClusterID:  "test-cluster",
				},
			}

			issues := mod.checkOrphanedRecords(records)
			if len(issues) != 3 {
				t.Fatalf("expected 3 orphaned records, got %d", len(issues))
			}

			// Check that all issues are for breakfix ID 200
			for _, issue := range issues {
				if issue.Type != "orphaned_record" {
					t.Errorf("expected issue type 'orphaned_record', got %s", issue.Type)
				}
				if issue.BreakfixID != 200 {
					t.Errorf("expected breakfix ID 200, got %d", issue.BreakfixID)
				}
				if issue.Hostname != "node-002" {
					t.Errorf("expected hostname 'node-002', got %s", issue.Hostname)
				}
				if issue.Severity != "error" {
					t.Errorf("expected severity 'error', got %s", issue.Severity)
				}
				if issue.Details["breakfix_id"] != "200" {
					t.Errorf("expected breakfix_id '200' in details, got %s", issue.Details["breakfix_id"])
				}
			}

			// Check specific event types
			eventTypes := make(map[string]bool)
			for _, issue := range issues {
				eventTypes[issue.Details["event_type"]] = true
			}
			expectedEventTypes := []string{DIAGNOSED, ASSIGNED_TO_ENGINEER, EXITED_BREAKFIX}
			for _, eventType := range expectedEventTypes {
				if !eventTypes[eventType] {
					t.Errorf("expected to find orphaned record for event type %s", eventType)
				}
			}
		})

		t.Run("no_orphaned_records", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"reason": "initial_state"},
				},
				{
					ID:         2,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  DIAGNOSED,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"component": "GPU"},
				},
				{
					ID:         3,
					OccurredAt: baseTime.Add(2 * time.Hour),
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  EXITED_BREAKFIX,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
				},
			}

			issues := mod.checkOrphanedRecords(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues, got %d", len(issues))
			}
		})

		t.Run("empty_records", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{}
			issues := mod.checkOrphanedRecords(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for empty records, got %d", len(issues))
			}
		})
	})

	t.Run("MissingRequiredTags", func(t *testing.T) {
		t.Parallel()
		mod := newModuleWithoutDB(t)

		t.Run("missing_reason_tag", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{}, // Missing required "reason" tag
				},
			}

			issues := mod.checkMissingRequiredTags(records)
			if len(issues) != 1 {
				t.Fatalf("expected 1 issue, got %d", len(issues))
			}

			issue := issues[0]
			if issue.Type != "missing_required_tag" {
				t.Errorf("expected issue type 'missing_required_tag', got %s", issue.Type)
			}
			if issue.Details["missing_tag"] != "reason" {
				t.Errorf("expected missing tag 'reason', got %s", issue.Details["missing_tag"])
			}
			if issue.Details["event_type"] != ENTERED_BREAKFIX {
				t.Errorf("expected event type '%s', got %s", ENTERED_BREAKFIX, issue.Details["event_type"])
			}
			if issue.Severity != "warning" {
				t.Errorf("expected severity 'warning', got %s", issue.Severity)
			}
		})

		t.Run("missing_component_tag", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  DIAGNOSED,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"signature": "xyz"}, // Missing required "component" tag
				},
			}

			issues := mod.checkMissingRequiredTags(records)
			if len(issues) != 1 {
				t.Fatalf("expected 1 issue, got %d", len(issues))
			}

			issue := issues[0]
			if issue.Details["missing_tag"] != "component" {
				t.Errorf("expected missing tag 'component', got %s", issue.Details["missing_tag"])
			}
			if issue.Details["event_type"] != DIAGNOSED {
				t.Errorf("expected event type '%s', got %s", DIAGNOSED, issue.Details["event_type"])
			}
		})

		t.Run("missing_assignment_tags", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"reason": "failure"}, // Missing ticket, status, resolved
				},
				{
					ID:         2,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-002",
					WorkflowID: "wf-002",
					EventType:  ASSIGNED_TO_OPERATOR,
					BreakfixID: 200,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"ticket": "OPS-12345"}, // Missing reason, status, resolved
				},
			}

			issues := mod.checkMissingRequiredTags(records)

			// Check that we have the expected missing tags
			missingTags := make(map[string]int)
			for _, issue := range issues {
				missingTags[issue.Details["missing_tag"]]++
			}

			expectedMissing := map[string]int{
				"ticket":   1, // First record missing ticket
				"status":   2, // Both records missing status
				"resolved": 2, // Both records missing resolved
				"reason":   1, // Second record missing reason
			}

			// Expected total: 1 + 2 + 2 + 1 = 6 issues
			if len(issues) != 6 {
				t.Fatalf("expected 6 issues, got %d", len(issues))
			}

			for tag, expectedCount := range expectedMissing {
				if missingTags[tag] != expectedCount {
					t.Errorf("expected %d missing '%s' tags, got %d", expectedCount, tag, missingTags[tag])
				}
			}
		})

		t.Run("all_required_tags_present", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  ENTERED_BREAKFIX,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"reason": "gpu_temp"},
				},
				{
					ID:         2,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  DIAGNOSED,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"component": "GPU"},
				},
				{
					ID:         3,
					OccurredAt: baseTime,
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"reason": "failure", "ticket": "OPS-12345", "status": "OPEN", "resolved": "false"},
				},
			}

			issues := mod.checkMissingRequiredTags(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues when all required tags are present, got %d", len(issues))
			}
		})

		t.Run("quarantine_missing_reason", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "gpu-h100-0042",
					WorkflowID: "wf-001",
					EventType:  QUARANTINE,
					BreakfixID: 100,
					ClusterID:  "example-dc-cs-001",
					Tags:       map[string]string{"ticket": "OPS-5678"}, // missing required "reason"
				},
			}

			issues := mod.checkMissingRequiredTags(records)
			if len(issues) != 1 {
				t.Fatalf("expected 1 issue for QUARANTINE missing reason, got %d", len(issues))
			}
			if issues[0].Details["missing_tag"] != "reason" {
				t.Errorf("expected missing_tag=reason, got %s", issues[0].Details["missing_tag"])
			}
		})

		t.Run("quarantine_with_reason", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "gpu-h100-0042",
					WorkflowID: "wf-001",
					EventType:  QUARANTINE,
					BreakfixID: 100,
					ClusterID:  "example-dc-cs-001",
					Tags:       map[string]string{"reason": "Bulk GPU replacement scheduled"},
				},
			}

			issues := mod.checkMissingRequiredTags(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for QUARANTINE with reason, got %d", len(issues))
			}
		})

		t.Run("events_with_no_required_tags", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  VALIDATION,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{}, // VALIDATION has no required tags
				},
				{
					ID:         2,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  EXITED_BREAKFIX,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{}, // EXITED_BREAKFIX has no required tags
				},
				{
					ID:         3,
					OccurredAt: baseTime.Add(90 * time.Minute),
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  REPAIR,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{}, // REPAIR has no required tags
				},
				{
					ID:         4,
					OccurredAt: baseTime.Add(2 * time.Hour),
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  SEEN,
					BreakfixID: 0,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{}, // SEEN has no required tags
				},
			}

			issues := mod.checkMissingRequiredTags(records)
			if len(issues) != 0 {
				t.Fatalf("expected 0 issues for events with no required tags, got %d", len(issues))
			}
		})
	})

	t.Run("MissingRequiredTags_KeyNormalization", func(t *testing.T) {
		t.Parallel()
		mod := newModuleWithoutDB(t)

		// Test that mixed case input values are correctly validated
		// This works because the normalization ensures keys are lowercase
		t.Run("mixed_case_resolved_values_should_be_valid", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         1,
					OccurredAt: baseTime,
					Hostname:   "node-001",
					WorkflowID: "wf-001",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 100,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"reason": "failure", "ticket": "OPS-12345", "status": "OPEN", "resolved": "True"}, // Mixed case
				},
				{
					ID:         2,
					OccurredAt: baseTime,
					Hostname:   "node-002",
					WorkflowID: "wf-002",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 200,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"reason": "failure", "ticket": "OPS-67890", "status": "OPEN", "resolved": "fAlSE"}, // Mixed case
				},
			}

			issues := mod.checkMissingRequiredTags(records)

			// Should have no invalid_tag_value issues because "True" and "FALSE" should be normalized to "true" and "false"
			invalidTagIssues := filterIssuesByType(issues, "invalid_tag_value")
			if len(invalidTagIssues) != 0 {
				t.Fatalf("expected 0 invalid tag issues for mixed case resolved values, got %d", len(invalidTagIssues))
			}
		})

		// Test that invalid values still get caught
		t.Run("invalid_resolved_values_should_be_caught", func(t *testing.T) {
			t.Parallel()
			records := []*NodeHistory{
				{
					ID:         3,
					OccurredAt: baseTime,
					Hostname:   "node-003",
					WorkflowID: "wf-003",
					EventType:  ASSIGNED_TO_ENGINEER,
					BreakfixID: 300,
					ClusterID:  "test-cluster",
					Tags:       map[string]string{"reason": "failure", "ticket": "OPS-11111", "status": "OPEN", "resolved": "maybe"}, // Invalid value
				},
			}

			issues := mod.checkMissingRequiredTags(records)

			// Should have 1 invalid_tag_value issue
			invalidTagIssues := filterIssuesByType(issues, "invalid_tag_value")
			if len(invalidTagIssues) != 1 {
				t.Fatalf("expected 1 invalid tag issue for 'maybe' resolved value, got %d", len(invalidTagIssues))
			}
		})
	})
}

func TestHistory_fixExitedBreakfixOpenTickets(t *testing.T) {
	ctx := t.Context()
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatalf("couldn't instantiate module: %v", err)
	}

	t.Run("EndToEnd", func(t *testing.T) {
		baseTime := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)

		testCases := []struct {
			name               string
			setupData          []*NodeHistory
			clusterID          string
			from               time.Time
			to                 time.Time
			expectedFixedCount int
			wantError          bool
		}{
			{
				name:      "fixes complex scenario with multiple ticket types",
				clusterID: "test-cluster",
				from:      baseTime,
				to:        baseTime.Add(24 * time.Hour),
				setupData: []*NodeHistory{
					// Complex breakfix with multiple overlapping tickets
					{
						OccurredAt: baseTime,
						Hostname:   "node-complex",
						WorkflowID: "workflow-complex",
						EventType:  ENTERED_BREAKFIX,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"reason": "initial_state"},
					},
					// First ticket - stays open
					{
						OccurredAt: baseTime.Add(1 * time.Hour),
						Hostname:   "node-complex",
						WorkflowID: "workflow-complex",
						EventType:  ASSIGNED_TO_ENGINEER,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"ticket": "OPS-OPEN", "resolved": "false", "status": "OPEN", "reason": "investigation"},
					},
					// Second ticket - gets closed
					{
						OccurredAt: baseTime.Add(2 * time.Hour),
						Hostname:   "node-complex",
						WorkflowID: "workflow-complex",
						EventType:  ASSIGNED_TO_OPERATOR,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"ticket": "OPS-TEMP", "resolved": "false", "status": "OPEN", "reason": "temp_fix"},
					},
					{
						OccurredAt: baseTime.Add(3 * time.Hour),
						Hostname:   "node-complex",
						WorkflowID: "workflow-complex",
						EventType:  ASSIGNED_TO_OPERATOR,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"ticket": "OPS-TEMP", "resolved": "true", "status": "CLOSED", "reason": "temp_fix_applied"},
					},
					// Third ticket - reopened, stays open
					{
						OccurredAt: baseTime.Add(4 * time.Hour),
						Hostname:   "node-complex",
						WorkflowID: "workflow-complex",
						EventType:  ASSIGNED_TO_PROVIDER,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"ticket": "PROV-CYCLE", "resolved": "false", "status": "OPEN", "reason": "hardware_issue"},
					},
					{
						OccurredAt: baseTime.Add(5 * time.Hour),
						Hostname:   "node-complex",
						WorkflowID: "workflow-complex",
						EventType:  ASSIGNED_TO_PROVIDER,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"ticket": "PROV-CYCLE", "resolved": "true", "status": "CLOSED", "reason": "hardware_replaced"},
					},
					{
						OccurredAt: baseTime.Add(6 * time.Hour),
						Hostname:   "node-complex",
						WorkflowID: "workflow-complex",
						EventType:  ASSIGNED_TO_PROVIDER,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"ticket": "PROV-CYCLE", "resolved": "false", "status": "REOPENED", "reason": "hardware_failed"},
					},
					// Exit with 2 open tickets
					{
						OccurredAt: baseTime.Add(7 * time.Hour),
						Hostname:   "node-complex",
						WorkflowID: "workflow-complex",
						EventType:  EXITED_BREAKFIX,
						ClusterID:  "test-cluster",
					},
				},
				expectedFixedCount: 2, // OPS-OPEN and PROV-CYCLE should be fixed
			},
			{
				name:      "no issues to fix - all tickets properly closed",
				clusterID: "test-cluster",
				from:      baseTime,
				to:        baseTime.Add(24 * time.Hour),
				setupData: []*NodeHistory{
					{
						OccurredAt: baseTime,
						Hostname:   "node-clean",
						WorkflowID: "workflow-clean",
						EventType:  ENTERED_BREAKFIX,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"reason": "initial_state"},
					},
					{
						OccurredAt: baseTime.Add(1 * time.Hour),
						Hostname:   "node-clean",
						WorkflowID: "workflow-clean",
						EventType:  ASSIGNED_TO_ENGINEER,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"ticket": "OPS-CLEAN", "resolved": "false", "status": "OPEN", "reason": "investigation"},
					},
					{
						OccurredAt: baseTime.Add(2 * time.Hour),
						Hostname:   "node-clean",
						WorkflowID: "workflow-clean",
						EventType:  ASSIGNED_TO_ENGINEER,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"ticket": "OPS-CLEAN", "resolved": "true", "status": "CLOSED", "reason": "fixed"},
					},
					{
						OccurredAt: baseTime.Add(3 * time.Hour),
						Hostname:   "node-clean",
						WorkflowID: "workflow-clean",
						EventType:  EXITED_BREAKFIX,
						ClusterID:  "test-cluster",
					},
				},
				expectedFixedCount: 0,
			},
		}

		testSuite := &testsuite.WorkflowTestSuite{}

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				// Clean up database before each test
				_, err := mod.pool.Exec(ctx, "DELETE FROM node_history WHERE 1=1")
				if err != nil {
					t.Fatalf("failed to clean up database: %v", err)
				}

				// Insert test data
				if len(tc.setupData) > 0 {
					err = mod.BatchInsert(ctx, tc.setupData)
					if err != nil {
						t.Fatalf("failed to insert test data: %v", err)
					}
				}

				// Create Temporal workflow test environment
				env := testSuite.NewTestWorkflowEnvironment()

				// Register the required activities
				env.RegisterActivityWithOptions(mod.activityCheckIntegrity, activity.RegisterOptions{
					Name: "history/check_integrity",
				})
				env.RegisterActivityWithOptions(mod.activityCloseTicket, activity.RegisterOptions{
					Name: "history/close_ticket",
				})

				// Execute the function in a workflow context
				var fixedCount int
				var funcErr error

				env.ExecuteWorkflow(func(ctx workflow.Context) error {
					fixedCount, funcErr = mod.fixExitedBreakfixOpenTickets(ctx, tc.clusterID, tc.from, tc.to)
					return funcErr
				})

				// Get workflow result
				err = env.GetWorkflowError()

				// Validate results
				if tc.wantError {
					if err == nil && funcErr == nil {
						t.Fatalf("expected error but got none")
					}
					return
				}

				if err != nil {
					t.Fatalf("unexpected workflow error: %v", err)
				}

				if funcErr != nil {
					t.Fatalf("unexpected function error: %v", funcErr)
				}

				if fixedCount != tc.expectedFixedCount {
					t.Errorf("expected fixed count %d, got %d", tc.expectedFixedCount, fixedCount)
				}

				// Verify that the issues are actually fixed
				if tc.expectedFixedCount > 0 {
					// Check that integrity issues are resolved
					issuesAfter, err := mod.CheckIntegrity(ctx, tc.clusterID, tc.from, tc.to)
					if err != nil {
						t.Fatalf("failed to check integrity after fix: %v", err)
					}

					exitedBreakfixIssuesAfter := 0
					for _, issue := range issuesAfter {
						if issue.Type == "exited_breakfix_with_open_ticket" {
							exitedBreakfixIssuesAfter++
						}
					}

					if exitedBreakfixIssuesAfter != 0 {
						t.Errorf("expected 0 exited_breakfix_with_open_ticket issues after fix, got %d", exitedBreakfixIssuesAfter)
					}

					// Verify that close records were created
					_, allRecords, err := mod.Query(ctx, QueryConditions{
						ClusterID: tc.clusterID,
					})
					if err != nil {
						t.Fatalf("failed to query records after fix: %v", err)
					}

					closedTicketCount := 0
					for _, record := range allRecords {
						if record.Tags["resolved"] == "true" && record.Tags["reason"] == "Integrity auto fix" {
							closedTicketCount++
						}
					}

					if closedTicketCount != tc.expectedFixedCount {
						t.Errorf("expected %d close ticket records, got %d", tc.expectedFixedCount, closedTicketCount)
					}
				}
			})
		}
	})

	t.Run("CloseTicket", func(t *testing.T) {
		// Clean up from previous subtests
		_, err := mod.pool.Exec(ctx, "DELETE FROM node_history WHERE 1=1")
		if err != nil {
			t.Fatalf("failed to clean up database: %v", err)
		}

		// Insert test data with an exited breakfix that has an open ticket
		baseTime := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
		err = mod.BatchInsert(ctx, []*NodeHistory{
			// Breakfix entry
			{
				CreatedAt:  baseTime,
				OccurredAt: baseTime,
				Hostname:   "node-001",
				WorkflowID: "workflow-001",
				EventType:  ENTERED_BREAKFIX,
				ClusterID:  "test-cluster",
				Tags:       map[string]string{"reason": "initial_state"},
			},
			// Ticket assignment (open ticket)
			{
				CreatedAt:  baseTime.Add(1 * time.Hour),
				OccurredAt: baseTime.Add(1 * time.Hour),
				Hostname:   "node-001",
				WorkflowID: "workflow-001",
				EventType:  ASSIGNED_TO_ENGINEER,
				ClusterID:  "test-cluster",
				Tags:       map[string]string{"ticket": "OPS-12345", "resolved": "false", "status": "OPEN", "reason": "needs investigation"},
			},
			// Breakfix exit (but ticket remains open)
			{
				CreatedAt:  baseTime.Add(2 * time.Hour),
				OccurredAt: baseTime.Add(2 * time.Hour),
				Hostname:   "node-001",
				WorkflowID: "workflow-001",
				EventType:  EXITED_BREAKFIX,
				ClusterID:  "test-cluster",
			},
		})
		if err != nil {
			t.Fatalf("failed to insert test data: %v", err)
		}

		// Get the actual breakfix ID that was assigned
		_, allRecords, err := mod.Query(ctx, QueryConditions{})
		if err != nil {
			t.Fatalf("failed to query all records: %v", err)
		}
		if len(allRecords) == 0 {
			t.Fatalf("no records found after insert")
		}
		actualBreakfixID := allRecords[0].BreakfixID // All records should have the same breakfix ID

		// Verify the integrity issue exists before fixing
		issues, err := mod.CheckIntegrity(ctx, "test-cluster", time.Time{}, time.Time{})
		if err != nil {
			t.Fatalf("failed to check integrity: %v", err)
		}

		exitedBreakfixIssues := 0
		for _, issue := range issues {
			if issue.Type == "exited_breakfix_with_open_ticket" {
				exitedBreakfixIssues++
			}
		}
		if exitedBreakfixIssues != 1 {
			t.Fatalf("expected 1 exited_breakfix_with_open_ticket issue, got %d", exitedBreakfixIssues)
		}

		// Count records before fix
		_, recordsBefore, err := mod.Query(ctx, QueryConditions{
			BreakfixID: actualBreakfixID,
			EventTypes: []string{ASSIGNED_TO_ENGINEER},
		})
		if err != nil {
			t.Fatalf("failed to query records before fix: %v", err)
		}

		if len(recordsBefore) == 0 {
			t.Fatalf("No ASSIGNED_TO_ENGINEER records found with BreakfixID=%d", actualBreakfixID)
		}

		// Apply the fix - this should close the open ticket 5 minutes after it was opened
		// (baseTime + 1 hour + 5 minutes = baseTime + 65 minutes)
		expectedCloseTime := baseTime.Add(1*time.Hour + 5*time.Minute)

		// Call the fix through CloseTicket directly to test the functionality
		// We'll get the record ID of the open ticket assignment
		openTicketRecord := recordsBefore[0]
		err = mod.CloseTicket(ctx, openTicketRecord.ID, expectedCloseTime, "Postmortem cleanup")
		if err != nil {
			t.Fatalf("failed to close ticket: %v", err)
		}

		// Verify the ticket was closed by checking for a new close record
		_, recordsAfter, err := mod.Query(ctx, QueryConditions{
			BreakfixID: actualBreakfixID,
			EventTypes: []string{ASSIGNED_TO_ENGINEER},
			SortBy:     "occurred_at",
			SortOrder:  "ASC",
		})
		if err != nil {
			t.Fatalf("failed to query records after fix: %v", err)
		}

		if len(recordsAfter) != 2 {
			t.Fatalf("expected 2 ASSIGNED_TO_ENGINEER records after fix (open + close), got %d", len(recordsAfter))
		}

		// Check the close record
		closeRecord := recordsAfter[1] // Second record should be the close
		if closeRecord.Tags["resolved"] != "true" {
			t.Errorf("expected close record to have resolved=true, got %s", closeRecord.Tags["resolved"])
		}
		if closeRecord.Tags["status"] != "CLOSED" {
			t.Errorf("expected close record to have status=CLOSED, got %s", closeRecord.Tags["status"])
		}
		if closeRecord.Tags["reason"] != "Postmortem cleanup" {
			t.Errorf("expected close record to have reason='Postmortem cleanup', got %s", closeRecord.Tags["reason"])
		}
		if !closeRecord.OccurredAt.Equal(expectedCloseTime) {
			t.Errorf("expected close record to occur at %v, got %v", expectedCloseTime, closeRecord.OccurredAt)
		}

		// Verify the integrity issue is now resolved
		issuesAfter, err := mod.CheckIntegrity(ctx, "test-cluster", time.Time{}, time.Time{})
		if err != nil {
			t.Fatalf("failed to check integrity after fix: %v", err)
		}

		exitedBreakfixIssuesAfter := 0
		for _, issue := range issuesAfter {
			if issue.Type == "exited_breakfix_with_open_ticket" {
				exitedBreakfixIssuesAfter++
			}
		}
		if exitedBreakfixIssuesAfter != 0 {
			t.Fatalf("expected 0 exited_breakfix_with_open_ticket issues after fix, got %d", exitedBreakfixIssuesAfter)
		}
	})

	t.Run("SkipTicketsAfterExit", func(t *testing.T) {
		baseTime := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)

		testCases := []struct {
			name               string
			setupData          []*NodeHistory
			expectedFixedCount int
			expectedSkipped    int
		}{
			{
				name: "skip_tickets_opened_after_breakfix_exit",
				setupData: []*NodeHistory{
					// Breakfix entry
					{
						OccurredAt: baseTime,
						Hostname:   "node-001",
						WorkflowID: "workflow-001",
						EventType:  ENTERED_BREAKFIX,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"reason": "initial_state"},
					},
					// Breakfix exit at T+2h
					{
						OccurredAt: baseTime.Add(2 * time.Hour),
						Hostname:   "node-001",
						WorkflowID: "workflow-001",
						EventType:  EXITED_BREAKFIX,
						ClusterID:  "test-cluster",
					},
					// Ticket opened AFTER breakfix exit at T+3h (should be skipped)
					{
						OccurredAt: baseTime.Add(3 * time.Hour),
						Hostname:   "node-001",
						WorkflowID: "workflow-001",
						EventType:  ASSIGNED_TO_ENGINEER,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"ticket": "OPS-AFTER-EXIT", "resolved": "false", "status": "OPEN", "reason": "manual_investigation"},
					},
				},
				expectedFixedCount: 0, // Should skip the ticket, not fix it
				expectedSkipped:    1,
			},
			{
				name: "mixed_scenario_some_before_some_after_exit",
				setupData: []*NodeHistory{
					// Breakfix entry
					{
						OccurredAt: baseTime,
						Hostname:   "node-mixed",
						WorkflowID: "workflow-mixed",
						EventType:  ENTERED_BREAKFIX,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"reason": "initial_state"},
					},
					// Ticket opened BEFORE breakfix exit at T+1h (should be fixed)
					{
						OccurredAt: baseTime.Add(1 * time.Hour),
						Hostname:   "node-mixed",
						WorkflowID: "workflow-mixed",
						EventType:  ASSIGNED_TO_ENGINEER,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"ticket": "OPS-BEFORE-EXIT", "resolved": "false", "status": "OPEN", "reason": "before_exit"},
					},
					// Breakfix exit at T+2h
					{
						OccurredAt: baseTime.Add(2 * time.Hour),
						Hostname:   "node-mixed",
						WorkflowID: "workflow-mixed",
						EventType:  EXITED_BREAKFIX,
						ClusterID:  "test-cluster",
					},
					// Ticket opened AFTER breakfix exit at T+3h (should be skipped)
					{
						OccurredAt: baseTime.Add(3 * time.Hour),
						Hostname:   "node-mixed",
						WorkflowID: "workflow-mixed",
						EventType:  ASSIGNED_TO_OPERATOR,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"ticket": "OPS-AFTER-EXIT", "resolved": "false", "status": "OPEN", "reason": "manual_follow_up"},
					},
				},
				expectedFixedCount: 1, // Should fix the ticket opened before exit
				expectedSkipped:    1, // Should skip the ticket opened after exit
			},
			{
				name: "normal_case_tickets_before_exit",
				setupData: []*NodeHistory{
					// Breakfix entry
					{
						OccurredAt: baseTime,
						Hostname:   "node-normal",
						WorkflowID: "workflow-normal",
						EventType:  ENTERED_BREAKFIX,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"reason": "initial_state"},
					},
					// Ticket opened BEFORE breakfix exit at T+1h (should be fixed)
					{
						OccurredAt: baseTime.Add(1 * time.Hour),
						Hostname:   "node-normal",
						WorkflowID: "workflow-normal",
						EventType:  ASSIGNED_TO_ENGINEER,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"ticket": "OPS-NORMAL", "resolved": "false", "status": "OPEN", "reason": "investigation"},
					},
					// Another ticket opened BEFORE breakfix exit at T+1.5h (should be fixed)
					{
						OccurredAt: baseTime.Add(1*time.Hour + 30*time.Minute),
						Hostname:   "node-normal",
						WorkflowID: "workflow-normal",
						EventType:  ASSIGNED_TO_PROVIDER,
						ClusterID:  "test-cluster",
						Tags:       map[string]string{"ticket": "PROV-NORMAL", "resolved": "false", "status": "OPEN", "reason": "hardware_check"},
					},
					// Breakfix exit at T+2h
					{
						OccurredAt: baseTime.Add(2 * time.Hour),
						Hostname:   "node-normal",
						WorkflowID: "workflow-normal",
						EventType:  EXITED_BREAKFIX,
						ClusterID:  "test-cluster",
					},
				},
				expectedFixedCount: 2, // Should fix both tickets opened before exit
				expectedSkipped:    0,
			},
		}

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				// Clean up database before each test
				_, err := mod.pool.Exec(ctx, "DELETE FROM node_history WHERE 1=1")
				if err != nil {
					t.Fatalf("failed to clean up database: %v", err)
				}

				// Insert test data
				if len(tc.setupData) > 0 {
					err = mod.BatchInsert(ctx, tc.setupData)
					if err != nil {
						t.Fatalf("failed to insert test data: %v", err)
					}
				}

				// Verify initial integrity issues exist
				issuesBefore, err := mod.CheckIntegrity(ctx, "test-cluster", time.Time{}, time.Time{})
				if err != nil {
					t.Fatalf("failed to check initial integrity: %v", err)
				}

				exitedBreakfixIssues := 0
				for _, issue := range issuesBefore {
					if issue.Type == "exited_breakfix_with_open_ticket" {
						exitedBreakfixIssues++
					}
				}

				expectedTotalIssues := tc.expectedFixedCount + tc.expectedSkipped
				if exitedBreakfixIssues != expectedTotalIssues {
					t.Fatalf("expected %d initial exited_breakfix_with_open_ticket issues, got %d", expectedTotalIssues, exitedBreakfixIssues)
				}

				// Create Temporal workflow test environment
				testSuite := &testsuite.WorkflowTestSuite{}
				env := testSuite.NewTestWorkflowEnvironment()

				// Register the required activities
				env.RegisterActivityWithOptions(mod.activityCheckIntegrity, activity.RegisterOptions{
					Name: "history/check_integrity",
				})
				env.RegisterActivityWithOptions(mod.activityCloseTicket, activity.RegisterOptions{
					Name: "history/close_ticket",
				})

				// Execute the function in a workflow context
				var fixedCount int
				var funcErr error

				env.ExecuteWorkflow(func(ctx workflow.Context) error {
					fixedCount, funcErr = mod.fixExitedBreakfixOpenTickets(ctx, "test-cluster", time.Time{}, time.Time{})
					return funcErr
				})

				// Get workflow result
				err = env.GetWorkflowError()
				if err != nil {
					t.Fatalf("unexpected workflow error: %v", err)
				}

				if funcErr != nil {
					t.Fatalf("unexpected function error: %v", funcErr)
				}

				// Verify fixed count
				if fixedCount != tc.expectedFixedCount {
					t.Errorf("expected fixed count %d, got %d", tc.expectedFixedCount, fixedCount)
				}

				// Verify that the correct number of issues remain (skipped ones)
				issuesAfter, err := mod.CheckIntegrity(ctx, "test-cluster", time.Time{}, time.Time{})
				if err != nil {
					t.Fatalf("failed to check integrity after fix: %v", err)
				}

				remainingExitedBreakfixIssues := 0
				for _, issue := range issuesAfter {
					if issue.Type == "exited_breakfix_with_open_ticket" {
						remainingExitedBreakfixIssues++
					}
				}

				if remainingExitedBreakfixIssues != tc.expectedSkipped {
					t.Errorf("expected %d remaining exited_breakfix_with_open_ticket issues (skipped), got %d", tc.expectedSkipped, remainingExitedBreakfixIssues)
				}

				// Verify that close records were created for fixed tickets
				if tc.expectedFixedCount > 0 {
					_, allRecords, err := mod.Query(ctx, QueryConditions{
						ClusterID: "test-cluster",
					})
					if err != nil {
						t.Fatalf("failed to query records after fix: %v", err)
					}

					closedTicketCount := 0
					for _, record := range allRecords {
						if record.Tags["resolved"] == "true" && record.Tags["reason"] == "Integrity auto fix" {
							closedTicketCount++
						}
					}

					if closedTicketCount != tc.expectedFixedCount {
						t.Errorf("expected %d close ticket records, got %d", tc.expectedFixedCount, closedTicketCount)
					}
				}

				// Verify that skipped tickets still exist in open state
				if tc.expectedSkipped > 0 {
					_, allRecords, err := mod.Query(ctx, QueryConditions{
						ClusterID: "test-cluster",
					})
					if err != nil {
						t.Fatalf("failed to query records after fix: %v", err)
					}

					// Count tickets that should have been skipped (opened after exit time)
					skippedTicketCount := 0
					for _, record := range allRecords {
						if record.Tags["resolved"] == "false" && record.Tags["ticket"] != "" {
							// Find the exit time for this breakfix
							exitTime := time.Time{}
							for _, r := range allRecords {
								if r.BreakfixID == record.BreakfixID && r.EventType == EXITED_BREAKFIX {
									exitTime = r.OccurredAt
									break
								}
							}

							// Check if ticket was opened after exit
							if !exitTime.IsZero() && record.OccurredAt.After(exitTime) {
								skippedTicketCount++
							}
						}
					}

					if skippedTicketCount != tc.expectedSkipped {
						t.Errorf("expected %d skipped tickets to remain open, got %d", tc.expectedSkipped, skippedTicketCount)
					}
				}
			})
		}
	})
}
