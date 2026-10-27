// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The discovery plan: deciding the phase's classified cohort from what the
// cluster reported. Pure — the reads live in mechanics
package touchless

import (
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// applyLiveOverlay is the one live-state precedence every classification
// reader applies: the cluster manager's disowning outranks a lock, which
// outranks the classifier's own platform state
func applyLiveOverlay(classification NodeClassification, bcmUnavailable map[string]string, lockHolders map[string]lockHolder) (out NodeClassification, bcmDown bool, holder lockHolder, locked bool) {
	out = classification
	if cause, down := bcmUnavailable[out.Hostname]; down {
		out.Launchability = NonLaunchable
		out.Reason = cause
		out.ReasonCode = pipeline.ReasonCodeNodeNotEligible
		return out, true, lockHolder{}, false
	}
	holder, locked = lockHolders[out.Hostname]
	if !locked || out.Launchability == NonLaunchable {
		return out, false, lockHolder{}, false
	}
	// custody is stamped only when the lock is the sole cause: a node the
	// platform also holds keeps its external verdict, which the lock's
	// bounded release cannot clear
	out.LockCustody = out.Launchability == Launchable
	out.Launchability = Resolving
	if out.Reason == "" {
		out.Reason = fmt.Sprintf("locked by screen test %s/%s", holder.WorkflowID, holder.RunID)
	}
	return out, false, holder, true
}

// planDiscoveryCohort turns discovery's raw facts into the phase's
// classified population
func planDiscoveryCohort(phase phaseSpec, facts *cohortFacts) (*DiscoverResult, []NotificationCondition, error) {
	if facts == nil {
		return nil, nil, fmt.Errorf("phase %s discovery got no cohort facts; refusing a producer bug", phase.Name)
	}
	hostnames, idByHostname, classifications, lockHolders := facts.hostnames, facts.idByHostname, facts.classifications, facts.lockHolders
	bcmUnavailable := facts.bcmUnavailable
	if len(hostnames) == 0 {
		// an empty role has nothing to raise, and these kinds never clear
		return &DiscoverResult{Phase: phase.Name}, nil, nil
	}

	seen := make(map[string]bool, len(hostnames))
	for _, hostname := range hostnames {
		if hostname == "" {
			return nil, nil, fmt.Errorf("role %s contains an empty hostname; refusing a producer bug", phase.Role)
		}
		if seen[hostname] {
			return nil, nil, fmt.Errorf("role %s contains hostname %s twice; refusing a producer bug", phase.Role, hostname)
		}
		seen[hostname] = true
	}

	// the fetch layer also skips unregistered nodes, but only to spare doomed
	// lookups; who is in the cohort is a decision, so it is derived again here
	// where a table test can pin it
	registered := make([]string, 0, len(hostnames))
	unregistered := make([]string, 0)
	hostnameByID := make(map[string]string, len(hostnames))
	for _, hostname := range hostnames {
		id := idByHostname[hostname]
		if id == "" {
			unregistered = append(unregistered, hostname)
			continue
		}
		// two hostnames sharing one identity would write two nodes' evidence
		// into one history
		if other, taken := hostnameByID[id]; taken {
			return nil, nil, fmt.Errorf("registry maps %s and %s to the same node id %s; refusing a producer bug", other, hostname, id)
		}
		hostnameByID[id] = hostname
		registered = append(registered, hostname)
	}
	if len(registered) > 0 && facts.owedHere == nil {
		return nil, nil, fmt.Errorf("phase %s discovery got no walk for its registered nodes; refusing a producer bug", phase.Name)
	}
	if len(classifications) != len(registered) {
		return nil, nil, fmt.Errorf("classifier returned %d classifications for %d identified nodes; refusing a partial result", len(classifications), len(registered))
	}
	byHostname := make(map[string]NodeClassification, len(classifications))
	for _, classification := range classifications {
		if _, dup := byHostname[classification.Hostname]; dup {
			return nil, nil, fmt.Errorf("classifier returned hostname %q twice; refusing a producer bug", classification.Hostname)
		}
		byHostname[classification.Hostname] = classification
	}

	result := &DiscoverResult{Phase: phase.Name, Nodes: make([]NodeClassification, 0, len(registered)), unregistered: unregistered}
	var unclassifiable []string
	var ineligible []string
	var unhealthy []string
	for _, hostname := range registered {
		classification, ok := byHostname[hostname]
		if !ok {
			return nil, nil, fmt.Errorf("classifier returned no classification for %q; refusing a partial result", hostname)
		}
		if !classification.Launchability.Valid() {
			return nil, nil, fmt.Errorf("classifier returned unknown launchability %q for %q; refusing a producer bug", classification.Launchability, hostname)
		}
		classification.DatacenterNodeID = idByHostname[hostname]
		classification.Role = phase.Role
		// nothing can safely run on a node the manager cannot vouch for
		var bcmDown bool
		classification, bcmDown, _, _ = applyLiveOverlay(classification, bcmUnavailable, lockHolders)
		// a data key names a node only at the phase it owes
		owed := facts.owedHere[hostname]
		if bcmDown {
			if owed {
				ineligible = append(ineligible, hostname)
			}
		} else if classification.Group == "" {
			// a blank group is the classifier marking a node it could not
			// fully account for this tick — legal only on a non-launchable
			// classification, and surfaced rather than blending into the
			// ordinary non-launchable population
			if classification.Launchability != NonLaunchable {
				return nil, nil, fmt.Errorf("classifier returned %s node %q with no group label; refusing a producer bug", classification.Launchability, hostname)
			}
			if owed {
				unclassifiable = append(unclassifiable, hostname)
			}
		} else if classification.Launchability == NonLaunchable && owed {
			// the classifier's own hard exclusion
			unhealthy = append(unhealthy, hostname)
		}
		result.Nodes = append(result.Nodes, classification)
	}
	return result, discoveryConditions(phase, unregistered, ineligible, unclassifiable, unhealthy), nil
}

// discoveryConditions raises each population kind while its hostnames are
// non-empty; data-only, so none ever clears
func discoveryConditions(phase phaseSpec, unregistered, ineligible, unclassifiable, unhealthy []string) []NotificationCondition {
	raise := func(kind notificationConditionKind, hostnames []string, reason string) []NotificationCondition {
		if len(hostnames) == 0 {
			return nil
		}
		return []NotificationCondition{raiseCondition(kind, phase.Name, "", hostnames, reason)}
	}
	var conditions []NotificationCondition
	conditions = append(conditions, raise(conditionUnregisteredNodes, unregistered,
		"no usable node registry identity (row missing or identity blank); excluded from discovery until registered")...)
	conditions = append(conditions, raise(conditionNodesIneligible, ineligible,
		"the cluster manager reports these nodes unavailable; excluded until it vouches for them")...)
	conditions = append(conditions, raise(conditionUnclassifiableNodes, unclassifiable,
		"could not be fully classified this tick (node table row or group label unavailable); excluded until a read accounts for them")...)
	conditions = append(conditions, raise(conditionUnhealthyNodes, unhealthy,
		"the platform reports these nodes broken; excluded from their groups until the platform reports them healthy")...)
	return conditions
}
