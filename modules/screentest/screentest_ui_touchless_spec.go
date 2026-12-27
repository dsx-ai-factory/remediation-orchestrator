// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"maps"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/touchless"
)

// touchlessRolesByName indexes shape's roles for lookup by name
func touchlessRolesByName(shape touchless.SpecShape) map[string]touchless.SpecShapeRole {
	roles := make(map[string]touchless.SpecShapeRole, len(shape.Roles))
	for _, role := range shape.Roles {
		roles[role.Name] = role
	}
	return roles
}

// touchlessRouteSources is each role a phase routes nodes to, graduating or
// failing, with the phases that route there, in the order the phases first
// reach the role
func touchlessRouteSources(shape touchless.SpecShape) ([]string, map[string][]string) {
	roleByName := touchlessRolesByName(shape)
	var order []string
	sources := map[string][]string{}
	route := func(role string, phase pipeline.PhaseType) {
		if _, seen := sources[role]; !seen {
			order = append(order, role)
		}
		sources[role] = append(sources[role], string(phase))
	}
	for _, phase := range shape.Phases {
		// a to_role naming the phase's own role finishes in place, so it stays
		// a testing role and nothing graduates out of it
		if roleByName[phase.OnPassToRole].Class == touchless.RoleClassGraduationTarget {
			route(phase.OnPassToRole, phase.Name)
		}
	}
	for _, phase := range shape.Phases {
		for _, level := range slices.Sorted(maps.Keys(phase.OnFail)) {
			route(phase.OnFail[level], phase.Name)
		}
	}
	return order, sources
}

// touchlessDrawnRoles is the roles the page draws, in the order the phases
// first reach them: the roles phases run in, then the roles they route to. A
// holding role no route targets is where a destination's owner keeps the node,
// not a place the pipeline sends it, so it is not drawn, though the parser
// keeps it for the engine
func touchlessDrawnRoles(shape touchless.SpecShape) []touchless.SpecShapeRole {
	roleByName := touchlessRolesByName(shape)
	routed, _ := touchlessRouteSources(shape)
	var drawn []touchless.SpecShapeRole
	seen := map[string]bool{}
	for _, name := range slices.Concat(touchlessPhaseRoles(shape), routed) {
		if !seen[name] {
			seen[name] = true
			drawn = append(drawn, roleByName[name])
		}
	}
	return drawn
}

// touchlessPhaseRoles is the role each phase runs in, in phase order
func touchlessPhaseRoles(shape touchless.SpecShape) []string {
	roles := make([]string, 0, len(shape.Phases))
	for _, phase := range shape.Phases {
		roles = append(roles, phase.Role)
	}
	return roles
}

// touchlessTopologyOf lays the resolved spec out as the page draws it
func touchlessTopologyOf(shape touchless.SpecShape) touchlessTopology {
	roleByName := touchlessRolesByName(shape)
	topology := emptyTouchlessTopology()
	for i, phase := range shape.Phases {
		topology.Phases = append(topology.Phases, touchlessPhaseNode{
			ID: string(phase.Name), Label: string(phase.Name), Role: phase.Role,
			Binding: roleByName[phase.Role].Binding, Order: i + 1,
		})
		if phase.OnPassTo != "" {
			topology.Edges = append(topology.Edges, touchlessPhaseEdge{
				ID: string(phase.Name) + "-" + string(phase.OnPassTo), FromPhaseID: string(phase.Name), ToPhaseID: string(phase.OnPassTo),
				Relationship: strings.ToUpper(phase.OnPassVia),
			})
		}
	}
	topology.Handoffs = append(topology.Handoffs, touchlessHandoffNodes(shape)...)
	return topology
}

// touchlessDelivery is what a delivery to a role records: its transition and
// the role's binding, which is empty on a release role since the spec parser
// refuses a release role that also binds
type touchlessDelivery struct {
	transition pipeline.NodeTransitionType
	binding    string
}

// touchlessDeliveryTo is the delivery a role's nodes are recorded with, and
// false for a role no transition delivers to
func touchlessDeliveryTo(class, binding string) (touchlessDelivery, bool) {
	transition, delivers := touchless.DeliveryTransition(class)
	return touchlessDelivery{transition: transition, binding: binding}, delivers
}

// touchlessHandoffNodes is the boxes the page draws for the drawn roles, in the
// order the phases first reach them. A box is a placement: a delivery records
// its transition and binding but no role, so destination roles that one
// delivery would match draw as one box that counts each node once, taking its
// first role's name as its ID. A release delivery records no binding, so a
// release role is never grouped
func touchlessHandoffNodes(shape touchless.SpecShape) []touchlessHandoffNode {
	_, sources := touchlessRouteSources(shape)
	var nodes []touchlessHandoffNode
	var firstRoles []touchless.SpecShapeRole
	boxByDelivery := map[touchlessDelivery]int{}
	for _, role := range touchlessDrawnRoles(shape) {
		key, delivers := touchlessDeliveryTo(role.Class, role.Binding)
		groupable := delivers && !role.Release
		box, grouped := boxByDelivery[key]
		if !groupable || !grouped {
			if groupable {
				boxByDelivery[key] = len(nodes)
			}
			box = len(nodes)
			nodes = append(nodes, touchlessHandoffNode{
				ID: role.Name, Label: role.Name, Class: role.Class,
				Binding: role.Binding, Release: role.Release,
				WaitSeconds:    int64(role.Wait.Seconds()),
				SourcePhaseIDs: []string{},
			})
			firstRoles = append(firstRoles, role)
		} else {
			// a box whose roles wait differently shows no wait, since any one
			// wait would misstate the others; a later role matching the first
			// does not restore it
			if firstRoles[box].Wait != role.Wait {
				nodes[box].WaitSeconds = 0
			}
			nodes[box].Label += " / " + role.Name
		}
		// a phase routing to two grouped roles draws one edge to their box
		for _, phase := range sources[role.Name] {
			if !slices.Contains(nodes[box].SourcePhaseIDs, phase) {
				nodes[box].SourcePhaseIDs = append(nodes[box].SourcePhaseIDs, phase)
			}
		}
	}
	return nodes
}
