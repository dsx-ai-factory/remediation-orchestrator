// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package topology

import (
	"slices"
	"testing"
)

func TestNewHierarchySupportsTopologyShapes(t *testing.T) {
	tests := []struct {
		name      string
		locations []NodeLocation
		assert    func(*testing.T, *Hierarchy)
	}{
		{
			name: "nodes without grouping",
			locations: []NodeLocation{
				{NodeName: "node-b"},
				{NodeName: "node-a"},
			},
			assert: func(t *testing.T, hierarchy *Hierarchy) {
				if got := hierarchy.Root().DescendantNodeNames(); !slices.Equal(got, []string{"node-a", "node-b"}) {
					t.Fatalf("root nodes = %v", got)
				}
				if got := hierarchy.Root().ChildrenOfType(ScopeTypeDomain); len(got) != 0 {
					t.Fatalf("domains = %v, want none", got)
				}
			},
		},
		{
			name: "flat domain and rack",
			locations: []NodeLocation{
				{NodeName: "rack-a-node-02", DomainName: "rack-a", RackName: "rack-a"},
				{NodeName: "rack-a-node-01", DomainName: "rack-a", RackName: "rack-a"},
			},
			assert: func(t *testing.T, hierarchy *Hierarchy) {
				domain := hierarchy.Root().Child(ScopeTypeDomain, "rack-a")
				if domain == nil {
					t.Fatal("flat domain is missing")
				}
				rack := domain.Child(ScopeTypeRack, "rack-a")
				if rack == nil {
					t.Fatal("flat rack is missing")
				}
				if got := rack.DescendantNodeNames(); !slices.Equal(got, []string{"rack-a-node-01", "rack-a-node-02"}) {
					t.Fatalf("rack nodes = %v", got)
				}
			},
		},
		{
			name: "hierarchical domains and racks",
			locations: []NodeLocation{
				{NodeName: "domain-b-rack-01-node-01", DomainName: "domain-b", RackName: "rack-01"},
				{NodeName: "domain-a-rack-02-node-01", DomainName: "domain-a", RackName: "rack-02"},
				{NodeName: "domain-a-rack-01-node-02", DomainName: "domain-a", RackName: "rack-01"},
				{NodeName: "domain-a-rack-01-node-01", DomainName: "domain-a", RackName: "rack-01"},
			},
			assert: func(t *testing.T, hierarchy *Hierarchy) {
				domains := hierarchy.Root().ChildrenOfType(ScopeTypeDomain)
				if len(domains) != 2 || domains[0].Name != "domain-a" || domains[1].Name != "domain-b" {
					t.Fatalf("domains = %v", scopeNames(domains))
				}
				domainA := domains[0]
				if got := scopeNames(domainA.ChildrenOfType(ScopeTypeRack)); !slices.Equal(got, []string{"rack-01", "rack-02"}) {
					t.Fatalf("domain-a racks = %v", got)
				}
				if got := domainA.DescendantNodeNames(); !slices.Equal(got, []string{
					"domain-a-rack-01-node-01",
					"domain-a-rack-01-node-02",
					"domain-a-rack-02-node-01",
				}) {
					t.Fatalf("domain-a nodes = %v", got)
				}
				if hierarchy.Root().Child(ScopeTypeRack, "rack-01") != nil {
					t.Fatal("same-named racks from different domains leaked to the root")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hierarchy, err := NewHierarchy(tt.locations)
			if err != nil {
				t.Fatalf("NewHierarchy() error = %v", err)
			}
			tt.assert(t, hierarchy)
		})
	}
}

func TestNewHierarchyRejectsInvalidLocations(t *testing.T) {
	tests := []struct {
		name      string
		locations []NodeLocation
	}{
		{
			name:      "missing node name",
			locations: []NodeLocation{{DomainName: "domain-a", RackName: "rack-01"}},
		},
		{
			name: "conflicting duplicate",
			locations: []NodeLocation{
				{NodeName: "node-01", DomainName: "domain-a", RackName: "rack-01"},
				{NodeName: "node-01", DomainName: "domain-b", RackName: "rack-01"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewHierarchy(tt.locations); err == nil {
				t.Fatal("NewHierarchy() error = nil")
			}
		})
	}
}

func TestNewHierarchyDeduplicatesEqualLocations(t *testing.T) {
	location := NodeLocation{NodeName: "node-01", DomainName: "domain-a", RackName: "rack-01"}
	hierarchy, err := NewHierarchy([]NodeLocation{location, location})
	if err != nil {
		t.Fatalf("NewHierarchy() error = %v", err)
	}
	if got := hierarchy.Root().DescendantNodeNames(); !slices.Equal(got, []string{"node-01"}) {
		t.Fatalf("nodes = %v", got)
	}
}

func scopeNames(scopes []*Scope) []string {
	names := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		names = append(names, scope.Name)
	}
	return names
}
