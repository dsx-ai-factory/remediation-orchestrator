// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package simcore

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	mcsrender "github.com/dsx-ai-factory/remediation-orchestrator/mcs/render"
)

func TestClusterCommandHandlerFallsBackForDirectClusterCommand(t *testing.T) {
	cluster := mcs.NewClusterState("gpu-node-03", "gpu-node-01")
	mcsrender.RegisterDefaults(cluster)
	handler := NewClusterCommandHandler(cluster)

	result := handler.HandleCommand("default", "scontrol show node --json --future")
	if result.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, stderr=%q", result.ExitCode, result.Stderr)
	}
	if !strings.Contains(result.Stdout, "gpu-node-01") || !strings.Contains(result.Stdout, "gpu-node-03") {
		t.Fatalf("scontrol output missing simulated nodes: %s", result.Stdout)
	}
}

func TestClusterCommandHandlerFallsBackForMCSControlNode(t *testing.T) {
	cluster := mcs.NewClusterState("gpu-node-03", "gpu-node-01")
	mcsrender.RegisterDefaults(cluster)
	handler := NewClusterCommandHandler(cluster)

	result := handler.HandleCommand("mcs-scontrol", "scontrol show node --json --future")
	if result.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, stderr=%q", result.ExitCode, result.Stderr)
	}
	if !strings.Contains(result.Stdout, "gpu-node-01") || !strings.Contains(result.Stdout, "gpu-node-03") {
		t.Fatalf("scontrol output missing simulated nodes: %s", result.Stdout)
	}
}

func TestClusterCommandHandlerNodeLocalAllocationsDoNotScaleWithCluster(t *testing.T) {
	newHandler := func(nodeCount int) *ClusterCommandHandler {
		nodeIDs := make([]string, nodeCount)
		for i := 0; i < nodeCount; i++ {
			nodeIDs[i] = fmt.Sprintf("node-%05d", i+1)
		}
		cluster := mcs.NewClusterState(nodeIDs...)
		mcsrender.RegisterDefaults(cluster)
		return NewClusterCommandHandler(cluster)
	}

	measure := func(handler *ClusterCommandHandler) float64 {
		return testing.AllocsPerRun(10, func() {
			result := handler.HandleCommand("default", "hostname")
			if result.ExitCode != 0 || result.Stdout != "node-00001\n" {
				t.Fatalf("hostname result = %+v, want node-00001", result)
			}
		})
	}

	oneNodeAllocs := measure(newHandler(1))
	tenThousandNodeAllocs := measure(newHandler(10_000))
	if tenThousandNodeAllocs > oneNodeAllocs*2+10 {
		t.Fatalf("10,000-node allocations = %.0f, want within a constant factor of 1-node allocations %.0f", tenThousandNodeAllocs, oneNodeAllocs)
	}
}

func TestClusterCommandHandlerPagedInventoryAllocationsDoNotScaleWithCluster(t *testing.T) {
	newHandler := func(nodeCount int) *ClusterCommandHandler {
		nodeIDs := make([]string, nodeCount)
		for i := range nodeIDs {
			nodeIDs[i] = fmt.Sprintf("node-%05d", i+1)
		}
		cluster := mcs.NewClusterState(nodeIDs...)
		cluster.SetClusterID("mcs-stress")
		mcsrender.RegisterDefaults(cluster)
		return NewClusterCommandHandler(cluster)
	}

	measure := func(handler *ClusterCommandHandler) float64 {
		return testing.AllocsPerRun(10, func() {
			result := handler.HandleCommand("default", "mcs-list-nodes --limit 1")
			if result.ExitCode != 0 || !strings.Contains(result.Stdout, `"datacenter_node_id":"node-00001"`) {
				t.Fatalf("paged inventory result = %+v, want node-00001", result)
			}
		})
	}

	oneNodeAllocs := measure(newHandler(1))
	tenThousandNodeAllocs := measure(newHandler(10_000))
	if tenThousandNodeAllocs > oneNodeAllocs*2+10 {
		t.Fatalf("10,000-node page allocations = %.0f, want within a constant factor of 1-node allocations %.0f", tenThousandNodeAllocs, oneNodeAllocs)
	}
}

