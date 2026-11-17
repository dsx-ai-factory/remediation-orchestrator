// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package noderegistry

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

// fakePerNodeLister pages a fixed hostname list like the node registry does.
type fakePerNodeLister struct {
	hostnames []string
	err       error
}

func (f *fakePerNodeLister) ListNodesWithFiltersCtx(_ context.Context, args ListNodesWithFiltersArgs) (*ListNodesWithFiltersResult, error) {
	if f.err != nil {
		return nil, f.err
	}
	if args.SyncStatus != SyncStatusCurrent {
		return nil, errors.New("per-node topology must list current nodes only")
	}
	start := (args.Page - 1) * args.PageSize
	end := min(start+args.PageSize, len(f.hostnames))
	if start > end {
		start = end
	}
	nodes := make([]*DatacenterNode, 0, end-start)
	for _, hostname := range f.hostnames[start:end] {
		nodes = append(nodes, &DatacenterNode{Hostname: hostname})
	}
	return &ListNodesWithFiltersResult{Nodes: nodes, Total: len(f.hostnames)}, nil
}

func TestPerNodeTopologyProvider_IdentityPlacement(t *testing.T) {
	p := NewPerNodeTopologyProvider(&fakePerNodeLister{})
	ctx := context.Background()

	domain, err := p.GetDomainName(ctx, "node-a")
	if err != nil || domain != "node-a" {
		t.Errorf("GetDomainName = %q, %v, want %q, nil", domain, err, "node-a")
	}

	loc, err := p.GetNodeLocation(ctx, "node-a")
	want := topology.NodeLocation{NodeName: "node-a", DomainName: "node-a", RackName: "node-a"}
	if err != nil || loc != want {
		t.Errorf("GetNodeLocation = %+v, %v, want %+v, nil", loc, err, want)
	}

	hosts, err := p.GetHostnamesInDomain(ctx, "node-a")
	if err != nil || len(hosts) != 1 || hosts[0] != "node-a" {
		t.Errorf("GetHostnamesInDomain = %v, %v, want [node-a], nil", hosts, err)
	}

	locs, err := p.GetNodeLocations(ctx, []string{"node-a", "", "node-b"})
	if err != nil {
		t.Fatalf("GetNodeLocations: %v", err)
	}
	if len(locs) != 2 || locs["node-a"] != want {
		t.Errorf("GetNodeLocations = %+v, want identity placements for node-a and node-b only", locs)
	}

	empty, err := p.GetNodeLocations(ctx, nil)
	if err != nil || len(empty) != 0 {
		t.Errorf("GetNodeLocations(nil) = %+v, %v, want empty map, nil", empty, err)
	}
}

func TestPerNodeTopologyProvider_EmptyHostnameSentinel(t *testing.T) {
	p := NewPerNodeTopologyProvider(&fakePerNodeLister{})
	ctx := context.Background()

	if _, err := p.GetDomainName(ctx, ""); !errors.Is(err, topology.ErrNoDomainForHostname) {
		t.Errorf("GetDomainName(\"\") err = %v, want ErrNoDomainForHostname", err)
	}
	if _, err := p.GetNodeLocation(ctx, ""); !errors.Is(err, topology.ErrNoDomainForHostname) {
		t.Errorf("GetNodeLocation(\"\") err = %v, want ErrNoDomainForHostname", err)
	}
	if _, err := p.GetHostnamesInDomain(ctx, ""); !errors.Is(err, topology.ErrNoDomainForHostname) {
		t.Errorf("GetHostnamesInDomain(\"\") err = %v, want ErrNoDomainForHostname", err)
	}
}

