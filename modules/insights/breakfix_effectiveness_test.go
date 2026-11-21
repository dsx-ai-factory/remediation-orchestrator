// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package insights

import (
	"log/slog"
	"sort"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"

	"github.com/neilotoole/slogt"
)

func createTestModule(t *testing.T, logger *slog.Logger) *history.Module {
	t.Helper()
	pool := dbtest.NewMaestroTestDB(t)
	historyModule, err := history.NewModule(&history.ModuleConfig{}, "http://localhost:4444/", pool, worker.NewMockWorker(), logger)
	if err != nil {
		t.Fatalf("failed to create history module: %v", err)
	}
	return historyModule
}

func TestAnalysis_CalculateBreakFixEffectiveness(t *testing.T) {
	ctx := t.Context()
	logger := slogt.New(t)
	historyModule := createTestModule(t, logger)

	// Insert test data
	baseTime := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
	err := historyModule.BatchInsert(ctx, []*history.NodeHistory{
		// node-001 assigned to engineer
		{
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			BreakfixID: 1,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "offline"},
		},
		{
			CreatedAt:  baseTime.Add(1 * time.Minute),
			OccurredAt: baseTime.Add(1 * time.Minute),
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			BreakfixID: 1,
			EventType:  history.DIAGNOSED,
			Tags:       map[string]string{"reason": "disk_failure"},
		},
		{
			CreatedAt:  baseTime.Add(2 * time.Minute),
			OccurredAt: baseTime.Add(2 * time.Minute),
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			BreakfixID: 1,
			EventType:  history.ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"reason": "automation failure", "ticket": "OPS-001", "status": "OPEN", "resolved": "false"},
		},
		// node-002 remediated by automation (remediation time: 19 minutes)
		{
			CreatedAt:  baseTime.Add(10 * time.Minute),
			OccurredAt: baseTime.Add(10 * time.Minute),
			Hostname:   "node-002",
			WorkflowID: "workflow-001",
			BreakfixID: 2,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "not reachable"},
		},
		{
			CreatedAt:  baseTime.Add(15 * time.Minute),
			OccurredAt: baseTime.Add(15 * time.Minute),
			Hostname:   "node-002",
			WorkflowID: "workflow-001",
			BreakfixID: 2,
			EventType:  history.DIAGNOSED,
			Tags:       map[string]string{"reason": "temp_gpu"},
		},
		{
			CreatedAt:  baseTime.Add(29 * time.Minute),
			OccurredAt: baseTime.Add(29 * time.Minute),
			Hostname:   "node-002",
			WorkflowID: "workflow-001",
			BreakfixID: 2,
			EventType:  history.EXITED_BREAKFIX,
		},
		// node-003 in process of validation
		{
			CreatedAt:  baseTime.Add(30 * time.Minute),
			OccurredAt: baseTime.Add(30 * time.Minute),
			Hostname:   "node-003",
			WorkflowID: "workflow-002",
			BreakfixID: 3,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "healthcheck_failed"},
		},
		{
			CreatedAt:  baseTime.Add(31 * time.Minute),
			OccurredAt: baseTime.Add(31 * time.Minute),
			Hostname:   "node-003",
			WorkflowID: "workflow-002",
			BreakfixID: 3,
			EventType:  history.DIAGNOSED,
			Tags:       map[string]string{"reason": "firmware_update_required"},
		},
		{
			CreatedAt:  baseTime.Add(31 * time.Minute),
			OccurredAt: baseTime.Add(31 * time.Minute),
			Hostname:   "node-003",
			WorkflowID: "workflow-002",
			BreakfixID: 3,
			EventType:  history.VALIDATION,
			Tags:       map[string]string{"reason": "validation_in_progress"},
		},
		// node-004 remediated by provider (remediation time: 1 hour 54 minutes 16 seconds)
		{
			CreatedAt:  baseTime.Add(6 * time.Minute),
			OccurredAt: baseTime.Add(6 * time.Minute),
			Hostname:   "node-004",
			WorkflowID: "workflow-004",
			BreakfixID: 4,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "not reachable"},
		},
		{
			CreatedAt:  baseTime.Add(15 * time.Minute),
			OccurredAt: baseTime.Add(15 * time.Minute),
			Hostname:   "node-004",
			WorkflowID: "workflow-004",
			BreakfixID: 4,
			EventType:  history.DIAGNOSED,
		},
		{
			CreatedAt:  baseTime.Add(30 * time.Minute),
			OccurredAt: baseTime.Add(30 * time.Minute),
			Hostname:   "node-004",
			WorkflowID: "workflow-004",
			BreakfixID: 4,
			EventType:  history.ASSIGNED_TO_PROVIDER,
			Tags:       map[string]string{"ticket": "PROV-123", "status": "OPEN", "reason": "hardware failure", "resolved": "false"},
		},
		{
			CreatedAt:  baseTime.Add(time.Hour + 50*time.Minute),
			OccurredAt: baseTime.Add(time.Hour + 50*time.Minute),
			Hostname:   "node-004",
			WorkflowID: "workflow-004",
			BreakfixID: 4,
			EventType:  history.ASSIGNED_TO_PROVIDER,
			Tags:       map[string]string{"ticket": "PROV-123", "status": "CLOSED", "reason": "hardware failure", "resolved": "true"},
		},
		{
			CreatedAt:  baseTime.Add(2*time.Hour + 16*time.Second),
			OccurredAt: baseTime.Add(2*time.Hour + 16*time.Second),
			Hostname:   "node-004",
			WorkflowID: "workflow-004",
			BreakfixID: 4,
			EventType:  history.EXITED_BREAKFIX,
		},
	})
	if err != nil {
		t.Fatalf("failed to insert tesst data: %v", err)
	}

	nextStartTime, effectiveness, err := calculateBreakFixEffectiveness(ctx, baseTime, time.Now(), historyModule, logger)
	if err != nil {
		t.Fatalf("failed to calculate breakfix effectiveness: %v", err)
	}

	if len(effectiveness) != 2 {
		t.Fatalf("expected 2 effectiveness records, got %d", len(effectiveness))
	}

	sort.Slice(effectiveness, func(i, j int) bool {
		return effectiveness[i].Hostname < effectiveness[j].Hostname
	})

	if effectiveness[0].Hostname != "node-002" {
		t.Errorf("expected hostname to be node-002, got %s", effectiveness[0].Hostname)
	}

	if effectiveness[0].RemediationDuration != 19*time.Minute {
		t.Errorf("expected remediation time to be 19 minutes, got %s", effectiveness[0].RemediationDuration)
	}

	if effectiveness[1].Hostname != "node-004" {
		t.Errorf("expected hostname to be node-004, got %s", effectiveness[1].Hostname)
	}

	if effectiveness[1].RemediationDuration != 114*time.Minute+16*time.Second {
		t.Errorf("expected remediation time to be 114 mins (1 hour 54 minutes 16 seconds), got %s", effectiveness[1].RemediationDuration)
	}

	if nextStartTime.IsZero() {
		t.Errorf("expected next start time to be set, got %s", nextStartTime)
	}
}

