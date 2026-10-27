// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tracker

import (
	"strings"
	"testing"
	"time"
)

func TestNewPhase(t *testing.T) {
	mockNow := func() time.Time {
		return time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	}

	groups := []*NodeGroup{
		{ID: "g1", Nodes: []string{"n1", "n2"}},
		{ID: "g2", Nodes: []string{"n3", "n4"}},
	}

	phase := NewPhase(mockNow, 1, groups)

	if phase.Number != 1 {
		t.Errorf("expected phase number 1, got %d", phase.Number)
	}

	if len(phase.Groups) != 2 {
		t.Errorf("expected 2 groups, got %d", len(phase.Groups))
	}

	if len(phase.GroupFailures) != 0 {
		t.Errorf("expected empty GroupFailures map")
	}

	if len(phase.NodeResults) != 0 {
		t.Errorf("expected empty NodeResults map")
	}
}

func TestPhase_PassGroup(t *testing.T) {
	mockNow := func() time.Time {
		return time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	}

	groups := []*NodeGroup{
		{ID: "g1", Nodes: []string{"n1", "n2"}, Status: GroupStatusPending},
		{ID: "g2", Nodes: []string{"n3", "n4"}, Status: GroupStatusPending},
	}

	phase := NewPhase(mockNow, 1, groups)

	tests := []struct {
		name        string
		groupID     string
		nodeResults map[string]NodeResult
		wantErr     bool
		errContains string
	}{
		{
			name:        "successful pass with no node issues",
			groupID:     "g1",
			nodeResults: map[string]NodeResult{},
			wantErr:     false,
		},
		{
			name:    "successful pass with node issues",
			groupID: "g1",
			nodeResults: map[string]NodeResult{
				"n1": {Passed: false, PermanentFailureReason: "node died", Error: "node died"},
			},
			wantErr: false,
		},
		{
			name:        "group not found",
			groupID:     "g999",
			nodeResults: map[string]NodeResult{},
			wantErr:     true,
			errContains: "not found",
		},
		{
			name:    "node not in group",
			groupID: "g1",
			nodeResults: map[string]NodeResult{
				"n999": {Passed: false},
			},
			wantErr:     true,
			errContains: "not in group",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := phase.PassGroup(tt.groupID, tt.nodeResults)
			if (err != nil) != tt.wantErr {
				t.Errorf("PassGroup() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && tt.errContains != "" {
				if !strings.Contains(err.Error(), tt.errContains) {
					t.Errorf("error %q doesn't contain %q", err.Error(), tt.errContains)
				}
			}

			if !tt.wantErr {
				// Verify group status was updated
				group, _ := phase.GetGroupByID(tt.groupID)
				if group.Status != GroupStatusPassed {
					t.Errorf("expected group status to be passed, got %v", group.Status)
				}

				// Verify group is not in failures map
				if _, exists := phase.GroupFailures[tt.groupID]; exists {
					t.Errorf("passed group should not be in failures map")
				}

				// Verify node results were recorded
				for nodeID, result := range tt.nodeResults {
					if recorded, exists := phase.NodeResults[nodeID]; !exists {
						t.Errorf("node result for %s not recorded", nodeID)
					} else if recorded != result {
						t.Errorf("node result mismatch for %s", nodeID)
					}
				}
			}
		})
	}
}

