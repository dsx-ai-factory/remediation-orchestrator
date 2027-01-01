// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	. "github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	mcsrender "github.com/dsx-ai-factory/remediation-orchestrator/mcs/render"
)

func probability(value float64) *float64 {
	return &value
}

func newRenderedCluster(nodeIDs ...string) *ClusterState {
	cluster := NewClusterState(nodeIDs...)
	mcsrender.RegisterDefaults(cluster)
	return cluster
}

func gpuNVLinkScenario() *Scenario {
	return &Scenario{
		ID:                  "gpu-nvlink-xid",
		Tags:                []string{"gpu", "nvlink", "xid149"},
		InitialState:        "gpu_triage",
		RecoveryProbability: probability(1.0),
		TotalChecks:         111,
		NodeState: NodeTemplate{
			SlurmState:  SlurmDrained,
			DrainReason: "[A] Automation; [HC] RUN_FIELD_DIAGS hw_drv_gpu_nvlink_active: GPU3 NVLink inactive; sw_sys_logs_nvidia_xid: GPU3 XID 149.25",
			GPUCount:    8,
			GPUModel:    "NVIDIA H100",
			FailingChecks: []string{
				"hw_drv_gpu_nvlink_active",
				"hw_drv_gpu_topology",
				"sw_sys_logs_nvidia_xid",
			},
			FailedDetail: []HealthcheckFailure{
				{
					Name:   "hw_drv_gpu_nvlink_active",
					Errors: []string{"GPU3 NVLink 0: Inactive"},
					Action: "GPU_RESET",
				},
				{
					Name:   "hw_drv_gpu_topology",
					Errors: []string{"Topo incorrect on GPU3"},
					Action: "GPU_RESET",
				},
				{
					Name:   "sw_sys_logs_nvidia_xid",
					Errors: []string{"gpu @3 XID 149.25=2"},
					Action: "GPU_RESET",
				},
			},
			Faults: []Fault{
				{
					ID:        "gpu.xid_149",
					Kind:      "gpu",
					Component: "GPU3",
					Metadata:  map[string]string{"xid": "149", "gpu": "3"},
				},
				{
					ID:        "gpu.nvlink.inactive",
					Kind:      "gpu",
					Component: "GPU3",
					Metadata:  map[string]string{"gpu": "3"},
				},
			},
			Reservations: []string{"oos_triage_breakfix"},
		},
		Commands: map[string]CommandMode{
			"dcgmi diag":                 CommandModeState,
			"healthcheck.py":             CommandModeState,
			"nvidia-smi":                 CommandModeState,
			"nvidia-smi nvlink -s":       CommandModeState,
			"scontrol show node":         CommandModeState,
			"scontrol show reservation":  CommandModeState,
			"sinfo":                      CommandModeState,
			"systemctl restart nvidia":   CommandModePassthrough,
			"systemctl restart nvidia-*": CommandModePassthrough,
		},
		Actions: []Action{
			{
				Name:        "gpu reset clears XID and NVLink faults",
				Kind:        ActionGPUReset,
				From:        []StateID{"gpu_triage"},
				To:          "standard_validation",
				CommandsAny: []string{"nvidia-smi -r", "nvidia-smi --gpu-reset"},
				RequireFaults: []string{
					"gpu.xid_149",
					"gpu.nvlink.inactive",
				},
				ClearFaults: []string{
					"gpu.xid_149",
					"gpu.nvlink.inactive",
				},
				ClearChecks: []string{
					"hw_drv_gpu_nvlink_active",
					"hw_drv_gpu_topology",
					"sw_sys_logs_nvidia_xid",
				},
				RecordAttempt: "gpu_reset",
			},
			{
				Name:        "standard validation healthcheck",
				Kind:        ActionHealthcheck,
				From:        []StateID{"standard_validation"},
				To:          "send_to_production",
				CommandsAny: []string{"healthcheck.py"},
				RequireChecksAbsent: []string{
					"hw_drv_gpu_nvlink_active",
					"hw_drv_gpu_topology",
					"sw_sys_logs_nvidia_xid",
				},
				RecordAttempt: "healthcheck",
			},
			{
				Name:               "resume repaired GPU node",
				Kind:               ActionSlurmResume,
				From:               []StateID{"send_to_production"},
				To:                 "returned_to_production",
				SetSlurmState:      SlurmIdle,
				ClearDrainReason:   true,
				RemoveReservations: []string{"oos_triage_breakfix"},
				ClearAllFaults:     true,
				ClearAllChecks:     true,
				ClearScenario:      true,
			},
		},
	}
}

func imexScenario() *Scenario {
	return &Scenario{
		ID:                  "imex-failure",
		Tags:                []string{"local", "imex", "service"},
		InitialState:        "triage",
		RecoveryProbability: probability(1.0),
		NodeState: NodeTemplate{
			SlurmState:    SlurmDrained,
			DrainReason:   "[FACT] hw_drv_gpu_imex_topo: imex topology check failed",
			GPUCount:      4,
			GPUModel:      "NVIDIA GB200",
			FailingChecks: []string{"hw_drv_gpu_imex_topo"},
			Faults: []Fault{{
				ID:        "service.nvidia_imex.wedged",
				Kind:      "service",
				Component: "nvidia-imex",
			}},
		},
		Actions: []Action{
			{
				Name:    "restart imex service",
				Kind:    ActionServiceRestart,
				From:    []StateID{"triage"},
				To:      "post_imex_restart",
				Service: "nvidia-imex",
				CommandsAny: []string{
					"systemctl restart nvidia-imex",
				},
				CommandSequences: [][]string{
					{
						"systemctl stop nvidia-imex",
						"systemctl start nvidia-imex",
					},
				},
				RequireFaults: []string{"service.nvidia_imex.wedged"},
				ClearFaults:   []string{"service.nvidia_imex.wedged"},
				ClearChecks:   []string{"hw_drv_gpu_imex_topo"},
				RecordAttempt: "imex_restart",
			},
			{
				Name:          "run healthcheck after imex repair",
				Kind:          ActionHealthcheck,
				From:          []StateID{"post_imex_restart"},
				To:            "validated",
				CommandsAny:   []string{"healthcheck.py"},
				RecordAttempt: "healthcheck",
			},
			{
				Name:             "resume repaired node",
				Kind:             ActionSlurmResume,
				From:             []StateID{"validated"},
				To:               "returned_to_production",
				SetSlurmState:    SlurmIdle,
				ClearDrainReason: true,
				ClearAllFaults:   true,
				ClearAllChecks:   true,
				ClearScenario:    true,
			},
		},
	}
}

func TestInjectScenarioSetsInitialNodeState(t *testing.T) {
	cluster := newRenderedCluster("node-1")
	if err := cluster.InjectScenario("node-1", gpuNVLinkScenario()); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	node, ok := cluster.GetNode("node-1")
	if !ok {
		t.Fatal("node-1 not found")
	}
	if node.ScenarioID != "gpu-nvlink-xid" {
		t.Errorf("ScenarioID = %q, want gpu-nvlink-xid", node.ScenarioID)
	}
	if node.State != "gpu_triage" {
		t.Errorf("State = %q, want gpu_triage", node.State)
	}
	if node.SlurmState != SlurmDrained {
		t.Errorf("SlurmState = %q, want drained", node.SlurmState)
	}
	if !node.HasFault("gpu.xid_149") {
		t.Fatal("GPU XID fault not present")
	}
	if !node.HasFault("gpu.nvlink.inactive") {
		t.Fatal("NVLink fault not present")
	}
	if !node.IsCheckFailing("hw_drv_gpu_nvlink_active") {
		t.Fatal("NVLink healthcheck should be failing")
	}
	if !node.Reservations["oos_triage_breakfix"] {
		t.Fatal("node should start in breakfix reservation")
	}
	if node.GPUCount != 8 {
		t.Errorf("GPUCount = %d, want 8", node.GPUCount)
	}
}

func TestActionSemanticsDoNotLetServiceRestartRepairGPUFault(t *testing.T) {
	cluster := newRenderedCluster("node-1")
	if err := cluster.InjectScenario("node-1", gpuNVLinkScenario()); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	result, err := cluster.ApplySSHCommand("node-1", "sudo systemctl restart nvidia-imex")
	if err != nil {
		t.Fatalf("ApplySSHCommand failed: %v", err)
	}
	if result.Matched {
		t.Fatal("service restart should not match the GPU/NVLink repair action")
	}

	node, _ := cluster.GetNode("node-1")
	if node.State != "gpu_triage" {
		t.Errorf("State = %q, want gpu_triage", node.State)
	}
	if !node.HasFault("gpu.xid_149") {
		t.Fatal("GPU XID fault should remain")
	}
	if !node.IsCheckFailing("hw_drv_gpu_nvlink_active") {
		t.Fatal("NVLink healthcheck should remain failing")
	}
}

func TestServiceRestartClearsIMEXFault(t *testing.T) {
	cluster := NewClusterState("node-1")
	if err := cluster.InjectScenario("node-1", imexScenario()); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	result, err := cluster.ApplySSHCommand("node-1", "sudo systemctl restart nvidia-imex")
	if err != nil {
		t.Fatalf("ApplySSHCommand failed: %v", err)
	}
	if !result.Matched {
		t.Fatal("expected IMEX restart action to match")
	}
	if result.Kind != ActionServiceRestart {
		t.Errorf("Kind = %q, want repair.service_restart", result.Kind)
	}

	node, _ := cluster.GetNode("node-1")
	if node.State != "post_imex_restart" {
		t.Errorf("State = %q, want post_imex_restart", node.State)
	}
	if node.HasFault("service.nvidia_imex.wedged") {
		t.Fatal("IMEX service fault should be cleared")
	}
	if node.IsCheckFailing("hw_drv_gpu_imex_topo") {
		t.Fatal("IMEX healthcheck should be cleared")
	}
	if got := node.Attempts["imex_restart"]; got != 1 {
		t.Errorf("imex_restart attempts = %d, want 1", got)
	}
}