// TestAnalysis_CalculateBreakFixEffectiveness_TimeAccounting tests the time calculation
// for a real scenario with events 20 minutes apart, including SEEN/UNSEEN and
// different assignee types.
func TestAnalysis_CalculateBreakFixEffectiveness_TimeAccounting(t *testing.T) {
	ctx := t.Context()
	logger := slogt.New(t)
	historyModule := createTestModule(t, logger)

	// Use a base time and space all events 20 minutes apart
	baseTime := time.Date(2025, 8, 1, 0, 0, 0, 0, time.UTC)

	err := historyModule.BatchInsert(ctx, []*history.NodeHistory{
		// Events for node-005 (mirroring original ID 3359 events)
		{
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			Hostname:   "node-005",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 5,
			EventType:  history.ENTERED_BREAKFIX,
			ClusterID:  "testcluster",
		},
		{
			CreatedAt:  baseTime.Add(20 * time.Minute),
			OccurredAt: baseTime.Add(20 * time.Minute),
			Hostname:   "node-005",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 5,
			EventType:  history.ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"ticket": "ENG-001", "reason": "automation failure", "status": "OPEN", "resolved": "false"},
			ClusterID:  "testcluster",
		},
		{
			CreatedAt:  baseTime.Add(40 * time.Minute),
			OccurredAt: baseTime.Add(40 * time.Minute),
			Hostname:   "node-005",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 5,
			EventType:  history.UNSEEN,
			ClusterID:  "testcluster",
		},
		{
			CreatedAt:  baseTime.Add(60 * time.Minute),
			OccurredAt: baseTime.Add(60 * time.Minute),
			Hostname:   "node-005",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 5,
			EventType:  history.SEEN,
			ClusterID:  "testcluster",
		},
		{
			CreatedAt:  baseTime.Add(80 * time.Minute),
			OccurredAt: baseTime.Add(80 * time.Minute),
			Hostname:   "node-005",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 5,
			EventType:  history.ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"ticket": "ENG-002", "reason": "automation failure", "status": "OPEN", "resolved": "false"},
			ClusterID:  "testcluster",
		},
		{
			CreatedAt:  baseTime.Add(100 * time.Minute),
			OccurredAt: baseTime.Add(100 * time.Minute),
			Hostname:   "node-005",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 5,
			EventType:  history.VALIDATION,
			Tags:       map[string]string{"status": "PASS"},
			ClusterID:  "testcluster",
		},
		{
			CreatedAt:  baseTime.Add(110 * time.Minute),
			OccurredAt: baseTime.Add(110 * time.Minute),
			Hostname:   "node-005",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 5,
			EventType:  history.ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"ticket": "ENG-001", "reason": "automation failure", "status": "CLOSED", "resolved": "true"},
			ClusterID:  "testcluster",
		},
		{
			CreatedAt:  baseTime.Add(110 * time.Minute),
			OccurredAt: baseTime.Add(110 * time.Minute),
			Hostname:   "node-005",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 5,
			EventType:  history.ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"ticket": "ENG-002", "reason": "automation failure", "status": "CLOSED", "resolved": "true"},
			ClusterID:  "testcluster",
		},
		{
			CreatedAt:  baseTime.Add(120 * time.Minute),
			OccurredAt: baseTime.Add(120 * time.Minute),
			Hostname:   "node-005",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 5,
			EventType:  history.EXITED_BREAKFIX,
			ClusterID:  "testcluster",
		},

		// Events for node-all-three: A hostname that goes through all 3 assignment types (operator -> engineer -> provider)
		{
			CreatedAt:  baseTime.Add(500 * time.Minute),
			OccurredAt: baseTime.Add(500 * time.Minute),
			Hostname:   "node-all-three",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 7,
			EventType:  history.ENTERED_BREAKFIX,
			ClusterID:  "testcluster",
		},
		{
			CreatedAt:  baseTime.Add(520 * time.Minute),
			OccurredAt: baseTime.Add(520 * time.Minute),
			Hostname:   "node-all-three",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 7,
			EventType:  history.ASSIGNED_TO_OPERATOR,
			Tags:       map[string]string{"ticket": "OP-001", "reason": "Replace hardware", "status": "OPEN", "resolved": "false"},
			ClusterID:  "testcluster",
		},
		{
			CreatedAt:  baseTime.Add(600 * time.Minute),
			OccurredAt: baseTime.Add(600 * time.Minute),
			Hostname:   "node-all-three",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 7,
			EventType:  history.ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"ticket": "ENG-003", "reason": "Nil reference", "status": "OPEN", "resolved": "false"},
			ClusterID:  "testcluster",
		},
		{
			CreatedAt:  baseTime.Add(680 * time.Minute),
			OccurredAt: baseTime.Add(680 * time.Minute),
			Hostname:   "node-all-three",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 7,
			EventType:  history.ASSIGNED_TO_PROVIDER,
			Tags:       map[string]string{"ticket": "PROV-004", "reason": "Faulty motherboard", "status": "OPEN", "resolved": "false"},
			ClusterID:  "testcluster",
		},
		{
			CreatedAt:  baseTime.Add(750 * time.Minute),
			OccurredAt: baseTime.Add(750 * time.Minute),
			Hostname:   "node-all-three",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 7,
			EventType:  history.ASSIGNED_TO_OPERATOR,
			Tags:       map[string]string{"ticket": "OP-001", "reason": "Replace hardware", "status": "CLOSED", "resolved": "true"},
			ClusterID:  "testcluster",
		},
		{
			CreatedAt:  baseTime.Add(750 * time.Minute),
			OccurredAt: baseTime.Add(750 * time.Minute),
			Hostname:   "node-all-three",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 7,
			EventType:  history.ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"ticket": "ENG-003", "reason": "Nil reference", "status": "CLOSED", "resolved": "true"},
			ClusterID:  "testcluster",
		},
		{
			CreatedAt:  baseTime.Add(750 * time.Minute),
			OccurredAt: baseTime.Add(750 * time.Minute),
			Hostname:   "node-all-three",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 7,
			EventType:  history.ASSIGNED_TO_PROVIDER,
			Tags:       map[string]string{"ticket": "PROV-004", "reason": "Faulty motherboard", "status": "CLOSED", "resolved": "true"},
			ClusterID:  "testcluster",
		},
		{
			CreatedAt:  baseTime.Add(760 * time.Minute),
			OccurredAt: baseTime.Add(760 * time.Minute),
			Hostname:   "node-all-three",
			WorkflowID: "workflow-real-scenario",
			BreakfixID: 7,
			EventType:  history.EXITED_BREAKFIX,
			ClusterID:  "testcluster",
		},
	})
	if err != nil {
		t.Fatalf("failed to insert test data: %v", err)
	}

	nextStartTime, effectiveness, err := calculateBreakFixEffectiveness(ctx, baseTime, time.Now(), historyModule, logger)
	if err != nil {
		t.Fatalf("failed to calculate breakfix effectiveness: %v", err)
	}

	// Print all metrics for debugging - do this FIRST before any other processing
	t.Logf("=== BREAKFIX EFFECTIVENESS RESULTS ===")
	t.Logf("Total records: %d", len(effectiveness))
	t.Logf("Next start time: %s", nextStartTime)

	for i, record := range effectiveness {
		t.Logf("--- Record %d ---", i+1)
		t.Logf("  ClusterID: %s", record.ClusterID)
		t.Logf("  Hostname: %s", record.Hostname)
		t.Logf("  Success: %t", record.Success)
		t.Logf("  EnterTime: %s", record.EnterTime)
		t.Logf("  ExitTime: %s", record.ExitTime)
		t.Logf("  RemediationDuration: %s", record.RemediationDuration)
		t.Logf("  AssignedToOperatorCount: %d", record.AssignedToOperatorCount)
		t.Logf("  AssignedToEngineerCount: %d", record.AssignedToEngineerCount)
		t.Logf("  AssignedToProviderCount: %d", record.AssignedToProviderCount)
		t.Logf("  FirstAssignment: %s", record.FirstAssignment)
		t.Logf("  FirstAssignmentTime: %s", record.FirstAssignmentTime)
		t.Logf("  TimeWithOperator: %s", record.TimeWithOperator)
		t.Logf("  TimeWithEngineer: %s", record.TimeWithEngineer)
		t.Logf("  TimeWithProvider: %s", record.TimeWithProvider)
		t.Logf("  TimeWithAutomation: %s", record.TimeWithAutomation)

		// Verify that sum of time with assignees equals remediation duration
		totalTimeWithAssignees := record.TimeWithOperator + record.TimeWithEngineer + record.TimeWithProvider + record.TimeWithAutomation
		if totalTimeWithAssignees != record.RemediationDuration {
			t.Errorf("Record %d: Sum of time with assignees (%s) does not match remediation duration (%s)",
				i+1, totalTimeWithAssignees, record.RemediationDuration)
		} else {
			t.Logf("  ✓ Time sum verification: %s + %s + %s = %s",
				record.TimeWithOperator, record.TimeWithEngineer, record.TimeWithProvider, record.RemediationDuration)
		}

		t.Logf("  ---")
	}

	if len(effectiveness) != 2 {
		t.Fatalf("expected 2 effectiveness records, got %d", len(effectiveness))
	}

	sort.Slice(effectiveness, func(i, j int) bool {
		return effectiveness[i].Hostname < effectiveness[j].Hostname
	})

	// Test node-005 (assigned to engineer)
	if effectiveness[0].Hostname != "node-005" {
		t.Errorf("expected hostname to be node-005, got %s", effectiveness[0].Hostname)
	}

	// Verify engineer time for node-005
	// With resolved events, engineer time is now 90 minutes (1h30m) due to ticket closure logic
	if effectiveness[0].TimeWithEngineer != 90*time.Minute {
		t.Errorf("expected node-005 time with engineer to be 90 minutes, got %s", effectiveness[0].TimeWithEngineer)
	}

	// Test node-all-three (assigned to all 3 types: operator -> engineer -> provider)
	if effectiveness[1].Hostname != "node-all-three" {
		t.Errorf("expected hostname to be node-all-three, got %s", effectiveness[1].Hostname)
	}

	// Verify time breakdown for node-all-three:
	// Based on actual calculation logic output:
	// - 1h20m with operator
	// - 1h20m with engineer
	// - 1h10m with provider (due to resolved events)
	// - 30m with automation
	if effectiveness[1].TimeWithOperator != 80*time.Minute {
		t.Errorf("expected node-all-three time with operator to be 80 minutes, got %s", effectiveness[1].TimeWithOperator)
	}
	if effectiveness[1].TimeWithEngineer != 80*time.Minute {
		t.Errorf("expected node-all-three time with engineer to be 80 minutes, got %s", effectiveness[1].TimeWithEngineer)
	}
	if effectiveness[1].TimeWithProvider != 70*time.Minute {
		t.Errorf("expected node-all-three time with provider to be 70 minutes, got %s", effectiveness[1].TimeWithProvider)
	}
	if effectiveness[1].TimeWithAutomation != 30*time.Minute {
		t.Errorf("expected node-all-three time with automation to be 30 minutes, got %s", effectiveness[1].TimeWithAutomation)
	}
}