func TestClusterCommandHandlerHandlesMCSListNodes(t *testing.T) {
	cluster := mcs.NewClusterState("gpu-node-02", "gpu-node-01")
	cluster.SetClusterID("mcs-demo")
	mcsrender.RegisterDefaults(cluster)
	handler := NewClusterCommandHandler(cluster)

	result := handler.HandleCommand("default", "mcs-list-nodes")
	if result.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, stderr=%q", result.ExitCode, result.Stderr)
	}

	var nodes []struct {
		DatacenterNodeID string   `json:"datacenter_node_id"`
		ClusterID        string   `json:"cluster_id"`
		Hostname         string   `json:"hostname"`
		IP               string   `json:"ip"`
		Tags             []string `json:"tags"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &nodes); err != nil {
		t.Fatalf("failed to unmarshal mcs-list-nodes output: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("nodes length = %d, want 2", len(nodes))
	}
	wantIPs := []string{"10.0.0.1", "10.0.0.2"}
	for i, node := range nodes {
		if node.ClusterID != "mcs-demo" {
			t.Fatalf("ClusterID = %q, want mcs-demo", node.ClusterID)
		}
		if node.Hostname == "" || node.DatacenterNodeID == "" {
			t.Fatalf("node missing identity: %+v", node)
		}
		if node.IP != wantIPs[i] {
			t.Fatalf("IP = %q, want %q", node.IP, wantIPs[i])
		}
		if slices.Contains(node.Tags, "scontrol") {
			t.Fatalf("Tags = %v, compute nodes should not be scontrol candidates", node.Tags)
		}
	}

	result = handler.HandleCommand("default", "mcs-list-nodes --limit 1 --after-node-id gpu-node-01")
	if result.ExitCode != 0 {
		t.Fatalf("paged ExitCode = %d, stderr=%q", result.ExitCode, result.Stderr)
	}
	nodes = nil
	if err := json.Unmarshal([]byte(result.Stdout), &nodes); err != nil {
		t.Fatalf("failed to unmarshal paged mcs-list-nodes output: %v", err)
	}
	if len(nodes) != 1 || nodes[0].DatacenterNodeID != "gpu-node-02" {
		t.Fatalf("paged nodes = %+v, want gpu-node-02", nodes)
	}
	if nodes[0].IP != "10.0.0.2" {
		t.Fatalf("paged node IP = %q, want stable IP 10.0.0.2", nodes[0].IP)
	}

	result = handler.HandleCommand("default", "mcs-list-nodes --limit 0")
	if result.ExitCode == 0 || !strings.Contains(result.Stderr, `invalid --limit "0"`) {
		t.Fatalf("invalid limit result = %+v", result)
	}
}

func TestClusterCommandHandlerMCSListNodesIPsStayValidPast65535Nodes(t *testing.T) {
	nodeIDs := make([]string, 65_537)
	for i := range nodeIDs {
		nodeIDs[i] = fmt.Sprintf("node-%05d", i+1)
	}
	cluster := mcs.NewClusterState(nodeIDs...)
	cluster.SetClusterID("mcs-stress")
	mcsrender.RegisterDefaults(cluster)
	handler := NewClusterCommandHandler(cluster)

	result := handler.HandleCommand("default", "mcs-list-nodes --limit 2 --after-node-id node-65534")
	if result.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, stderr=%q", result.ExitCode, result.Stderr)
	}
	var nodes []struct {
		Hostname string `json:"hostname"`
		IP       string `json:"ip"`
	}
	if err := json.Unmarshal([]byte(result.Stdout), &nodes); err != nil {
		t.Fatalf("failed to unmarshal mcs-list-nodes output: %v", err)
	}
	want := []struct{ Hostname, IP string }{
		{Hostname: "node-65535", IP: "10.0.255.255"},
		{Hostname: "node-65536", IP: "10.1.0.0"},
	}
	if len(nodes) != len(want) {
		t.Fatalf("nodes = %+v, want %+v", nodes, want)
	}
	for i, node := range nodes {
		if node.Hostname != want[i].Hostname || node.IP != want[i].IP {
			t.Fatalf("node %d = %+v, want %+v", i, node, want[i])
		}
	}
}

func TestClusterCommandHandlerTargetsNodeBySerial(t *testing.T) {
	cluster, err := mcs.NewClusterStateFromConfig(mcs.ClusterConfig{
		Nodes: []mcs.NodeConfig{{ID: "gpu-node-01", Serial: "S0001"}, {ID: "gpu-node-02"}},
	})
	if err != nil {
		t.Fatalf("NewClusterStateFromConfig: %v", err)
	}
	mcsrender.RegisterDefaults(cluster)
	handler := NewClusterCommandHandler(cluster)

	for _, target := range []string{"S0001", "gpu-node-01"} {
		if result := handler.HandleCommand(target, "hostname"); result.ExitCode != 0 || result.Stdout != "gpu-node-01\n" {
			t.Fatalf("hostname on %s = %+v, want gpu-node-01", target, result)
		}
	}
	if result := handler.HandleCommand("S0002", "hostname"); result.ExitCode == 0 {
		t.Fatalf("hostname on unknown serial = %+v, want an error", result)
	}

	var nodes []struct {
		DatacenterNodeID string `json:"datacenter_node_id"`
		Hostname         string `json:"hostname"`
	}
	if err := json.Unmarshal([]byte(handler.HandleCommand("default", "mcs-list-nodes").Stdout), &nodes); err != nil {
		t.Fatalf("unmarshal mcs-list-nodes: %v", err)
	}
	var got []string
	for _, node := range nodes {
		got = append(got, node.DatacenterNodeID+"/"+node.Hostname)
	}
	if want := []string{"S0001/gpu-node-01", "gpu-node-02/gpu-node-02"}; !slices.Equal(got, want) {
		t.Fatalf("registry nodes = %v, want %v", got, want)
	}

	// A caller pages after the last entry's datacenter node ID, here a serial.
	nodes = nil
	if err := json.Unmarshal([]byte(handler.HandleCommand("default", "mcs-list-nodes --after-node-id S0001").Stdout), &nodes); err != nil {
		t.Fatalf("unmarshal paged mcs-list-nodes: %v", err)
	}
	if len(nodes) != 1 || nodes[0].Hostname != "gpu-node-02" {
		t.Fatalf("nodes after S0001 = %+v, want gpu-node-02", nodes)
	}
}

func TestClusterCommandHandlerControlCommandsReachOnlyNamedNodes(t *testing.T) {
	cluster := mcs.NewClusterState("gpu-node-01", "gpu-node-02")
	mcsrender.RegisterDefaults(cluster)
	handler := NewClusterCommandHandler(cluster)
	for _, nodeID := range []string{"gpu-node-01", "gpu-node-02"} {
		err := cluster.InjectScenario(nodeID, &mcs.Scenario{
			ID:           "watch-scontrol",
			InitialState: "drained",
			Commands:     map[string]mcs.CommandMode{"scontrol show node": mcs.CommandModeSilentSuccess},
			Actions: []mcs.Action{
				{Name: "observe", Kind: mcs.ActionScontrolShow, From: []mcs.StateID{"drained"}, To: "observed"},
				{Name: "resume", Kind: mcs.ActionSlurmResume, From: []mcs.StateID{"drained"}, To: "resumed"},
			},
		})
		if err != nil {
			t.Fatalf("InjectScenario %s: %v", nodeID, err)
		}
	}
	states := func() []string {
		first, _ := cluster.GetNode("gpu-node-01")
		second, _ := cluster.GetNode("gpu-node-02")
		return []string{string(first.State), string(second.State)}
	}

	// Control commands run on gpu-node-01 without reaching its scenario.
	result := handler.HandleCommand(ControlNode, "scontrol show node --json")
	if result.ExitCode != 0 || !strings.Contains(result.Stdout, "gpu-node-02") {
		t.Fatalf("control scontrol show = %+v, want the cluster's nodes", result)
	}
	if result = handler.HandleCommand(ControlNode, "scontrol update state=RESUME"); result.ExitCode == 0 {
		t.Fatalf("control update without NodeName = %+v, want an error", result)
	}
	if got := states(); !slices.Equal(got, []string{"drained", "drained"}) {
		t.Fatalf("states = %v, want both drained", got)
	}

	if result = handler.HandleCommand(ControlNode, "scontrol update nodename=gpu-node-02 state=RESUME"); result.ExitCode != 0 {
		t.Fatalf("control resume = %+v", result)
	}
	if got := states(); !slices.Equal(got, []string{"drained", "resumed"}) {
		t.Fatalf("states = %v, want only gpu-node-02 resumed", got)
	}

	result = handler.HandleCommand("gpu-node-01", "scontrol show node --json")
	if result.ExitCode != 0 || result.Stdout != "" {
		t.Fatalf("node scontrol show = %+v, want the scenario's silent success", result)
	}
	if got := states(); !slices.Equal(got, []string{"observed", "resumed"}) {
		t.Fatalf("states = %v, want gpu-node-01 observed", got)
	}
}