func TestServiceRestartSequenceMatchesSameAction(t *testing.T) {
	cluster := NewClusterState("node-1")
	if err := cluster.InjectScenario("node-1", imexScenario()); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	result, err := cluster.ApplySSHCommand("node-1", "sudo systemctl stop nvidia-imex")
	if err != nil {
		t.Fatalf("ApplySSHCommand stop failed: %v", err)
	}
	if result.Matched {
		t.Fatal("stop alone should only record sequence progress")
	}

	result, err = cluster.ApplyEvent(Event{
		Kind:    ActionServiceRestart,
		NodeID:  "node-1",
		Command: "sudo systemctl reload nvidia-imex",
		Service: "nvidia-imex",
	})
	if err != nil {
		t.Fatalf("ApplyEvent unrelated failed: %v", err)
	}
	if result.Matched {
		t.Fatal("same-action unrelated command should not match")
	}

	result, err = cluster.ApplySSHCommand("node-1", "sudo systemctl start nvidia-imex")
	if err != nil {
		t.Fatalf("ApplySSHCommand start failed: %v", err)
	}
	if result.Matched {
		t.Fatal("start after same-action unrelated command should not match the default contiguous sequence")
	}

	result, err = cluster.ApplySSHCommand("node-1", "sudo systemctl stop nvidia-imex")
	if err != nil {
		t.Fatalf("ApplySSHCommand second stop failed: %v", err)
	}
	if result.Matched {
		t.Fatal("stop alone should only record sequence progress")
	}

	result, err = cluster.ApplySSHCommand("node-1", "sudo systemctl start nvidia-imex")
	if err != nil {
		t.Fatalf("ApplySSHCommand second start failed: %v", err)
	}
	if !result.Matched {
		t.Fatal("contiguous stop/start should match the IMEX restart action")
	}

	node, _ := cluster.GetNode("node-1")
	if node.State != "post_imex_restart" {
		t.Errorf("State = %q, want post_imex_restart", node.State)
	}
	if node.HasFault("service.nvidia_imex.wedged") {
		t.Fatal("IMEX service fault should be cleared")
	}
}

func TestDefaultActionRestartsSlurmdFromDownToIdle(t *testing.T) {
	cluster := NewClusterState("node-1")
	scenario := &Scenario{
		ID:           "slurmd-down",
		InitialState: "triage",
		NodeState: NodeTemplate{
			SlurmState:  SlurmDown,
			DrainReason: "slurmd not responding",
		},
	}
	if err := cluster.InjectScenario("node-1", scenario); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	result, err := cluster.ApplySSHCommand("node-1", "sudo systemctl restart slurmd")
	if err != nil {
		t.Fatalf("ApplySSHCommand restart slurmd failed: %v", err)
	}
	if !result.Matched || !result.Succeeded {
		t.Fatalf("result = %+v, want matched success", result)
	}
	if result.Name != "restart slurmd re-registers node" {
		t.Fatalf("result name = %q, want default slurmd action", result.Name)
	}

	node, _ := cluster.GetNode("node-1")
	if node.SlurmState != SlurmIdle {
		t.Fatalf("SlurmState = %q, want idle", node.SlurmState)
	}
	if node.DrainReason != "" {
		t.Fatalf("DrainReason = %q, want cleared", node.DrainReason)
	}
	if got := node.Attempts["slurmd_restart"]; got != 1 {
		t.Fatalf("slurmd_restart attempts = %d, want 1", got)
	}
}

func TestDefaultActionDoesNotRestartSlurmdThroughDrainFlag(t *testing.T) {
	cluster := NewClusterState("node-1")
	scenario := &Scenario{
		ID:           "drained-slurmd-down",
		InitialState: "triage",
		NodeState: NodeTemplate{
			SlurmState:  SlurmDown,
			SlurmFlags:  []SlurmFlag{SlurmFlagDrain},
			DrainReason: "admin drain",
		},
	}
	if err := cluster.InjectScenario("node-1", scenario); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	result, err := cluster.ApplySSHCommand("node-1", "sudo systemctl restart slurmd")
	if err != nil {
		t.Fatalf("ApplySSHCommand restart slurmd failed: %v", err)
	}
	if result.Matched {
		t.Fatalf("result = %+v, want no default match for DRAIN flag", result)
	}

	node, _ := cluster.GetNode("node-1")
	if node.SlurmState != SlurmDown {
		t.Fatalf("SlurmState = %q, want down", node.SlurmState)
	}
	if !node.SlurmFlags[SlurmFlagDrain] {
		t.Fatalf("SlurmFlags = %#v, want DRAIN preserved", node.SlurmFlags)
	}
	if node.DrainReason != "admin drain" {
		t.Fatalf("DrainReason = %q, want admin drain", node.DrainReason)
	}
}

func TestScenarioActionOverridesDefaultSlurmdRestart(t *testing.T) {
	cluster := NewClusterState("node-1")
	scenario := &Scenario{
		ID:           "slurmd-restart-fails",
		InitialState: "triage",
		OutcomeMode:  OutcomeModeProbabilistic,
		NodeState: NodeTemplate{
			SlurmState:  SlurmDown,
			DrainReason: "slurmd not responding",
		},
		Actions: []Action{{
			Name:               "slurmd restart failed",
			Kind:               ActionServiceRestart,
			From:               []StateID{"triage"},
			To:                 "triage",
			Service:            "slurmd",
			CommandsAny:        []string{"systemctl restart slurmd"},
			SuccessProbability: probability(0),
			OnFailure: Effects{
				SetSlurmState: SlurmDown,
				RecordAttempt: "scenario_slurmd_restart",
			},
		}},
	}
	if err := cluster.InjectScenario("node-1", scenario); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	result, err := cluster.ApplySSHCommand("node-1", "sudo systemctl restart slurmd")
	if err != nil {
		t.Fatalf("ApplySSHCommand restart slurmd failed: %v", err)
	}
	if !result.Matched || result.Succeeded {
		t.Fatalf("result = %+v, want matched scenario failure", result)
	}
	if result.Name != "slurmd restart failed" {
		t.Fatalf("result name = %q, want scenario action", result.Name)
	}

	node, _ := cluster.GetNode("node-1")
	if node.SlurmState != SlurmDown {
		t.Fatalf("SlurmState = %q, want down", node.SlurmState)
	}
	if got := node.Attempts["scenario_slurmd_restart"]; got != 1 {
		t.Fatalf("scenario_slurmd_restart attempts = %d, want 1", got)
	}
	if got := node.Attempts["slurmd_restart"]; got != 0 {
		t.Fatalf("default slurmd_restart attempts = %d, want 0", got)
	}
}

func TestResolveCommandRendersHealthcheckFromState(t *testing.T) {
	cluster := newRenderedCluster("node-1")
	scenario := gpuNVLinkScenario()
	if err := cluster.InjectScenario("node-1", scenario); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	response, err := cluster.ResolveCommand("node-1", "sudo /cm/shared/healthcheck/healthcheck.py -v --no-slurm")
	if err != nil {
		t.Fatalf("ResolveCommand failed: %v", err)
	}
	if response.ExitCode != 0 {
		t.Fatalf("healthcheck exit code = %d, want 0", response.ExitCode)
	}
	assertHealthcheckSchema(t, response.Stdout, 111, 3, "hw_drv_gpu_nvlink_active")

	_, err = cluster.ResolveCommand("node-1", "sudo nvidia-smi --gpu-reset")
	if err != nil {
		t.Fatalf("ResolveCommand GPU reset failed: %v", err)
	}
	response, err = cluster.ResolveCommand("node-1", "sudo /cm/shared/healthcheck/healthcheck.py -v --no-slurm")
	if err != nil {
		t.Fatalf("ResolveCommand healthcheck after repair failed: %v", err)
	}
	if response.ExitCode != 0 {
		t.Fatalf("healthcheck exit code = %d, want 0; stdout=%q", response.ExitCode, response.Stdout)
	}
	assertHealthcheckSchema(t, response.Stdout, 111, 0, "")
}

