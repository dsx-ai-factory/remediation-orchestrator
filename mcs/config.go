// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs

import (
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// ClusterConfig is the TOML schema used to seed an in-memory MCS cluster.
type ClusterConfig struct {
	ClusterID    string              `toml:"cluster_id"`
	GPUModel     string              `toml:"gpu_model"`
	GPUsPerNode  int                 `toml:"gpus_per_node"`
	Nodes        []NodeConfig        `toml:"node"`
	Topology     *TopologyConfig     `toml:"topology"`
	Reservations []ReservationConfig `toml:"reservation"`
	Faults       []FaultConfig       `toml:"fault"`
}

// TopologyConfig describes a uniform cluster compactly, so the config stays a
// few lines at any size. It expands to the same NodeConfig entries an explicit
// [[node]] list would hold. Set either DomainCount and RacksPerDomain, or
// RackCountsPerDomain (one rack count per domain), not both
type TopologyConfig struct {
	DomainCount         int   `toml:"domain_count"`
	RacksPerDomain      int   `toml:"racks_per_domain"`
	RackCountsPerDomain []int `toml:"rack_counts_per_domain"`
	NodesPerRack        int   `toml:"nodes_per_rack"`
	// DomainNameFormat takes the 1-based domain number, RackNameFormat the
	// domain name then the 1-based rack number, NodeNameFormat the rack name
	// then the 1-based node number
	DomainNameFormat   string   `toml:"domain_name_format"`
	RackNameFormat     string   `toml:"rack_name_format"`
	NodeNameFormat     string   `toml:"node_name_format"`
	ActiveReservations []string `toml:"active_reservations"`
}

type NodeConfig struct {
	ID string `toml:"id"`
	// Serial is the node's datacenter node ID when it differs from its
	// hostname, which is ID. Commands may target the node by either.
	Serial             string   `toml:"serial"`
	GPUModel           string   `toml:"gpu_model"`
	GPUsPerNode        int      `toml:"gpus_per_node"`
	Partitions         []string `toml:"partitions"`
	ScontrolState      []string `toml:"scontrol_state"`
	ActiveReservations []string `toml:"active_reservations"`
	Reason             string   `toml:"reason"`
	Domain             string   `toml:"domain"`
	Rack               string   `toml:"rack"`
	Stale              bool     `toml:"stale"`
}

type ReservationConfig struct {
	Name  string   `toml:"name"`
	Nodes []string `toml:"nodes"`
	Flags []string `toml:"flags"`
}

type FaultConfig struct {
	Node     string `toml:"node"`
	Scenario string `toml:"scenario"`
}

// ClusterStateConfigOptions controls how a ClusterConfig is converted into a
// ClusterState.
type ClusterStateConfigOptions struct {
	// ScenarioBaseDir is used to resolve relative [[fault]].scenario paths.
	// LoadClusterState defaults this to the directory containing the config.
	ScenarioBaseDir string
	// ObjectStoreUploader, if set, lets the veracity renderer write results
	// directly to an object store for submits that carry no --upload-policy.
	// Nil is a valid, common state (no local RustFS configured).
	ObjectStoreUploader ObjectStoreUploader
}

func LoadClusterConfig(configPath string) (ClusterConfig, error) {
	data, readErr := os.ReadFile(configPath)
	if readErr != nil {
		return ClusterConfig{}, fmt.Errorf("reading config: %w", readErr)
	}
	return ParseClusterConfig(data)
}

func ParseClusterConfig(data []byte) (ClusterConfig, error) {
	var cfg ClusterConfig
	if parseErr := toml.Unmarshal(data, &cfg); parseErr != nil {
		return ClusterConfig{}, fmt.Errorf("parsing config: %w", parseErr)
	}
	return cfg, nil
}

func LoadClusterState(configPath string) (*ClusterState, error) {
	return LoadClusterStateWithOptions(configPath, ClusterStateConfigOptions{})
}

func LoadClusterStateWithOptions(configPath string, opts ClusterStateConfigOptions) (*ClusterState, error) {
	cfg, err := LoadClusterConfig(configPath)
	if err != nil {
		return nil, err
	}
	if opts.ScenarioBaseDir == "" {
		opts.ScenarioBaseDir = filepath.Dir(configPath)
	}
	cluster, err := NewClusterStateFromConfigWithOptions(cfg, opts)
	if err != nil {
		return nil, fmt.Errorf("loading cluster state from %s: %w", configPath, err)
	}
	return cluster, nil
}

func NewClusterStateFromConfig(cfg ClusterConfig) (*ClusterState, error) {
	return NewClusterStateFromConfigWithOptions(cfg, ClusterStateConfigOptions{})
}

func NewClusterStateFromConfigWithOptions(cfg ClusterConfig, opts ClusterStateConfigOptions) (*ClusterState, error) {
	cluster, err := buildClusterState(cfg)
	if err != nil {
		return nil, err
	}
	cluster.SetObjectStoreUploader(opts.ObjectStoreUploader)
	for _, fault := range cfg.Faults {
		if fault.Node == "" {
			return nil, fmt.Errorf("fault node is required")
		}
		if fault.Scenario == "" {
			return nil, fmt.Errorf("fault scenario is required for node %q", fault.Node)
		}
		scenarioPath := resolveClusterConfigPath(opts.ScenarioBaseDir, fault.Scenario)
		scenario, loadErr := LoadClusterScenario(scenarioPath)
		if loadErr != nil {
			return nil, fmt.Errorf("loading scenario for node %s: %w", fault.Node, loadErr)
		}
		if injectErr := cluster.InjectScenario(fault.Node, scenario); injectErr != nil {
			return nil, fmt.Errorf("injecting scenario for node %s: %w", fault.Node, injectErr)
		}
	}
	return cluster, nil
}

func buildClusterState(cfg ClusterConfig) (*ClusterState, error) {
	if cfg.GPUModel == "" {
		cfg.GPUModel = "NVIDIA H100"
	}
	if cfg.GPUsPerNode == 0 {
		cfg.GPUsPerNode = 8
	}

	nodes, err := cfg.expandedNodes()
	if err != nil {
		return nil, err
	}

	snapshots := make([]SlurmNodeSnapshot, 0, len(nodes))
	for _, node := range nodes {
		if node.ID == "" {
			return nil, fmt.Errorf("node id is required")
		}
		state := node.ScontrolState
		if len(state) == 0 {
			state = []string{"IDLE"}
		}
		partitions := node.Partitions
		if len(partitions) == 0 {
			partitions = []string{"batch"}
		}
		snapshots = append(snapshots, SlurmNodeSnapshot{
			NodeID:             node.ID,
			ScontrolState:      append([]string(nil), state...),
			ActiveReservations: append([]string(nil), node.ActiveReservations...),
			Partitions:         append([]string(nil), partitions...),
			Stale:              node.Stale,
			Reason:             node.Reason,
			Domain:             node.Domain,
			Rack:               node.Rack,
		})
	}

	cluster := NewClusterState()
	if err := cluster.CloneSlurmSnapshot(snapshots, reservationConfigsToClusterState(cfg.Reservations)); err != nil {
		return nil, err
	}
	if cfg.ClusterID != "" {
		cluster.SetClusterID(cfg.ClusterID)
	}
	for _, node := range nodes {
		gpuModel := node.GPUModel
		if gpuModel == "" {
			gpuModel = cfg.GPUModel
		}
		gpuCount := node.GPUsPerNode
		if gpuCount == 0 {
			gpuCount = cfg.GPUsPerNode
		}
		if err := cluster.SetNodeHardware(node.ID, gpuCount, gpuModel); err != nil {
			return nil, err
		}
		if node.Serial != "" {
			if err := cluster.SetNodeSerial(node.ID, node.Serial); err != nil {
				return nil, err
			}
		}
	}
	return cluster, nil
}

// expandedNodes returns the explicit nodes, or the nodes that [topology]
// expands to, so both take the same build path
func (cfg ClusterConfig) expandedNodes() ([]NodeConfig, error) {
	if cfg.Topology == nil {
		return cfg.Nodes, nil
	}
	if len(cfg.Nodes) > 0 {
		return nil, fmt.Errorf("[topology] and [[node]] entries cannot both be set")
	}
	return cfg.Topology.expand()
}

func (t TopologyConfig) expand() ([]NodeConfig, error) {
	if t.NodesPerRack <= 0 {
		return nil, fmt.Errorf("topology.nodes_per_rack must be > 0, got %d", t.NodesPerRack)
	}
	for _, f := range []struct{ key, value string }{
		{"domain_name_format", t.DomainNameFormat},
		{"rack_name_format", t.RackNameFormat},
		{"node_name_format", t.NodeNameFormat},
	} {
		if f.value == "" {
			return nil, fmt.Errorf("topology.%s is required", f.key)
		}
	}

	var rackCounts []int
	switch {
	case len(t.RackCountsPerDomain) > 0:
		if t.DomainCount != 0 || t.RacksPerDomain != 0 {
			return nil, fmt.Errorf("topology.rack_counts_per_domain cannot be combined with domain_count or racks_per_domain")
		}
		for i, count := range t.RackCountsPerDomain {
			if count <= 0 {
				return nil, fmt.Errorf("topology.rack_counts_per_domain[%d] must be > 0, got %d", i, count)
			}
		}
		rackCounts = t.RackCountsPerDomain
	default:
		if t.DomainCount <= 0 {
			return nil, fmt.Errorf("topology.domain_count must be > 0, got %d", t.DomainCount)
		}
		if t.RacksPerDomain <= 0 {
			return nil, fmt.Errorf("topology.racks_per_domain must be > 0, got %d", t.RacksPerDomain)
		}
		rackCounts = make([]int, t.DomainCount)
		for i := range rackCounts {
			rackCounts[i] = t.RacksPerDomain
		}
	}

	total := 0
	for _, count := range rackCounts {
		// the node slice is allocated up front, so an overflowing count must
		// refuse here rather than panic in make
		if count > (math.MaxInt-total)/t.NodesPerRack {
			return nil, fmt.Errorf("topology node count overflows: racks times nodes_per_rack %d is too large", t.NodesPerRack)
		}
		total += count * t.NodesPerRack
	}
	nodes := make([]NodeConfig, 0, total)
	seen := make(map[string]struct{}, total)
	for d, rackCount := range rackCounts {
		domain := fmt.Sprintf(t.DomainNameFormat, d+1)
		for r := 0; r < rackCount; r++ {
			rack := fmt.Sprintf(t.RackNameFormat, domain, r+1)
			for n := 0; n < t.NodesPerRack; n++ {
				id := fmt.Sprintf(t.NodeNameFormat, rack, n+1)
				if id == "" {
					return nil, fmt.Errorf("topology.node_name_format generated an empty node id")
				}
				// A format missing its verbs repeats the same id, which would
				// silently collapse nodes
				if _, dup := seen[id]; dup {
					return nil, fmt.Errorf("topology generated duplicate node id %q; check the name formats", id)
				}
				seen[id] = struct{}{}
				nodes = append(nodes, NodeConfig{
					ID:                 id,
					Domain:             domain,
					Rack:               rack,
					ActiveReservations: t.ActiveReservations,
				})
			}
		}
	}
	return nodes, nil
}

func reservationConfigsToClusterState(configs []ReservationConfig) []Reservation {
	reservations := make([]Reservation, 0, len(configs))
	for _, cfg := range configs {
		nodes := make(map[string]bool, len(cfg.Nodes))
		for _, nodeID := range cfg.Nodes {
			if nodeID != "" {
				nodes[nodeID] = true
			}
		}
		flags := make(map[SlurmFlag]bool, len(cfg.Flags))
		for _, flag := range cfg.Flags {
			if flag != "" {
				flags[SlurmFlag(flag)] = true
			}
		}
		reservations = append(reservations, Reservation{
			Name:  cfg.Name,
			Nodes: nodes,
			Flags: flags,
		})
	}
	return reservations
}

// LoadClusterScenario loads a scenario file, or the config.toml in a scenario
// directory.
func LoadClusterScenario(path string) (*Scenario, error) {
	info, err := os.Stat(path)
	if err == nil && info.IsDir() {
		path = filepath.Join(path, "config.toml")
	}
	return LoadScenarioConfig(path)
}

func resolveClusterConfigPath(baseDir, path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	if baseDir != "" {
		candidate := filepath.Join(baseDir, path)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return path
}
