// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func intPtr(i int) *int {
	return &i
}

func stringPtr(s string) *string {
	return &s
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > len(substr) && (s[:len(substr)] == substr || contains(s[1:], substr)))
}

func TestDetermineEntityType(t *testing.T) {
	tests := []struct {
		name        string
		phaseNumber *int
		groupID     *string
		want        EntityType
		wantErr     bool
		errContains string
	}{
		{
			name:        "orchestration entity",
			phaseNumber: nil,
			groupID:     nil,
			want:        EntityTypeOrchestration,
			wantErr:     false,
		},
		{
			name:        "phase entity",
			phaseNumber: intPtr(1),
			groupID:     nil,
			want:        EntityTypePhase,
			wantErr:     false,
		},
		{
			name:        "group entity",
			phaseNumber: intPtr(2),
			groupID:     stringPtr("group-1"),
			want:        EntityTypeGroup,
			wantErr:     false,
		},
		{
			name:        "invalid - only group ID",
			phaseNumber: nil,
			groupID:     stringPtr("group-1"),
			wantErr:     true,
			errContains: "group_id is set but phase_number is not",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := determineEntityType(tt.phaseNumber, tt.groupID)
			if (err != nil) != tt.wantErr {
				t.Errorf("DetermineEntityType() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if tt.wantErr && err != nil && tt.errContains != "" {
				if !strings.Contains(err.Error(), tt.errContains) {
					t.Errorf("DetermineEntityType() error = %v, should contain %v", err, tt.errContains)
				}
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("DetermineEntityType() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEntityTypeDetermineAndValidate(t *testing.T) {
	// Test that DetermineEntityType now includes validation
	tests := []struct {
		name          string
		phaseNumber   *int
		groupID       *string
		shouldBeValid bool
	}{
		{
			name:          "orchestration",
			phaseNumber:   nil,
			groupID:       nil,
			shouldBeValid: true,
		},
		{
			name:          "phase",
			phaseNumber:   intPtr(1),
			groupID:       nil,
			shouldBeValid: true,
		},
		{
			name:          "group",
			phaseNumber:   intPtr(1),
			groupID:       stringPtr("group-1"),
			shouldBeValid: true,
		},
		{
			name:          "invalid - only group ID",
			phaseNumber:   nil,
			groupID:       stringPtr("group-1"),
			shouldBeValid: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entityType, err := determineEntityType(tt.phaseNumber, tt.groupID)

			if tt.shouldBeValid && err != nil {
				t.Errorf("Expected valid combination, but got error: %v", err)
			}
			if !tt.shouldBeValid && err == nil {
				t.Errorf("Expected invalid combination, but validation passed with entity type: %v", entityType)
			}
		})
	}
}

func TestHistoryData(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)

	t.Run("TestInsert", func(t *testing.T) {
		_, err := db.Exec(t.Context(), "DELETE FROM screentest_history")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		tests := []struct {
			name        string
			record      *ScreenTestHistory
			wantErr     bool
			errContains string
		}{
			{
				name: "valid orchestration",
				record: &ScreenTestHistory{
					OccurredAt:      time.Now(),
					OrchestrationID: 123,

					TestKind:   "test",
					EventType:  EventTypeRunning,
					WorkflowID: "wf-123",
					RunID:      "run-123",
				},
				wantErr: false,
			},
			{
				name: "valid phase",
				record: &ScreenTestHistory{
					OccurredAt:      time.Now(),
					OrchestrationID: 123,
					PhaseNumber:     intPtr(1),

					TestKind:   "test",
					EventType:  EventTypeRunning,
					WorkflowID: "wf-123",
					RunID:      "run-123",
				},
				wantErr: false,
			},
			{
				name: "valid group",
				record: &ScreenTestHistory{
					OccurredAt:      time.Now(),
					OrchestrationID: 123,
					PhaseNumber:     intPtr(1),
					GroupID:         stringPtr("group-1"),
					Hostname:        stringPtr("host-1"),

					TestKind:   "test",
					EventType:  EventTypeRunning,
					WorkflowID: "wf-123",
					RunID:      "run-123",
				},
				wantErr: false,
			},
			{
				name: "invalid - group without phase",
				record: &ScreenTestHistory{
					OccurredAt:      time.Now(),
					OrchestrationID: 123,
					GroupID:         stringPtr("group-1"),

					TestKind:   "test",
					EventType:  EventTypeRunning,
					WorkflowID: "wf-123",
					RunID:      "run-123",
				},
				wantErr:     true,
				errContains: "invalid entity fields",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				err := Insert(context.Background(), db, tt.record)
				if (err != nil) != tt.wantErr {
					t.Errorf("Insert() error = %v, wantErr %v", err, tt.wantErr)
					return
				}
				if err != nil && tt.errContains != "" {
					if !contains(err.Error(), tt.errContains) {
						t.Errorf("Insert() error = %v, should contain %v", err, tt.errContains)
					}
				}

				// If insert succeeded, verify the entity type was set correctly
				if err == nil && tt.record.ID != 0 {
					expectedType, err := determineEntityType(tt.record.PhaseNumber, tt.record.GroupID)
					if err != nil && !tt.wantErr {
						t.Errorf("Failed to determine entity type: %v", err)
					}
					if tt.record.EntityType != expectedType {
						t.Errorf("Insert() set EntityType = %v, want %v", tt.record.EntityType, expectedType)
					}
				}
			})
		}
	})

	t.Run("TestGetRunningOrchestrations", func(t *testing.T) {
		_, err := db.Exec(t.Context(), "DELETE FROM screentest_history")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		ctx := context.Background()

		records := []*ScreenTestHistory{
			{
				OccurredAt:      time.Now().UTC(),
				OrchestrationID: 1,

				TestKind:   "nccl_test",
				EventType:  EventTypeRunning,
				WorkflowID: "workflow-1",
				RunID:      "run-1",
			},
			{
				OccurredAt:      time.Now().UTC().Add(time.Hour),
				OrchestrationID: 1,

				TestKind:   "nccl_test",
				EventType:  EventTypePassed,
				WorkflowID: "workflow-1",
				RunID:      "run-1",
			},
			{
				OccurredAt:      time.Now().UTC(),
				OrchestrationID: 2,

				TestKind:   "dcgm_test",
				EventType:  EventTypeRunning,
				WorkflowID: "workflow-2",
				RunID:      "run-2",
			},
		}

		for _, rec := range records {
			if err = Insert(ctx, db, rec); err != nil {
				t.Fatalf("Failed to insert test data: %v", err)
			}
		}

		running, err := GetRunningOrchestrations(ctx, db)
		if err != nil {
			t.Fatalf("GetRunningOrchestrations failed: %v", err)
		}

		if len(running) != 1 {
			t.Errorf("Expected 1 running orchestration, got %d", len(running))
		}

		if len(running) > 0 && running[0].OrchestrationID != 2 {
			t.Errorf("Expected orchestration ID 2, got %d", running[0].OrchestrationID)
		}
	})

	t.Run("TestCalculateDuration", func(t *testing.T) {
		_, err := db.Exec(t.Context(), "DELETE FROM screentest_history")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		ctx := context.Background()

		startTime := time.Now().UTC()
		endTime := startTime.Add(30 * time.Minute)

		records := []*ScreenTestHistory{
			{
				OccurredAt:      startTime,
				OrchestrationID: 1,

				TestKind:   "nccl_test",
				EventType:  EventTypeRunning,
				WorkflowID: "workflow-1",
				RunID:      "run-1",
			},
			{
				OccurredAt:      endTime,
				OrchestrationID: 1,

				TestKind:   "nccl_test",
				EventType:  EventTypePassed,
				WorkflowID: "workflow-1",
				RunID:      "run-1",
			},
		}

		for _, rec := range records {
			if err = Insert(ctx, db, rec); err != nil {
				t.Fatalf("Failed to insert test data: %v", err)
			}
		}

		duration, err := CalculateDuration(ctx, db, 1, nil, nil)
		if err != nil {
			t.Fatalf("CalculateDuration failed: %v", err)
		}

		expectedDuration := 30 * time.Minute
		if duration != expectedDuration {
			t.Errorf("Expected duration %v, got %v", expectedDuration, duration)
		}
	})
}

func TestIsValidEventType(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"RUNNING", "PASSED", "FAILED", "UNKNOWN", "SKIPPED", "CANCELED"} {
		if !IsValidEventType(v) {
			t.Errorf("IsValidEventType(%q) = false, want true", v)
		}
	}
	// Lowercase and near-misses must be rejected: the SQL filter treats an
	// unrecognised name as "no rows", which a caller cannot tell apart from a
	// node that has no such event.
	for _, v := range []string{"", "passed", "PASSSED", "PASS", "ERROR", "ABORTED"} {
		if IsValidEventType(v) {
			t.Errorf("IsValidEventType(%q) = true, want false", v)
		}
	}
}
