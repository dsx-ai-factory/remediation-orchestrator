// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package replserver

import (
	"context"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/mockstore"
)

func TestInsertREPLSession(t *testing.T) {
	tests := []struct {
		name    string
		args    insertREPLSessionArgs
		wantErr bool
	}{
		{
			name: "successful insert with all fields",
			args: insertREPLSessionArgs{
				WorkflowID:   "repl_test-workflow-id",
				RunID:        "test-run-id",
				UserID:       "test-user",
				ClusterID:    "test-cluster",
				DatacenterID: "test-dc",
				SessionName:  "test-name",
				StartedAt:    time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC),
			},
			wantErr: false,
		},
		{
			name: "successful insert with empty optional fields",
			args: insertREPLSessionArgs{
				WorkflowID: "repl_workflow-2",
				RunID:      "run-2",
				UserID:     "user-2",
				StartedAt:  time.Now(),
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ms := mockstore.NewMockStore(mockstore.MockStoreData{})
			ra := &replActivities{store: ms}

			result, err := ra.insertREPLSession(context.Background(), tt.args)

			if tt.wantErr {
				if err == nil {
					t.Error("expected error, got nil")
				}
				return
			}

			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}

			if result == nil {
				t.Error("expected non-nil result")
				return
			}

			if result.SessionID == 0 {
				t.Error("expected non-zero SessionID")
			}

			// Verify the REPL session was stored correctly
			session, err := ms.GetREPLSession(context.Background(), tt.args.WorkflowID, tt.args.RunID)
			if err != nil {
				t.Fatalf("failed to get REPL session: %v", err)
			}

			if session.UserID != tt.args.UserID {
				t.Errorf("expected UserID = %q, got %q", tt.args.UserID, session.UserID)
			}

			if session.ClusterID != tt.args.ClusterID {
				t.Errorf("expected ClusterID = %q, got %q", tt.args.ClusterID, session.ClusterID)
			}

			if session.DatacenterID != tt.args.DatacenterID {
				t.Errorf("expected DatacenterID = %q, got %q", tt.args.DatacenterID, session.DatacenterID)
			}

			gotName := ""
			if session.SessionName != nil {
				gotName = *session.SessionName
			}
			if gotName != tt.args.SessionName {
				t.Errorf("expected SessionName = %q, got %q", tt.args.SessionName, gotName)
			}

			if session.Status != SessionStatusRunning {
				t.Errorf("expected Status = %q, got %q", SessionStatusRunning, session.Status)
			}
		})
	}
}

func TestUpdateREPLSessionStatus(t *testing.T) {
	now := time.Now()

	tests := []struct {
		name           string
		args           updateREPLSessionStatusArgs
		wantErr        bool
		expectedStatus string
	}{
		{
			name: "update to COMPLETED",
			args: updateREPLSessionStatusArgs{
				WorkflowID:  "repl_workflow-1",
				RunID:       "run-1",
				Status:      SessionStatusCompleted,
				CompletedAt: &now,
			},
			wantErr:        false,
			expectedStatus: SessionStatusCompleted,
		},
		{
			name: "update to TIMED_OUT",
			args: updateREPLSessionStatusArgs{
				WorkflowID:  "repl_workflow-2",
				RunID:       "run-2",
				Status:      SessionStatusTimedOut,
				CompletedAt: &now,
			},
			wantErr:        false,
			expectedStatus: SessionStatusTimedOut,
		},
		{
			name: "update to FAILED",
			args: updateREPLSessionStatusArgs{
				WorkflowID:  "repl_workflow-3",
				RunID:       "run-3",
				Status:      SessionStatusFailed,
				CompletedAt: &now,
			},
			wantErr:        false,
			expectedStatus: SessionStatusFailed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ms := mockstore.NewMockStore(mockstore.MockStoreData{})
			ra := &replActivities{store: ms}

			// First, insert a REPL session so we can update it
			_, err := ra.insertREPLSession(context.Background(), insertREPLSessionArgs{
				WorkflowID: tt.args.WorkflowID,
				RunID:      tt.args.RunID,
				UserID:     "test-user",
				StartedAt:  time.Now(),
			})
			if err != nil {
				t.Fatalf("failed to insert session: %v", err)
			}

			// Now update the status
			result, err := ra.updateREPLSessionStatus(context.Background(), tt.args)

			if tt.wantErr {
				if err == nil {
					t.Error("expected error, got nil")
				}
				return
			}

			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}

			if result == nil {
				t.Error("expected non-nil result")
				return
			}

			// Verify the REPL session was updated correctly
			session, err := ms.GetREPLSession(context.Background(), tt.args.WorkflowID, tt.args.RunID)
			if err != nil {
				t.Fatalf("failed to get REPL session: %v", err)
			}

			if session.Status != tt.expectedStatus {
				t.Errorf("expected Status = %q, got %q", tt.expectedStatus, session.Status)
			}

			if session.CompletedAt == nil {
				t.Error("expected CompletedAt to be set")
			}
		})
	}
}

func TestUpdateREPLSessionStatus_NonExistentRun(t *testing.T) {
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})
	ra := &replActivities{store: ms}

	now := time.Now()
	_, err := ra.updateREPLSessionStatus(context.Background(), updateREPLSessionStatusArgs{
		WorkflowID:  "non-existent",
		RunID:       "non-existent",
		Status:      SessionStatusCompleted,
		CompletedAt: &now,
	})

	if err == nil {
		t.Error("expected error for non-existent run, got nil")
	}
}
