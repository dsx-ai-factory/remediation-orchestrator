// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for the discovery plan
package touchless

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// owingAll puts every node at this phase, so a row's exclusions come from
// its classification alone
func owingAll(ids map[string]string) map[string]bool {
	owed := make(map[string]bool, len(ids))
	for hostname := range ids {
		owed[hostname] = true
	}
	return owed
}

// planDiscoveryCohort is pure, so its producer contracts pin as table rows —
// no fakes. The reads are exercised through discoverAndClassify's tests
func TestPlanDiscoveryCohort(t *testing.T) {
	phase := phaseSpec{Name: "SNST", Role: "screening", GroupingUnit: groupingUnitNode}
	launchable := func(hostname string) NodeClassification {
		return NodeClassification{NodeRef: NodeRef{Hostname: hostname}, Group: hostname, Launchability: Launchable}
	}

	tests := []struct {
		name            string
		hostnames       []string
		ids             map[string]string
		classifications []NodeClassification
		wantErr         bool
		wantNodes       int
		wantConditions  int
	}{
		{
			name:      "identity and role attached, unregistered excluded visibly",
			hostnames: []string{"n1", "n2", "n3"},
			ids:       map[string]string{"n1": "d-n1", "n2": "d-n2"},
			classifications: []NodeClassification{
				launchable("n1"), launchable("n2"),
			},
			wantNodes: 2, wantConditions: 1,
		},
		{name: "empty cohort emits nothing", wantConditions: 0},
		{
			name:            "empty hostname fails closed",
			hostnames:       []string{"", "n1"},
			ids:             map[string]string{"n1": "d-n1"},
			classifications: []NodeClassification{launchable(""), launchable("n1")},
			wantErr:         true,
		},
		{
			name:            "duplicate hostname fails closed",
			hostnames:       []string{"n1", "n1"},
			ids:             map[string]string{"n1": "d-n1"},
			classifications: []NodeClassification{launchable("n1"), launchable("n1")},
			wantErr:         true,
		},
		{
			name:            "two hostnames sharing one identity fail closed",
			hostnames:       []string{"n1", "n2"},
			ids:             map[string]string{"n1": "d-n1", "n2": "d-n1"},
			classifications: []NodeClassification{launchable("n1"), launchable("n2")},
			wantErr:         true,
		},
		{
			name:            "classification count mismatch fails closed",
			hostnames:       []string{"n1", "n2"},
			ids:             map[string]string{"n1": "d-n1", "n2": "d-n2"},
			classifications: []NodeClassification{launchable("n1")},
			wantErr:         true,
		},
		{
			name:            "duplicate classification fails closed",
			hostnames:       []string{"n1", "n2"},
			ids:             map[string]string{"n1": "d-n1", "n2": "d-n2"},
			classifications: []NodeClassification{launchable("n1"), launchable("n1")},
			wantErr:         true,
		},
		{
			name:            "classification for a node never requested fails closed",
			hostnames:       []string{"n1", "n2"},
			ids:             map[string]string{"n1": "d-n1", "n2": "d-n2"},
			classifications: []NodeClassification{launchable("n1"), launchable("n9")},
			wantErr:         true,
		},
		{
			name:            "unclassifiable node raises its own condition",
			hostnames:       []string{"n1", "n2"},
			ids:             map[string]string{"n1": "d-n1", "n2": "d-n2"},
			classifications: []NodeClassification{launchable("n1"), {NodeRef: NodeRef{Hostname: "n2"}, Launchability: NonLaunchable}},
			wantNodes:       2, wantConditions: 1,
		},
		{
			name:            "unregistered and unclassifiable raise distinct conditions",
			hostnames:       []string{"n1", "n2", "n3"},
			ids:             map[string]string{"n1": "d-n1", "n2": "d-n2"},
			classifications: []NodeClassification{launchable("n1"), {NodeRef: NodeRef{Hostname: "n2"}, Launchability: NonLaunchable}},
			wantNodes:       2, wantConditions: 2,
		},
		{
			name:            "blank group on a healthy classification fails closed",
			hostnames:       []string{"n1"},
			ids:             map[string]string{"n1": "d-n1"},
			classifications: []NodeClassification{{NodeRef: NodeRef{Hostname: "n1"}, Launchability: Launchable}},
			wantErr:         true,
		},
		{
			name:            "unknown launchability class fails closed",
			hostnames:       []string{"n1", "n2"},
			ids:             map[string]string{"n1": "d-n1", "n2": "d-n2"},
			classifications: []NodeClassification{launchable("n1"), {NodeRef: NodeRef{Hostname: "n2"}, Group: "n2", Launchability: "DEGRADED"}},
			wantErr:         true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, conditions, err := planDiscoveryCohort(phase, &cohortFacts{hostnames: tt.hostnames, idByHostname: tt.ids, classifications: tt.classifications, owedHere: owingAll(tt.ids)})
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if len(result.Nodes) != tt.wantNodes || len(conditions) != tt.wantConditions {
				t.Errorf("nodes = %d, conditions = %d, want %d and %d", len(result.Nodes), len(conditions), tt.wantNodes, tt.wantConditions)
			}
			for _, node := range result.Nodes {
				if node.DatacenterNodeID == "" || node.Role != "screening" {
					t.Errorf("node %s missing identity or role: %+v", node.Hostname, node)
				}
			}
		})
	}
}