func TestResolveCommandRendersGPUFaultScopeAndDiagnostics(t *testing.T) {
	cluster := newRenderedCluster("node-1")
	if err := cluster.InjectScenario("node-1", gpuNVLinkScenario()); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	response, err := cluster.ResolveCommand("node-1", "nvidia-smi")
	if err != nil {
		t.Fatalf("ResolveCommand nvidia-smi failed: %v", err)
	}
	if gpu0 := gpuTableLine(response.Stdout, "GPU 0"); !strings.Contains(gpu0, "OK") {
		t.Fatalf("GPU 0 line = %q, want unaffected GPU OK", gpu0)
	}
	if gpu3 := gpuTableLine(response.Stdout, "GPU 3"); !strings.Contains(gpu3, "ERR") {
		t.Fatalf("GPU 3 line = %q, want scoped GPU fault", gpu3)
	}

	response, err = cluster.ResolveCommand("node-1", "nvidia-smi nvlink -s")
	if err != nil {
		t.Fatalf("ResolveCommand nvlink status failed: %v", err)
	}
	if !strings.Contains(response.Stdout, "GPU 3 NVLink 0: Inactive") {
		t.Fatalf("NVLink stdout = %q, want GPU3 inactive", response.Stdout)
	}
	if !strings.Contains(response.Stdout, "GPU 0 NVLink 0: Active") {
		t.Fatalf("NVLink stdout = %q, want GPU0 active", response.Stdout)
	}

	response, err = cluster.ResolveCommand("node-1", "dcgmi diag")
	if err != nil {
		t.Fatalf("ResolveCommand dcgmi diag failed: %v", err)
	}
	if response.ExitCode != 1 || !strings.Contains(response.Stdout, "GPU3") {
		t.Fatalf("dcgmi response = %+v, want scoped GPU3 failure", response)
	}

	_, err = cluster.ResolveCommand("node-1", "sudo nvidia-smi --gpu-reset")
	if err != nil {
		t.Fatalf("ResolveCommand GPU reset failed: %v", err)
	}
	response, err = cluster.ResolveCommand("node-1", "dcgmi diag")
	if err != nil {
		t.Fatalf("ResolveCommand dcgmi diag after reset failed: %v", err)
	}
	if response.ExitCode != 0 || !strings.Contains(response.Stdout, "Pass") {
		t.Fatalf("dcgmi response = %+v, want pass after GPU reset", response)
	}
}

func TestResolveCommandCoversBlockingReadCommands(t *testing.T) {
	cluster := newRenderedCluster("node-1", "node-2")
	if err := cluster.InjectScenario("node-1", gpuNVLinkScenario()); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	response, err := cluster.ResolveCommand("node-1", "nvidia-smi -L 2>/dev/null | wc -l")
	if err != nil {
		t.Fatalf("ResolveCommand nvidia-smi count failed: %v", err)
	}
	if response.Stdout != "8\n" {
		t.Fatalf("GPU count stdout = %q, want 8", response.Stdout)
	}

	response, err = cluster.ResolveCommand("node-1", "sinfo --noheader --format='%T %D'")
	if err != nil {
		t.Fatalf("ResolveCommand sinfo failed: %v", err)
	}
	if !strings.Contains(response.Stdout, "drained 1") || !strings.Contains(response.Stdout, "idle 1") {
		t.Fatalf("sinfo stdout = %q, want drained and idle counts", response.Stdout)
	}

	response, err = cluster.ResolveCommand("node-1", "sudo systemctl stop slurmd")
	if err != nil {
		t.Fatalf("ResolveCommand stop slurmd failed: %v", err)
	}
	if response.ExitCode != 0 {
		t.Fatalf("systemctl stop exit code = %d, want 0", response.ExitCode)
	}
}

func TestResolveCommandUpdatesSlurmReservations(t *testing.T) {
	cluster := newRenderedCluster("node-1", "node-2")
	if _, err := cluster.ResolveCommand("node-1", "sudo $(which scontrol) create ReservationName=healthy Nodes=node-1"); err != nil {
		t.Fatalf("ResolveCommand reservation create failed: %v", err)
	}

	response, err := cluster.ResolveCommand("node-1", "sudo $(which scontrol) update reservation=healthy nodes+=node-1,node-2")
	if err != nil {
		t.Fatalf("ResolveCommand reservation add failed: %v", err)
	}
	if response.ExitCode != 0 {
		t.Fatalf("reservation add exit code = %d, want 0", response.ExitCode)
	}

	node, _ := cluster.GetNode("node-2")
	if !node.Reservations["healthy"] {
		t.Fatalf("node-2 reservations = %#v, want healthy", node.Reservations)
	}

	response, err = cluster.ResolveCommand("node-1", "sudo $(which scontrol) update reservation=healthy nodes-=node-2")
	if err != nil {
		t.Fatalf("ResolveCommand reservation remove failed: %v", err)
	}
	if response.ExitCode != 0 {
		t.Fatalf("reservation remove exit code = %d, want 0", response.ExitCode)
	}
	node, _ = cluster.GetNode("node-2")
	if node.Reservations["healthy"] {
		t.Fatalf("node-2 reservations = %#v, want healthy removed", node.Reservations)
	}
}

func TestResolveCommandExpandsSlurmHostlistRanges(t *testing.T) {
	cluster := newRenderedCluster("nvl72-T01", "nvl72-T02", "nvl72-T03", "nvl73-T05")

	response, err := cluster.ResolveCommand("nvl72-T01", "sudo $(which scontrol) create ReservationName=healthy Nodes=nvl72-T[01-03],nvl73-T05 Flags=MAINT")
	if err != nil {
		t.Fatalf("ResolveCommand reservation create failed: %v", err)
	}
	if response.ExitCode != 0 {
		t.Fatalf("reservation create exit code = %d, want 0", response.ExitCode)
	}

	for _, nodeID := range []string{"nvl72-T01", "nvl72-T02", "nvl72-T03", "nvl73-T05"} {
		node, _ := cluster.GetNode(nodeID)
		if !node.Reservations["healthy"] {
			t.Fatalf("%s reservations = %#v, want healthy", nodeID, node.Reservations)
		}
	}

	reservation, ok := cluster.GetReservation("healthy")
	if !ok {
		t.Fatal("healthy reservation not stored")
	}
	for _, nodeID := range []string{"nvl72-T01", "nvl72-T02", "nvl72-T03", "nvl73-T05"} {
		if !reservation.Nodes[nodeID] {
			t.Fatalf("reservation nodes = %#v, want %s", reservation.Nodes, nodeID)
		}
	}
}

func TestResolveCommandManagesSlurmReservationLifecycleAndFlags(t *testing.T) {
	cluster := newRenderedCluster("node-1", "node-2")

	response, err := cluster.ResolveCommand("node-1", "sudo $(which scontrol) create reservation=breakfix nodes=node-1,node-2 flags=MAINT,IGNORE_JOBS start_time=2099-01-01T00:00:00 duration=01:00:00")
	if err != nil {
		t.Fatalf("ResolveCommand reservation create failed: %v", err)
	}
	if response.ExitCode != 0 {
		t.Fatalf("reservation create exit code = %d, want 0", response.ExitCode)
	}

	reservation, ok := cluster.GetReservation("breakfix")
	if !ok {
		t.Fatal("breakfix reservation not stored")
	}
	if !reservation.Flags[SlurmFlagMaint] || !reservation.Flags[SlurmFlagIgnoreJobs] {
		t.Fatalf("reservation flags = %#v, want MAINT and IGNORE_JOBS", reservation.Flags)
	}
	if reservation.EffectiveState(timeNowForTest()) != ReservationPending {
		t.Fatalf("reservation state = %q, want PENDING", reservation.EffectiveState(timeNowForTest()))
	}

	node, _ := cluster.GetNode("node-1")
	if !node.Reservations["breakfix"] {
		t.Fatalf("node reservations = %#v, want breakfix", node.Reservations)
	}
	if !node.SlurmFlags[SlurmFlagReserved] || !node.SlurmFlags[SlurmFlagMaint] {
		t.Fatalf("node flags = %#v, want RESERVED and MAINT", node.SlurmFlags)
	}

	response, err = cluster.ResolveCommand("node-1", "scontrol show reservation --json")
	if err != nil {
		t.Fatalf("ResolveCommand show reservation failed: %v", err)
	}
	var payload struct {
		Reservations []struct {
			Name      string        `json:"name"`
			Nodes     string        `json:"nodes"`
			NodeList  string        `json:"node_list"`
			Flags     []string      `json:"flags"`
			State     string        `json:"state"`
			StartTime slurmTimeJSON `json:"start_time"`
			EndTime   slurmTimeJSON `json:"end_time"`
		} `json:"reservations"`
	}
	if err := json.Unmarshal([]byte(response.Stdout), &payload); err != nil {
		t.Fatalf("show reservation JSON = %q: %v", response.Stdout, err)
	}
	if len(payload.Reservations) != 1 || payload.Reservations[0].Name != "breakfix" {
		t.Fatalf("reservations = %#v, want breakfix", payload.Reservations)
	}
	if payload.Reservations[0].State != string(ReservationPending) {
		t.Fatalf("reservation render state = %q, want PENDING", payload.Reservations[0].State)
	}
	if !strings.Contains(strings.Join(payload.Reservations[0].Flags, ","), string(SlurmFlagMaint)) {
		t.Fatalf("reservation render flags = %#v, want MAINT", payload.Reservations[0].Flags)
	}
	if payload.Reservations[0].NodeList != "node-1,node-2" {
		t.Fatalf("reservation render node_list = %q, want node-1,node-2", payload.Reservations[0].NodeList)
	}
	start := time.Date(2099, 1, 1, 0, 0, 0, 0, time.Local)
	if want := (slurmTimeJSON{Set: true, Number: start.Unix()}); payload.Reservations[0].StartTime != want {
		t.Fatalf("reservation render start_time = %+v, want %+v", payload.Reservations[0].StartTime, want)
	}
	if want := (slurmTimeJSON{Set: true, Number: start.Add(time.Hour).Unix()}); payload.Reservations[0].EndTime != want {
		t.Fatalf("reservation render end_time = %+v, want %+v", payload.Reservations[0].EndTime, want)
	}

	if _, err := cluster.ResolveCommand("node-1", "scontrol update reservation=breakfix nodes-=node-2"); err != nil {
		t.Fatalf("ResolveCommand reservation remove node failed: %v", err)
	}
	node, _ = cluster.GetNode("node-2")
	if node.Reservations["breakfix"] || node.SlurmFlags[SlurmFlagReserved] {
		t.Fatalf("node-2 after removal = %+v, want no breakfix reservation/RESERVED flag", node)
	}

	if _, err := cluster.ResolveCommand("node-1", "scontrol delete reservation=breakfix"); err != nil {
		t.Fatalf("ResolveCommand reservation delete failed: %v", err)
	}
	if _, ok := cluster.GetReservation("breakfix"); ok {
		t.Fatal("breakfix reservation should be deleted")
	}
	node, _ = cluster.GetNode("node-1")
	if node.Reservations["breakfix"] || node.SlurmFlags[SlurmFlagReserved] || node.SlurmFlags[SlurmFlagMaint] {
		t.Fatalf("node-1 after reservation delete = %+v, want reservation flags cleared", node)
	}
}

