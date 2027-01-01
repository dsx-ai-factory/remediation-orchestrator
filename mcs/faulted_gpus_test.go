// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs

import "testing"

// FaultedGPUs is seeded from the scenario template. Action effects must clear
// it when they clear the last GPU fault, and only then, or nvidia-smi keeps
// rendering ERR GPUs after the scenario declared the fault repaired.
func TestClearingGPUFaultsClearsFaultedGPUs(t *testing.T) {
	gpuFault := Fault{ID: "gpu.xid_149", Kind: "gpu", Component: "GPU3"}
	secondGPUFault := Fault{ID: "gpu.ecc", Kind: "gpu", Component: "GPU1"}
	storageFault := Fault{ID: "disk.failed", Kind: "storage", Component: "nvme0"}

	tests := []struct {
		name            string
		faults          []Fault
		action          Action
		wantFaultedGPUs int
	}{
		{
			name:   "clearing the only gpu fault clears the surface",
			faults: []Fault{gpuFault},
			action: Action{
				Name: "reset", Kind: ActionGPUReset,
				From: []StateID{"triage"}, To: "done",
				CommandsAny: []string{"nvidia-smi -r"},
				ClearFaults: []string{gpuFault.ID},
			},
			wantFaultedGPUs: 0,
		},
		{
			name:   "clear_all_faults clears the surface",
			faults: []Fault{gpuFault, storageFault},
			action: Action{
				Name: "reset", Kind: ActionGPUReset,
				From: []StateID{"triage"}, To: "done",
				CommandsAny:    []string{"nvidia-smi -r"},
				ClearAllFaults: true,
			},
			wantFaultedGPUs: 0,
		},
		{
			name:   "clearing one of two gpu faults keeps the surface",
			faults: []Fault{gpuFault, secondGPUFault},
			action: Action{
				Name: "reset", Kind: ActionGPUReset,
				From: []StateID{"triage"}, To: "done",
				CommandsAny: []string{"nvidia-smi -r"},
				ClearFaults: []string{gpuFault.ID},
			},
			wantFaultedGPUs: 1,
		},
		{
			name:   "clearing a non-gpu fault keeps the surface",
			faults: []Fault{gpuFault, storageFault},
			action: Action{
				Name: "fix disk", Kind: ActionGPUReset,
				From: []StateID{"triage"}, To: "done",
				CommandsAny: []string{"nvidia-smi -r"},
				ClearFaults: []string{storageFault.ID},
			},
			wantFaultedGPUs: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cluster := NewClusterState("node-1")
			scenario := &Scenario{
				ID:           "faulted-gpus",
				InitialState: "triage",
				NodeState: NodeTemplate{
					GPUCount:    8,
					FaultedGPUs: []int{3},
					Faults:      tc.faults,
				},
				Actions: []Action{tc.action},
			}
			scenario.Normalize()
			if err := cluster.InjectScenario("node-1", scenario); err != nil {
				t.Fatalf("InjectScenario: %v", err)
			}

			if _, err := cluster.ResolveCommand("node-1", "nvidia-smi -r"); err != nil {
				t.Fatalf("ResolveCommand: %v", err)
			}

			node, ok := cluster.GetNode("node-1")
			if !ok {
				t.Fatal("node-1 not found")
			}
			if len(node.FaultedGPUs) != tc.wantFaultedGPUs {
				t.Errorf("FaultedGPUs = %v, want %d entries", node.FaultedGPUs, tc.wantFaultedGPUs)
			}
		})
	}
}