// A cycle that exits twice must not be counted again in the window of its second exit.
func TestAnalysis_CalculateBreakFixEffectiveness_RepeatedExit(t *testing.T) {
	ctx := t.Context()
	logger := slogt.New(t)
	historyModule := createTestModule(t, logger)

	baseTime := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
	var events []*history.NodeHistory
	for i, eventType := range []string{history.ENTERED_BREAKFIX, history.EXITED_BREAKFIX, history.EXITED_BREAKFIX} {
		at := baseTime.Add(time.Duration(i) * time.Hour)
		events = append(events, &history.NodeHistory{CreatedAt: at, OccurredAt: at, Hostname: "node-001", WorkflowID: "workflow-001", BreakfixID: 1, EventType: eventType})
	}
	if err := historyModule.BatchInsert(ctx, events); err != nil {
		t.Fatalf("failed to insert test data: %v", err)
	}

	_, records, err := calculateBreakFixEffectiveness(ctx, baseTime.Add(2*time.Hour), time.Now(), historyModule, logger)
	if err != nil {
		t.Fatalf("failed to calculate breakfix effectiveness: %v", err)
	}
	if len(records) != 0 {
		t.Errorf("expected no record in the window of the second exit, got %d", len(records))
	}
}

func Test_convertFailureMessageToCategory(t *testing.T) {
	tests := []struct {
		name     string
		message  string
		expected string
	}{
		{
			name:     "standard validation message with parentheses - extract first word",
			message:  "3/108 checks failed. (sw_sys_mem_free,hw_drv_gpu_compute_apps,hw_drv_gpu_clock_idle)",
			expected: "sw_sys_mem_free",
		},
		{
			name:     "5/108 checks failed with multiple categories - extract first word",
			message:  "5/108 checks failed. (sw_sys_logs_bmc_health,sw_sys_logs_mce_errors,sw_sys_logs_gpu_missing,sw_sys_l",
			expected: "sw_sys_logs_bmc_health",
		},
		{
			name:     "7/108 checks failed with GPU categories - extract first word",
			message:  "7/108 checks failed. (hw_drv_gpu_nvlink_active,hw_drv_gpu_topology,hw_drv_gpu_link_capability,sw_sys",
			expected: "hw_drv_gpu_nvlink_active",
		},
		{
			name:     "2/108 checks failed with NVIDIA XID and NVLink - extract first word",
			message:  "2/108 checks failed. (sw_sys_logs_nvidia_xid,sw_sys_logs_nvlink)",
			expected: "sw_sys_logs_nvidia_xid",
		},
		{
			name:     "1/108 checks failed with NVIDIA XID - extract first word",
			message:  "1/108 checks failed. (sw_sys_logs_nvidia_xid)",
			expected: "sw_sys_logs_nvidia_xid",
		},
		{
			name:     "1/108 checks failed with IB link downed - extract first word",
			message:  "1/108 checks failed. (hw_sys_net_ib_link_downed)",
			expected: "hw_sys_net_ib_link_downed",
		},
		{
			name:     "wfrun message - should return wfrun",
			message:  "wfrun didn't create a results.json, either it didn't run or it crashed",
			expected: "wfrun",
		},
		{
			name:     "NVSSVT message - should return nvssvt",
			message:  "NVSSVT Failure, Test: [nccl] Profile: [oci_hsg_gb200_ps]",
			expected: "nvssvt",
		},
		{
			name:     "4/108 checks failed with IB and GPU categories - extract first word",
			message:  "4/108 checks failed. (hw_sys_net_ib_link_downed,hw_drv_net_ib_status,hw_drv_net_ib_ber,hw_drv_net_ib",
			expected: "hw_sys_net_ib_link_downed",
		},
		{
			name:     "1/103 checks failed (different total) - extract first word",
			message:  "1/103 checks failed. (hw_sys_net_ib_link_downed)",
			expected: "hw_sys_net_ib_link_downed",
		},
		{
			name:     "2/108 checks failed with firmware categories - extract first word",
			message:  "2/108 checks failed. (hw_drv_net_ib_fw_cx7,hw_drv_gpu_fw_vbios)",
			expected: "hw_drv_net_ib_fw_cx7",
		},
		{
			name:     "6/108 checks failed with GPU and system categories - extract first word",
			message:  "6/108 checks failed. (hw_drv_gpu_nvlink_active,hw_drv_gpu_topology,hw_drv_gpu_link_capability,sw_sys",
			expected: "hw_drv_gpu_nvlink_active",
		},
		{
			name:     "8/108 checks failed with multiple categories - extract first word",
			message:  "8/108 checks failed. (hw_sys_net_ib_link_downed,hw_drv_gpu_nvlink_active,hw_drv_gpu_topology,hw_drv_",
			expected: "hw_sys_net_ib_link_downed",
		},
		{
			name:     "3/108 checks failed with filesystem and IB categories - extract first word",
			message:  "3/108 checks failed. (sw_drv_fs_lustre_lnet,hw_drv_net_ib_status,hw_drv_net_ib_rate_cx7)",
			expected: "sw_drv_fs_lustre_lnet",
		},
		{
			name:     "3/108 checks failed with logs and NVLink - extract first word",
			message:  "3/108 checks failed. (sw_sys_logs_nvidia_xid,sw_sys_logs_qspi_timeout,sw_sys_logs_nvlink)",
			expected: "sw_sys_logs_nvidia_xid",
		},
		{
			name:     "11/108 checks failed with multiple categories - extract first word",
			message:  "11/108 checks failed. (hw_sys_net_ib_link_downed,hw_drv_gpu_nvlink_active,hw_drv_gpu_topology,hw_drv",
			expected: "hw_sys_net_ib_link_downed",
		},
		{
			name:     "10/108 checks failed with multiple categories - extract first word",
			message:  "10/108 checks failed. (hw_sys_net_ib_link_downed,hw_drv_gpu_nvlink_active,hw_drv_gpu_topology,hw_drv_",
			expected: "hw_sys_net_ib_link_downed",
		},
		{
			name:     "1/108 checks failed with filesystem - extract first word",
			message:  "1/108 checks failed. (sw_drv_fs_lustre_lnet)",
			expected: "sw_drv_fs_lustre_lnet",
		},
		{
			name:     "10/108 checks failed with GPU and system - extract first word",
			message:  "10/108 checks failed. (hw_drv_gpu_nvlink_active,hw_drv_gpu_topology,hw_drv_gpu_link_capability,sw_sy",
			expected: "hw_drv_gpu_nvlink_active",
		},
		{
			name:     "6/108 checks failed with mixed categories - extract first word",
			message:  "6/108 checks failed. (hw_sys_net_ib_link_downed,sw_sys_logs_nvidia_xid,sw_sys_logs_nvlink,hw_drv_net",
			expected: "hw_sys_net_ib_link_downed",
		},
		{
			name:     "1/108 checks failed with GPU ECC error - extract first word",
			message:  "1/108 checks failed. (hw_drv_gpu_ecc_error)",
			expected: "hw_drv_gpu_ecc_error",
		},
		{
			name:     "1/108 checks failed with system config services - extract first word",
			message:  "1/108 checks failed. (sw_sys_config_services)",
			expected: "sw_sys_config_services",
		},
		{
			name:     "9/108 checks failed with multiple system categories - extract first word",
			message:  "9/108 checks failed. (hw_sys_net_ib_link_downed,sw_sys_logs_bmc_health,sw_sys_logs_mce_errors,sw_sys",
			expected: "hw_sys_net_ib_link_downed",
		},
		{
			name:     "Diags done message",
			message:  "Diags done",
			expected: "Diags done",
		},
		{
			name:     "3/108 checks failed with IB categories - extract first word",
			message:  "3/108 checks failed. (hw_sys_net_ib_link_downed,hw_drv_net_ib_status,hw_drv_net_ib_rate_cx7)",
			expected: "hw_sys_net_ib_link_downed",
		},
		{
			name:     "3/108 checks failed with IB and logs - extract first word",
			message:  "3/108 checks failed. (hw_sys_net_ib_link_downed,sw_sys_logs_nvidia_xid,sw_sys_logs_nvlink)",
			expected: "hw_sys_net_ib_link_downed",
		},
		{
			name:     "message without parentheses - should return first 32 chars",
			message:  "No parentheses in this message",
			expected: "No parentheses in this message",
		},
		{
			name:     "empty message",
			message:  "",
			expected: "",
		},
		{
			name:     "message with only opening parenthesis - extract first word after (",
			message:  "Message with (unclosed parenthesis",
			expected: "unclosed",
		},
		{
			name:     "message with only closing parenthesis - should return first 32 chars",
			message:  "Message with unopened) parenthesis",
			expected: "Message with unopened) parenthes",
		},
		{
			name:     "message with empty parentheses - fallback to first 32 chars",
			message:  "Message with () empty parentheses",
			expected: "Message with () empty parenthese",
		},
		{
			name:     "message with text after opening parenthesis but no closing - extract first word",
			message:  "Check failed (hw_drv_gpu_memory but no closing",
			expected: "hw_drv_gpu_memory",
		},
		{
			name:     "long message without parentheses - should return first 32 chars",
			message:  "This is a very long message without any parentheses that should be truncated",
			expected: "This is a very long message with",
		},
		{
			name:     "short message without parentheses - should return entire message",
			message:  "Short msg",
			expected: "Short msg",
		},
		{
			name:     "message with semicolon delimiter - extract first word",
			message:  "Test failed (category1;category2;category3)",
			expected: "category1",
		},
		{
			name:     "message with pipe delimiter - extract first word",
			message:  "Test failed (category1|category2|category3)",
			expected: "category1",
		},
		{
			name:     "message with space delimiter - extract first word",
			message:  "Test failed (category1 category2 category3)",
			expected: "category1",
		},
		{
			name:     "message with mixed delimiters - extract first word",
			message:  "Test failed (category1,category2;category3|category4)",
			expected: "category1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := convertFailureMessageToCategory(tt.message)
			if result != tt.expected {
				t.Errorf("convertFailureMessageToCategory(%q) = %q, want %q", tt.message, result, tt.expected)
			}
		})
	}
}