func TestClusterClockMakesReservationLifecycleDeterministic(t *testing.T) {
	now := timeNowForTest()
	cluster := newRenderedCluster("node-1")
	cluster.SetClockForTest(func() time.Time {
		return now
	})

	response, err := cluster.ResolveCommand("node-1", "scontrol create reservation=maint nodes=node-1 start_time=now duration=01:00:00")
	if err != nil {
		t.Fatalf("ResolveCommand reservation create failed: %v", err)
	}
	if response.ExitCode != 0 {
		t.Fatalf("reservation create exit code = %d, want 0", response.ExitCode)
	}

	reservation, ok := cluster.GetReservation("maint")
	if !ok {
		t.Fatal("maint reservation not stored")
	}
	if got := reservation.EffectiveState(now); got != ReservationActive {
		t.Fatalf("reservation state = %q, want ACTIVE", got)
	}

	response, err = cluster.ResolveCommand("node-1", "scontrol show reservation --json")
	if err != nil {
		t.Fatalf("ResolveCommand show reservation failed: %v", err)
	}
	var payload struct {
		Reservations []struct {
			Name      string        `json:"name"`
			State     string        `json:"state"`
			StartTime slurmTimeJSON `json:"start_time"`
			EndTime   slurmTimeJSON `json:"end_time"`
		} `json:"reservations"`
	}
	if err := json.Unmarshal([]byte(response.Stdout), &payload); err != nil {
		t.Fatalf("show reservation JSON = %q: %v", response.Stdout, err)
	}
	if len(payload.Reservations) != 1 || payload.Reservations[0].Name != "maint" {
		t.Fatalf("reservations = %#v, want maint", payload.Reservations)
	}
	if payload.Reservations[0].State != string(ReservationActive) {
		t.Fatalf("reservation render state = %q, want ACTIVE", payload.Reservations[0].State)
	}
	if want := (slurmTimeJSON{Set: true, Number: now.Unix()}); payload.Reservations[0].StartTime != want {
		t.Fatalf("reservation start_time = %+v, want pinned clock %+v", payload.Reservations[0].StartTime, want)
	}
	if want := (slurmTimeJSON{Set: true, Number: now.Add(time.Hour).Unix()}); payload.Reservations[0].EndTime != want {
		t.Fatalf("reservation end_time = %+v, want pinned clock + duration %+v", payload.Reservations[0].EndTime, want)
	}
}

func TestResolveCommandShowNodeMatchesSlurm(t *testing.T) {
	now := timeNowForTest()
	cluster := newRenderedCluster("node-1", "node-2", "node-3")
	cluster.SetClockForTest(func() time.Time {
		return now
	})

	if _, err := cluster.ResolveCommand("node-1", `scontrol update NodeName=node-1 state=DRAIN reason="breakfix"`); err != nil {
		t.Fatalf("ResolveCommand drain failed: %v", err)
	}
	if _, err := cluster.ResolveCommand("node-2", "scontrol update NodeName=node-2 state=ALLOCATED"); err != nil {
		t.Fatalf("ResolveCommand allocate failed: %v", err)
	}

	type renderedNode struct {
		Name            string        `json:"name"`
		State           []string      `json:"state"`
		ReasonChangedAt slurmTimeJSON `json:"reason_changed_at"`
		LastBusy        slurmTimeJSON `json:"last_busy"`
	}
	show := func(command string) map[string]renderedNode {
		t.Helper()
		response, err := cluster.ResolveCommand("node-1", command)
		if err != nil {
			t.Fatalf("ResolveCommand %q failed: %v", command, err)
		}
		if response.ExitCode != 0 {
			t.Fatalf("%q exit code = %d, want 0", command, response.ExitCode)
		}
		var payload struct {
			Nodes []renderedNode `json:"nodes"`
		}
		if err := json.Unmarshal([]byte(response.Stdout), &payload); err != nil {
			t.Fatalf("%q JSON = %q: %v", command, response.Stdout, err)
		}
		nodes := make(map[string]renderedNode, len(payload.Nodes))
		for _, node := range payload.Nodes {
			nodes[node.Name] = node
		}
		return nodes
	}

	named := show("scontrol show node node-[1-2] --json")
	drained, drainedOK := named["node-1"]
	allocated, allocatedOK := named["node-2"]
	if len(named) != 2 || !drainedOK || !allocatedOK {
		t.Fatalf("show node node-[1-2] = %+v, want node-1 and node-2 only", named)
	}
	if want := (slurmTimeJSON{Set: true, Number: now.Unix()}); drained.ReasonChangedAt != want {
		t.Fatalf("drained reason_changed_at = %+v, want %+v", drained.ReasonChangedAt, want)
	}
	if drained.LastBusy != (slurmTimeJSON{}) {
		t.Fatalf("drained last_busy = %+v, want unset", drained.LastBusy)
	}
	if len(allocated.State) == 0 || allocated.State[0] != "ALLOCATED" {
		t.Fatalf("allocated state = %v, want ALLOCATED", allocated.State)
	}
	if want := (slurmTimeJSON{Set: true, Number: now.Unix()}); allocated.LastBusy != want {
		t.Fatalf("allocated last_busy = %+v, want %+v", allocated.LastBusy, want)
	}

	if unknown := show("scontrol show node missing-node --json"); len(unknown) != 0 {
		t.Fatalf("show node missing-node = %+v, want no nodes", unknown)
	}

	if err := cluster.CloneSlurmSnapshot([]SlurmNodeSnapshot{{NodeID: "node-1", ScontrolState: []string{"MIXED"}}}, nil); err != nil {
		t.Fatalf("CloneSlurmSnapshot failed: %v", err)
	}
	if mixed := show("scontrol show node node-1 --json")["node-1"]; len(mixed.State) == 0 || mixed.State[0] != "MIXED" {
		t.Fatalf("mixed state = %v, want MIXED", mixed.State)
	}
}