// the lock merge: a lock is occupancy the platform state may not show
func TestPlanDiscoveryCohortLockMerge(t *testing.T) {
	phase := phaseSpec{Name: "MNST", Role: "screening", GroupingUnit: groupingUnitDomain, MinNodes: 2}
	hostnames := []string{"n1", "n2", "n3"}
	ids := map[string]string{"n1": "d1", "n2": "d2", "n3": "d3"}
	classifications := []NodeClassification{
		{NodeRef: NodeRef{Hostname: "n1"}, Group: "dom1", Launchability: Launchable},
		{NodeRef: NodeRef{Hostname: "n2"}, Group: "dom1", Launchability: Resolving, PlatformState: "ALLOCATED"},
		{NodeRef: NodeRef{Hostname: "n3"}, Group: "dom1", Launchability: NonLaunchable, Reason: "state DOWN"},
	}
	locked := map[string]lockHolder{
		"n1": {WorkflowID: "wf-1", RunID: "run-1"},
		"n2": {WorkflowID: "wf-2", RunID: "run-2"},
		"n3": {WorkflowID: "wf-3", RunID: "run-3"},
	}
	result, _, err := planDiscoveryCohort(phase, &cohortFacts{hostnames: hostnames, idByHostname: ids, classifications: classifications, lockHolders: locked, owedHere: owingAll(ids)})
	if err != nil {
		t.Fatalf("planDiscoveryCohort: %v", err)
	}
	byHost := map[string]NodeClassification{}
	for _, node := range result.Nodes {
		byHost[node.Hostname] = node
	}
	// a locked launchable node would only be vetoed at dispatch, failing the
	// whole group's launch — it resolves instead, naming the holder, and the
	// custody stamp says the lock is the sole cause
	if node := byHost["n1"]; node.Launchability != Resolving || !strings.Contains(node.Reason, "wf-1/run-1") || !node.LockCustody {
		t.Errorf("n1 = %+v, want Resolving with the lock holder named and custody stamped", node)
	}
	// an already-resolving node gains the explanation it lacked, but never
	// the custody stamp: the platform state outlives the lock's release
	if node := byHost["n2"]; node.Launchability != Resolving || !strings.Contains(node.Reason, "wf-2/run-2") || node.LockCustody {
		t.Errorf("n2 = %+v, want the lock holder as its reason and no custody stamp", node)
	}
	// broken outranks locked: a lock resolves, broken does not
	if node := byHost["n3"]; node.Launchability != NonLaunchable || node.Reason != "state DOWN" || node.LockCustody {
		t.Errorf("n3 = %+v, want NonLaunchable with its own reason kept", node)
	}
}