// TestCalculateProviderValidationMetrics tests the new validation metrics calculation function
func TestCalculateProviderValidationMetrics(t *testing.T) {
	tests := []struct {
		name           string
		events         []*history.NodeHistory
		expectedResult *BreakFixEffectiveness
	}{
		{
			name: "first validation after provider assignment - PASS",
			events: []*history.NodeHistory{
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC),
					Tags: map[string]string{
						"ticket":          "TICKET-001",
						"status":          "OPEN",
						"resolved":        "false",
						"failure":         "healthcheck",
						"failure_message": "3/108 checks failed. (sw_sys_mem_free,hw_drv_gpu_compute_apps,hw_drv_gpu_clock_idle)",
					},
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: time.Date(2024, 1, 1, 10, 15, 0, 0, time.UTC),
					Tags: map[string]string{
						"status":          "START",
						"validation_type": "Single_Node_Validation",
					},
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: time.Date(2024, 1, 1, 10, 30, 0, 0, time.UTC),
					Tags: map[string]string{
						"status":          "PASS",
						"validation_type": "Single_Node_Validation",
						"message":         "",
						"runbook":         "",
					},
				},
			},
			expectedResult: &BreakFixEffectiveness{
				FirstValidationPass:               1,
				FirstValidationFail:               0,
				ValidationPass:                    1,
				ValidationFail:                    0,
				FirstValidationType:               "Single_Node_Validation",
				FirstValidationMessage:            "", // No message for PASS status
				FirstValidationRunbook:            "", // No runbook for PASS status
				FirstAssignmentFailureAttribution: "healthcheck",
				FirstAssignmentHealthcheckMessage: "sw_sys_mem_free",
			},
		},
		{
			name: "first validation after provider assignment - FAIL",
			events: []*history.NodeHistory{
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC),
					Tags: map[string]string{
						"ticket":   "TICKET-002",
						"status":   "OPEN",
						"resolved": "false",
					},
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: time.Date(2024, 1, 1, 10, 15, 0, 0, time.UTC),
					Tags: map[string]string{
						"status":          "START",
						"validation_type": "Single_Node_Validation",
					},
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: time.Date(2024, 1, 1, 10, 30, 0, 0, time.UTC),
					Tags: map[string]string{
						"status":          "FAIL",
						"validation_type": "Single_Node_Validation",
						"message":         "1/108 checks failed. (hw_sys_net_ib_link_downed)",
						"runbook":         "healthcheck",
					},
				},
			},
			expectedResult: &BreakFixEffectiveness{
				FirstValidationPass:    0,
				FirstValidationFail:    1,
				ValidationPass:         0,
				ValidationFail:         1,
				FirstValidationType:    "Single_Node_Validation",
				FirstValidationMessage: "hw_sys_net_ib_link_downed",
				FirstValidationRunbook: "healthcheck",
			},
		},
		{
			name: "multiple validations after provider assignment - only first counts for first validation",
			events: []*history.NodeHistory{
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC),
					Tags: map[string]string{
						"ticket":   "TICKET-003",
						"status":   "OPEN",
						"resolved": "false",
					},
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: time.Date(2024, 1, 1, 10, 15, 0, 0, time.UTC),
					Tags: map[string]string{
						"status":          "START",
						"validation_type": "Single_Node_Validation",
					},
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: time.Date(2024, 1, 1, 10, 30, 0, 0, time.UTC),
					Tags: map[string]string{
						"status":          "FAIL",
						"validation_type": "Single_Node_Validation",
						"message":         "3/108 checks failed. (sw_sys_mem_free,hw_drv_gpu_compute_apps,hw_drv_gpu_clock_idle)",
						"runbook":         "Health_Check",
					},
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: time.Date(2024, 1, 1, 11, 0, 0, 0, time.UTC),
					Tags: map[string]string{
						"status":          "PASS",
						"validation_type": "Single_Node_Validation",
					},
				},
			},
			expectedResult: &BreakFixEffectiveness{
				FirstValidationPass:    0, // Only the first validation after provider assignment
				FirstValidationFail:    1,
				ValidationPass:         1, // Both validations count for total
				ValidationFail:         1,
				FirstValidationType:    "Single_Node_Validation",
				FirstValidationMessage: "sw_sys_mem_free",
				FirstValidationRunbook: "Health_Check",
			},
		},
		{
			name: "skip START validation events",
			events: []*history.NodeHistory{
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC),
					Tags: map[string]string{
						"ticket":   "TICKET-004",
						"status":   "OPEN",
						"resolved": "false",
					},
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: time.Date(2024, 1, 1, 10, 15, 0, 0, time.UTC),
					Tags: map[string]string{
						"status":          "START",
						"validation_type": "Single_Node_Validation",
					},
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: time.Date(2024, 1, 1, 10, 30, 0, 0, time.UTC),
					Tags: map[string]string{
						"status":          "PASS",
						"validation_type": "Single_Node_Validation",
					},
				},
			},
			expectedResult: &BreakFixEffectiveness{
				FirstValidationPass:    1,
				FirstValidationFail:    0,
				ValidationPass:         1, // START event is skipped, only PASS counts
				ValidationFail:         0,
				FirstValidationType:    "Single_Node_Validation",
				FirstValidationMessage: "", // No message for PASS status
			},
		},
		{
			name: "validation without status tags is skipped",
			events: []*history.NodeHistory{
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC),
					Tags: map[string]string{
						"ticket":   "TICKET-005",
						"status":   "OPEN",
						"resolved": "false",
					},
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: time.Date(2024, 1, 1, 10, 30, 0, 0, time.UTC),
					Tags: map[string]string{
						"validation_type": "Single_Node_Validation",
						// Missing status tag
					},
				},
			},
			expectedResult: &BreakFixEffectiveness{
				FirstValidationPass:    0,
				FirstValidationFail:    0,
				ValidationPass:         0,
				ValidationFail:         0,
				FirstValidationType:    "",
				FirstValidationMessage: "",
				FirstValidationRunbook: "",
			},
		},
		{
			name: "non-PASS status is considered FAIL",
			events: []*history.NodeHistory{
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC),
					Tags: map[string]string{
						"ticket":          "TICKET-006",
						"status":          "OPEN",
						"resolved":        "false",
						"failure":         "nvssvt",
						"failure_message": "NVSSVT Failure, Test: [nccl] Profile: [oci_hsg_gb200_ps]",
					},
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: time.Date(2024, 1, 1, 10, 30, 0, 0, time.UTC),
					Tags: map[string]string{
						"status":          "TIMEOUT",
						"validation_type": "Single_Node_Validation",
						"message":         "NVSSVT Failure, Test: [nccl] Profile: [oci_hsg_gb200_ps]",
						"runbook":         "NVSSVT",
					},
				},
			},
			expectedResult: &BreakFixEffectiveness{
				FirstValidationPass:               0,
				FirstValidationFail:               1, // TIMEOUT is considered FAIL
				ValidationPass:                    0,
				ValidationFail:                    1, // TIMEOUT is considered FAIL
				FirstValidationType:               "Single_Node_Validation",
				FirstValidationMessage:            "nvssvt",
				FirstValidationRunbook:            "NVSSVT",
				FirstAssignmentFailureAttribution: "nvssvt",
				FirstAssignmentHealthcheckMessage: "",
			},
		},
		{
			name: "repair events are processed like validation",
			events: []*history.NodeHistory{
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC),
					Tags: map[string]string{
						"ticket":   "TICKET-008",
						"status":   "OPEN",
						"resolved": "false",
					},
				},
				{
					EventType:  history.REPAIR,
					OccurredAt: time.Date(2024, 1, 1, 10, 15, 0, 0, time.UTC),
					Tags: map[string]string{
						"status":          "START",
						"validation_type": "Single_Node_Validation",
					},
				},
				{
					EventType:  history.REPAIR,
					OccurredAt: time.Date(2024, 1, 1, 10, 30, 0, 0, time.UTC),
					Tags: map[string]string{
						"status":          "PASS",
						"validation_type": "Single_Node_Validation",
					},
				},
			},
			expectedResult: &BreakFixEffectiveness{
				FirstValidationPass:    1,
				FirstValidationFail:    0,
				ValidationPass:         1,
				ValidationFail:         0,
				FirstValidationType:    "Single_Node_Validation",
				FirstValidationMessage: "",
				FirstValidationRunbook: "",
			},
		},
		{
			name: "events processed in chronological order",
			events: []*history.NodeHistory{
				{
					EventType:  history.VALIDATION,
					OccurredAt: time.Date(2024, 1, 1, 10, 30, 0, 0, time.UTC),
					Tags: map[string]string{
						"status":          "PASS",
						"validation_type": "Single_Node_Validation",
					},
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC), // Earlier time but later in slice
					Tags: map[string]string{
						"ticket":   "TICKET-007",
						"status":   "OPEN",
						"resolved": "false",
					},
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: time.Date(2024, 1, 1, 11, 0, 0, 0, time.UTC),
					Tags: map[string]string{
						"status":          "FAIL",
						"validation_type": "Single_Node_Validation",
						"message":         "1/108 checks failed. (sw_sys_logs_nvidia_xid)",
						"runbook":         "Health_Check",
					},
				},
			},
			expectedResult: &BreakFixEffectiveness{
				FirstValidationPass:    1, // After sorting, provider assignment (10:00) comes before first validation (10:30 PASS)
				FirstValidationFail:    0,
				ValidationPass:         1,
				ValidationFail:         1,
				FirstValidationType:    "Single_Node_Validation",
				FirstValidationMessage: "",
				FirstValidationRunbook: "",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			effectiveness := &BreakFixEffectiveness{}

			// Call the function under test
			calculateProviderValidationMetrics(effectiveness, tt.events)

			// Verify the results
			if effectiveness.FirstValidationPass != tt.expectedResult.FirstValidationPass {
				t.Errorf("FirstValidationPass = %d, want %d", effectiveness.FirstValidationPass, tt.expectedResult.FirstValidationPass)
			}
			if effectiveness.FirstValidationFail != tt.expectedResult.FirstValidationFail {
				t.Errorf("FirstValidationFail = %d, want %d", effectiveness.FirstValidationFail, tt.expectedResult.FirstValidationFail)
			}
			if effectiveness.ValidationPass != tt.expectedResult.ValidationPass {
				t.Errorf("ValidationPass = %d, want %d", effectiveness.ValidationPass, tt.expectedResult.ValidationPass)
			}
			if effectiveness.ValidationFail != tt.expectedResult.ValidationFail {
				t.Errorf("ValidationFail = %d, want %d", effectiveness.ValidationFail, tt.expectedResult.ValidationFail)
			}
			if effectiveness.FirstValidationType != tt.expectedResult.FirstValidationType {
				t.Errorf("FirstValidationType = %s, want %s", effectiveness.FirstValidationType, tt.expectedResult.FirstValidationType)
			}
			if effectiveness.FirstValidationMessage != tt.expectedResult.FirstValidationMessage {
				t.Errorf("FirstValidationMessage = %s, want %s", effectiveness.FirstValidationMessage, tt.expectedResult.FirstValidationMessage)
			}
			if effectiveness.FirstValidationRunbook != tt.expectedResult.FirstValidationRunbook {
				t.Errorf("FirstValidationRunbook = %s, want %s", effectiveness.FirstValidationRunbook, tt.expectedResult.FirstValidationRunbook)
			}
			if effectiveness.FirstAssignmentFailureAttribution != tt.expectedResult.FirstAssignmentFailureAttribution {
				t.Errorf("FirstAssignmentFailureAttribution = %s, want %s", effectiveness.FirstAssignmentFailureAttribution, tt.expectedResult.FirstAssignmentFailureAttribution)
			}
			if effectiveness.FirstAssignmentHealthcheckMessage != tt.expectedResult.FirstAssignmentHealthcheckMessage {
				t.Errorf("FirstAssignmentHealthcheckMessage = %s, want %s", effectiveness.FirstAssignmentHealthcheckMessage, tt.expectedResult.FirstAssignmentHealthcheckMessage)
			}
		})
	}
}
