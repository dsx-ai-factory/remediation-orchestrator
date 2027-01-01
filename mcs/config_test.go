// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestNewClusterStateFromConfigUsesSlurmSnapshot(t *testing.T) {
	cluster, err := NewClusterStateFromConfig(ClusterConfig{
		ClusterID:   "example-cluster",
		GPUModel:    "NVIDIA H100",
		GPUsPerNode: 8,
		Nodes: []NodeConfig{
			{
				ID:                 "nvl72001-T01",
				ScontrolState:      []string{"ALLOCATED", "DRAIN"},
				ActiveReservations: []string{"oos_triage"},
				Partitions:         []string{"batch_long"},
				Reason:             "[A] testing",
				Domain:             "nvl72001",
				Rack:               "nvl72001-R01",
				GPUModel:           "GB200",
				GPUsPerNode:        4,
			},
		},
	})
	if err != nil {
		t.Fatalf("NewClusterStateFromConfig failed: %v", err)
	}

	node, ok := cluster.GetNode("nvl72001-T01")
	if !ok {
		t.Fatal("node not found")
	}
	if node.SlurmState != SlurmAlloc || !node.SlurmFlags[SlurmFlagDrain] {
		t.Fatalf("slurm state/flags = %s/%v", node.SlurmState, node.SlurmFlags)
	}
	if node.GPUModel != "GB200" || node.GPUCount != 4 {
		t.Fatalf("gpu = %q/%d, want GB200/4", node.GPUModel, node.GPUCount)
	}
	if !node.Reservations["oos_triage"] {
		t.Fatalf("reservations = %#v, want oos_triage", node.Reservations)
	}
	if domain, ok := cluster.GetDomainName("nvl72001-T01"); !ok || domain != "nvl72001" {
		t.Fatalf("domain = %q, %v; want nvl72001, true", domain, ok)
	}
	if rack, ok := cluster.GetRackName("nvl72001-T01"); !ok || rack != "nvl72001-R01" {
		t.Fatalf("rack = %q, %v; want nvl72001-R01, true", rack, ok)
	}
	if cluster.ClusterID() != "example-cluster" {
		t.Fatalf("ClusterID = %q, want example-cluster", cluster.ClusterID())
	}
}

func TestLoadClusterStateImportsConfigFileAndFault(t *testing.T) {
	dir := t.TempDir()
	scenarioDir := filepath.Join(dir, "scenario")
	if err := os.MkdirAll(scenarioDir, 0o755); err != nil {
		t.Fatalf("MkdirAll scenario: %v", err)
	}
	if err := os.WriteFile(filepath.Join(scenarioDir, "config.toml"), []byte(`
id = "gpu-fault"
initial_state = "triage"

[node_state]
slurm_state = "drained"
drain_reason = "GPU fault"
gpu_count = 8
gpu_model = "NVIDIA H100"
failing_checks = ["hw_drv_gpu_ecc_error"]

[[node_state.fault]]
id = "gpu.xid"
kind = "gpu"
component = "GPU0"

[[action]]
name = "resume node"
kind = "slurm.resume"
to = "returned"
commands_any = ["state=RESUME"]
`), 0o644); err != nil {
		t.Fatalf("WriteFile scenario: %v", err)
	}

	configPath := filepath.Join(dir, "cluster.toml")
	if err := os.WriteFile(configPath, []byte(`
cluster_id = "mcs-test"
gpu_model = "NVIDIA H100"
gpus_per_node = 8

[[node]]
id = "gpu-node-01"
scontrol_state = ["IDLE"]

[[fault]]
node = "gpu-node-01"
scenario = "scenario"
`), 0o644); err != nil {
		t.Fatalf("WriteFile config: %v", err)
	}

	cluster, err := LoadClusterState(configPath)
	if err != nil {
		t.Fatalf("LoadClusterState failed: %v", err)
	}
	node, ok := cluster.GetNode("gpu-node-01")
	if !ok {
		t.Fatal("node not found")
	}
	if node.ScenarioID != "gpu-fault" || node.State != "triage" {
		t.Fatalf("scenario state = %q/%q, want gpu-fault/triage", node.ScenarioID, node.State)
	}
	if node.SlurmState != SlurmDrained || node.DrainReason != "GPU fault" {
		t.Fatalf("slurm state/reason = %q/%q, want drained/GPU fault", node.SlurmState, node.DrainReason)
	}
	if !node.HasFault("gpu.xid") || !node.IsCheckFailing("hw_drv_gpu_ecc_error") {
		t.Fatalf("fault/check state not imported: faults=%v checks=%v", node.Faults, node.FailingChecks)
	}
}

