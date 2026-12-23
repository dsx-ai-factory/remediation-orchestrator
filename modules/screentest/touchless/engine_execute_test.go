// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// a handle from one phase's gates must not drive another phase's tick

func TestExecuteTestRoundsRefusesForeignHandles(t *testing.T) {
	module, spec, phase := engineFixture(t, newFakeCluster())
	discovered := engineDiscovery("n1", "n2")
	discovered.Phase = "MNST"
	_, _, err := module.executeTestRounds(nil, retick(t, module, spec), phase, discovered, engineSelect(2, "n1", "n2"))
	if err == nil || !strings.Contains(err.Error(), "stamped") {
		t.Errorf("err = %v, want the foreign discovery handle refused", err)
	}
}

func TestExecuteTestRoundsRefusesProducerBugs(t *testing.T) {
	cluster := newFakeCluster()
	module, spec, phase := engineFixture(t, cluster)
	discovered := engineDiscovery("n1", "n2")
	selected := engineSelect(2, "n1", "n2")

	if _, _, err := module.executeTestRounds(nil, nil, phase, discovered, selected); err == nil {
		t.Error("a nil spec was accepted")
	}
	if _, _, err := module.executeTestRounds(nil, retick(t, module, spec), phase, nil, selected); err == nil {
		t.Error("a nil discovery result was accepted")
	}
	if _, _, err := module.executeTestRounds(nil, retick(t, module, spec), phase, discovered, nil); err == nil {
		t.Error("a nil readiness result was accepted")
	}
	liveIDTick := retick(t, module, spec)
	liveIDTick.pipelineRunID = 0
	if _, _, err := module.executeTestRounds(nil, liveIDTick, phase, discovered, selected); err == nil {
		t.Error("pipeline run id 0 was accepted")
	}

	if _, _, err := module.executeTestRounds(nil, retick(t, module, spec), phase, engineDiscovery("n1"), selected); err == nil || !strings.Contains(err.Error(), "never discovered") {
		t.Errorf("undiscovered gate-cleared member = %v, want the contradiction refused", err)
	}
}

// the reservation-coherence pin: discovery reads exactly one role — one
// reservation — so a launch cohort can never draft a node from another
// reservation. memberRefs refuses the tick whole when a gate-cleared member
// the phase never discovered shows up
func TestExecuteTestRoundsRefusesUndiscoveredCohortMember(t *testing.T) {
	cluster := newFakeCluster()
	module, spec, phase := engineFixture(t, cluster)

	_, _, err := module.executeTestRounds(nil, retick(t, module, spec), phase, engineDiscovery("n1"), engineSelect(2, "n1", "n2"))
	if err == nil || !strings.Contains(err.Error(), "never discovered") {
		t.Errorf("err = %v, want the undiscovered member refused by name", err)
	}
}

// a live tick without a minted run id records under nothing; a dry tick
// carries the unminted 0

func TestExecuteTestRoundsRunIDGuardTracksDryRun(t *testing.T) {
	module, spec, phase := engineFixture(t, newFakeCluster())
	dryIDTick := retick(t, module, spec)
	dryIDTick.pipelineRunID = 0
	if _, _, err := module.executeTestRounds(nil, dryIDTick, phase, engineDiscovery("n1", "n2"), engineSelect(2, "n1", "n2")); err == nil {
		t.Error("a live tick with run id 0 was accepted")
	}
	dry := dryTick(t, module, spec.spec)
	dry.pipelineRunID = 0
	if _, _, err := module.executeTestRounds(nil, dry, phase, engineDiscovery("n1", "n2"), engineSelect(2, "n1", "n2")); err != nil {
		t.Errorf("dry tick with run id 0 = %v, want accepted", err)
	}
}

// a manager-down peer is excluded with a typed record and its group
// proceeds without it

func TestExecuteTestRoundsExcludesManagerDownNodes(t *testing.T) {
	cluster := newFakeCluster().withRole("screening", "n1", "n2")
	cluster.nodeIDs = map[string]string{"n1": "d-n1", "n2": "d-n2"}
	cluster.bcmDown = map[string]string{"n2": "BCM status is DOWN"}
	module, spec, phase := engineFixture(t, cluster)
	discovered, conditions, err := module.discoverAndClassify(nil, spec, phase)
	if err != nil {
		t.Fatalf("discoverAndClassify: %v", err)
	}
	raised := false
	for _, condition := range conditions {
		if condition.Kind == conditionNodesIneligible && len(condition.Hostnames) == 1 && condition.Hostnames[0] == "n2" {
			raised = true
		}
	}
	if !raised {
		t.Fatalf("conditions = %+v, want nodes_ineligible naming the down node", conditions)
	}
	if _, _, reconcileErr := module.reconcilePlacement(nil, spec, phase, discovered); reconcileErr != nil {
		t.Fatalf("reconcilePlacement: %v", reconcileErr)
	}
	selected := engineSelect(1, "n1")
	outcome, _, err := module.executeTestRounds(nil, retick(t, module, spec), phase, discovered, selected)
	if err != nil {
		t.Fatalf("executeTestRounds: %v", err)
	}
	if len(outcome.Launched) != 1 || outcome.Launched[0] != "n1" {
		t.Errorf("launched = %v, want the vouched-for peer to proceed alone", outcome.Launched)
	}
	for _, record := range cluster.recorded {
		if record.TransitionType == pipeline.NodeTransitionExcluded && record.Nodes[0].Hostname == "n2" {
			if record.ReasonCode != pipeline.ReasonCodeNodeNotEligible {
				t.Errorf("exclusion = %+v, want NODE_NOT_ELIGIBLE", record)
			}
			return
		}
	}
	t.Error("no EXCLUDED record for the manager-down node")
}

