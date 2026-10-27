// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Group membership and quorum: the pure helpers the readiness gates consume.
// Group-level verdicts themselves live with the gates
package touchless

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// engineLabelMarker marks a group label the engine minted for its own
// condition keys and batch roll-ups, and joins the pair labels. '+' sits
// outside the hostname alphabet, so no hostname- or domain-derived group
// label can carry it: a minted label is structurally impossible as a real
// group name instead of guarded against
const engineLabelMarker = "+"

func engineOwnedLabel(label string) bool {
	return strings.Contains(label, engineLabelMarker)
}

// groupMembership is one group's label and sorted members
type groupMembership struct {
	Group   string
	Members []string
}

// groupOf is the one grouping rule: a member's group follows from its place
// and the phase's unit alone, so every reader files a member alike
func groupOf(ref NodeRef, unit groupingUnit) string {
	switch unit {
	case groupingUnitNode:
		return ref.Hostname
	case groupingUnitRack:
		return ref.Rack
	case groupingUnitDomain:
		return ref.Domain
	default:
		return ""
	}
}

// groupMembers buckets nodes by their grouping label, returned ordered rather
// than as a map so workflow callers cannot range non-deterministically.
// Participants are the members away from the phase's role: a peer routed
// away leaves discovery entirely, and judging a group on what remains is what
// lets a lone survivor advance
//
//workflowcheck:ignore ranges maps only to build sorted output
func groupMembers(nodes []NodeClassification, participants map[string]string) ([]groupMembership, error) {
	groups := map[string][]string{}
	seen := map[string]bool{}

	for _, node := range nodes {
		if strings.TrimSpace(node.Hostname) == "" {
			return nil, fmt.Errorf("discovered node with empty hostname; refusing a producer bug")
		}
		if node.Group != "" && strings.TrimSpace(node.Group) == "" {
			return nil, fmt.Errorf("node %s has a whitespace group label; refusing a producer bug", node.Hostname)
		}
		if seen[node.Hostname] {
			return nil, fmt.Errorf("node %s was discovered twice; refusing a producer bug", node.Hostname)
		}
		if node.Group != "" {
			groups[node.Group] = append(groups[node.Group], node.Hostname)
		}
		seen[node.Hostname] = true
	}

	hostnames := make([]string, 0, len(participants))
	for hostname := range participants {
		hostnames = append(hostnames, hostname)
	}
	slices.Sort(hostnames)
	for _, hostname := range hostnames {
		if strings.TrimSpace(hostname) == "" {
			return nil, fmt.Errorf("participant with empty hostname; refusing a producer bug")
		}
		if seen[hostname] {
			continue
		}
		// a membership row is nothing but a (node, group) pair, so a blank
		// group here can only be a producer bug — the classifier's blank
		// (unaccounted) nodes are non-launchable and never reach grouping — and
		// silently skipping it would let the group advance while this
		// member is away
		if strings.TrimSpace(participants[hostname]) == "" {
			return nil, fmt.Errorf("participant %s has an empty group label; refusing a producer bug", hostname)
		}
		groups[participants[hostname]] = append(groups[participants[hostname]], hostname)
	}

	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	slices.Sort(names)
	out := make([]groupMembership, 0, len(names))
	for _, name := range names {
		slices.Sort(groups[name])
		out = append(out, groupMembership{Group: name, Members: groups[name]})
	}
	return out, nil
}

// governingThresholdOverride returns the approved count that actually
// governs this phase's quorum for the group, and whether one does: only a
// genuinely lowering threshold override governs. A no-op override — zero,
// or at or above the phase's own minimum — neither lowers the bar
func governingThresholdOverride(phase phaseSpec, group string, thresholdOverrides map[string]int) (int, bool) {
	override, hasOverride := thresholdOverrides[group]
	return override, hasOverride && override > 0 && override < phase.MinNodes
}

// effectiveQuorum applies an active threshold override to a phase's quorum.
// A threshold override only ever lowers the bar (a concession, never a
// raiser — a mistyped one must not block a full group) and never speaks to
// occupancy. It is re-read per launch and never consumed here, so it
// survives failed attempts
func effectiveQuorum(phase phaseSpec, group string, thresholdOverrides map[string]int) int {
	if override, governs := governingThresholdOverride(phase, group, thresholdOverrides); governs {
		return override
	}
	if phase.MinNodes > 0 {
		return phase.MinNodes
	}
	// parsing guarantees a positive min_nodes; this floor only protects
	// hand-built specs from letting an empty group count as ready
	return 1
}

// launchFloor resolves a phase's launch mode into the dispatch floor the
// launch action states. Quorum is judged once, at the gate: available accepts
// a node lost between gate and dispatch, so its floor is one
func launchFloor(mode pipeline.LaunchMode, cohortSize int) (int, error) {
	switch mode {
	case pipeline.LaunchModeAvailable:
		return 1, nil
	case pipeline.LaunchModeAllOrNothing:
		return cohortSize, nil
	default:
		return 0, fmt.Errorf("launch mode %q has no floor rule; refusing to dispatch over it", mode)
	}
}
