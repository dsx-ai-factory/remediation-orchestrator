// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package noderegistry

import (
	"context"
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

// TopologyProviderPerNode is the ModuleConfig.TopologyProvider value that
// selects PerNodeTopologyProvider. Never a fallback: a tenant with real
// topology but broken slurm/nautobot config must fail to load, not quietly
// screen with single-node grouping.
const TopologyProviderPerNode = "per_node"

// TopologyProvider answers topology questions from registry data. Per-node is
// the first implementation; further topology_provider values (e.g. one that
// reads domain or rack columns the populators sync) add implementations here
// without touching consumers.
type TopologyProvider interface {
	GetTopologyCtx(ctx context.Context) (*topology.Topology, error)
	GetTopologyHierarchyCtx(ctx context.Context) (*topology.Hierarchy, error)
	GetHostnamesInDomain(ctx context.Context, hostname string) ([]string, error)
	GetDomainName(ctx context.Context, hostname string) (string, error)
	GetNodeLocation(ctx context.Context, hostname string) (topology.NodeLocation, error)
	GetNodeLocations(ctx context.Context, hostnames []string) (map[string]topology.NodeLocation, error)
}

// Topology returns the topology provider the tenant's [modules.noderegistry]
// table declares with topology_provider, and nil when the table declares
// none. Consumers (e.g. screentest) treat a nil return as "the registry
// supplies no topology" and fall back to their own module-based selection.
func (n *Module) Topology() TopologyProvider {
	if n.config == nil {
		return nil
	}
	switch n.config.TopologyProvider {
	case TopologyProviderPerNode:
		return NewPerNodeTopologyProvider(n)
	default:
		// ModuleConfig.Validate rejects every other non-empty value.
		return nil
	}
}

// registryNodeLister is the provider's one registry read, so tests fake one
// method instead of a Module.
type registryNodeLister interface {
	ListNodesWithFiltersCtx(ctx context.Context, args ListNodesWithFiltersArgs) (*ListNodesWithFiltersResult, error)
}

// PerNodeTopologyProvider serves clusters with no topology source (no Slurm,
// no Nautobot): every node is its own domain and rack. Placement answers are
// identity and consult nothing, so departed hosts still resolve; only
// whole-topology reads list the registry.
type PerNodeTopologyProvider struct {
	nodeRegistry registryNodeLister
}

func NewPerNodeTopologyProvider(nodeRegistry registryNodeLister) *PerNodeTopologyProvider {
	return &PerNodeTopologyProvider{nodeRegistry: nodeRegistry}
}

// perNodeListPageSize bounds each registry read while listing every node.
const perNodeListPageSize = 1000

func (p *PerNodeTopologyProvider) listHostnames(ctx context.Context) ([]string, error) {
	var hostnames []string
	// Skip empty names (they fail NewHierarchy for the whole tenant) and
	// dedupe: two current rows can share a hostname, and a duplicate would
	// produce conflicting single-host blocks.
	seen := make(map[string]struct{})
	listed := 0
	for page := 1; ; page++ {
		// Current only, matching every other topology-feeding registry read:
		// a node the sync no longer reports must not linger as a ghost domain.
		result, err := p.nodeRegistry.ListNodesWithFiltersCtx(ctx, ListNodesWithFiltersArgs{
			SyncStatus: SyncStatusCurrent,
			Page:       page,
			PageSize:   perNodeListPageSize,
		})
		if err != nil {
			return nil, fmt.Errorf("list nodes for per-node topology: %w", err)
		}
		listed += len(result.Nodes)
		for _, node := range result.Nodes {
			if node == nil || node.Hostname == "" {
				continue
			}
			if _, ok := seen[node.Hostname]; ok {
				continue
			}
			seen[node.Hostname] = struct{}{}
			hostnames = append(hostnames, node.Hostname)
		}
		if len(result.Nodes) < perNodeListPageSize || listed >= result.Total {
			return hostnames, nil
		}
	}
}

// GetTopologyCtx returns one single-host block per registry node; non-nil
// even when empty, per the consumer contract.
func (p *PerNodeTopologyProvider) GetTopologyCtx(ctx context.Context) (*topology.Topology, error) {
	hostnames, err := p.listHostnames(ctx)
	if err != nil {
		return nil, err
	}
	blocks := make([]*topology.Block, 0, len(hostnames))
	for i, hostname := range hostnames {
		block := topology.NewBlock(i, hostname, hostname, []string{hostname})
		block.DomainName = hostname
		blocks = append(blocks, block)
	}
	return &topology.Topology{Blocks: blocks}, nil
}

// GetTopologyHierarchyCtx names each domain and rack after its host, keeping
// domain pages meaningful when no scope groups more than one node.
func (p *PerNodeTopologyProvider) GetTopologyHierarchyCtx(ctx context.Context) (*topology.Hierarchy, error) {
	hostnames, err := p.listHostnames(ctx)
	if err != nil {
		return nil, err
	}
	locations := make([]topology.NodeLocation, 0, len(hostnames))
	for _, hostname := range hostnames {
		locations = append(locations, topology.NodeLocation{
			NodeName:   hostname,
			DomainName: hostname,
			RackName:   hostname,
		})
	}
	return topology.NewHierarchy(locations)
}

// GetHostnamesInDomain returns the host alone: no host shares a domain.
func (p *PerNodeTopologyProvider) GetHostnamesInDomain(_ context.Context, hostname string) ([]string, error) {
	if hostname == "" {
		return nil, fmt.Errorf("empty hostname: %w", topology.ErrNoDomainForHostname)
	}
	return []string{hostname}, nil
}

// GetDomainName answers from identity rather than the registry, so departed
// hosts still resolve, like GetNodeLocation.
func (p *PerNodeTopologyProvider) GetDomainName(_ context.Context, hostname string) (string, error) {
	if hostname == "" {
		return "", fmt.Errorf("empty hostname: %w", topology.ErrNoDomainForHostname)
	}
	return hostname, nil
}

// GetNodeLocation places the host in its own domain and rack; identity needs
// no membership data, so departed hosts still resolve.
func (p *PerNodeTopologyProvider) GetNodeLocation(_ context.Context, hostname string) (topology.NodeLocation, error) {
	if hostname == "" {
		return topology.NodeLocation{}, fmt.Errorf("empty hostname: %w", topology.ErrNoDomainForHostname)
	}
	return topology.NodeLocation{NodeName: hostname, DomainName: hostname, RackName: hostname}, nil
}

// GetNodeLocations places every host by identity; empty hostnames are absent
// from the map, per the cannot-place contract.
func (p *PerNodeTopologyProvider) GetNodeLocations(_ context.Context, hostnames []string) (map[string]topology.NodeLocation, error) {
	locations := make(map[string]topology.NodeLocation, len(hostnames))
	for _, hostname := range hostnames {
		if hostname == "" {
			continue
		}
		locations[hostname] = topology.NodeLocation{NodeName: hostname, DomainName: hostname, RackName: hostname}
	}
	return locations, nil
}