func TestPerNodeTopologyProvider_Topology(t *testing.T) {
	hostnames := []string{"node-a", "node-b", "node-c"}
	p := NewPerNodeTopologyProvider(&fakePerNodeLister{hostnames: hostnames})
	ctx := context.Background()

	topo, err := p.GetTopologyCtx(ctx)
	if err != nil {
		t.Fatalf("GetTopologyCtx: %v", err)
	}
	if topo == nil || len(topo.Blocks) != len(hostnames) {
		t.Fatalf("GetTopologyCtx blocks = %v, want %d single-host blocks", topo, len(hostnames))
	}
	for i, block := range topo.Blocks {
		if block.Name != hostnames[i] || block.DomainName != hostnames[i] {
			t.Errorf("block %d = name %q domain %q, want both %q", i, block.Name, block.DomainName, hostnames[i])
		}
		if got := block.Hostnames(); len(got) != 1 || got[0] != hostnames[i] {
			t.Errorf("block %d hostnames = %v, want [%s]", i, got, hostnames[i])
		}
	}

	hierarchy, err := p.GetTopologyHierarchyCtx(ctx)
	if err != nil {
		t.Fatalf("GetTopologyHierarchyCtx: %v", err)
	}
	if hierarchy == nil || hierarchy.Root() == nil {
		t.Fatal("GetTopologyHierarchyCtx returned nil hierarchy or root")
	}
	domains := hierarchy.Root().ChildrenOfType(topology.ScopeTypeDomain)
	if len(domains) != len(hostnames) {
		t.Errorf("hierarchy domains = %d, want %d (one per node)", len(domains), len(hostnames))
	}
}

func TestPerNodeTopologyProvider_EmptyRegistry(t *testing.T) {
	p := NewPerNodeTopologyProvider(&fakePerNodeLister{})
	ctx := context.Background()

	topo, err := p.GetTopologyCtx(ctx)
	if err != nil || topo == nil {
		t.Fatalf("GetTopologyCtx = %v, %v, want non-nil empty topology, nil", topo, err)
	}
	if len(topo.Blocks) != 0 {
		t.Errorf("GetTopologyCtx blocks = %d, want 0", len(topo.Blocks))
	}

	hierarchy, err := p.GetTopologyHierarchyCtx(ctx)
	if err != nil || hierarchy == nil || hierarchy.Root() == nil {
		t.Fatalf("GetTopologyHierarchyCtx = %v, %v, want non-nil hierarchy with root, nil", hierarchy, err)
	}
}

func TestPerNodeTopologyProvider_Pagination(t *testing.T) {
	hostnames := make([]string, perNodeListPageSize+3)
	for i := range hostnames {
		hostnames[i] = fmt.Sprintf("node-%04d", i)
	}
	p := NewPerNodeTopologyProvider(&fakePerNodeLister{hostnames: hostnames})

	got, err := p.listHostnames(context.Background())
	if err != nil {
		t.Fatalf("listHostnames: %v", err)
	}
	if len(got) != len(hostnames) {
		t.Errorf("listHostnames = %d hostnames, want %d across pages", len(got), len(hostnames))
	}
}

func TestPerNodeTopologyProvider_SkipsEmptyAndDuplicateHostnames(t *testing.T) {
	p := NewPerNodeTopologyProvider(&fakePerNodeLister{hostnames: []string{"node-a", "", "node-a", "node-b"}})

	got, err := p.listHostnames(context.Background())
	if err != nil {
		t.Fatalf("listHostnames: %v", err)
	}
	if len(got) != 2 || got[0] != "node-a" || got[1] != "node-b" {
		t.Errorf("listHostnames = %v, want [node-a node-b]: empties fail NewHierarchy and duplicates conflict", got)
	}
}

// Topology is the consumer seam: nil unless the tenant's registry table
// explicitly declares a topology_provider, so registry topology is never a
// fallback.
func TestModuleTopology_ExplicitOptIn(t *testing.T) {
	enabled := &Module{config: &ModuleConfig{TopologyProvider: TopologyProviderPerNode}}
	if _, ok := enabled.Topology().(*PerNodeTopologyProvider); !ok {
		t.Errorf("Topology() with per_node = %T, want *PerNodeTopologyProvider", enabled.Topology())
	}
	for name, m := range map[string]*Module{
		"empty config": {config: &ModuleConfig{}},
		"nil config":   {},
	} {
		if m.Topology() != nil {
			t.Errorf("Topology() with %s = non-nil, want nil: registry topology must be explicit", name)
		}
	}
}

func TestModuleConfigValidate_TopologyProvider(t *testing.T) {
	if err := (ModuleConfig{TopologyProvider: TopologyProviderPerNode}).Validate(); err != nil {
		t.Errorf("Validate(per_node) = %v, want nil", err)
	}
	if err := (ModuleConfig{}).Validate(); err != nil {
		t.Errorf("Validate(empty) = %v, want nil", err)
	}
	if err := (ModuleConfig{TopologyProvider: "slurm"}).Validate(); err == nil {
		t.Error("Validate(topology_provider = slurm) = nil, want error: only empty or per_node are valid")
	}
}