func TestPhase_FailGroup(t *testing.T) {
	mockNow := func() time.Time {
		return time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	}

	groups := []*NodeGroup{
		{ID: "g1", Nodes: []string{"n1", "n2"}, Status: GroupStatusPending},
		{ID: "g2", Nodes: []string{"n3", "n4"}, Status: GroupStatusPending},
	}

	phase := NewPhase(mockNow, 1, groups)

	tests := []struct {
		name          string
		groupID       string
		workflowError string
		nodeResults   map[string]NodeResult
		wantErr       bool
		errContains   string
	}{
		{
			name:          "successful failure recording",
			groupID:       "g1",
			workflowError: "validation failed",
			nodeResults:   map[string]NodeResult{},
			wantErr:       false,
		},
		{
			name:          "failure with node issues",
			groupID:       "g2",
			workflowError: "network error",
			nodeResults: map[string]NodeResult{
				"n3": {Passed: false, PermanentFailureReason: "node unreachable", Error: "node unreachable"},
			},
			wantErr: false,
		},
		{
			name:          "group not found",
			groupID:       "g999",
			workflowError: "error",
			nodeResults:   map[string]NodeResult{},
			wantErr:       true,
			errContains:   "not found",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := phase.FailGroup(tt.groupID, tt.workflowError, tt.nodeResults)
			if (err != nil) != tt.wantErr {
				t.Errorf("FailGroup() error = %v, wantErr %v", err, tt.wantErr)
			}

			if !tt.wantErr {
				// Verify group status
				group, _ := phase.GetGroupByID(tt.groupID)
				if group.Status != GroupStatusFailed {
					t.Errorf("expected group status to be failed, got %v", group.Status)
				}
				if group.Error != tt.workflowError {
					t.Errorf("expected error %q, got %q", tt.workflowError, group.Error)
				}

				// Verify failure was recorded
				if failure, exists := phase.GroupFailures[tt.groupID]; !exists {
					t.Errorf("group failure not recorded")
				} else if failure != tt.workflowError {
					t.Errorf("recorded failure mismatch")
				}
			}
		})
	}
}

func TestPhase_SetGroupRunning(t *testing.T) {
	mockNow := func() time.Time {
		return time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	}

	phase := NewPhase(mockNow, 1, []*NodeGroup{
		{ID: "g1", Status: GroupStatusPending},
		{ID: "g2", Status: GroupStatusRunning},
		{ID: "g3", Status: GroupStatusPassed},
	})

	tests := []struct {
		name        string
		groupID     string
		wantErr     bool
		errContains string
	}{
		{
			name:    "set pending group to running",
			groupID: "g1",
			wantErr: false,
		},
		{
			name:        "group already running",
			groupID:     "g2",
			wantErr:     true,
			errContains: "not in pending state",
		},
		{
			name:        "group already passed",
			groupID:     "g3",
			wantErr:     true,
			errContains: "not in pending state",
		},
		{
			name:        "group not found",
			groupID:     "g999",
			wantErr:     true,
			errContains: "not found",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := phase.SetGroupRunning(tt.groupID)
			if (err != nil) != tt.wantErr {
				t.Errorf("SetGroupRunning() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && tt.errContains != "" {
				if !strings.Contains(err.Error(), tt.errContains) {
					t.Errorf("error %q doesn't contain %q", err.Error(), tt.errContains)
				}
			}

			if !tt.wantErr {
				group, _ := phase.GetGroupByID(tt.groupID)
				if group.Status != GroupStatusRunning {
					t.Errorf("expected group status to be running, got %v", group.Status)
				}
			}
		})
	}
}

func TestPhase_GetPendingGroups(t *testing.T) {
	mockNow := func() time.Time {
		return time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	}

	phase := NewPhase(mockNow, 1, []*NodeGroup{
		{ID: "g1", Status: GroupStatusPending},
		{ID: "g2", Status: GroupStatusRunning},
		{ID: "g3", Status: GroupStatusPending},
		{ID: "g4", Status: GroupStatusPassed},
	})

	pending := phase.GetPendingGroups()
	if len(pending) != 2 {
		t.Errorf("expected 2 pending groups, got %d", len(pending))
	}

	pendingIDs := make(map[string]bool)
	for _, g := range pending {
		pendingIDs[g.ID] = true
	}

	if !pendingIDs["g1"] || !pendingIDs["g3"] {
		t.Errorf("unexpected pending groups: %v", pendingIDs)
	}
}

func TestPhase_GetRunningGroups(t *testing.T) {
	mockNow := func() time.Time {
		return time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	}

	phase := NewPhase(mockNow, 1, []*NodeGroup{
		{ID: "g1", Status: GroupStatusPending},
		{ID: "g2", Status: GroupStatusRunning},
		{ID: "g3", Status: GroupStatusRunning},
		{ID: "g4", Status: GroupStatusFailed},
	})

	running := phase.GetRunningGroups()
	if len(running) != 2 {
		t.Errorf("expected 2 running groups, got %d", len(running))
	}
}