func TestResolveCommandRendersSlurmStateFlags(t *testing.T) {
	cluster := newRenderedCluster("node-1")

	if _, err := cluster.ResolveCommand("node-1", `scontrol update NodeName=node-1 state=DRAIN reason="breakfix"`); err != nil {
		t.Fatalf("ResolveCommand drain failed: %v", err)
	}
	if _, err := cluster.ResolveCommand("node-1", "scontrol create reservation=maint nodes=node-1 flags=MAINT"); err != nil {
		t.Fatalf("ResolveCommand reservation create failed: %v", err)
	}
	response, err := cluster.ResolveCommand("node-1", "scontrol show node --json")
	if err != nil {
		t.Fatalf("ResolveCommand show node failed: %v", err)
	}
	var payload struct {
		Nodes []struct {
			State []string `json:"state"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal([]byte(response.Stdout), &payload); err != nil {
		t.Fatalf("show node JSON = %q: %v", response.Stdout, err)
	}
	if want := []string{"IDLE", "DRAIN", "MAINTENANCE", "RESERVED"}; len(payload.Nodes) != 1 || !slices.Equal(payload.Nodes[0].State, want) {
		t.Fatalf("show node = %+v, want state %v", payload.Nodes, want)
	}
}

func TestResolveCommandSetsDownAndResumeStates(t *testing.T) {
	cluster := newRenderedCluster("node-1")

	if _, err := cluster.ResolveCommand("node-1", "scontrol update NodeName=node-1 state=DOWN"); err != nil {
		t.Fatalf("ResolveCommand down failed: %v", err)
	}
	node, _ := cluster.GetNode("node-1")
	if node.SlurmState != SlurmDown || node.SlurmFlags[SlurmFlagDrain] {
		t.Fatalf("node after DOWN = %+v, want SlurmDown without DRAIN flag", node)
	}

	if _, err := cluster.ResolveCommand("node-1", "scontrol update NodeName=node-1 state=RESUME"); err != nil {
		t.Fatalf("ResolveCommand resume failed: %v", err)
	}
	node, _ = cluster.GetNode("node-1")
	if node.SlurmState != SlurmIdle || node.SlurmFlags[SlurmFlagDrain] || node.DrainReason != "" {
		t.Fatalf("node after RESUME = %+v, want idle, undrained, empty reason", node)
	}

	if _, err := cluster.ResolveCommand("node-1", "scontrol update NodeName=node-1 state=ALLOCATED"); err != nil {
		t.Fatalf("ResolveCommand allocated failed: %v", err)
	}
	node, _ = cluster.GetNode("node-1")
	if node.SlurmState != SlurmAlloc || node.LastBusyAt.IsZero() {
		t.Fatalf("node after ALLOCATED = %+v, want SlurmAlloc with LastBusyAt", node)
	}
}

func TestResolveCommandRendersSlurmPartitionsAndTopologyDomains(t *testing.T) {
	cluster := newRenderedCluster("node-a", "node-b", "node-c")
	if err := cluster.SetNodePartitions("node-a", []string{"debug", "batch"}); err != nil {
		t.Fatalf("SetNodePartitions node-a: %v", err)
	}
	if err := cluster.SetNodePartitions("node-b", []string{"debug"}); err != nil {
		t.Fatalf("SetNodePartitions node-b: %v", err)
	}
	if err := cluster.SetNodeDomain("node-a", "rack-a"); err != nil {
		t.Fatalf("SetNodeDomain node-a: %v", err)
	}
	if err := cluster.SetNodeDomain("node-b", "rack-a"); err != nil {
		t.Fatalf("SetNodeDomain node-b: %v", err)
	}
	if err := cluster.SetNodeDomain("node-c", "rack-b"); err != nil {
		t.Fatalf("SetNodeDomain node-c: %v", err)
	}

	response, err := cluster.ResolveCommand("node-a", "scontrol show node --json")
	if err != nil {
		t.Fatalf("ResolveCommand show node failed: %v", err)
	}
	for _, want := range []string{`"partitions":["batch","debug"]`, `"name":"node-a"`} {
		if !strings.Contains(response.Stdout, want) {
			t.Fatalf("show node stdout = %q, want %s", response.Stdout, want)
		}
	}

	response, err = cluster.ResolveCommand("node-a", "scontrol show partitions --json")
	if err != nil {
		t.Fatalf("ResolveCommand show partitions failed: %v", err)
	}
	for _, want := range []string{`"name":"batch"`, `"name":"debug"`} {
		if !strings.Contains(response.Stdout, want) {
			t.Fatalf("show partitions stdout = %q, want %s", response.Stdout, want)
		}
	}

	response, err = cluster.ResolveCommand("node-a", "scontrol show topology")
	if err != nil {
		t.Fatalf("ResolveCommand show topology failed: %v", err)
	}
	for _, want := range []string{
		"BlockName=rack-a BlockIndex=0 Nodes=node-a,node-b BlockSize=2",
		"BlockName=rack-b BlockIndex=1 Nodes=node-c BlockSize=1",
	} {
		if !strings.Contains(response.Stdout, want) {
			t.Fatalf("show topology stdout = %q, want %s", response.Stdout, want)
		}
	}
}

func TestResolveCommandRendersRackBlocksWithinDomain(t *testing.T) {
	cluster := newRenderedCluster("fabric001-R01-T01", "fabric001-R01-T02", "fabric001-R02-T01")
	for _, nodeID := range []string{"fabric001-R01-T01", "fabric001-R01-T02", "fabric001-R02-T01"} {
		if err := cluster.SetNodeDomain(nodeID, "fabric001"); err != nil {
			t.Fatalf("SetNodeDomain(%s): %v", nodeID, err)
		}
	}
	for nodeID, rack := range map[string]string{
		"fabric001-R01-T01": "fabric001-R01",
		"fabric001-R01-T02": "fabric001-R01",
		"fabric001-R02-T01": "fabric001-R02",
	} {
		if err := cluster.SetNodeRack(nodeID, rack); err != nil {
			t.Fatalf("SetNodeRack(%s): %v", nodeID, err)
		}
	}

	response, err := cluster.ResolveCommand("fabric001-R01-T01", "scontrol show topology")
	if err != nil {
		t.Fatalf("ResolveCommand show topology failed: %v", err)
	}
	for _, want := range []string{
		"BlockName=fabric001-R01 BlockIndex=0 Nodes=fabric001-R01-T01,fabric001-R01-T02 BlockSize=2",
		"BlockName=fabric001-R02 BlockIndex=1 Nodes=fabric001-R02-T01 BlockSize=1",
	} {
		if !strings.Contains(response.Stdout, want) {
			t.Errorf("show topology stdout = %q, want %s", response.Stdout, want)
		}
	}
}

func TestReservationEffectiveStateUsesLifecycleTimes(t *testing.T) {
	// Slurm times carry no zone, so the simulator reads them as local time.
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
	tests := []struct {
		name        string
		reservation Reservation
		want        ReservationState
	}{
		{
			name: "pending before start",
			reservation: Reservation{
				StartTime: "2099-01-01T00:00:00",
				Duration:  "01:00:00",
			},
			want: ReservationPending,
		},
		{
			name: "active inside duration",
			reservation: Reservation{
				StartTime: "2025-12-31T23:00:00",
				Duration:  "02:00:00",
			},
			want: ReservationActive,
		},
		{
			name: "inactive after end",
			reservation: Reservation{
				StartTime: "2025-12-31T20:00:00",
				EndTime:   "2025-12-31T21:00:00",
			},
			want: ReservationInactive,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.reservation.EffectiveState(now); got != tc.want {
				t.Fatalf("EffectiveState = %q, want %q", got, tc.want)
			}
		})
	}
}

// slurmTimeJSON is the part of Slurm's JSON time object the renderer varies.
type slurmTimeJSON struct {
	Set    bool  `json:"set"`
	Number int64 `json:"number"`
}

func timeNowForTest() time.Time {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
}

func TestResolveCommandCoversCanaryResourceAndNetworkCommands(t *testing.T) {
	cluster := newRenderedCluster("node-1")

	cases := []struct {
		name    string
		command string
		want    string
	}{
		{
			name:    "resource check",
			command: "free -h && df -h / && uptime",
			want:    "Filesystem",
		},
		{
			name:    "network ping",
			command: "ping -c 3 8.8.8.8 && ping -c 3 nvcr.io",
			want:    "0% packet loss",
		},
		{
			name:    "service liveness",
			command: "systemctl is-active sshd && systemctl is-active systemd-networkd",
			want:    "active\nactive\n",
		},
		{
			name:    "canary submit",
			command: "sbatch /tmp/canary.sh",
			want:    "Submitted batch job",
		},
		{
			name:    "canary poll",
			command: "bash /tmp/poll.sh",
			want:    `"status":"COMPLETED"`,
		},
		{
			name:    "slurm conf env",
			command: "echo $SLURM_CONF",
			want:    "/etc/slurm/slurm.conf",
		},
		{
			name:    "shared install marker",
			command: "ls /cm/shared",
			want:    "hobbits",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			response, err := cluster.ResolveCommand("node-1", tc.command)
			if err != nil {
				t.Fatalf("ResolveCommand failed: %v", err)
			}
			if !strings.Contains(response.Stdout, tc.want) {
				t.Fatalf("Stdout = %q, want %q", response.Stdout, tc.want)
			}
		})
	}
}

func TestResolveCommandCoversHardwareTriageCommands(t *testing.T) {
	cluster := newRenderedCluster("node-1")

	cases := []string{
		"lshw -C display",
		"modinfo nvidia",
		"sudo mst status -v",
		"lstopo",
		"sudo nvme list",
		"dmesg | grep -i ipmi | tail -n 50",
		"lsmod | grep ipmi",
		"sudo ipmitool sensor list",
		"sudo ipmitool fru print",
		"sudo ipmitool lan print",
		"ipmitool -H node-bmc -U admin chassis bootparam get 5",
	}

	for _, command := range cases {
		t.Run(command, func(t *testing.T) {
			response, err := cluster.ResolveCommand("node-1", command)
			if err != nil {
				t.Fatalf("ResolveCommand failed: %v", err)
			}
			if response.ExitCode != 0 {
				t.Fatalf("ExitCode = %d, want 0", response.ExitCode)
			}
		})
	}
}

func TestResolveCommandCoversRunnerAndNoopCommands(t *testing.T) {
	cluster := newRenderedCluster("node-1")

	cases := []string{
		"/opt/bin/wrappers/nvcloudhealth -config=dcgmi",
		"wfrun exec -- multiperf",
		"wfrun exec -- multinccl",
		"imex-check",
		"prolog",
		"epilog",
		"ls /automation",
	}

	for _, command := range cases {
		t.Run(command, func(t *testing.T) {
			response, err := cluster.ResolveCommand("node-1", command)
			if err != nil {
				t.Fatalf("ResolveCommand failed: %v", err)
			}
			if response.ExitCode != 0 {
				t.Fatalf("ExitCode = %d, want 0", response.ExitCode)
			}
		})
	}
}

func TestResolveCommandCoversGPUQueryVariants(t *testing.T) {
	cluster := newRenderedCluster("node-1")
	if err := cluster.InjectScenario("node-1", gpuNVLinkScenario()); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	response, err := cluster.ResolveCommand("node-1", "nvidia-smi --query-gpu=count --format=csv,noheader | head -1")
	if err != nil {
		t.Fatalf("ResolveCommand GPU count query failed: %v", err)
	}
	if response.Stdout != "8\n" {
		t.Fatalf("Stdout = %q, want 8", response.Stdout)
	}

	response, err = cluster.ResolveCommand("node-1", "nvidia-smi --query-gpu=name,driver_version --format=csv,noheader")
	if err != nil {
		t.Fatalf("ResolveCommand GPU name query failed: %v", err)
	}
	if !strings.Contains(response.Stdout, "NVIDIA H100, 555.00.00") {
		t.Fatalf("Stdout = %q, want GPU model and driver", response.Stdout)
	}
}

func TestResolveCommandReplaysSampleMode(t *testing.T) {
	dir := t.TempDir()
	samplePath := filepath.Join(dir, "nvidia-smi-q.json")
	if err := os.WriteFile(samplePath, []byte(`{"stdout":"sample output\n","exit_code":0}`), 0o600); err != nil {
		t.Fatalf("WriteFile sample failed: %v", err)
	}

	scenario := gpuNVLinkScenario()
	scenario.BaseDir = dir
	scenario.Commands = map[string]CommandMode{
		"nvidia-smi -q": CommandModeSample,
	}
	scenario.Samples = []Sample{{
		Command: "nvidia-smi -q",
		State:   "gpu_triage",
		Path:    "nvidia-smi-q.json",
	}}
	cluster := newRenderedCluster("node-1")
	if err := cluster.InjectScenario("node-1", scenario); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	response, err := cluster.ResolveCommand("node-1", "nvidia-smi -q")
	if err != nil {
		t.Fatalf("ResolveCommand sample failed: %v", err)
	}
	if response.Stdout != "sample output\n" {
		t.Fatalf("sample stdout = %q, want sample output", response.Stdout)
	}
}

func TestActionFailureEffects(t *testing.T) {
	cluster := newRenderedCluster("node-1")
	scenario := &Scenario{
		ID:           "gpu-reset-fails",
		InitialState: "triage",
		OutcomeMode:  OutcomeModeProbabilistic,
		NodeState: NodeTemplate{
			SlurmState:    SlurmDrained,
			GPUCount:      8,
			GPUModel:      "NVIDIA H100",
			FailingChecks: []string{"hw_drv_gpu_ecc_error"},
			Faults: []Fault{{
				ID:        "gpu.xid_149",
				Kind:      "gpu",
				Component: "GPU3",
			}},
		},
		Actions: []Action{{
			Name:               "gpu reset",
			Kind:               ActionGPUReset,
			From:               []StateID{"triage"},
			To:                 "post_gpu_reset",
			SuccessProbability: probability(0),
			CommandsAny:        []string{"nvidia-smi --gpu-reset"},
			OnSuccess: Effects{
				ClearFaults:   []string{"gpu.xid_149"},
				ClearChecks:   []string{"hw_drv_gpu_ecc_error"},
				RecordAttempt: "gpu_reset",
			},
			OnFailure: Effects{
				To:            "triage",
				RecordAttempt: "gpu_reset",
			},
		}},
	}
	if err := cluster.InjectScenario("node-1", scenario); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	result, err := cluster.ApplySSHCommand("node-1", "sudo nvidia-smi --gpu-reset")
	if err != nil {
		t.Fatalf("ApplySSHCommand failed: %v", err)
	}
	if !result.Matched || result.Succeeded {
		t.Fatalf("result = %+v, want matched failure", result)
	}
	node, _ := cluster.GetNode("node-1")
	if node.State != "triage" {
		t.Fatalf("State = %q, want triage", node.State)
	}
	if !node.HasFault("gpu.xid_149") || !node.IsCheckFailing("hw_drv_gpu_ecc_error") {
		t.Fatalf("failure effects should not clear the GPU fault/check")
	}
	if got := node.Attempts["gpu_reset"]; got != 1 {
		t.Fatalf("gpu_reset attempts = %d, want 1", got)
	}
}

func TestFixedOutcomeModesIgnoreProbabilities(t *testing.T) {
	successCluster := NewClusterState("node-1")
	successScenario := &Scenario{
		ID:           "fixed-success",
		InitialState: "triage",
		OutcomeMode:  OutcomeModeFixedSuccess,
		Actions: []Action{{
			Name:               "gpu reset",
			Kind:               ActionGPUReset,
			From:               []StateID{"triage"},
			To:                 "post_reset",
			CommandsAny:        []string{"nvidia-smi --gpu-reset"},
			SuccessProbability: probability(0),
			OnSuccess: Effects{
				RecordAttempt: "success",
			},
			OnFailure: Effects{
				RecordAttempt: "failure",
			},
		}},
	}
	if err := successCluster.InjectScenario("node-1", successScenario); err != nil {
		t.Fatalf("InjectScenario fixed success failed: %v", err)
	}
	result, err := successCluster.ApplySSHCommand("node-1", "sudo nvidia-smi --gpu-reset")
	if err != nil {
		t.Fatalf("ApplySSHCommand fixed success failed: %v", err)
	}
	if !result.Succeeded {
		t.Fatalf("fixed_success result = %+v, want success even with success_probability=0", result)
	}

	failureCluster := NewClusterState("node-1")
	failureScenario := &Scenario{
		ID:           "fixed-failure",
		InitialState: "triage",
		OutcomeMode:  OutcomeModeFixedFailure,
		Actions: []Action{{
			Name:               "gpu reset",
			Kind:               ActionGPUReset,
			From:               []StateID{"triage"},
			To:                 "post_reset",
			CommandsAny:        []string{"nvidia-smi --gpu-reset"},
			SuccessProbability: probability(1),
			OnFailure: Effects{
				To:            "triage",
				RecordAttempt: "failure",
			},
		}},
	}
	if injectErr := failureCluster.InjectScenario("node-1", failureScenario); injectErr != nil {
		t.Fatalf("InjectScenario fixed failure failed: %v", injectErr)
	}
	result, err = failureCluster.ApplySSHCommand("node-1", "sudo nvidia-smi --gpu-reset")
	if err != nil {
		t.Fatalf("ApplySSHCommand fixed failure failed: %v", err)
	}
	if result.Succeeded {
		t.Fatalf("fixed_failure result = %+v, want failure even with success_probability=1", result)
	}
}

func TestHealthcheckAndResumeActions(t *testing.T) {
	cluster := NewClusterState("node-1")
	if err := cluster.InjectScenario("node-1", gpuNVLinkScenario()); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}
	if _, err := cluster.ApplySSHCommand("node-1", "sudo nvidia-smi --gpu-reset"); err != nil {
		t.Fatalf("ApplySSHCommand GPU reset failed: %v", err)
	}

	result, err := cluster.ApplySSHCommand("node-1", "sudo /cm/shared/healthcheck/healthcheck.py -v --no-slurm")
	if err != nil {
		t.Fatalf("ApplySSHCommand healthcheck failed: %v", err)
	}
	if !result.Matched {
		t.Fatal("healthcheck action should match")
	}

	node, _ := cluster.GetNode("node-1")
	if node.State != "send_to_production" {
		t.Errorf("State = %q, want send_to_production", node.State)
	}
	if node.HasFault("gpu.xid_149") || node.HasFault("gpu.nvlink.inactive") {
		t.Fatalf("GPU faults should be cleared before return: %#v", node.Faults)
	}
	if got := node.Attempts["healthcheck"]; got != 1 {
		t.Errorf("healthcheck attempts = %d, want 1", got)
	}

	result, err = cluster.ApplyEvent(Event{Kind: ActionSlurmResume, NodeID: "node-1"})
	if err != nil {
		t.Fatalf("ApplyEvent resume failed: %v", err)
	}
	if !result.Matched {
		t.Fatal("resume action should match")
	}

	node, _ = cluster.GetNode("node-1")
	if node.ScenarioID != "" {
		t.Errorf("ScenarioID = %q, want empty", node.ScenarioID)
	}
	if node.State != "" {
		t.Errorf("State = %q, want empty", node.State)
	}
	if node.SlurmState != SlurmIdle {
		t.Errorf("SlurmState = %q, want idle", node.SlurmState)
	}
	if node.DrainReason != "" {
		t.Errorf("DrainReason = %q, want empty", node.DrainReason)
	}
	if node.Reservations["oos_triage_breakfix"] {
		t.Fatal("breakfix reservation should be removed")
	}
}

func TestCanonicalScenarioInputInitializesComponents(t *testing.T) {
	dir := t.TempDir()
	writeScenarioSample(t, dir, "samples/triage/nvidia-smi-q/001.json", `{"stdout":"sample nvidia-smi -q\n","exit_code":0}`)
	writeScenarioSample(t, dir, "samples/triage/dmesg-nvrm/001.json", `{"stdout":"sample dmesg NVRM\n","exit_code":0}`)
	configPath := filepath.Join(dir, "scenario.toml")
	config := []byte(`
id = "generic-gpu-service-failure"
tags = ["generic", "gpu", "service", "repair"]
initial_state = "triage"
outcome_mode = "probabilistic" # fixed_success | fixed_failure | probabilistic
seed = 12345
unmatched_command = "warn" # silent_success | warn | fail

[node_state]
slurm_state = "drained"
drain_reason = "[FACT] generic GPU/service failure"
gpu_count = 8
gpu_model = "NVIDIA H100"
failing_checks = [
  "hw_drv_gpu_ecc_error",
  "hw_drv_gpu_topology",
  "sw_sys_service_example",
]
reservations = ["oos_triage_breakfix"]

[[node_state.fault]]
id = "gpu.xid_149"
kind = "gpu"
component = "GPU3"

[[node_state.fault]]
id = "service.example.wedged"
kind = "service"
component = "example-service"

[commands]
"nvidia-smi" = "template"
"nvidia-smi -q" = "sample"
"dcgmi diag" = "state"
"healthcheck.py" = "state"
"scontrol show node" = "state"
"scontrol show reservation" = "state"
"systemctl status" = "state"
"dmesg | grep NVRM" = "sample"

[[sample]]
command = "nvidia-smi -q"
phase = "triage"
path = "samples/triage/nvidia-smi-q/001.json"

[[sample]]
command = "dmesg | grep NVRM"
phase = "triage"
path = "samples/triage/dmesg-nvrm/001.json"

[[action]]
name = "gpu reset"
kind = "repair.gpu_reset"
from = ["triage"]
to = "post_gpu_reset"
success_probability = 0.7

commands_any = [
  "nvidia-smi -r",
  "nvidia-smi --gpu-reset",
]

require_faults = ["gpu.xid_149"]
require_checks = ["hw_drv_gpu_ecc_error"]

[action.on_success]
clear_faults = ["gpu.xid_149"]
clear_checks = ["hw_drv_gpu_ecc_error"]
record_attempt = "gpu_reset"

[action.on_failure]
to = "triage"
record_attempt = "gpu_reset"

[[action]]
name = "restart example service"
kind = "repair.service_restart"
from = ["triage", "post_gpu_reset"]
to = "post_service_restart"
service = "example-service"
success_probability = 0.9

commands_any = [
  "systemctl restart example-service",
]

command_sequences = [
  [
    "systemctl stop example-service",
    "systemctl start example-service",
  ],
]

require_faults = ["service.example.wedged"]

[action.on_success]
clear_faults = ["service.example.wedged"]
clear_checks = ["sw_sys_service_example"]
record_attempt = "service_restart"

[action.on_failure]
to = "triage"
record_attempt = "service_restart"

[[action]]
name = "run validation healthcheck"
kind = "validation.healthcheck"
from = ["post_gpu_reset", "post_service_restart"]
to = "validated"

commands_any = [
  "healthcheck.py",
  "/cm/shared/healthcheck/healthcheck.py",
  "/opt/health-checks/healthcheck.py",
  "/opt/bin/wrappers/healthcheck",
]

require_checks_absent = [
  "hw_drv_gpu_ecc_error",
  "sw_sys_service_example",
]

[action.on_success]
record_attempt = "healthcheck"

[action.on_failure]
to = "triage"
record_attempt = "healthcheck"

[[action]]
name = "run dcgm validation"
kind = "validation.dcgmi_diag"
from = ["post_gpu_reset", "post_service_restart", "validated"]
to = "validated"

commands_any = [
  "dcgmi diag",
  "wfrun exec",
]

[action.on_success]
record_attempt = "dcgmi_diag"

[action.on_failure]
to = "triage"
set_failing_checks = ["hw_drv_gpu_ecc_error"]
record_attempt = "dcgmi_diag"

[[action]]
name = "drain node"
kind = "slurm.drain"
from = ["*"]
to = "triage"

commands_all = [
  "scontrol update",
  "state=DRAIN",
]

[action.on_success]
set_slurm_state = "drained"
drain_reason = "maestro requested drain"
add_reservations = ["oos_triage_breakfix"]

[[action]]
name = "resume node"
kind = "slurm.resume"
from = ["validated"]
to = "returned_to_production"

commands_any = [
  "state=RESUME",
  "state=IDLE",
  "state=UNDRAIN",
]

commands_all = [
  "scontrol update",
]

[action.on_success]
set_slurm_state = "idle"
clear_drain_reason = true
remove_reservations = ["oos_triage_breakfix"]
clear_all_faults = true
clear_all_checks = true
clear_scenario = true
`)
	if err := os.WriteFile(configPath, config, 0o600); err != nil {
		t.Fatalf("WriteFile scenario failed: %v", err)
	}

	scenario, err := LoadScenarioConfig(configPath)
	if err != nil {
		t.Fatalf("LoadScenarioConfig failed: %v", err)
	}
	if scenario.ID != "generic-gpu-service-failure" || scenario.InitialState != "triage" {
		t.Fatalf("scenario identity = %q/%q, want generic-gpu-service-failure/triage", scenario.ID, scenario.InitialState)
	}
	if scenario.OutcomeMode != OutcomeModeProbabilistic || scenario.Seed != 12345 || scenario.UnmatchedCommand != UnmatchedCommandWarn {
		t.Fatalf("scenario controls = %+v, want probabilistic seed 12345 warn", scenario)
	}
	if len(scenario.Tags) != 4 || len(scenario.Commands) != 8 || len(scenario.Samples) != 2 || len(scenario.Actions) != 6 {
		t.Fatalf("scenario shape tags=%d commands=%d samples=%d actions=%d, want 4/8/2/6", len(scenario.Tags), len(scenario.Commands), len(scenario.Samples), len(scenario.Actions))
	}
	if mode, _ := scenario.CommandMode("nvidia-smi -q"); mode != CommandModeSample {
		t.Fatalf("nvidia-smi -q mode = %q, want sample", mode)
	}
	if mode, _ := scenario.CommandMode("nvidia-smi"); mode != CommandModeTemplate {
		t.Fatalf("nvidia-smi mode = %q, want template", mode)
	}

	cluster := newRenderedCluster("node-1")
	err = cluster.InjectScenario("node-1", scenario)
	if err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}
	node, ok := cluster.GetNode("node-1")
	if !ok {
		t.Fatal("node-1 not found")
	}
	if node.ScenarioID != scenario.ID || node.State != "triage" {
		t.Fatalf("node scenario state = %q/%q, want scenario triage", node.ScenarioID, node.State)
	}
	if node.SlurmState != SlurmDrained || !node.SlurmFlags[SlurmFlagDrain] || !node.SlurmFlags[SlurmFlagReserved] {
		t.Fatalf("node slurm state/flags = %q/%#v, want drained with DRAIN and RESERVED", node.SlurmState, node.SlurmFlags)
	}
	if node.DrainReason != "[FACT] generic GPU/service failure" || node.GPUCount != 8 || node.GPUModel != "NVIDIA H100" {
		t.Fatalf("node hardware/drain state = %+v, want configured values", node)
	}
	if len(node.FailingChecks) != 3 || !node.IsCheckFailing("hw_drv_gpu_ecc_error") || !node.IsCheckFailing("sw_sys_service_example") {
		t.Fatalf("node failing checks = %#v, want configured checks", node.FailingChecks)
	}
	if len(node.Faults) != 2 || !node.HasFault("gpu.xid_149") || !node.HasFault("service.example.wedged") {
		t.Fatalf("node faults = %#v, want gpu and service faults", node.Faults)
	}
	reservation, ok := cluster.GetReservation("oos_triage_breakfix")
	if !ok || !reservation.Nodes["node-1"] {
		t.Fatalf("reservation = %+v ok=%v, want node-1 in oos_triage_breakfix", reservation, ok)
	}

	response, err := cluster.ResolveCommand("node-1", "nvidia-smi")
	if err != nil {
		t.Fatalf("ResolveCommand nvidia-smi failed: %v", err)
	}
	if !strings.Contains(response.Stdout, "NVIDIA-SMI") || !strings.Contains(response.Stdout, "NVIDIA H100") {
		t.Fatalf("nvidia-smi stdout = %q, want rendered table", response.Stdout)
	}
	response, err = cluster.ResolveCommand("node-1", "nvidia-smi -q")
	if err != nil {
		t.Fatalf("ResolveCommand nvidia-smi sample failed: %v", err)
	}
	if response.Stdout != "sample nvidia-smi -q\n" {
		t.Fatalf("nvidia-smi sample stdout = %q, want sample", response.Stdout)
	}
	response, err = cluster.ResolveCommand("node-1", "dmesg | grep NVRM")
	if err != nil {
		t.Fatalf("ResolveCommand dmesg sample failed: %v", err)
	}
	if response.Stdout != "sample dmesg NVRM\n" {
		t.Fatalf("dmesg sample stdout = %q, want sample", response.Stdout)
	}
	response, err = cluster.ResolveCommand("node-1", "healthcheck.py")
	if err != nil {
		t.Fatalf("ResolveCommand healthcheck failed: %v", err)
	}
	assertHealthcheckSchema(t, response.Stdout, 4, 3, "hw_drv_gpu_ecc_error")
	response, err = cluster.ResolveCommand("node-1", "systemctl status example-service")
	if err != nil {
		t.Fatalf("ResolveCommand systemctl failed: %v", err)
	}
	assertResponse(t, response, "inactive", 3)
	response, err = cluster.ResolveCommand("node-1", "dcgmi diag")
	if err != nil {
		t.Fatalf("ResolveCommand dcgmi failed: %v", err)
	}
	assertResponse(t, response, "Fail", 1)
	response, err = cluster.ResolveCommand("node-1", "scontrol show node --json")
	if err != nil {
		t.Fatalf("ResolveCommand show node failed: %v", err)
	}
	for _, want := range []string{"DRAIN", "RESERVED", "oos_triage_breakfix"} {
		if !strings.Contains(response.Stdout, want) {
			t.Fatalf("show node stdout = %q, want %s", response.Stdout, want)
		}
	}
	response, err = cluster.ResolveCommand("node-1", "scontrol show reservation --json")
	if err != nil {
		t.Fatalf("ResolveCommand show reservation failed: %v", err)
	}
	if !strings.Contains(response.Stdout, "oos_triage_breakfix") || !strings.Contains(response.Stdout, "node-1") {
		t.Fatalf("show reservation stdout = %q, want reservation membership", response.Stdout)
	}
}

func writeScenarioSample(t *testing.T, baseDir string, relativePath string, content string) {
	t.Helper()
	path := filepath.Join(baseDir, relativePath)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("MkdirAll sample dir failed: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile sample failed: %v", err)
	}
}

func TestParseGenericScenarioExampleAndRunFlow(t *testing.T) {
	config := []byte(`
id = "generic-gpu-service-failure"
tags = ["generic", "gpu", "service", "repair"]
initial_state = "triage"
outcome_mode = "probabilistic"
seed = 12345
unmatched_command = "warn"
recovery_probability = 1.0
total_checks = 111

[node_state]
slurm_state = "drained"
drain_reason = "[FACT] generic GPU/service failure"
gpu_count = 8
gpu_model = "NVIDIA H100"
faulted_gpus = [3]
failing_checks = [
  "hw_drv_gpu_ecc_error",
  "hw_drv_gpu_topology",
  "sw_sys_service_example",
]
reservations = ["oos_triage_breakfix"]

[[node_state.fault]]
id = "gpu.xid_149"
kind = "gpu"
component = "GPU3"

[node_state.fault.metadata]
xid = "149"
severity = "transient"

[[node_state.fault]]
id = "service.example.wedged"
kind = "service"
component = "example-service"

[commands]
"nvidia-smi" = "state"
"healthcheck.py" = "state"
"scontrol show node" = "state"
"systemctl status" = "state"

[[action]]
name = "gpu reset"
kind = "repair.gpu_reset"
from = ["triage"]
to = "post_gpu_reset"
success_probability = 1.0
commands_any = ["nvidia-smi -r", "nvidia-smi --gpu-reset"]
require_faults = ["gpu.xid_149"]
require_checks = ["hw_drv_gpu_ecc_error"]

[action.on_success]
clear_faults = ["gpu.xid_149"]
clear_checks = ["hw_drv_gpu_ecc_error", "hw_drv_gpu_topology"]
record_attempt = "gpu_reset"

[action.on_failure]
to = "triage"
record_attempt = "gpu_reset"

[[action]]
name = "restart example service"
kind = "repair.service_restart"
from = ["triage", "post_gpu_reset"]
to = "post_service_restart"
service = "example-service"
success_probability = 1.0
commands_any = ["systemctl restart example-service"]
command_sequences = [["systemctl stop example-service", "systemctl start example-service"]]
require_faults = ["service.example.wedged"]

[action.on_success]
clear_faults = ["service.example.wedged"]
clear_checks = ["sw_sys_service_example"]
record_attempt = "service_restart"

[action.on_failure]
to = "triage"
record_attempt = "service_restart"

[[action]]
name = "run validation healthcheck"
kind = "validation.healthcheck"
from = ["post_gpu_reset", "post_service_restart"]
to = "validated"
commands_any = ["healthcheck.py", "/cm/shared/healthcheck/healthcheck.py"]
require_checks_absent = [
  "hw_drv_gpu_ecc_error",
  "hw_drv_gpu_topology",
  "sw_sys_service_example",
]

[action.on_success]
record_attempt = "healthcheck"

[action.on_failure]
to = "triage"
record_attempt = "healthcheck"

[[action]]
name = "resume node"
kind = "slurm.resume"
from = ["validated"]
to = "returned_to_production"
commands_any = ["state=RESUME", "state=IDLE", "state=UNDRAIN"]
commands_all = ["scontrol update"]

[action.on_success]
set_slurm_state = "idle"
clear_drain_reason = true
remove_reservations = ["oos_triage_breakfix"]
clear_all_faults = true
clear_all_checks = true
clear_scenario = true
`)

	scenario, err := ParseScenarioConfig(config)
	if err != nil {
		t.Fatalf("ParseScenarioConfig failed: %v", err)
	}
	cluster := newRenderedCluster("node-1")
	err = cluster.InjectScenario("node-1", scenario)
	if err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	response, err := cluster.ResolveCommand("node-1", "sudo nvidia-smi --gpu-reset")
	if err != nil {
		t.Fatalf("ResolveCommand gpu reset failed: %v", err)
	}
	if !response.Action.Matched || !response.Action.Succeeded {
		t.Fatalf("gpu reset action = %+v, want matched success", response.Action)
	}
	node, _ := cluster.GetNode("node-1")
	if node.State != "post_gpu_reset" || node.HasFault("gpu.xid_149") || node.IsCheckFailing("hw_drv_gpu_ecc_error") {
		t.Fatalf("node after gpu reset = %+v, want GPU fault/check cleared and post_gpu_reset", node)
	}

	response, err = cluster.ResolveCommand("node-1", "sudo systemctl restart example-service")
	if err != nil {
		t.Fatalf("ResolveCommand service restart failed: %v", err)
	}
	if !response.Action.Matched || response.Action.To != "post_service_restart" {
		t.Fatalf("service restart action = %+v, want post_service_restart", response.Action)
	}

	response, err = cluster.ResolveCommand("node-1", "sudo /cm/shared/healthcheck/healthcheck.py -v --no-slurm")
	if err != nil {
		t.Fatalf("ResolveCommand healthcheck failed: %v", err)
	}
	if response.ExitCode != 0 || !strings.Contains(response.Stdout, `"status":"PASS"`) {
		t.Fatalf("healthcheck response = %+v, want PASS", response)
	}

	response, err = cluster.ResolveCommand("node-1", "scontrol update NodeName=node-1 state=RESUME")
	if err != nil {
		t.Fatalf("ResolveCommand resume failed: %v", err)
	}
	if !response.Action.Matched {
		t.Fatalf("resume action = %+v, want matched", response.Action)
	}
	node, _ = cluster.GetNode("node-1")
	if node.ScenarioID != "" || node.SlurmState != SlurmIdle || node.DrainReason != "" {
		t.Fatalf("node after resume = %+v, want idle with cleared scenario/drain reason", node)
	}
}

func TestTopLevelFailingChecksNormalizeIntoNodeState(t *testing.T) {
	config := []byte(`
id = "top-level-failing-checks"
initial_state = "triage"
failing_checks = ["hw_drv_gpu_nvlink_active"]

[node_state]
slurm_state = "drained"
gpu_count = 8
gpu_model = "NVIDIA H100"
`)
	scenario, err := ParseScenarioConfig(config)
	if err != nil {
		t.Fatalf("ParseScenarioConfig failed: %v", err)
	}
	if scenario.InitialState != "triage" {
		t.Fatalf("InitialState = %q, want triage", scenario.InitialState)
	}
	if len(scenario.NodeState.FailingChecks) != 1 || scenario.NodeState.FailingChecks[0] != "hw_drv_gpu_nvlink_active" {
		t.Fatalf("FailingChecks = %#v, want top-level checks copied into node_state", scenario.NodeState.FailingChecks)
	}
	if len(scenario.Actions) != 0 {
		t.Fatalf("Actions count = %d, want no generated actions", len(scenario.Actions))
	}
}

func TestRendererRegistryAllowsPowerResetExtension(t *testing.T) {
	cluster := NewClusterState("node-1")
	powerReset := ActionKind("repair.power_reset")
	cluster.RegisterRenderer(powerReset, func(ctx RenderContext) (CommandResponse, bool, error) {
		return CommandResponse{Stdout: "power reset accepted for " + ctx.Node.ID + "\n"}, true, nil
	})

	response, err := cluster.ResolveEvent(Event{
		Kind:    powerReset,
		NodeID:  "node-1",
		Command: "bcm power reset node-1",
	})
	if err != nil {
		t.Fatalf("ResolveEvent failed: %v", err)
	}
	if response.Stdout != "power reset accepted for node-1\n" {
		t.Fatalf("Stdout = %q, want custom power reset renderer", response.Stdout)
	}
}

func TestRendererContextMemoizesNodeSnapshot(t *testing.T) {
	cluster := NewClusterState("node-2", "node-1")
	inspectCluster := ActionKind("inspect.cluster")
	usedSameSnapshot := false
	cluster.RegisterRenderer(inspectCluster, func(ctx RenderContext) (CommandResponse, bool, error) {
		first := ctx.Nodes()
		second := ctx.Nodes()
		usedSameSnapshot = len(first) == 2 && len(second) == 2 && &first[0] == &second[0]
		return CommandResponse{}, true, nil
	})

	if _, err := cluster.ResolveEvent(Event{
		Kind:    inspectCluster,
		NodeID:  "node-1",
		Command: "inspect cluster",
	}); err != nil {
		t.Fatalf("ResolveEvent failed: %v", err)
	}
	if !usedSameSnapshot {
		t.Fatal("renderer node snapshots were not memoized for one command")
	}
}

func TestParseActionScenarioConfig(t *testing.T) {
	config := []byte(`
id = "imex-failure"
tags = ["local", "imex", "service"]
initial_state = "triage"
recovery_probability = 1.0

[node_state]
slurm_state = "drained"
drain_reason = "[FACT] hw_drv_gpu_imex_topo: imex topology check failed"
gpu_count = 4
gpu_model = "NVIDIA GB200"
failing_checks = ["hw_drv_gpu_imex_topo"]

[[node_state.fault]]
id = "service.nvidia_imex.wedged"
kind = "service"
component = "nvidia-imex"

[[action]]
name = "restart imex service"
kind = "repair.service_restart"
from = ["triage"]
to = "post_imex_restart"
service = "nvidia-imex"
commands_any = ["systemctl restart nvidia-imex"]
command_sequences = [["systemctl stop nvidia-imex", "systemctl start nvidia-imex"]]
require_faults = ["service.nvidia_imex.wedged"]
clear_faults = ["service.nvidia_imex.wedged"]
clear_checks = ["hw_drv_gpu_imex_topo"]
record_attempt = "imex_restart"
`)

	scenario, err := ParseScenarioConfig(config)
	if err != nil {
		t.Fatalf("ParseScenarioConfig failed: %v", err)
	}
	if scenario.ID != "imex-failure" {
		t.Errorf("ID = %q, want imex-failure", scenario.ID)
	}
	if len(scenario.Actions) != 1 {
		t.Fatalf("action count = %d, want 1", len(scenario.Actions))
	}
	action := scenario.Actions[0]
	if action.Kind != ActionServiceRestart {
		t.Errorf("action kind = %q, want repair.service_restart", action.Kind)
	}
	if len(action.CommandSequences) != 1 || len(action.CommandSequences[0]) != 2 {
		t.Fatalf("command sequence not parsed: %#v", action.CommandSequences)
	}
}
