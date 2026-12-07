// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/rocs"
	rocsrender "github.com/dsx-ai-factory/remediation-orchestrator/rocs/render"
)

func TestQuickstartRecovery(t *testing.T) {
	for _, test := range []struct {
		name   string
		reset  string
		resume string
	}{
		{"documented", "nvidia-smi --gpu-reset", "scontrol update NodeName=gpu-node-01 State=RESUME"},
		{"short_reset", "nvidia-smi -r", "scontrol update NodeName=gpu-node-01 State=RESUME"},
		{"lowercase_resume", "nvidia-smi --gpu-reset", "scontrol update nodename=gpu-node-01 state=resume"},
		{"mixed_case_resume", "nvidia-smi --gpu-reset", "scontrol update NodeName=gpu-node-01 StAtE=ReSuMe"},
		{"selector_before_long_reset", "nvidia-smi -i 0 --gpu-reset", "scontrol update NodeName=gpu-node-01 State=RESUME"},
		{"selector_after_long_reset", "nvidia-smi --gpu-reset -i 0", "scontrol update NodeName=gpu-node-01 State=RESUME"},
		{"selector_before_short_reset", "nvidia-smi -i 0 -r", "scontrol update NodeName=gpu-node-01 State=RESUME"},
		{"idle", "nvidia-smi --gpu-reset", "scontrol update NodeName=gpu-node-01 State=IDLE"},
		{"undrain", "nvidia-smi --gpu-reset", "scontrol update NodeName=gpu-node-01 State=UNDRAIN"},
	} {
		t.Run(test.name, func(t *testing.T) {
			testQuickstartRecovery(t, test.reset, test.resume)
		})
	}
}

