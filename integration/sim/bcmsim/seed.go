// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package bcmsim

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/bcm"
)

// Seed describes a complete, caller-owned simulator inventory.
type Seed struct {
	Version    string              `json:"version"`
	Nodes      []bcm.Node          `json:"nodes"`
	Categories []bcm.Category      `json:"categories"`
	Statuses   []bcm.GuiNodeStatus `json:"statuses"`
}

// Reset atomically restores the supplied seed and clears mutation receipts.
// Callers must stop fixture traffic before resetting an active smoke.
func (s *BCMSimulator) Reset(seed Seed) error {
	// Copy nested slices so fixture callers cannot mutate state without its lock.
	data, err := json.Marshal(seed)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(data, &seed); err != nil {
		return err
	}
	if seed.Version == "" || len(seed.Nodes) == 0 {
		return fmt.Errorf("seed version and nodes are required")
	}
	nodes := make(map[string]cloudNode)
	ids := make(map[string]bool)
	categories := make(map[string]bool)
	for _, category := range seed.Categories {
		if category.UUID == "" || categories[category.UUID] {
			return fmt.Errorf("empty or duplicate category UUID")
		}
		categories[category.UUID] = true
	}
	for _, node := range seed.Nodes {
		if node.Hostname == "" || node.UUID == "" || ids[node.UUID] {
			return fmt.Errorf("empty or duplicate node identity")
		}
		if _, exists := nodes[node.Hostname]; exists {
			return fmt.Errorf("duplicate node hostname")
		}
		if !categories[node.CategoryUUID] {
			return fmt.Errorf("node category is not seeded")
		}
		nodes[node.Hostname] = cloudNode{Node: node}
		ids[node.UUID] = true
	}
	statuses := make(map[string]bcm.GuiNodeStatus)
	for _, status := range seed.Statuses {
		if !ids[status.NodeID] {
			return fmt.Errorf("status references unknown node")
		}
		if _, exists := statuses[status.NodeID]; exists {
			return fmt.Errorf("duplicate node status")
		}
		statuses[status.NodeID] = status
	}
	if len(statuses) != len(nodes) {
		return fmt.Errorf("every node requires status")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nodes, s.nodeStatuses, s.categories = nodes, statuses, seed.Categories
	s.gpuMemoryClusters = make(map[string]bcm.OCIGPUMemoryCluster)
	s.availableServices = make(map[string]bool)
	s.closeCalls = nil
	return nil
}

// Snapshot returns independently observed simulator state in stable order.
func (s *BCMSimulator) Snapshot(version string) Seed {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := Seed{Version: version, Categories: append([]bcm.Category(nil), s.categories...)}
	for _, node := range s.nodes {
		result.Nodes = append(result.Nodes, node.Node)
	}
	for _, status := range s.nodeStatuses {
		result.Statuses = append(result.Statuses, status)
	}
	sort.Slice(result.Nodes, func(i, j int) bool { return result.Nodes[i].Hostname < result.Nodes[j].Hostname })
	sort.Slice(result.Statuses, func(i, j int) bool { return result.Statuses[i].NodeID < result.Statuses[j].NodeID })
	data, _ := json.Marshal(result)
	var copied Seed
	_ = json.Unmarshal(data, &copied)
	return copied
}
