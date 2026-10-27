// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Classifying Slurm nodes: the state-token sets, the pure mapper over them,
// and the capability wrapper that reads node state into it. Nothing above
// this file sees a Slurm token, and classification reads state tokens only,
// never the free-text drain reason — prose is not a contract.
//
// slurm_-prefixed files are this package's only platform-specific code;
// another platform adds sibling files, not folders.
package touchless

import (
	"fmt"
	"slices"
	"strings"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
)

// hardUnhealthyStates cannot be treated as self-resolving (even operator-set
// DOWN promises nothing about coming back), so waiting is not a strategy:
// they win over every other token and the node routes out for a human to judge.
var hardUnhealthyStates = map[string]bool{
	slurmStateDown:          true,
	slurmStateInvalidReg:    true,
	slurmStateUnknown:       true,
	slurmStateFuture:        true,
	slurmStateFailing:       true,
	slurmStateFail:          true,
	slurmStateNotResponding: true,
}

// busyStates have work that frees itself: fully allocated, partially
// allocated, in the post-job epilog tail, or idle-but-claimed by a pending
// job (PLANNED) — the scheduler resolves that claim on its own, so it holds
// the group like any other occupation rather than routing the node out.
var busyStates = map[string]bool{
	slurmStateAllocated:  true,
	slurmStateMixed:      true,
	slurmStateCompleting: true,
	slurmStatePlanned:    true,
}

// drainStates block new work while running work finishes — a temporary
// occupation (including work invisible to the scheduler, e.g. SSH jobs under
// a drain lock), not brokenness.
var drainStates = map[string]bool{
	slurmStateDrain:    true,
	slurmStateDraining: true,
}

// knownBenignStates is the complete set a RESOLVING node may carry, built
// as a union so the busy/drain sets cannot drift out of it. Anything else
// fails closed to NON_LAUNCHABLE: the pipeline cannot know an unrecognized
// condition resolves on its own. MAINT is deliberately benign — maintenance
// reservations overlap screening by design; membership safety comes from the
// move mechanics allowlist, not classification. DYNAMIC_NORM marks a node
// registered dynamically, a topology fact with no health meaning
var knownBenignStates = union(map[string]bool{
	slurmStateIdle:        true,
	slurmStateReserved:    true,
	slurmStateMaint:       true,
	slurmStateMaintenance: true,
	slurmStateDynamicNorm: true,
}, busyStates, drainStates)

func union(sets ...map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, set := range sets {
		for token := range set {
			out[token] = true
		}
	}
	return out
}

// classifySlurmLaunchability maps one node's complete tokenized scontrol
// state (base state plus every flag, e.g. ["IDLE", "DRAIN", "RESERVED"]) to a
// launchability class; a single token cannot represent the drained-idle hold case.
//
// Precedence: hard-unhealthy wins; unrecognized fails closed to NON_LAUNCHABLE;
// any drain or busy token means RESOLVING; otherwise LAUNCHABLE.
//
// Tokens are never suffix-trimmed: Slurm's structured output reports flags as
// their own tokens (NOT_RESPONDING, not a "*" suffix), so a suffixed or
// unsplit token is unparsed input and fails closed. An empty list also fails
// closed — an unknown cannot be judged launchable.
func classifySlurmLaunchability(stateTokens []string) Launchability {
	if len(stateTokens) == 0 {
		return NonLaunchable
	}
	resolving := false
	for _, raw := range stateTokens {
		token := strings.ToUpper(strings.TrimSpace(raw))
		if hardUnhealthyStates[token] {
			return NonLaunchable
		}
		if !knownBenignStates[token] {
			return NonLaunchable
		}
		if drainStates[token] || busyStates[token] {
			resolving = true
		}
	}
	if resolving {
		return Resolving
	}
	return Launchable
}

// slurmReadPageSize is both the page of a full-population read and one
// by-ID chunk, so a chunk is one page. A page of drained rows must stay well
// under Temporal's per-payload limit: a drained row runs near 1 KB
const slurmReadPageSize = 1000