// a superseded non-launchable node (its story already settled past this
// phase) must not get a spurious EXCLUDED record at the earlier phase it
// has moved beyond — the same supersession rule that routes nowhere and
// parks nothing for it also withholds this observation
func TestExecuteTestRoundsSkipsExclusionForSupersededNonLaunchableNode(t *testing.T) {
	cluster := newFakeCluster().withRole("screening", "n1").
		withTestStatus("st/snst", "d-n1", nodeTestStatus{LatestEvent: EventFailed, NumberOfRuns: 1}).
		// n1's story already settled past SNST via MNST's own pass: a stale
		// projection shape, the same one TestSelectReadyParksGroupOnParticipantSettledPast uses
		withTestStatus("st/mnst", "d-n1", nodeTestStatus{LatestEvent: EventPassed, NumberOfRuns: 1})
	module := New(cluster.deps())
	spec, err := module.resolveSpec(twoRoleDict())
	if err != nil {
		t.Fatalf("resolveSpec: %v", err)
	}
	snst, err := spec.phaseByName("SNST")
	if err != nil {
		t.Fatalf("phaseByName SNST: %v", err)
	}
	tick := mustTick(t, module, spec)
	discovered := &DiscoverResult{Phase: "SNST", Nodes: []NodeClassification{
		{NodeRef: NodeRef{Hostname: "n1", DatacenterNodeID: "d-n1"}, Group: "dom1", Launchability: NonLaunchable, Reason: "state DOWN"},
	}}
	if _, _, err := module.executeTestRounds(nil, tick, snst, discovered, &SelectResult{Phase: "SNST"}); err != nil {
		t.Fatalf("executeTestRounds: %v", err)
	}
	for _, record := range cluster.recorded {
		if record.TransitionType == pipeline.NodeTransitionExcluded {
			t.Errorf("recorded = %+v, want no EXCLUDED row: n1's story already settled past SNST", cluster.recorded)
		}
	}
}

func pairFixture(t *testing.T, cluster *fakeCluster, groups map[string][]string) (*Module, *TickContext, phaseSpec, *DiscoverResult, *SelectResult) {
	t.Helper()
	module, spec, phase := engineFixture(t, cluster)
	phase.LaunchCombine = 2
	discovered := &DiscoverResult{Phase: phase.Name}
	selected := &SelectResult{Phase: phase.Name}
	labels := make([]string, 0, len(groups))
	for label := range groups {
		labels = append(labels, label)
	}
	slices.Sort(labels)
	for _, label := range labels {
		for _, hostname := range groups[label] {
			discovered.Nodes = append(discovered.Nodes, NodeClassification{
				NodeRef:       NodeRef{Hostname: hostname, DatacenterNodeID: "d-" + hostname, Domain: label},
				Group:         label,
				Launchability: Launchable,
			})
		}
		selected.Ready = append(selected.Ready, GroupReadiness{
			Group: label, Ready: true, EffectiveQuorum: len(groups[label]), Members: groups[label],
		})
	}
	return module, retick(t, module, spec), phase, discovered, selected
}

func TestTickStageOrderIsTotal(t *testing.T) {
	t.Run("total in order", func(t *testing.T) {
		run := &tickRun{}
		for _, stage := range tickStageOrder {
			if err := run.enterStage(stage); err != nil {
				t.Fatalf("enterStage(%s) = %v, want nil", stage, err)
			}
		}
		err := run.enterStage(tickStageOrder[0])
		if err == nil || !strings.Contains(err.Error(), "every stage already ran") {
			t.Errorf("enterStage after the sequence = %v, want an error containing %q", err, "every stage already ran")
		}
	})
	t.Run("out of order", func(t *testing.T) {
		run := &tickRun{}
		err := run.enterStage(tickStageOrder[1])
		if err == nil || !strings.Contains(err.Error(), "out of order") {
			t.Errorf("enterStage(%s) first = %v, want an error containing %q", tickStageOrder[1], err, "out of order")
		}
	})
}

// the stage cursor's refusal pin: the green path — a full tick advancing
// every stage in order — already rides every executeTestRounds test, so what
// needs pinning is the refusal: a stage entered first or over a skipped
// predecessor must refuse and name both the attempted stage and the expected
// one

func TestTickStagesRefuseOutOfOrderEntry(t *testing.T) {
	t.Parallel()
	run := &tickRun{tick: &TickContext{spec: &pipelineSpec{}}, phase: phaseSpec{LaunchCombine: 1}, outcome: newPhaseOutcome()}
	err := run.deriveTickConditions(&SelectResult{})
	if err == nil {
		t.Fatal("tick_conditions entered before any planning stage was accepted")
	}
	for _, name := range []tickStage{stageTickConditions, stageAllocateLaunches} {
		if !strings.Contains(err.Error(), string(name)) {
			t.Errorf("out-of-order refusal %q does not name %s", err, name)
		}
	}
	if err := run.allocateLaunches(nil, &SelectResult{}); err != nil {
		t.Fatalf("allocateLaunches entered in order = %v, want accepted", err)
	}
	if err := run.judgeWithheldGroups(nil, &SelectResult{}); err != nil {
		t.Fatalf("judgeWithheldGroups entered in order = %v, want accepted", err)
	}
	if err := run.composeLaunches(); err == nil {
		t.Error("compose_launches entered over a skipped unlaunchable_pass was accepted")
	}
}