func TestPlanDiscoveryCohortRefusesMissingFacts(t *testing.T) {
	// nil is a skipped fetch, not an empty role
	if _, _, err := planDiscoveryCohort(phaseSpec{Name: "SNST", Role: "screening"}, nil); err == nil {
		t.Error("nil cohort facts were accepted")
	}
}

// the manager's verdict outranks platform state and locks alike: nothing
// can safely run on a node the manager cannot vouch for
func TestPlanDiscoveryCohortManagerVerdict(t *testing.T) {
	phase := phaseSpec{Name: "MNST", Role: "screening", GroupingUnit: groupingUnitDomain, MinNodes: 2}
	facts := &cohortFacts{
		hostnames:    []string{"n1", "n2"},
		idByHostname: map[string]string{"n1": "d1", "n2": "d2"},
		owedHere:     owingAll(map[string]string{"n1": "d1", "n2": "d2"}),
		classifications: []NodeClassification{
			{NodeRef: NodeRef{Hostname: "n1"}, Group: "dom1", Launchability: Launchable},
			{NodeRef: NodeRef{Hostname: "n2"}, Group: "dom1", Launchability: Launchable},
		},
		lockHolders:    map[string]lockHolder{"n2": {WorkflowID: "wf", RunID: "run"}},
		bcmUnavailable: map[string]string{"n2": "BCM status is DOWN"},
	}
	result, conditions, err := planDiscoveryCohort(phase, facts)
	if err != nil {
		t.Fatalf("planDiscoveryCohort: %v", err)
	}
	byHost := map[string]NodeClassification{}
	for _, node := range result.Nodes {
		byHost[node.Hostname] = node
	}
	if node := byHost["n2"]; node.Launchability != NonLaunchable || node.Reason != "BCM status is DOWN" || node.ReasonCode != pipeline.ReasonCodeNodeNotEligible {
		t.Errorf("n2 = %+v, want the manager's verdict over the lock, typed NODE_NOT_ELIGIBLE", node)
	}
	if node := byHost["n1"]; node.Launchability != Launchable {
		t.Errorf("n1 = %+v, want the vouched-for peer untouched", node)
	}
	var ineligible *NotificationCondition
	for i := range conditions {
		if conditions[i].Kind == conditionNodesIneligible {
			ineligible = &conditions[i]
		}
	}
	if ineligible == nil || len(ineligible.Hostnames) != 1 || ineligible.Hostnames[0] != "n2" {
		t.Fatalf("conditions = %+v, want nodes_ineligible naming n2", conditions)
	}
}

// data-only: a tick with every node vouched for raises nothing, since
// nodes_ineligible never clears
func TestPlanDiscoveryCohortNoIneligibleRaiseWhenAllVouched(t *testing.T) {
	phase := phaseSpec{Name: "MNST", Role: "screening", GroupingUnit: groupingUnitDomain, MinNodes: 2}
	facts := &cohortFacts{
		hostnames:    []string{"n1"},
		idByHostname: map[string]string{"n1": "d1"},
		owedHere:     owingAll(map[string]string{"n1": "d1"}),
		classifications: []NodeClassification{
			{NodeRef: NodeRef{Hostname: "n1"}, Group: "dom1", Launchability: Launchable},
		},
	}
	_, conditions, err := planDiscoveryCohort(phase, facts)
	if err != nil {
		t.Fatalf("planDiscoveryCohort: %v", err)
	}
	if ineligible := conditionOf(conditions, conditionNodesIneligible, ""); ineligible != nil {
		t.Errorf("condition = %+v, want no nodes_ineligible emission when every node is vouched for", ineligible)
	}
}