// readNodesByIDs is every wrapper's read of named nodes, one chunk per call
func readNodesByIDs(ctx workflow.Context, api SlurmAPI, hostnames []string) ([]*slurm.Node, error) {
	var nodes []*slurm.Node
	for chunk := range slices.Chunk(hostnames, slurmReadPageSize) {
		read, err := api.GetNodesByIDs(ctx, chunk)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, read...)
	}
	return nodes, nil
}

// slurmClassifier implements NodeClassifierCapability over the node table
type slurmClassifier struct {
	slurm SlurmAPI
}

var _ NodeClassifierCapability = (*slurmClassifier)(nil)

func newSlurmClassifier(module SlurmAPI) *slurmClassifier {
	return &slurmClassifier{slurm: module}
}

// ClassifyNodes implements NodeClassifierCapability's contract over the node
// table; the unaccountable case here is a missing row
func (c *slurmClassifier) ClassifyNodes(ctx workflow.Context, hostnames []string, unit groupingUnit) ([]NodeClassification, error) {
	// an unlabelable unit is a producer bug, not per-node churn: fail the
	// call before reading anything rather than mark a whole cohort non-launchable
	if !slices.Contains(unitsFineToCoarse, unit) {
		return nil, fmt.Errorf("grouping unit %q has no label source in this wrapper", unit)
	}
	nodes, err := readNodesByIDs(ctx, c.slurm, hostnames)
	if err != nil {
		return nil, fmt.Errorf("read %d nodes for classification: %w", len(hostnames), err)
	}
	out := make([]NodeClassification, 0, len(hostnames))
	nodeByHostname := make(map[string]*slurm.Node, len(nodes))
	for _, node := range nodes {
		if node == nil {
			return nil, fmt.Errorf("classification read returned a nil node; refusing a producer bug")
		}
		nodeByHostname[node.NodeID] = node
	}
	for _, hostname := range hostnames {
		ref, err := c.locate(hostname)
		if err != nil {
			return nil, err
		}
		node, found := nodeByHostname[hostname]
		if !found {
			// gone between the population read and this one: its state is
			// unknown, and an unknown cannot be judged launchable, so the
			// decision fails closed to the exclude bucket. The blank
			// Group marks it unaccounted-for. Only leavers reach this
			// branch — a newly joined node was never in this tick's
			// population and simply enters the next one
			out = append(out, NodeClassification{
				NodeRef:       ref,
				Launchability: classifySlurmLaunchability(nil),
				Reason:        "no node table row",
			})
			continue
		}
		group := groupOf(ref, unit)
		if group == "" {
			return nil, fmt.Errorf("node %s has no %s label; the cluster's naming gives the unit nothing to group it by", hostname, unit)
		}
		// the full token list crosses into the mapper: a single token
		// cannot represent the drained-idle hold case
		class := classifySlurmLaunchability(node.ScontrolState)
		classification := NodeClassification{
			NodeRef: ref, Group: group, Launchability: class,
			PlatformState: strings.Join(node.ScontrolState, "+"),
		}
		if class == NonLaunchable {
			classification.Reason = "state " + classification.PlatformState
			// the exclusion's typed code is this wrapper's to name: the
			// planners stay platform-agnostic
			classification.ReasonCode = pipeline.ReasonCodeSlurmUnhealthy
		}
		out = append(out, classification)
	}
	return out, nil
}

// locate names the node's place from its hostname alone, so a node the
// table no longer holds still carries it. Every named node resolves a
// domain; a rack is kept only when the naming yields one, and a phase that
// labels by rack refuses a node without it rather than guess
func (c *slurmClassifier) locate(hostname string) (NodeRef, error) {
	domain, err := c.slurm.GetDomainName(hostname)
	if err != nil {
		return NodeRef{}, fmt.Errorf("name the domain of %s: %w", hostname, err)
	}
	if strings.TrimSpace(domain) == "" {
		return NodeRef{}, fmt.Errorf("name the domain of %s: the naming pattern captured an empty domain", hostname)
	}
	ref := NodeRef{Hostname: hostname, Domain: domain}
	if rack, err := c.slurm.GetRackName(hostname); err == nil {
		ref.Rack = rack
	}
	return ref, nil
}