func TestNewClusterStateFromConfigRejectsDuplicateSerial(t *testing.T) {
	_, err := NewClusterStateFromConfig(ClusterConfig{
		Nodes: []NodeConfig{{ID: "a", Serial: "S1"}, {ID: "b", Serial: "S1"}},
	})
	if err == nil || !strings.Contains(err.Error(), `serial "S1"`) {
		t.Fatalf("err = %v, want duplicate serial error", err)
	}
	_, err = NewClusterStateFromConfig(ClusterConfig{
		Nodes: []NodeConfig{{ID: "a"}, {ID: "b", Serial: "a"}},
	})
	if err == nil || !strings.Contains(err.Error(), `serial "a"`) {
		t.Fatalf("err = %v, want serial matching another node's ID rejected", err)
	}
}

func TestResolveNodeIDFollowsSerialChanges(t *testing.T) {
	cluster, err := NewClusterStateFromConfig(ClusterConfig{
		Nodes: []NodeConfig{{ID: "a", Serial: "S1"}, {ID: "b"}},
	})
	if err != nil {
		t.Fatalf("NewClusterStateFromConfig: %v", err)
	}
	if nodeID, ok := cluster.ResolveNodeID("S1"); !ok || nodeID != "a" {
		t.Fatalf("ResolveNodeID(S1) = %q, %v; want a", nodeID, ok)
	}
	if err := cluster.SetNodeSerial("a", "S2"); err != nil {
		t.Fatalf("SetNodeSerial: %v", err)
	}
	if err := cluster.SetNodeSerial("b", "S1"); err != nil {
		t.Fatalf("SetNodeSerial reusing a released serial: %v", err)
	}
	if nodeID, ok := cluster.ResolveNodeID("S1"); !ok || nodeID != "b" {
		t.Fatalf("ResolveNodeID(S1) = %q, %v; want b", nodeID, ok)
	}
	if err := cluster.CloneSlurmState([]NodeState{{ID: "a"}}, nil); err != nil {
		t.Fatalf("CloneSlurmState: %v", err)
	}
	if nodeID, ok := cluster.ResolveNodeID("S2"); ok {
		t.Fatalf("ResolveNodeID(S2) = %q after CloneSlurmState, want no node", nodeID)
	}
}

const topologyTestHeader = `cluster_id = "topo"
`

// clusterNodeView captures what a cluster holds per node so two clusters can
// be compared without depending on map ordering
func clusterNodeView(t *testing.T, cluster *ClusterState) map[string]string {
	t.Helper()
	view := map[string]string{}
	for _, node := range cluster.ListNodes() {
		domain, _ := cluster.GetDomainName(node.ID)
		rack, _ := cluster.GetRackName(node.ID)
		var reservations []string
		for name := range node.Reservations {
			reservations = append(reservations, name)
		}
		sort.Strings(reservations)
		view[node.ID] = strings.Join([]string{domain, rack, strings.Join(reservations, ",")}, "|")
	}
	return view
}

func TestTopologyMatchesExplicitNodes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		topology string
		counts   []int
		nodes    int
		domain   string
		rack     string
		node     string
	}{
		{
			name: "domain count",
			topology: `domain_count = 3
racks_per_domain = 2
nodes_per_rack = 4
domain_name_format = "mcs-stress-4d%03d"
rack_name_format = "%s-R%d"
node_name_format = "%s-T%02d"
active_reservations = ["oos_triage", "hold"]`,
			counts: []int{2, 2, 2},
			nodes:  4,
			domain: "mcs-stress-4d%03d", rack: "%s-R%d", node: "%s-T%02d",
		},
		{
			name: "rack counts per domain",
			topology: `rack_counts_per_domain = [1, 3, 2]
nodes_per_rack = 3
domain_name_format = "mcs-nvl576d%03d"
rack_name_format = "%s-R%d"
node_name_format = "%s-T%02d"`,
			counts: []int{1, 3, 2},
			nodes:  3,
			domain: "mcs-nvl576d%03d", rack: "%s-R%d", node: "%s-T%02d",
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			compact, err := ParseClusterConfig([]byte(topologyTestHeader + "[topology]\n" + tt.topology))
			if err != nil {
				t.Fatalf("ParseClusterConfig: %v", err)
			}
			var reservations []string
			if compact.Topology != nil {
				reservations = compact.Topology.ActiveReservations
			}
			explicit := ClusterConfig{ClusterID: "topo"}
			for d, rackCount := range tt.counts {
				domain := fmt.Sprintf(tt.domain, d+1)
				for r := 0; r < rackCount; r++ {
					rack := fmt.Sprintf(tt.rack, domain, r+1)
					for n := 0; n < tt.nodes; n++ {
						explicit.Nodes = append(explicit.Nodes, NodeConfig{
							ID:                 fmt.Sprintf(tt.node, rack, n+1),
							Domain:             domain,
							Rack:               rack,
							ActiveReservations: reservations,
						})
					}
				}
			}
			gotCluster, err := NewClusterStateFromConfig(compact)
			if err != nil {
				t.Fatalf("topology config: %v", err)
			}
			wantCluster, err := NewClusterStateFromConfig(explicit)
			if err != nil {
				t.Fatalf("explicit config: %v", err)
			}
			got, want := clusterNodeView(t, gotCluster), clusterNodeView(t, wantCluster)
			if len(got) != len(want) || len(want) == 0 {
				t.Fatalf("node count = %d, want %d (nonzero)", len(got), len(want))
			}
			for id, wantView := range want {
				if got[id] != wantView {
					t.Fatalf("node %s = %q, want %q", id, got[id], wantView)
				}
			}
		})
	}
}

