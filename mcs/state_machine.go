// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mcs

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// bmcHostRE matches the BMC host an out-of-band ipmitool command targets.
var bmcHostRE = regexp.MustCompile(`-H\s+(\S+)`)

func (c *ClusterState) ApplySSHCommand(nodeID, command string) (ActionResult, error) {
	return c.ApplyEvent(ClassifySSHCommand(nodeID, command))
}

func (c *ClusterState) ApplyEvent(event Event) (ActionResult, error) {
	if event.NodeID == "" {
		return ActionResult{}, fmt.Errorf("event node id is required")
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	return c.applyEventLocked(event, c.clockNow())
}

func (c *ClusterState) applyEventLocked(event Event, now time.Time) (ActionResult, error) {
	node, ok := c.nodes[event.NodeID]
	if !ok {
		return ActionResult{}, fmt.Errorf("node %q not found", event.NodeID)
	}
	if node.PoweredOff && !event.Control {
		return ActionResult{}, fmt.Errorf("ssh: connect to host %s port 22: No route to host", event.NodeID)
	}
	// A Slurm node update acts on the nodes it names, wherever scontrol ran,
	// and a chassis power command acts on its -H node, so their scenarios see
	// it. Other control node commands reach none.
	nodes := []*NodeState{node}
	if event.Control {
		nodes = nil
	}
	switch event.Kind {
	case ActionSlurmDrain, ActionSlurmResume, ActionSlurmReasonUpdate:
		var err error
		if nodes, err = c.nodesForCommandLocked(event); err != nil {
			return ActionResult{}, err
		}
	case ActionPowerOff, ActionPowerOn:
		if host := regexFirstSubmatch(bmcHostRE, event.Command); host != "" {
			target, err := c.bmcHostNodeLocked(host)
			if err != nil {
				return ActionResult{}, err
			}
			nodes = []*NodeState{target}
		}
	}
	if err := c.applyBuiltInEventLocked(event, nodes, now); err != nil {
		return ActionResult{}, err
	}
	var result ActionResult
	for _, node := range nodes {
		nodeResult, err := c.applyNodeActionLocked(node, event)
		if err != nil {
			return ActionResult{}, err
		}
		if !result.Matched {
			result = nodeResult
		}
	}
	return result, nil
}

func (c *ClusterState) applyNodeActionLocked(node *NodeState, event Event) (ActionResult, error) {
	if node.ScenarioID == "" {
		result, matched, err := c.applyDefaultActionLocked(node, event)
		if matched || err != nil {
			return result, err
		}
		return ActionResult{}, nil
	}
	scenario, ok := c.scenarios[node.ID]
	if !ok {
		return ActionResult{}, fmt.Errorf("scenario for node %q not found", node.ID)
	}

	for i := range scenario.Actions {
		action := &scenario.Actions[i]
		if !stateMatches(action.From, node.State) {
			continue
		}
		if !actionMatchesEvent(node, action, event) {
			continue
		}
		if !actionGuardMatches(node, action) {
			continue
		}

		from := node.State
		succeeded := resolveActionOutcome(scenario, node, action, event)
		outcome := ActionOutcomeSuccess
		effects := actionSuccessEffects(action)
		defaultTo := action.To
		if !succeeded {
			outcome = ActionOutcomeFailure
			effects = action.OnFailure
			defaultTo = from
		}
		to, err := applyEffects(node, effects, defaultTo)
		if err != nil {
			return ActionResult{}, err
		}
		c.reconcileReservationsLocked()
		if effects.ClearScenario {
			delete(c.scenarios, node.ID)
		}
		return ActionResult{
			Matched:    true,
			Succeeded:  succeeded,
			Outcome:    outcome,
			Name:       action.Name,
			Kind:       action.Kind,
			From:       from,
			To:         to,
			ScenarioID: scenario.ID,
		}, nil
	}
	result, matched, err := c.applyDefaultActionLocked(node, event)
	if matched || err != nil {
		return result, err
	}
	return ActionResult{}, nil
}

// bmcHostNodeLocked returns the node whose BMC is host. A BMC host is the node
// ID followed by the BMC network domain.
func (c *ClusterState) bmcHostNodeLocked(host string) (*NodeState, error) {
	nodeID, _, _ := strings.Cut(host, ".")
	node, ok := c.nodes[nodeID]
	if !ok {
		return nil, fmt.Errorf("Address lookup for %s failed", host)
	}
	return node, nil
}