func testQuickstartRecovery(t *testing.T, resetCommand, resumeCommand string) {
	t.Helper()
	cluster, err := rocs.LoadClusterState("cluster.toml")
	if err != nil {
		t.Fatal(err)
	}
	rocsrender.RegisterDefaults(cluster)
	const nodeID = "gpu-node-01"
	node := func() rocs.NodeState {
		t.Helper()
		state, ok := cluster.GetNode(nodeID)
		if !ok {
			t.Fatal("example node is missing")
		}
		return state
	}
	run := func(command string, exitCode int) rocs.CommandResponse {
		t.Helper()
		response, err := cluster.ResolveCommand(nodeID, command)
		if err != nil {
			t.Fatalf("%s: %v", command, err)
		}
		if response.ExitCode != exitCode {
			t.Fatalf("%s: exit code = %d, want %d; stderr = %q", command, response.ExitCode, exitCode, response.Stderr)
		}
		return response
	}
	assertAction := func(response rocs.CommandResponse, from, to rocs.StateID) {
		t.Helper()
		if action := response.Action; !action.Matched || !action.Succeeded || action.From != from || action.To != to {
			t.Fatalf("action = %+v, want successful %s -> %s", action, from, to)
		}
	}
	assertUnknownFails := func() {
		t.Helper()
		before := node()
		response := run("unknown-example-command", 127)
		if !strings.Contains(response.Stderr, "unmatched simulator command") {
			t.Fatalf("unknown command stderr = %q", response.Stderr)
		}
		if after := node(); after.State != before.State || after.ScenarioID != before.ScenarioID || response.Action.Matched {
			t.Fatalf("unknown command changed scenario: before = %+v, after = %+v, action = %+v", before, after, response.Action)
		}
	}
	assertSlurmState := func(states []string, reason string) {
		t.Helper()
		response := run("scontrol show node gpu-node-01 --json", 0)
		var rendered struct {
			Nodes []struct {
				Name   string   `json:"name"`
				State  []string `json:"state"`
				Reason string   `json:"reason"`
			} `json:"nodes"`
		}
		if err := json.Unmarshal([]byte(response.Stdout), &rendered); err != nil {
			t.Fatal(err)
		}
		if len(rendered.Nodes) != 1 || rendered.Nodes[0].Name != nodeID || !slices.Equal(rendered.Nodes[0].State, states) || rendered.Nodes[0].Reason != reason {
			t.Fatalf("Slurm output = %s, want node %s in %v with reason %q", response.Stdout, nodeID, states, reason)
		}
	}

	if initial := node(); initial.State != "triage" || initial.ScenarioID != "gpu-reset-recovery" || initial.SlurmState != rocs.SlurmDrained || !initial.HasFault("gpu.reset_required") || !initial.IsCheckFailing("gpu_health") {
		t.Fatalf("unexpected initial state: %+v", initial)
	}
	assertSlurmState([]string{"IDLE", "DRAIN"}, "GPU validation failed")
	if response := run("dcgmi diag", 1); !strings.Contains(response.Stdout, "Fail") || response.Action.Matched {
		t.Fatalf("initial diagnostic = %+v", response)
	}
	assertUnknownFails()

	if response := run("nvidia-smi -L", 0); response.Action.Matched {
		t.Fatalf("GPU observation triggered an action: %+v", response.Action)
	}
	if observed := node(); observed.State != "triage" || observed.ScenarioID != "gpu-reset-recovery" || !observed.HasFault("gpu.reset_required") || !observed.IsCheckFailing("gpu_health") || observed.Attempts["gpu_reset"] != 0 {
		t.Fatalf("GPU observation changed the recovery scenario: %+v", observed)
	}

	assertAction(run(resetCommand, 0), "triage", "post_repair")
	if repaired := node(); repaired.State != "post_repair" || repaired.HasFault("gpu.reset_required") || !repaired.IsCheckFailing("gpu_health") || repaired.Attempts["gpu_reset"] != 1 {
		t.Fatalf("unexpected repaired state: %+v", repaired)
	}
	assertUnknownFails()

	if response := run("dcgmi diag", 0); !strings.Contains(response.Stdout, "Pass") {
		t.Fatalf("post-repair diagnostic = %+v", response)
	} else {
		assertAction(response, "post_repair", "validated")
	}
	if validated := node(); validated.State != "validated" || len(validated.Faults) != 0 || len(validated.FailingChecks) != 0 || validated.Attempts["gpu_reset"] != 1 || validated.Attempts["dcgmi_diag"] != 1 {
		t.Fatalf("unexpected validated state: %+v", validated)
	}
	assertUnknownFails()

	if response := run("scontrol update NodeName=gpu-node-01 State=DRAIN", 0); response.Action.Matched {
		t.Fatalf("drain triggered a recovery action: %+v", response.Action)
	}
	if drained := node(); drained.State != "validated" || drained.ScenarioID != "gpu-reset-recovery" || drained.SlurmState != rocs.SlurmDrained || drained.DrainReason != "GPU validation failed" || len(drained.Faults) != 0 || len(drained.FailingChecks) != 0 || drained.Attempts["gpu_reset"] != 1 || drained.Attempts["dcgmi_diag"] != 1 {
		t.Fatalf("drain completed the recovery scenario: %+v", drained)
	}

	assertAction(run(resumeCommand, 0), "validated", "in_service")
	// Completing the scenario clears its tracking fields after the transition.
	if resumed := node(); resumed.ScenarioID != "" || resumed.State != "" || resumed.SlurmState != rocs.SlurmIdle || resumed.DrainReason != "" || len(resumed.Faults) != 0 || len(resumed.FailingChecks) != 0 {
		t.Fatalf("unexpected resumed state: %+v", resumed)
	}
	if response := run("dcgmi diag", 0); !strings.Contains(response.Stdout, "Pass") || response.Action.Matched {
		t.Fatalf("final diagnostic = %+v", response)
	}
	assertSlurmState([]string{"IDLE"}, "")
	if final := node(); final.Attempts["gpu_reset"] != 1 || final.Attempts["dcgmi_diag"] != 1 {
		t.Fatalf("scenario actions executed more than once: %v", final.Attempts)
	}
}
