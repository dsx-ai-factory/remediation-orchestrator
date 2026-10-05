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
	"slices"
)

func (c *ClusterState) SetNodeDomain(nodeID, domain string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.nodes[nodeID]; !ok {
		return fmt.Errorf("node %q not found", nodeID)
	}

	c.clearNodeDomainLocked(nodeID)
	if domain == "" {
		return nil
	}
	c.nodeDomains[nodeID] = domain
	if c.domainNodes[domain] == nil {
		c.domainNodes[domain] = map[string]bool{}
	}
	c.domainNodes[domain][nodeID] = true
	return nil
}

func (c *ClusterState) GetDomainName(nodeID string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	domain, ok := c.nodeDomains[nodeID]
	return domain, ok
}

func (c *ClusterState) SetNodeRack(nodeID, rack string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	node, ok := c.nodes[nodeID]
	if !ok {
		return fmt.Errorf("node %q not found", nodeID)
	}
	node.Rack = rack
	return nil
}

func (c *ClusterState) GetRackName(nodeID string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	node, ok := c.nodes[nodeID]
	if !ok || node.Rack == "" {
		return "", false
	}
	return node.Rack, true
}

func (c *ClusterState) GetDomainNodes(domain string) []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return sortedDomainNodesLocked(c.domainNodes[domain])
}

func (c *ClusterState) GetNodesInDomain(nodeID string) ([]string, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if _, ok := c.nodes[nodeID]; !ok {
		return nil, fmt.Errorf("node %q not found", nodeID)
	}
	domain, ok := c.nodeDomains[nodeID]
	if !ok {
		return nil, fmt.Errorf("node %q has no domain", nodeID)
	}
	return sortedDomainNodesLocked(c.domainNodes[domain]), nil
}

func (c *ClusterState) clearNodeDomainLocked(nodeID string) {
	domain, ok := c.nodeDomains[nodeID]
	if !ok {
		return
	}
	delete(c.nodeDomains, nodeID)
	delete(c.domainNodes[domain], nodeID)
	if len(c.domainNodes[domain]) == 0 {
		delete(c.domainNodes, domain)
	}
}

func sortedDomainNodesLocked(nodes map[string]bool) []string {
	out := make([]string, 0, len(nodes))
	for nodeID := range nodes {
		out = append(out, nodeID)
	}
	slices.Sort(out)
	return out
}
