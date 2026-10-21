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
	"fmt"
	"slices"
)

// ScopeType identifies one level in a topology hierarchy.
type ScopeType string

const (
	ScopeTypeCluster ScopeType = "cluster"
	ScopeTypeDomain  ScopeType = "domain"
	ScopeTypeRack    ScopeType = "rack"
	ScopeTypeNode    ScopeType = "node"
)

// NodeLocation is one node's resolved placement in the topology hierarchy.
// DomainName and RackName are optional so the same model also represents
// deployments without either grouping level.
type NodeLocation struct {
	NodeName   string
	DomainName string
	RackName   string
}

// Scope is one containment boundary in a topology hierarchy.
type Scope struct {
	Type ScopeType
	Name string

	children []*Scope
}

// ChildrenOfType returns the scope's direct children at one topology level.
func (s *Scope) ChildrenOfType(scopeType ScopeType) []*Scope {
	children := make([]*Scope, 0)
	for _, child := range s.children {
		if child.Type == scopeType {
			children = append(children, child)
		}
	}
	return children
}

// Child returns the direct child with the requested type and name.
func (s *Scope) Child(scopeType ScopeType, name string) *Scope {
	for _, child := range s.children {
		if child.Type == scopeType && child.Name == name {
			return child
		}
	}
	return nil
}

// DescendantNodeNames returns every node contained by the scope.
func (s *Scope) DescendantNodeNames() []string {
	nodes := make([]string, 0)
	var collect func(*Scope)
	collect = func(scope *Scope) {
		if scope.Type == ScopeTypeNode {
			nodes = append(nodes, scope.Name)
			return
		}
		for _, child := range scope.children {
			collect(child)
		}
	}
	collect(s)
	slices.Sort(nodes)
	return nodes
}

// Hierarchy is a provider-independent tree of topology scopes.
type Hierarchy struct {
	root *Scope
}

// Root returns the cluster scope containing every resolved and unscoped node.
func (h *Hierarchy) Root() *Scope {
	return h.root
}

type scopeKey struct {
	type_ ScopeType
	name  string
}

// NewHierarchy builds a deterministic containment tree from resolved node
// locations. Equal DomainName and RackName values deliberately remain two
// levels: callers can collapse that flat-topology presentation while domain
// and rack operations still address explicit scopes with the same members.
func NewHierarchy(locations []NodeLocation) (*Hierarchy, error) {
	root := &Scope{Type: ScopeTypeCluster}
	childrenByScope := map[*Scope]map[scopeKey]*Scope{
		root: {},
	}
	locationsByNode := make(map[string]NodeLocation, len(locations))

	child := func(parent *Scope, scopeType ScopeType, name string) *Scope {
		key := scopeKey{type_: scopeType, name: name}
		if existing := childrenByScope[parent][key]; existing != nil {
			return existing
		}
		created := &Scope{Type: scopeType, Name: name}
		parent.children = append(parent.children, created)
		childrenByScope[parent][key] = created
		childrenByScope[created] = make(map[scopeKey]*Scope)
		return created
	}

	for _, location := range locations {
		if location.NodeName == "" {
			return nil, fmt.Errorf("topology hierarchy node name is required")
		}
		if existing, ok := locationsByNode[location.NodeName]; ok {
			if existing != location {
				return nil, fmt.Errorf("topology hierarchy node %q has conflicting locations", location.NodeName)
			}
			continue
		}
		locationsByNode[location.NodeName] = location

		parent := root
		if location.DomainName != "" {
			parent = child(parent, ScopeTypeDomain, location.DomainName)
		}
		if location.RackName != "" {
			parent = child(parent, ScopeTypeRack, location.RackName)
		}
		child(parent, ScopeTypeNode, location.NodeName)
	}

	var sortScopes func(*Scope)
	sortScopes = func(scope *Scope) {
		slices.SortFunc(scope.children, func(a, b *Scope) int {
			if byType := scopeTypeOrder(a.Type) - scopeTypeOrder(b.Type); byType != 0 {
				return byType
			}
			if a.Name < b.Name {
				return -1
			}
			if a.Name > b.Name {
				return 1
			}
			return 0
		})
		for _, child := range scope.children {
			sortScopes(child)
		}
	}
	sortScopes(root)

	return &Hierarchy{root: root}, nil
}

func scopeTypeOrder(scopeType ScopeType) int {
	switch scopeType {
	case ScopeTypeCluster:
		return 0
	case ScopeTypeDomain:
		return 1
	case ScopeTypeRack:
		return 2
	case ScopeTypeNode:
		return 3
	default:
		return 4
	}
}
