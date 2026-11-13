// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The Kubernetes classification wrapper. Rack and domain come from the
// topology provider, since a node's labels carry no topology the pipeline can
// trust
package touchless

import (
	"fmt"
	"slices"
	"strings"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kubernetes"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

// PlatformState tokens stay stable, since they reach recorded reasons
const (
	kubeStateReady        = "Ready"
	kubeStateNotReady     = "NotReady"
	kubeStateNoGPU        = "NoGPU"
	kubeStateGPUUnhealthy = "GPUUnhealthy"
	kubeStateForeignTaint = "ForeignTaint"
	kubeStateUnfenced     = "Unfenced"
)

type kubeVerdict struct {
	class  Launchability
	state  string
	reason string
}

// classifyKubeNode takes role empty when the node's value binds none of ours.
// Every class but Launchable is a fault no wait resolves
func classifyKubeNode(node kubernetes.NodeDetail, role string, mustBeFenced bool, fenceKey string, tolerated map[string]bool) kubeVerdict {
	if node.Ready != kubeConditionTrue {
		reason := "the node is not Ready"
		if node.ReadyReason != "" {
			reason = fmt.Sprintf("the node is not Ready (%s)", node.ReadyReason)
		}
		return kubeVerdict{class: NonLaunchable, state: kubeStateNotReady, reason: reason}
	}
	if node.GPUCapacity == 0 {
		return kubeVerdict{class: NonLaunchable, state: kubeStateNoGPU, reason: "the node has no nvidia.com/gpu capacity"}
	}
	if node.GPUAllocatable < node.GPUCapacity {
		return kubeVerdict{
			class: NonLaunchable, state: kubeStateGPUUnhealthy,
			reason: fmt.Sprintf("%d of %d GPUs are allocatable; a GPU is marked unhealthy", node.GPUAllocatable, node.GPUCapacity),
		}
	}
	if foreign := kubeForeignTaints(node.Taints, role != "", fenceKey, tolerated); len(foreign) > 0 {
		return kubeVerdict{class: NonLaunchable, state: kubeStateForeignTaint, reason: "tainted by another owner: " + strings.Join(foreign, ", ")}
	}
	if mustBeFenced && !kubeHasFenceTaint(node, fenceKey) {
		// the pipeline never fences on discovery: hand-in is the operator's job
		reason := fmt.Sprintf("in testing role %s without taint %s; the operator completes the hand-in", role, fenceKey)
		return kubeVerdict{class: NonLaunchable, state: kubeStateUnfenced, reason: reason}
	}
	return kubeVerdict{class: Launchable, state: kubeStateReady}
}

// kubeHasFenceTaint accepts any effect, since the module replaces a taint by
// key whatever its effect
func kubeHasFenceTaint(node kubernetes.NodeDetail, fenceKey string) bool {
	return slices.ContainsFunc(node.Taints, func(taint *kubernetes.Taint) bool { return taint.Key == fenceKey })
}

// kubeForeignTaints counts our fence as foreign on a node in no role of ours:
// it is another pipeline's or one an interrupted move left, and either way
// not ours to launch through. A tolerated key is never foreign, whatever its effect
func kubeForeignTaints(taints []*kubernetes.Taint, inOurRole bool, fenceKey string, tolerated map[string]bool) []string {
	var foreign []string
	for _, taint := range taints {
		if tolerated[taint.Key] || (inOurRole && taint.Key == fenceKey) {
			continue
		}
		if taint.Effect == kubeTaintNoSchedule || taint.Effect == kubeTaintNoExecute {
			foreign = append(foreign, taint.Key+":"+taint.Effect)
		}
	}
	slices.Sort(foreign)
	return slices.Compact(foreign)
}

type kubeClassifier struct {
	population  *kubePopulation
	locations   locationReader
	roleByValue map[string]string
	fenceKey    string
	tolerated   map[string]bool
	testing     map[string]bool
	// located is nil where the provider could not place the node. A place
	// cannot change within a tick, so each node is located once
	located map[string]*topology.NodeLocation
}

var _ NodeClassifierCapability = (*kubeClassifier)(nil)

func newKubeClassifier(population *kubePopulation, locations locationReader, kubeBound kubernetesBindings, testingRoles map[string]bool) *kubeClassifier {
	return &kubeClassifier{
		population: population, locations: locations,
		roleByValue: kubeBound.roleByValue, fenceKey: kubeBound.fenceTaintKey, tolerated: kubeBound.toleratedTaintKeys, testing: testingRoles,
		located: map[string]*topology.NodeLocation{},
	}
}

func (c *kubeClassifier) roleOf(node kubernetes.NodeDetail) (string, bool) {
	role := c.roleByValue[node.Labels[kubernetesRoleKey]]
	return role, c.testing[role]
}

// ClassifyNodes answers a hostname the read does not hold as non-launchable
// with a blank Group: it left the cluster since discovery
func (c *kubeClassifier) ClassifyNodes(ctx workflow.Context, hostnames []string, unit groupingUnit) ([]NodeClassification, error) {
	if !slices.Contains(unitsFineToCoarse, unit) {
		return nil, fmt.Errorf("grouping unit %q has no label source in this wrapper", unit)
	}
	if err := c.population.load(ctx); err != nil {
		return nil, err
	}
	if err := c.placePopulation(ctx); err != nil {
		return nil, err
	}
	out := make([]NodeClassification, 0, len(hostnames))
	for _, hostname := range hostnames {
		node, found := c.population.byName[hostname]
		if !found {
			out = append(out, NodeClassification{
				NodeRef:       NodeRef{Hostname: hostname},
				Launchability: NonLaunchable,
				Reason:        "no node of that name in the cluster",
			})
			continue
		}
		role, testing := c.roleOf(node)
		verdict := classifyKubeNode(node, role, testing, c.fenceKey, c.tolerated)
		ref := NodeRef{Hostname: hostname}
		var group string
		if location := c.located[hostname]; location == nil {
			verdict = kubeVerdict{class: NonLaunchable, state: verdict.state, reason: "no inventory location"}
		} else {
			ref.Domain, ref.Rack = location.DomainName, location.RackName
			if group = groupOf(ref, unit); group == "" {
				verdict = kubeVerdict{class: NonLaunchable, state: verdict.state, reason: fmt.Sprintf("inventory places the node in no %s", unit)}
			}
		}
		classification := NodeClassification{NodeRef: ref, Group: group, Launchability: verdict.class, PlatformState: verdict.state, Reason: verdict.reason}
		if verdict.class == NonLaunchable {
			classification.ReasonCode = pipeline.ReasonCodeNodeNotEligible
		}
		out = append(out, classification)
	}
	return out, nil
}

// placePopulation looks up only nodes not yet located, so a later phase
// classifying again costs no lookup
func (c *kubeClassifier) placePopulation(ctx workflow.Context) error {
	var unlocated []string
	for _, name := range c.population.names() {
		if _, asked := c.located[name]; !asked {
			unlocated = append(unlocated, name)
		}
	}
	if len(unlocated) == 0 {
		return nil
	}
	locations, err := c.locations.NodeLocations(ctx, unlocated)
	if err != nil {
		return fmt.Errorf("locate %d nodes: %w", len(unlocated), err)
	}
	// walks the asked names so a miss is remembered as well as a hit
	for _, name := range unlocated {
		if location, placed := locations[name]; placed {
			c.located[name] = &location
		} else {
			c.located[name] = nil
		}
	}
	return nil
}

// locate leaves a run-only member's labels blank, which the row accepts
func (c *kubeClassifier) locate(hostname string) (NodeRef, error) {
	return NodeRef{Hostname: hostname}, nil
}