// the platform's own hard exclusion raises unhealthy_nodes; a node the
// manager also disowns raises as ineligible alone, and a healthy tick
// raises neither
func TestPlanDiscoveryCohortUnhealthyNodes(t *testing.T) {
	phase := phaseSpec{Name: "MNST", Role: "screening", GroupingUnit: groupingUnitDomain, MinNodes: 2}
	facts := &cohortFacts{
		hostnames:    []string{"n1", "n2", "n3"},
		idByHostname: map[string]string{"n1": "d1", "n2": "d2", "n3": "d3"},
		owedHere:     owingAll(map[string]string{"n1": "d1", "n2": "d2", "n3": "d3"}),
		classifications: []NodeClassification{
			{NodeRef: NodeRef{Hostname: "n1"}, Group: "dom1", Launchability: Launchable},
			{NodeRef: NodeRef{Hostname: "n2"}, Group: "dom1", Launchability: NonLaunchable, Reason: "state DOWN"},
			{NodeRef: NodeRef{Hostname: "n3"}, Group: "dom1", Launchability: NonLaunchable, Reason: "state DOWN"},
		},
		bcmUnavailable: map[string]string{"n3": "BCM status is DOWN"},
	}
	_, conditions, err := planDiscoveryCohort(phase, facts)
	if err != nil {
		t.Fatalf("planDiscoveryCohort: %v", err)
	}
	unhealthy := conditionOf(conditions, conditionUnhealthyNodes, "")
	if unhealthy == nil || unhealthy.Clearing() || len(unhealthy.Hostnames) != 1 || unhealthy.Hostnames[0] != "n2" {
		t.Fatalf("conditions = %+v, want unhealthy_nodes naming n2 alone: the manager's verdict owns n3", conditions)
	}
	if ineligible := conditionOf(conditions, conditionNodesIneligible, ""); ineligible == nil || len(ineligible.Hostnames) != 1 || ineligible.Hostnames[0] != "n3" {
		t.Errorf("condition = %+v, want nodes_ineligible owning n3", ineligible)
	}

	// the tick that finds everyone healthy raises neither condition
	facts.classifications[1].Launchability = Launchable
	facts.classifications[2].Launchability = Launchable
	facts.bcmUnavailable = nil
	_, conditions, err = planDiscoveryCohort(phase, facts)
	if err != nil {
		t.Fatalf("planDiscoveryCohort: %v", err)
	}
	if unhealthy := conditionOf(conditions, conditionUnhealthyNodes, ""); unhealthy != nil {
		t.Errorf("condition = %+v, want no unhealthy_nodes emission once every node reads healthy", unhealthy)
	}
}

// a data-only key about a node is raised only at the phase it owes: n1 is
// broken and still owes SNST, so SNST names it and MNST, sharing the role,
// stays silent about it
func TestDiscoverAndClassifyNamesANodeOnlyAtThePhaseItOwes(t *testing.T) {
	cluster := newFakeCluster().withRole("screening", "n1", "n2")
	for _, hostname := range []string{"n1", "n2"} {
		cluster.nodeIDs[hostname] = "d-" + hostname
		cluster.groups[hostname] = "dom1"
	}
	cluster.launchabilityByHost["n1"] = NonLaunchable
	module := New(cluster.deps())
	spec, err := module.resolveSpec(engineTwoPhaseDict())
	if err != nil {
		t.Fatalf("resolveSpec: %v", err)
	}
	tick := mustTick(t, module, spec)
	for name, want := range map[pipeline.PhaseType]bool{"SNST": true, "MNST": false} {
		phase, err := spec.phaseByName(name)
		if err != nil {
			t.Fatalf("phaseByName: %v", err)
		}
		_, conditions, err := module.discoverAndClassify(nil, tick, phase)
		if err != nil {
			t.Fatalf("discoverAndClassify(%s): %v", name, err)
		}
		if got := len(conditionsByKind(conditions, conditionUnhealthyNodes)) == 1; got != want {
			t.Errorf("%s: conditions = %+v, want unhealthy_nodes naming n1 %v", name, conditions, want)
		}
	}
}
