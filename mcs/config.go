// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mcs

import (
	"fmt"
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
	Reservations []ReservationConfig `toml:"reservation"`
	Faults       []FaultConfig       `toml:"fault"`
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

	snapshots := make([]SlurmNodeSnapshot, 0, len(cfg.Nodes))
	for _, node := range cfg.Nodes {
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
	for _, node := range cfg.Nodes {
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