func TestPhase_IsComplete(t *testing.T) {
	mockNow := func() time.Time {
		return time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	}

	tests := []struct {
		name     string
		groups   []*NodeGroup
		complete bool
	}{
		{
			name: "all complete",
			groups: []*NodeGroup{
				{ID: "g1", Status: GroupStatusPassed},
				{ID: "g2", Status: GroupStatusFailed},
			},
			complete: true,
		},
		{
			name: "has pending",
			groups: []*NodeGroup{
				{ID: "g1", Status: GroupStatusPassed},
				{ID: "g2", Status: GroupStatusPending},
			},
			complete: false,
		},
		{
			name: "has running",
			groups: []*NodeGroup{
				{ID: "g1", Status: GroupStatusPassed},
				{ID: "g2", Status: GroupStatusRunning},
			},
			complete: false,
		},
		{
			name:     "empty phase",
			groups:   []*NodeGroup{},
			complete: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			phase := NewPhase(mockNow, 1, tt.groups)
			if got := phase.IsComplete(); got != tt.complete {
				t.Errorf("IsComplete() = %v, want %v", got, tt.complete)
			}
		})
	}
}

// TestPhase_FailAllGroups_OnPhaseError covers the orchestrator pattern of failing every
// group in a phase when the phase child workflow returns an error (e.g. a starlark
// validation error before tests run).
func TestPhase_FailAllGroups_OnPhaseError(t *testing.T) {
	mockNow := func() time.Time {
		return time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	}

	tests := []struct {
		name       string
		groups     []*NodeGroup
		phaseError string
	}{
		{
			name: "single group",
			groups: []*NodeGroup{
				{ID: "g1", Nodes: []string{"n1"}, Status: GroupStatusPending},
			},
			phaseError: "validation failed: starlark runtime error",
		},
		{
			name: "multiple groups all pending",
			groups: []*NodeGroup{
				{ID: "g1", Nodes: []string{"n1", "n2"}, Status: GroupStatusPending},
				{ID: "g2", Nodes: []string{"n3", "n4"}, Status: GroupStatusPending},
				{ID: "g3", Nodes: []string{"n5"}, Status: GroupStatusPending},
			},
			phaseError: "validation failed: error in runbooks.cluster_config: unknown kwarg",
		},
		{
			// FailGroup has no status guard — it succeeds on Running groups too,
			// which matters if PhaseRunnerWorkflow fails mid-execution after some
			// groups have transitioned to Running inside its own tracker.
			name: "group already running",
			groups: []*NodeGroup{
				{ID: "g1", Nodes: []string{"n1"}, Status: GroupStatusRunning},
			},
			phaseError: "phase failed: worker restarted mid-execution",
		},
		{
			// Cancellation path uses ctx.Err().Error() as the error message —
			// same FailGroup loop as the failure path.
			name: "cancellation message",
			groups: []*NodeGroup{
				{ID: "g1", Nodes: []string{"n1"}, Status: GroupStatusPending},
				{ID: "g2", Nodes: []string{"n2"}, Status: GroupStatusPending},
			},
			phaseError: "workflow execution canceled",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			phase := NewPhase(mockNow, 1, tt.groups)

			for _, group := range phase.Groups {
				if err := phase.FailGroup(group.ID, tt.phaseError, nil); err != nil {
					t.Fatalf("FailGroup(%q) unexpected error: %v", group.ID, err)
				}
			}

			for _, group := range phase.Groups {
				g, err := phase.GetGroupByID(group.ID)
				if err != nil {
					t.Fatalf("GetGroupByID(%q): %v", group.ID, err)
				}
				if g.Status != GroupStatusFailed {
					t.Errorf("group %q: status = %v, want Failed", group.ID, g.Status)
				}
				if g.Error != tt.phaseError {
					t.Errorf("group %q: error = %q, want %q", group.ID, g.Error, tt.phaseError)
				}
				if recorded, ok := phase.GroupFailures[group.ID]; !ok {
					t.Errorf("group %q not in GroupFailures", group.ID)
				} else if recorded != tt.phaseError {
					t.Errorf("group %q: GroupFailures[id] = %q, want %q", group.ID, recorded, tt.phaseError)
				}
			}

			if !phase.IsComplete() {
				t.Errorf("phase should be complete after all groups failed")
			}
		})
	}
}