func TestTopologyRefusals(t *testing.T) {
	t.Parallel()
	const formats = `
domain_name_format = "d%03d"
rack_name_format = "%s-R%d"
node_name_format = "%s-T%02d"`
	tests := []struct {
		name    string
		toml    string
		wantErr string
	}{
		{"both forms", "[topology]\ndomain_count = 2\nracks_per_domain = 1\nrack_counts_per_domain = [1, 1]\nnodes_per_rack = 2" + formats, "rack_counts_per_domain cannot be combined"},
		{"plus explicit nodes", "[topology]\ndomain_count = 1\nracks_per_domain = 1\nnodes_per_rack = 1" + formats + "\n[[node]]\nid = \"x\"", "cannot both be set"},
		{"zero domain count", "[topology]\ndomain_count = 0\nracks_per_domain = 1\nnodes_per_rack = 1" + formats, "topology.domain_count"},
		{"negative racks per domain", "[topology]\ndomain_count = 1\nracks_per_domain = -1\nnodes_per_rack = 1" + formats, "topology.racks_per_domain"},
		{"zero nodes per rack", "[topology]\ndomain_count = 1\nracks_per_domain = 1\nnodes_per_rack = 0" + formats, "topology.nodes_per_rack"},
		{"zero rack count entry", "[topology]\nrack_counts_per_domain = [2, 0]\nnodes_per_rack = 1" + formats, "topology.rack_counts_per_domain[1]"},
		{"missing domain format", "[topology]\ndomain_count = 1\nracks_per_domain = 1\nnodes_per_rack = 1\nrack_name_format = \"%s-R%d\"\nnode_name_format = \"%s-T%02d\"", "topology.domain_name_format"},
		{"missing rack format", "[topology]\ndomain_count = 1\nracks_per_domain = 1\nnodes_per_rack = 1\ndomain_name_format = \"d%03d\"\nnode_name_format = \"%s-T%02d\"", "topology.rack_name_format"},
		{"missing node format", "[topology]\ndomain_count = 1\nracks_per_domain = 1\nnodes_per_rack = 1\ndomain_name_format = \"d%03d\"\nrack_name_format = \"%s-R%d\"", "topology.node_name_format"},
		{"node count overflow", "[topology]\nrack_counts_per_domain = [2]\nnodes_per_rack = 4611686018427387904" + formats, "topology node count overflows"},
		{"duplicate ids", "[topology]\ndomain_count = 1\nracks_per_domain = 1\nnodes_per_rack = 2\ndomain_name_format = \"d%03d\"\nrack_name_format = \"%s-R%d\"\nnode_name_format = \"%[1]s\"", `duplicate node id "d001-R1"`},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := ParseClusterConfig([]byte(tt.toml))
			if err != nil {
				t.Fatalf("ParseClusterConfig: %v", err)
			}
			_, err = NewClusterStateFromConfig(cfg)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestTopologyHundredThousandNodes(t *testing.T) {
	t.Parallel()
	cfg, err := ParseClusterConfig([]byte(`[topology]
domain_count = 5556
racks_per_domain = 1
nodes_per_rack = 18
domain_name_format = "mcs-stress-4d%03d"
rack_name_format = "%s-R%d"
node_name_format = "%s-T%02d"`))
	if err != nil {
		t.Fatalf("ParseClusterConfig: %v", err)
	}
	cluster, err := NewClusterStateFromConfig(cfg)
	if err != nil {
		t.Fatalf("NewClusterStateFromConfig: %v", err)
	}
	if got, want := len(cluster.ListNodes()), 5556*18; got != want {
		t.Fatalf("node count = %d, want %d", got, want)
	}
}
