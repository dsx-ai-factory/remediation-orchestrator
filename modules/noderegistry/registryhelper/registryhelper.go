// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package registryhelper

import (
	"context"
	"net/netip"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

// Populator helps populate test data in the node registry
type Populator struct {
	store *noderegistry.NodeRegistryStore
}

// NewPopulator creates a new test data populator
func NewPopulator(store *noderegistry.NodeRegistryStore) *Populator {
	return &Populator{
		store: store,
	}
}

// NodeBuilder provides a fluent interface for building test nodes
type NodeBuilder struct {
	node *noderegistry.DatacenterNode
}

// NewNodeBuilder creates a new node builder
func NewNodeBuilder(datacenterNodeID string) *NodeBuilder {
	return &NodeBuilder{
		node: &noderegistry.DatacenterNode{
			DatacenterNodeID: datacenterNodeID,
			Identifiers:      make(map[string]*noderegistry.SystemNodeIdentifier),
		},
	}
}

// WithClusterID sets the cluster ID for the node
func (nb *NodeBuilder) WithClusterID(clusterID string) *NodeBuilder {
	nb.node.ClusterID = clusterID
	return nb
}

// WithHostname sets the hostname for the node
func (nb *NodeBuilder) WithHostname(hostname string) *NodeBuilder {
	nb.node.Hostname = hostname
	return nb
}

// WithIP sets the IP address for the node
func (nb *NodeBuilder) WithIP(ip netip.Addr) *NodeBuilder {
	nb.node.IP = ip
	return nb
}

// WithSystemIdentifier adds a system identifier to the node
func (nb *NodeBuilder) WithSystemIdentifier(systemName, systemNodeID string) *NodeBuilder {
	nb.node.Identifiers[systemName] = &noderegistry.SystemNodeIdentifier{
		DatacenterNodeID: nb.node.DatacenterNodeID,
		SystemName:       systemName,
		SystemNodeID:     systemNodeID,
	}
	return nb
}

// Build returns the constructed DatacenterNode
func (nb *NodeBuilder) Build() *noderegistry.DatacenterNode {
	return nb.node
}

// PopulateNodes inserts the given nodes into the database
func (p *Populator) PopulateNodes(ctx context.Context, nodes []*noderegistry.DatacenterNode) error {
	_, err := p.store.SetNodeIdentifiers(ctx, noderegistry.SetNodeIdentifiersArgs{Nodes: nodes})
	return err
}
