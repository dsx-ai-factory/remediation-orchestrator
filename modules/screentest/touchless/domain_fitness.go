// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Fitness decisions for the domains a terminal phase moves out: which domains
// a tick moved, and the subject each decision judges. Pure: the performed
// moves and the phase's members in, subjects out
package touchless

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

// fitnessSubject is the planner's own copy of the store's subject, since
// planner files may not import the client package that owns the wire type.
// Members stay flat because a domain's nodes have no members of their own
type fitnessSubject struct {
	Target  v3.Target
	Members []v3.Target
}

// fitnessProcess names the registered pipeline and the phase asking for a
// decision, which a published event carries
type fitnessProcess struct {
	ScriptName     string
	EntrypointName string
	Phase          string
}

// DomainFitness pairs a decision with the domain it judges. An event
// published for a reader to decide carries only its MessageID
type DomainFitness struct {
	Domain    string
	RecordID  string
	Verdict   string
	MessageID string
}

// movedDomains names, sorted, the domains any of whose nodes a performed move
// took out through the phase's terminal role. Only a move that landed is
// performed, so a refused or failed move asks for no decision; the domain's
// next landed move does
func movedDomains(phase phaseSpec, performed []PlannedAction) ([]string, error) {
	domains := map[string]bool{}
	for _, action := range performed {
		if action.Kind != ActionMove || action.Phase != phase.Name || action.ToRole != phase.OnPassToGraduationRole {
			continue
		}
		for _, node := range action.Nodes {
			domain := groupOf(node, groupingUnitDomain)
			if strings.TrimSpace(domain) == "" {
				return nil, fmt.Errorf("phase %s moved node %s out with no domain label; refusing a producer bug", phase.Name, node.Hostname)
			}
			domains[domain] = true
		}
	}
	return slices.Sorted(maps.Keys(domains)), nil
}

// domainFitnessSubject names the domain by its label and lists, sorted by
// durable node id, every node the pipeline knows in it: the nodes moving now,
// the ones that moved before, and the ones that failed or are away in repair,
// so the policy judges the whole domain rather than the part that passed
func domainFitnessSubject(domain string, members []NodeRef) (fitnessSubject, error) {
	if strings.TrimSpace(domain) == "" {
		return fitnessSubject{}, fmt.Errorf("a fitness subject needs a domain label; refusing a producer bug")
	}
	if len(members) == 0 {
		return fitnessSubject{}, fmt.Errorf("domain %s has no members to judge it by; refusing a producer bug", domain)
	}
	sorted := slices.SortedFunc(slices.Values(members), func(a, b NodeRef) int { return strings.Compare(a.DatacenterNodeID, b.DatacenterNodeID) })
	targets := make([]v3.Target, 0, len(sorted))
	for _, node := range sorted {
		if strings.TrimSpace(node.DatacenterNodeID) == "" {
			return fitnessSubject{}, fmt.Errorf("domain %s member %q carries no durable node id; refusing a producer bug", domain, node.Hostname)
		}
		targets = append(targets, memberTarget(node))
	}
	return fitnessSubject{Target: domainTarget(domain), Members: targets}, nil
}

// a domain has no hostname or serial, so its label, the only name the
// pipeline has for it, goes out as NAME: the schema's type for a unit known
// by a name the site gives it
func domainTarget(domain string) v3.Target {
	return v3.Target{
		TargetIdentifiers: []v3.TargetIdentifier{{TargetID: domain, TargetIDType: v3.TargetIDTypeName}},
		TargetType:        v3.TargetTypeDomain,
	}
}

// memberTarget names a member node by its durable id alone: a hostname can be
// reassigned to other hardware, so it never says which board a decision
// judged. The pipeline's dispatches name the node by the same registry id, so
// the store still maps the results of a dispatched run to the member
func memberTarget(node NodeRef) v3.Target {
	return v3.Target{
		TargetIdentifiers: []v3.TargetIdentifier{{TargetID: node.DatacenterNodeID, TargetIDType: v3.TargetIDTypeRegistryID}},
		TargetType:        v3.TargetTypeNode,
	}
}
