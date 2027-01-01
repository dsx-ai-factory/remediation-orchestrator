// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs_test

import (
	"testing"
	"time"

	. "github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

// resolveControl runs command on the control node, as the SSH bridge does for
// commands addressed to the Slurm controller.
func resolveControl(t *testing.T, cluster *ClusterState, command string) (CommandResponse, error) {
	t.Helper()
	event := ClassifySSHCommand("node-1", command)
	event.Control = true
	return cluster.ResolveEvent(event)
}

func chassisPower(host, state string) string {
	return "sudo ipmitool -H " + host + ".bmc -U admin -P $REDFISH_PASSWORD -L OPERATOR chassis power " + state
}

func TestChassisPowerCycleFromControlNode(t *testing.T) {
	now := timeNowForTest()
	cluster := newRenderedCluster("node-1", "node-2")
	cluster.SetClockForTest(func() time.Time { return now })

	if _, err := resolveControl(t, cluster, chassisPower("node-2", "off")); err != nil {
		t.Fatalf("chassis power off: %v", err)
	}
	if node, _ := cluster.GetNode("node-2"); !node.PoweredOff {
		t.Fatal("node-2 not powered off")
	}
	if node, _ := cluster.GetNode("node-1"); node.PoweredOff {
		t.Fatal("node-1 powered off, want only the -H target")
	}
	if _, err := cluster.ResolveCommand("node-2", "echo test"); err == nil {
		t.Fatal("echo test on a powered-off node succeeded, want unreachable")
	}

	if _, err := resolveControl(t, cluster, chassisPower("node-2", "on")); err != nil {
		t.Fatalf("chassis power on: %v", err)
	}
	now = now.Add(90 * time.Second)
	response, err := cluster.ResolveCommand("node-2", "cat /proc/uptime")
	if err != nil {
		t.Fatalf("cat /proc/uptime: %v", err)
	}
	assertResponse(t, response, "90.00 ", 0)
}

func TestChassisPowerOnWhileOnKeepsUptime(t *testing.T) {
	cluster := newRenderedCluster("node-1", "node-2")
	if _, err := resolveControl(t, cluster, chassisPower("node-2", "on")); err != nil {
		t.Fatalf("chassis power on: %v", err)
	}
	response, err := cluster.ResolveCommand("node-2", "cat /proc/uptime")
	if err != nil {
		t.Fatalf("cat /proc/uptime: %v", err)
	}
	assertResponse(t, response, "604800.00 ", 0)
}

func TestChassisPowerRejectsUnknownHost(t *testing.T) {
	cluster := newRenderedCluster("node-1")
	if _, err := resolveControl(t, cluster, chassisPower("missing", "off")); err == nil {
		t.Fatal("chassis power off for an unknown host succeeded, want error")
	}
}

func TestPowerOnActionClearsScenarioFault(t *testing.T) {
	cluster := newRenderedCluster("node-1", "node-2")
	scenario := &Scenario{
		ID:           "gpu-fault-cleared-by-power-cycle",
		InitialState: "triage",
		NodeState: NodeTemplate{
			GPUCount:    8,
			FaultedGPUs: []int{3},
			Faults:      []Fault{{ID: "gpu.xid_79", Kind: "gpu", Component: "GPU3"}},
		},
		Actions: []Action{{
			Name:        "power cycle",
			Kind:        ActionPowerOn,
			From:        []StateID{"triage"},
			To:          "recovered",
			ClearFaults: []string{"gpu.xid_79"},
		}},
	}
	scenario.Normalize()
	if err := cluster.InjectScenario("node-2", scenario); err != nil {
		t.Fatalf("InjectScenario: %v", err)
	}

	for _, state := range []string{"off", "on"} {
		if _, err := resolveControl(t, cluster, chassisPower("node-2", state)); err != nil {
			t.Fatalf("chassis power %s: %v", state, err)
		}
	}
	node, _ := cluster.GetNode("node-2")
	if node.HasFault("gpu.xid_79") {
		t.Fatal("gpu.xid_79 survived the power cycle")
	}
	if node.State != "recovered" {
		t.Fatalf("state = %q, want recovered", node.State)
	}
}
