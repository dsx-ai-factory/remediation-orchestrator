// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for launch composition: lifting due launches into one dispatch per launch unit or pair, and the floor it enforces
package touchless

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

// a pair dispatch in available mode has floor one over the combined cohort
func TestPlanDispatchPairFloor(t *testing.T) {
	phase := phaseSpec{
		Name: "MNST", Role: "screening", LaunchMode: pipeline.LaunchModeAvailable, LaunchCombine: 2,
		Suite: suite{ScriptName: "st", WorkflowName: "mnst"},
	}
	first := &dueLaunches{
		cohort:        []NodeRef{{Hostname: "n1"}, {Hostname: "n2"}},
		launchReasons: map[string]string{"n1": "retry"},
	}
	second := &dueLaunches{
		cohort:        []NodeRef{{Hostname: "n3"}},
		launchReasons: map[string]string{"n3": "first launch"},
	}

	due := map[string]*dueLaunches{"g1": first, "g2": second}
	batch, err := planDispatch(phase, []string{"g1", "g2"}, []string{"g1", "g2"}, due, 30)
	if err != nil {
		t.Fatalf("planDispatch: %v", err)
	}
	if batch.label != "g1"+engineLabelMarker+"g2" {
		t.Errorf("label = %q, want the pair label", batch.label)
	}
	if got, want := batch.groups, []string{"g1", "g2"}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("groups = %v, want %v", got, want)
	}
	if len(batch.actions) != 1 {
		t.Fatalf("actions = %d, want one launch for the pair", len(batch.actions))
	}
	for _, action := range batch.actions {
		if action.MinLaunchable != 1 {
			t.Errorf("floor = %d, want one: quorum is judged at the gate, not at dispatch", action.MinLaunchable)
		}
		if len(action.Nodes) != 3 {
			t.Errorf("combined cohort = %d nodes, want all 3 from both groups", len(action.Nodes))
		}
		if action.LaunchReasons["n1"] != "retry" || action.LaunchReasons["n3"] != "first launch" {
			t.Errorf("launch reasons = %v, want both groups' reasons merged", action.LaunchReasons)
		}
	}
}

// two due groups launch as one flat pair: one dispatch over both cohorts
func TestExecuteTestRoundsPairsDueGroups(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster().
		withTestStatus("st/snst", "d-n1", nodeTestStatus{LatestEvent: EventFailed, NumberOfRuns: 1})
	module, spec, phase, discovered, selected := pairFixture(t, cluster, map[string][]string{
		"dom-a": {"n1", "n2"}, "dom-b": {"n3", "n4"},
	})
	outcome, _, err := module.executeTestRounds(nil, retick(t, module, spec), phase, discovered, selected)
	if err != nil {
		t.Fatalf("executeTestRounds: %v", err)
	}
	launches := make([]string, 0)
	for _, call := range cluster.calls {
		if strings.HasPrefix(call, "launch:") {
			launches = append(launches, call)
		}
	}
	if len(launches) != 1 || launches[0] != "launch:n1,n2,n3,n4:st/snst" {
		t.Fatalf("launches = %v, want one flat combined dispatch", launches)
	}
	if len(outcome.Launched) != 4 {
		t.Errorf("launched = %v, want all four pair members", outcome.Launched)
	}
	if !slices.ContainsFunc(outcome.Actions, func(a PlannedAction) bool { return a.LaunchReasons["n1"] != "" }) {
		t.Errorf("actions = %+v, want the pair's launch to carry retrying n1's reason", outcome.Actions)
	}
	started := 0
	for _, record := range cluster.recorded {
		if record.TransitionType == pipeline.NodeTransitionPhaseStarted {
			started += len(record.Nodes)
		}
	}
	if started != 4 {
		t.Errorf("started receipts cover %d nodes, want 4", started)
	}
}

// a lone due group waits for a partner, exactly once: the wait re-derives
// every tick and the delta rule drops the restatement

func TestExecuteTestRoundsRecordsPairWaitOnce(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster()
	module, spec, phase, discovered, selected := pairFixture(t, cluster, map[string][]string{
		"dom-a": {"n1", "n2"},
	})
	waits := func() int {
		count := 0
		for _, record := range cluster.recorded {
			if record.TransitionType == pipeline.NodeTransitionPhaseSkipped && strings.Contains(record.Reason, "partner") {
				count += len(record.Nodes)
			}
		}
		return count
	}
	if _, _, err := module.executeTestRounds(nil, retick(t, module, spec), phase, discovered, selected); err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	if waits() != 2 {
		t.Fatalf("wait records cover %d nodes after tick 1, want the due cohort (2)", waits())
	}
	if len(cluster.launched()) != 0 {
		t.Fatalf("launches = %v, want none: a lone group never launches alone", cluster.launched())
	}
	if _, _, err := module.executeTestRounds(nil, retick(t, module, spec), phase, discovered, selected); err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	if waits() != 2 {
		t.Errorf("wait records cover %d nodes after tick 2, want no restatement", waits())
	}
}

// a partner wait names the due members only: a passed peer riding along in
// the cohort keeps its pass as its last word
func TestExecuteTestRoundsPairWaitSkipsSettledPeer(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster().
		withTestStatus("st/snst", "d-n1", nodeTestStatus{LatestEvent: EventFailed, NumberOfRuns: 1}).
		withTestStatus("st/snst", "d-n2", nodeTestStatus{LatestEvent: EventPassed, NumberOfRuns: 1})
	module, tick, phase, discovered, selected := pairFixture(t, cluster, map[string][]string{"dom-a": {"n1", "n2"}})
	if _, _, err := module.executeTestRounds(nil, tick, phase, discovered, selected); err != nil {
		t.Fatalf("executeTestRounds: %v", err)
	}
	if countSkipsWithReason(cluster.recorded, "d-n1", "too few partner groups ready") != 1 ||
		countSkipsWithReason(cluster.recorded, "d-n2", "too few partner groups ready") != 0 {
		t.Errorf("recorded = %+v, want the partner wait on retrying n1 alone", cluster.recorded)
	}
}

// a lone due group with no partner on its way raises the notice on its due
// members alone, and a repeat tick restates it byte for byte so the dedup
// holds
func TestExecuteTestRoundsPartnerlessWaitRaisesNotice(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster().
		withTestStatus("st/snst", "d-n1", nodeTestStatus{LatestEvent: EventFailed, NumberOfRuns: 1}).
		withTestStatus("st/snst", "d-n2", nodeTestStatus{LatestEvent: EventPassed, NumberOfRuns: 1})
	module, tick, phase, discovered, selected := pairFixture(t, cluster, map[string][]string{"dom-a": {"n1", "n2"}})
	_, first, err := module.executeTestRounds(nil, tick, phase, discovered, selected)
	if err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	notices := conditionsByKind(first, conditionNoLaunchPartner)
	want := raiseCondition(conditionNoLaunchPartner, phase.Name, "dom-a", []string{"n1"},
		"SNST launches 2 domains at a time; 1 ready (dom-a), 1 more needed and none is on its way")
	if len(notices) != 1 || !reflect.DeepEqual(notices[0], want) {
		t.Fatalf("notices = %+v, want %+v", notices, want)
	}
	_, second, err := module.executeTestRounds(nil, retick(t, module, tick), phase, discovered, selected)
	if err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	if again := conditionsByKind(second, conditionNoLaunchPartner); len(again) != 1 || !reflect.DeepEqual(again[0], notices[0]) {
		t.Errorf("tick 2 notices = %+v, want the identical %+v", again, notices[0])
	}
}

// the notice stays silent whenever the wait ends by itself: a partner is
// running, a set formed and the waiter is the rotation's leftover, or the
// pair launched; and a tick recorded before the replay gate never raises it
func TestExecuteTestRoundsPartnerlessNoticeSilentCases(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		groups  map[string][]string
		running string
		gateOff bool
		// waits says a partner wait is recorded, so the silence is the notice's own
		waits    bool
		launches bool
	}{
		{"a partner group runs", map[string][]string{"dom-a": {"n1", "n2"}, "dom-b": {"n3", "n4"}}, "d-n3", false, true, false},
		{"a leftover beside a formed set", map[string][]string{"dom-a": {"n1"}, "dom-b": {"n2"}, "dom-c": {"n3"}}, "", false, true, true},
		{"a pair launches", map[string][]string{"dom-a": {"n1", "n2"}, "dom-b": {"n3", "n4"}}, "", false, false, true},
		{"the replay gate is off", map[string][]string{"dom-a": {"n1", "n2"}}, "", true, true, false},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cluster := newFakeCluster()
			if tt.running != "" {
				cluster.withTestStatus("st/snst", tt.running, nodeTestStatus{LatestEvent: EventRunning, NumberOfRuns: 1})
			}
			module, tick, phase, discovered, selected := pairFixture(t, cluster, tt.groups)
			tick.noLaunchPartnerChange = !tt.gateOff
			_, conditions, err := module.executeTestRounds(nil, tick, phase, discovered, selected)
			if err != nil {
				t.Fatalf("executeTestRounds: %v", err)
			}
			if notices := conditionsByKind(conditions, conditionNoLaunchPartner); len(notices) != 0 {
				t.Errorf("notices = %+v, want none", notices)
			}
			waited := 0
			for _, id := range []string{"d-n1", "d-n2", "d-n3"} {
				waited += countSkipsWithReason(cluster.recorded, id, "too few partner groups ready")
			}
			if (waited > 0) != tt.waits {
				t.Errorf("partner wait records = %d, want any: %v", waited, tt.waits)
			}
			if launched := len(cluster.launched()) > 0; launched != tt.launches {
				t.Errorf("launches = %v, want any: %v", cluster.launched(), tt.launches)
			}
		})
	}
}

// a pair is one batch: the first pair's dispatch failure is collected and
// named, and the second pair still gets its turn

func TestExecuteTestRoundsQuarantinesFailedPairs(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster()
	cluster.launchErr = errBoom
	module, spec, phase, discovered, selected := pairFixture(t, cluster, map[string][]string{
		"dom-a": {"n1", "n2"}, "dom-b": {"n3", "n4"}, "dom-c": {"n5", "n6"}, "dom-d": {"n7", "n8"},
	})
	outcome, _, err := module.executeTestRounds(nil, retick(t, module, spec), phase, discovered, selected)
	if err != nil {
		t.Fatalf("executeTestRounds: %v", err)
	}
	reported := strings.Join(outcome.Errors, "; ")
	pairsNamed := 0
	for _, label := range []string{"dom-a", "dom-b", "dom-c", "dom-d"} {
		if strings.Contains(reported, label) {
			pairsNamed++
		}
	}
	if pairsNamed != 4 {
		t.Errorf("outcome errors = %v, want both pairs attempted and named despite the first failing", outcome.Errors)
	}
}

// a pair's refusal fans its raise out to both member groups, but the
// platform refused one launch: the counter must not double it
func TestExecuteTestRoundsRefusedPairCountsOnce(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster()
	cluster.refuseLaunches = true
	module, tick, phase, discovered, selected := pairFixture(t, cluster, map[string][]string{
		"dom-a": {"n1", "n2"}, "dom-b": {"n3", "n4"},
	})
	if _, _, err := module.executeTestRounds(nil, tick, phase, discovered, selected); err != nil {
		t.Fatalf("executeTestRounds: %v", err)
	}
	if got := strings.Count(strings.Join(cluster.calls, ","), "metric:touchless_launches_refused"); got != 1 {
		t.Errorf("refusal increments = %d, want the one refused pair launch counted once, not once per member group", got)
	}
}

// quorum is judged at the gate, so an available dispatch demands one node,
// alone or paired, whatever the gates' quorums were
func TestExecuteTestRoundsAvailableLaunchFloorIsOne(t *testing.T) {
	t.Parallel()
	module, spec, phase := engineFixture(t, newFakeCluster())
	phase.LaunchMode = pipeline.LaunchModeAvailable
	outcome, _, err := module.executeTestRounds(nil, retick(t, module, spec), phase, engineDiscovery("n1", "n2"), engineSelect(2, "n1", "n2"))
	if err != nil {
		t.Fatalf("executeTestRounds: %v", err)
	}
	floors := launchFloors(outcome.Actions)
	if len(floors) != 1 || floors[0] != 1 {
		t.Errorf("floors = %v, want one", floors)
	}

	cluster := newFakeCluster()
	module, tick, pairPhase, discovered, selected := pairFixture(t, cluster, map[string][]string{
		"dom-a": {"n1", "n2"}, "dom-b": {"n3", "n4"},
	})
	pairPhase.LaunchMode = pipeline.LaunchModeAvailable
	outcome, _, err = module.executeTestRounds(nil, tick, pairPhase, discovered, selected)
	if err != nil {
		t.Fatalf("pair executeTestRounds: %v", err)
	}
	floors = launchFloors(outcome.Actions)
	if len(floors) != 1 || floors[0] != 1 {
		t.Errorf("pair floors = %v, want one over the combined cohort", floors)
	}
}

func launchFloors(actions []PlannedAction) []int {
	floors := make([]int, 0)
	for _, action := range actions {
		if action.Kind == ActionLaunch {
			floors = append(floors, action.MinLaunchable)
		}
	}
	return floors
}

// launchUnitFixture judges every node alone and launches by domain, the
// SNST shape: one ready group per hostname, its domain on the ref
func launchUnitFixture(t *testing.T, cluster *fakeCluster, nodesByDomain map[string][]string) (*Module, *TickContext, phaseSpec, *DiscoverResult, *SelectResult) {
	t.Helper()
	module, spec, phase := engineFixture(t, cluster)
	phase.GroupingUnit = groupingUnitNode
	phase.LaunchUnit = groupingUnitDomain
	phase.MinNodes = 1
	discovered := &DiscoverResult{Phase: phase.Name}
	selected := &SelectResult{Phase: phase.Name}
	for _, domain := range slices.Sorted(maps.Keys(nodesByDomain)) {
		for _, hostname := range nodesByDomain[domain] {
			cluster.nodeIDs[hostname] = "d-" + hostname
			discovered.Nodes = append(discovered.Nodes, NodeClassification{
				NodeRef:       NodeRef{Hostname: hostname, DatacenterNodeID: "d-" + hostname, Domain: domain},
				Group:         hostname,
				Launchability: Launchable,
			})
			selected.Ready = append(selected.Ready, GroupReadiness{
				Group: hostname, Ready: true, EffectiveQuorum: 1, Members: []string{hostname},
			})
		}
	}
	return module, retick(t, module, spec), phase, discovered, selected
}

// node groups judged apart still dispatch by domain: three due nodes of one
// domain launch in one run, the other domain's node in its own
func TestExecuteTestRoundsBatchesDueNodeGroupsByDomain(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster()
	module, tick, phase, discovered, selected := launchUnitFixture(t, cluster, map[string][]string{
		"dom-a": {"n1", "n2", "n3"}, "dom-b": {"n4"},
	})
	var outcome *PhaseOutcome
	inWorkflow(t, func(ctx workflow.Context) error {
		var err error
		outcome, _, err = module.executeTestRounds(ctx, tick, phase, discovered, selected)
		return err
	})
	if got, want := callsWith(cluster, "launch:"), []string{"n1,n2,n3:st/snst", "n4:st/snst"}; !slices.Equal(got, want) {
		t.Fatalf("launches = %v, want one dispatch per domain %v", got, want)
	}
	if got, want := cluster.launchFloors, []int{3, 1}; !slices.Equal(got, want) {
		t.Errorf("floors = %v, want each all-or-nothing dispatch's whole cohort %v", got, want)
	}
	if len(outcome.Launched) != 4 {
		t.Errorf("launched = %v, want all four nodes", outcome.Launched)
	}
}

// a late node is due on its own: its passed domain-mates are settled in
// their own groups, so it dispatches alone and nobody reruns beside it
func TestExecuteTestRoundsLateNodeDispatchesAlone(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster().
		withTestStatus("st/snst", "d-n1", nodeTestStatus{LatestEvent: EventPassed, NumberOfRuns: 1}).
		withTestStatus("st/snst", "d-n2", nodeTestStatus{LatestEvent: EventPassed, NumberOfRuns: 1})
	module, tick, phase, discovered, selected := launchUnitFixture(t, cluster, map[string][]string{
		"dom-a": {"n1", "n2", "n3"},
	})
	if _, _, err := module.executeTestRounds(nil, tick, phase, discovered, selected); err != nil {
		t.Fatalf("executeTestRounds: %v", err)
	}
	if got, want := callsWith(cluster, "launch:"), []string{"n3:st/snst"}; !slices.Equal(got, want) {
		t.Errorf("launches = %v, want the late node alone %v", got, want)
	}
}

// composition reads labels only: a rack-labeled launch unit batches and
// pairs through the same step with no unit named anywhere
func TestPlanDispatchesComposesAnyLabel(t *testing.T) {
	due := map[string]*dueLaunches{}
	for _, group := range []string{"g1", "g2", "g3"} {
		due[group] = &dueLaunches{cohort: []NodeRef{{Hostname: "h-" + group, Rack: "rk-" + group}}}
	}
	labelOf := map[string]string{"g1": "rack-r1", "g2": "rack-r1", "g3": "rack-r2"}
	phase := phaseSpec{
		Name: "FAST_IN_RACK", LaunchMode: pipeline.LaunchModeAvailable, LaunchCombine: 1, LaunchUnit: groupingUnitRack,
		Suite: suite{ScriptName: "st", WorkflowName: "fast_in_rack"},
	}

	batches, waiting, err := planDispatches(phase, []string{"g3", "g2", "g1"}, labelOf, due, 1)
	if err != nil {
		t.Fatalf("single: %v", err)
	}
	if len(batches) != 2 || len(waiting) != 0 ||
		batches[0].label != "rack-r1" || !slices.Equal(batches[0].groups, []string{"g1", "g2"}) ||
		!slices.Equal(hostnamesOf(batches[0].actions[0].Nodes), []string{"h-g1", "h-g2"}) ||
		batches[1].label != "rack-r2" || !slices.Equal(batches[1].groups, []string{"g3"}) {
		t.Fatalf("single batches = %+v waiting = %v, want rack-r1 carrying g1+g2 and rack-r2 carrying g3", batches, waiting)
	}
	if tags := batches[0].actions[0].RunTags; !slices.Contains(tags, "rk-g1") || !slices.Contains(tags, "rk-g2") {
		t.Errorf("single run tags = %v, want the racks tagged", tags)
	}

	phase.LaunchCombine = 2
	labelOf["g3"] = "rack-r3"
	labelOf["g2"] = "rack-r2"
	batches, waiting, err = planDispatches(phase, []string{"g1", "g2", "g3"}, labelOf, due, 0)
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	if len(batches) != 1 || len(waiting) != 1 || len(batches[0].groups) != 2 || len(waiting[0].groups) != 1 ||
		!strings.Contains(batches[0].label, engineLabelMarker) || !strings.HasPrefix(waiting[0].label, "rack-") {
		t.Errorf("pair batches = %+v waiting = %+v, want one rack pair and one rack waiting for a partner", batches, waiting)
	}
	// a combined launch would overflow the run tag cap with a tag per rack
	if tags := batches[0].actions[0].RunTags; slices.ContainsFunc(tags, func(tag string) bool { return strings.HasPrefix(tag, "rk-") }) {
		t.Errorf("combined run tags = %v, want no rack tags", tags)
	}
}

// a dispatch carries the phase suite's invocations over every due group it
// batches or pairs
func TestPlanDispatchCarriesThePhaseInvocations(t *testing.T) {
	test := suite{
		ScriptName: "st", WorkflowName: "dispatch",
		Invocations: []specInvocation{
			{
				TestEntryPoint: v3.TestEntryPoint{Reference: "node-check:extended", TestType: "SNST"},
				Criteria: []v3.Criterion{{
					CriterionID: "throughput-floor", MetricName: "throughput", Operation: v3.OperationGE, Limit: 80.0,
				}},
			},
			{TestEntryPoint: v3.TestEntryPoint{Reference: "node-check:baseline", TestType: "SNST"}},
		},
	}
	due := map[string]*dueLaunches{
		"a": {cohort: []NodeRef{{Hostname: "a"}}},
		"b": {cohort: []NodeRef{{Hostname: "b"}}},
	}
	cohort := func(combine int) []string {
		phase := phaseSpec{Name: "SNST", LaunchMode: pipeline.LaunchModeAvailable, LaunchCombine: combine, Suite: test}
		batch, err := planDispatch(phase, []string{"dom-a"}, []string{"a", "b"}, due, 0)
		if err != nil {
			t.Fatalf("planDispatch combine %d: %v", combine, err)
		}
		if len(batch.actions) != 1 {
			t.Fatalf("combine %d actions = %d, want 1", combine, len(batch.actions))
		}
		action := batch.actions[0]
		if !reflect.DeepEqual(action.Invocations, test.Invocations) {
			t.Errorf("combine %d invocations = %#v, want %#v", combine, action.Invocations, test.Invocations)
		}
		return hostnamesOf(action.Nodes)
	}
	if got := cohort(1); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("batched cohort = %v, want both due groups", got)
	}
	if got := cohort(2); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("pair cohort = %v, want the whole pair", got)
	}
}

func TestLaunchLabel(t *testing.T) {
	nodeJudgedDomainLaunched := phaseSpec{Name: "SNST", GroupingUnit: groupingUnitNode, LaunchUnit: groupingUnitDomain}
	tests := []struct {
		name   string
		phase  phaseSpec
		cohort []NodeRef
		want   string
		err    string
	}{
		{"same unit is the group itself", phaseSpec{GroupingUnit: groupingUnitDomain, LaunchUnit: groupingUnitDomain}, []NodeRef{{Hostname: "n1", Domain: "other"}}, "g", ""},
		{"coarser unit reads the node's label", nodeJudgedDomainLaunched, []NodeRef{{Hostname: "n1", Domain: "dom-a"}}, "dom-a", ""},
		{"an unnamed launch unit is refused", nodeJudgedDomainLaunched, []NodeRef{{Hostname: "n1"}}, "", "no domain label to launch under"},
		{"a rack launch with no rack is refused", phaseSpec{Name: "SRST", GroupingUnit: groupingUnitNode, LaunchUnit: groupingUnitRack}, []NodeRef{{Hostname: "n1", Domain: "d1"}}, "", "no rack label to launch under"},
		{"a group across two launch units is refused", nodeJudgedDomainLaunched, []NodeRef{{Hostname: "n1", Domain: "dom-a"}, {Hostname: "n2", Domain: "dom-b"}}, "", "spans launch units"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := launchLabel(tt.phase, "g", tt.cohort)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Errorf("error = %v, want containing %q", err, tt.err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("launchLabel = (%q, %v), want %q", got, err, tt.want)
			}
		})
	}
}

// combiningPipelineDict is the three-phase pipeline with MRST combining
// domains in twos
func combiningPipelineDict() map[string]any {
	dict := multiPhaseRootDict()
	mrst := dict["phases"].([]any)[2].(map[string]any)
	mrst["launch"] = map[string]any{"unit": "domain", "combine": 2}
	return dict
}

// a lone due domain at MRST, with a never-run node of entryDomain sitting in
// the entry phase's role: the node is not MRST's member, only SNST's
func partnerUpstreamCluster(entryDomain string) *fakeCluster {
	cluster := newFakeCluster().
		withRole("multirack", "n1").
		withRole("screening", "n2").
		withTestStatus("st/snst", "d-n1", nodeTestStatus{LatestEvent: EventPassed, NumberOfRuns: 1}).
		withTestStatus("st/mnst", "d-n1", nodeTestStatus{LatestEvent: EventPassed, NumberOfRuns: 1})
	cluster.nodeIDs = map[string]string{"n1": "d-n1", "n2": "d-n2"}
	cluster.groups = map[string]string{"n1": "dom1", "n2": entryDomain}
	return cluster
}

// the partner check reads the phases before the combining one: a unit still
// at the entry phase under another label is on its way, while one under the
// waiting label is the waiter's own and brings no partner
func TestPartnerlessNoticeSeesEarlierPhases(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		entryDomain string
		wantNotice  bool
	}{
		{"a never-run domain waits at the entry phase", "dom2", false},
		{"the never-run node belongs to the waiting domain", "dom1", true},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cluster := partnerUpstreamCluster(tt.entryDomain)
			inWorkflow(t, func(ctx workflow.Context) error {
				_, err := runPipelineDict(New(cluster.deps()), ctx, combiningPipelineDict(), liveScope(t), false)
				return err
			})
			if got := countConditionSends(cluster.sentConditions, conditionNoLaunchPartner, "dom1", false) > 0; got != tt.wantNotice {
				t.Errorf("notice sent = %v, want %v; sent %+v", got, tt.wantNotice, cluster.sentConditions)
			}
		})
	}
}

// a combining phase judged without its earlier phases this tick cannot rule
// a partner out, so it stays silent rather than risk a false notice
func TestPartnerlessNoticeSilentWithoutEarlierPhases(t *testing.T) {
	t.Parallel()
	cluster := partnerUpstreamCluster("dom1")
	module := New(cluster.deps())
	spec, err := module.resolveSpec(combiningPipelineDict())
	if err != nil {
		t.Fatalf("resolveSpec: %v", err)
	}
	phase, err := spec.phaseByName("MRST")
	if err != nil {
		t.Fatalf("phaseByName: %v", err)
	}
	tick := mustTick(t, module, spec)
	discovered, _, err := module.discoverAndClassify(nil, tick, phase)
	if err != nil {
		t.Fatalf("discoverAndClassify: %v", err)
	}
	selected, _, err := module.selectReady(nil, tick, phase, discovered)
	if err != nil {
		t.Fatalf("selectReady: %v", err)
	}
	_, conditions, err := module.executeTestRounds(nil, tick, phase, discovered, selected)
	if err != nil {
		t.Fatalf("executeTestRounds: %v", err)
	}
	if countSkipsWithReason(cluster.recorded, "d-n1", "too few partner groups ready") != 1 {
		t.Fatalf("recorded = %+v, want dom1's partner wait", cluster.recorded)
	}
	if notices := conditionsByKind(conditions, conditionNoLaunchPartner); len(notices) != 0 {
		t.Errorf("notices = %+v, want none while SNST and MNST are unjudged", notices)
	}
}

func combineDomains(n int, borrow ...string) map[string]any {
	launch := map[string]any{"unit": "domain", "combine": n}
	if len(borrow) > 0 {
		launch["borrow_passed"] = borrow
	}
	return launch
}

// lendScenario's nodes are "host domain role test...", a "!" test failed
type lendScenario struct {
	name string
	// launch replaces SNST's, MNST's and MRST's launch block where set
	launch       [3]map[string]any
	mrstMinNodes int
	nodeGrouped  bool
	nodes        []string
	unlaunchable string
	standing     []NotificationCondition
	failReset    bool
	dry          bool

	// resets "host:phase", planned "phase:unit", moves "host>role", launches "hosts:test"
	resets, planned, moves, launches []string
	// raised is before the flush nets, cleared after; reasons are substrings of raised reasons
	raised, reasons, cleared []string
	// records maps "host@phase" to the transitions written there this tick
	records map[string]string
}

func lendScenarioTick(t *testing.T, sc lendScenario) (*fakeCluster, *Module, *pipelineSpec) {
	t.Helper()
	dict := multiPhaseRootDict()
	phases := dict["phases"].([]any)
	for i, launch := range sc.launch {
		if launch != nil {
			phases[i].(map[string]any)["launch"] = launch
		}
	}
	if sc.mrstMinNodes > 0 {
		phases[2].(map[string]any)["min_nodes"] = sc.mrstMinNodes
	}
	if sc.nodeGrouped {
		phases[1].(map[string]any)["grouping"] = map[string]any{"unit": "node"}
	}
	cluster := newFakeCluster()
	for _, node := range sc.nodes {
		fields := strings.Fields(node)
		host := fields[0]
		cluster.withRole(fields[2], host).seedParticipant(host, fields[1], time.Now().Add(-time.Hour))
		cluster.groups[host], cluster.nodeIDs[host] = fields[1], "d-"+host
		for _, test := range fields[3:] {
			status := nodeTestStatus{LatestEvent: EventPassed, NumberOfRuns: 1}
			if failed, ok := strings.CutPrefix(test, "!"); ok {
				test, status.LatestEvent = failed, EventFailed
			}
			cluster.withTestStatus("st/"+test, "d-"+host, status)
		}
	}
	if sc.unlaunchable != "" {
		cluster.launchabilityByHost[sc.unlaunchable] = NonLaunchable
	}
	for _, condition := range sc.standing {
		cluster.seedStanding(condition)
	}
	if sc.failReset {
		cluster.fromPhaseResetErr = errBoom
	}
	module := New(cluster.deps())
	spec, err := module.resolveSpec(dict)
	if err != nil {
		t.Fatalf("resolveSpec: %v", err)
	}
	return cluster, module, spec
}

func callsWith(cluster *fakeCluster, prefix string) []string {
	var got []string
	for _, call := range cluster.calls {
		if rest, ok := strings.CutPrefix(call, prefix); ok {
			got = append(got, rest)
		}
	}
	return got
}

// noticeKeys keeps the pairing notices and the failures of the batches behind them
func noticeKeys(conditions []NotificationCondition, clearing bool) []string {
	var keys []string
	for _, condition := range conditions {
		pairing := condition.Kind == conditionNoLaunchPartner || condition.Kind == conditionLaunchPartnerPulledBack || condition.Kind == conditionActionFailed
		if pairing && condition.Clearing() == clearing {
			keys = append(keys, string(condition.Kind)+" "+string(condition.Phase)+" "+condition.Group)
		}
	}
	slices.Sort(keys)
	return keys
}

func TestLendScenarios(t *testing.T) {
	t.Parallel()
	lendToSNST := [3]map[string]any{combineDomains(2, "MRST", "SNST", "MNST"), combineDomains(2), combineDomains(2)}
	terminalSelf := [3]map[string]any{combineDomains(2), combineDomains(2), combineDomains(2, "MRST")}
	lendAtMNST := [3]map[string]any{nil, combineDomains(2, "MNST"), combineDomains(2)}
	later := func(n int) [3]map[string]any { return [3]map[string]any{combineDomains(n, "MNST", "MRST")} }
	tests := []lendScenario{
		{
			name:   "a dry tick plans the lend at every phase holding the unit and resets nothing",
			launch: lendToSNST, dry: true,
			nodes: []string{"n1 dom1 screening", "n2 dom2 screening snst"},
			// nothing performed, so MNST holds dom2 still and plans it again
			planned: []string{"SNST:dom2", "MNST:dom2"},
			raised:  []string{"launch_partner_pulled_back SNST dom2", "launch_partner_pulled_back SNST dom2", "no_launch_partner SNST dom1"},
		},
		{
			name:   "a lend takes one unit and leaves the next phase alone",
			launch: lendToSNST,
			nodes:  []string{"n1 dom1 screening", "n2 dom2 screening snst", "n3 dom3 multirack snst mnst"},
			resets: []string{"n2:SNST"}, planned: []string{"SNST:dom2"},
			raised:  []string{"launch_partner_pulled_back SNST dom2", "no_launch_partner SNST dom1"},
			records: map[string]string{"n2@MNST": "", "n3@MNST": ""},
		},
		{
			name:   "a same-phase lend at the terminal phase records the pass and holds the move, and the eligible unit not lent still graduates",
			launch: terminalSelf,
			nodes:  []string{"n1 dom1 multirack snst mnst !mrst", "n2 dom2 multirack snst mnst mrst", "n3 dom3 multirack snst mnst mrst"},
			resets: []string{"n2:MRST"}, planned: []string{"MRST:dom2"}, moves: []string{"n3>healthy"},
			raised:  []string{"launch_partner_pulled_back MRST dom2", "no_launch_partner MRST dom1"},
			records: map[string]string{"n2@MRST": "PHASE_PASSED"},
		},
		{
			name:   "a same-phase lend via move records the pass and holds the move, and the eligible unit not lent still graduates",
			launch: [3]map[string]any{combineDomains(2), combineDomains(2, "MNST"), combineDomains(2)},
			nodes:  []string{"n1 dom1 screening snst !mnst", "n2 dom2 screening snst mnst", "n3 dom3 screening snst mnst"},
			resets: []string{"n2:MNST"}, planned: []string{"MNST:dom2"}, moves: []string{"n3>multirack"},
			raised:  []string{"launch_partner_pulled_back MNST dom2", "no_launch_partner MNST dom1"},
			records: map[string]string{"n2@MNST": "PHASE_PASSED"},
		},
		{
			name:   "a unit that cannot launch is not lent and graduates",
			launch: terminalSelf, unlaunchable: "n3",
			nodes: []string{"n1 dom1 multirack snst mnst !mrst", "n2 dom2 multirack snst mnst mrst", "n3 dom2 multirack snst mnst mrst"},
			// the settlement the tick gives dom2 with no borrow_passed at all
			moves:   []string{"n2>healthy"},
			raised:  []string{"no_launch_partner MRST dom1"},
			records: map[string]string{"n2@MRST": "PHASE_PASSED MOVED_TO_HEALTHY"},
		},
		{
			name:   "a later phase lends its waiting unit before its own wait, and its standing partner notice clears",
			launch: lendAtMNST,
			nodes:  []string{"n1 dom1 screening snst", "n2 dom2 multirack snst mnst"},
			standing: []NotificationCondition{
				raiseCondition(conditionNoLaunchPartner, "MRST", "dom2", []string{"n2"}, "earlier"),
			},
			resets: []string{"n2:MNST"}, planned: []string{"MRST:dom2"},
			raised:  []string{"launch_partner_pulled_back MNST dom2", "no_launch_partner MNST dom1"},
			reasons: []string{"MNST launches 2 domains at a time; dom2 was reset back from MRST to pair with dom1"},
			cleared: []string{"no_launch_partner MRST dom2"},
			records: map[string]string{"n2@MRST": ""},
		},
		{
			name:   "a due unit under the lender's min_nodes is held for review and not lent",
			launch: lendAtMNST, mrstMinNodes: 2, unlaunchable: "n3",
			nodes:   []string{"n1 dom1 screening snst", "n2 dom2 multirack snst mnst", "n3 dom2 multirack snst mnst"},
			raised:  []string{"no_launch_partner MNST dom1"},
			reasons: []string{"1 launchable member(s) of required quorum 2; exclusions withheld the group"},
		},
		{
			name:   "a lender that seats a set lends the leftover",
			launch: lendAtMNST,
			nodes:  []string{"n1 dom1 screening snst", "n3 dom3 multirack snst mnst", "n4 dom4 multirack snst mnst", "n5 dom5 multirack snst mnst"},
			resets: []string{"n4:MNST"}, planned: []string{"MRST:dom4"}, launches: []string{"n5,n3:st/mrst"},
			raised: []string{"launch_partner_pulled_back MNST dom4", "no_launch_partner MNST dom1"},
		},
		{
			name:   "only the nearest later phase lends a need of one",
			launch: later(2),
			nodes:  []string{"n1 dom1 screening", "n2 dom2 screening snst mnst", "n3 dom3 multirack snst mnst mrst"},
			resets: []string{"n2:SNST"}, planned: []string{"MNST:dom2"}, moves: []string{"n3>healthy"},
			raised:  []string{"launch_partner_pulled_back SNST dom2", "no_launch_partner SNST dom1"},
			records: map[string]string{"n2@MNST": "PHASE_PASSED"},
		},
		{
			name:   "a failed reset leaves the wait open and a later phase can still lend",
			launch: later(2), failReset: true,
			nodes:  []string{"n1 dom1 screening", "n2 dom2 screening snst mnst", "n3 dom3 multirack snst mnst mrst"},
			resets: []string{"n2:SNST", "n3:SNST"}, planned: []string{"MNST:dom2", "MRST:dom3"}, moves: []string{"n2>multirack"},
			raised: []string{"action_failed MNST dom2", "action_failed MRST dom3", "no_launch_partner SNST dom1"},
		},
		{
			// dom1 waits at SNST through n1 and at MNST through n1b, judged per
			// node there, so neither wait is the other's partner
			name:   "the earlier wait is served first",
			launch: [3]map[string]any{combineDomains(2, "MNST"), combineDomains(2, "MNST"), combineDomains(2)}, nodeGrouped: true,
			nodes:  []string{"n1 dom1 screening", "n1b dom1 screening snst", "n3 dom3 multirack snst mnst"},
			resets: []string{"n3:SNST"}, planned: []string{"MRST:dom3"},
			raised: []string{"launch_partner_pulled_back SNST dom3", "no_launch_partner MNST n1b", "no_launch_partner SNST dom1"},
		},
		{
			name:   "two waits are each lent their own unit",
			launch: [3]map[string]any{combineDomains(2, "MNST"), combineDomains(2, "MNST"), combineDomains(2)}, nodeGrouped: true,
			nodes:  []string{"n1 dom1 screening", "n1b dom1 screening snst", "n3 dom3 screening snst mnst", "n4 dom4 multirack snst mnst"},
			resets: []string{"n3:SNST", "n4:MNST"}, planned: []string{"MNST:dom3", "MRST:dom4"},
			raised: []string{"launch_partner_pulled_back MNST dom4", "launch_partner_pulled_back SNST dom3", "no_launch_partner MNST n1b", "no_launch_partner SNST dom1"},
		},
		{
			name:   "a waiting group lent whole records no wait",
			launch: [3]map[string]any{combineDomains(2, "SNST"), combineDomains(3), nil}, nodeGrouped: true, failReset: true,
			nodes:  []string{"n1 dom1 screening", "n1b dom1 screening snst", "n3 dom3 screening snst"},
			resets: []string{"n3:SNST", "n3:SNST"}, planned: []string{"SNST:dom3", "MNST:dom3"},
			raised:  []string{"action_failed MNST dom3", "action_failed SNST dom3", "no_launch_partner SNST dom1"},
			records: map[string]string{"n3@MNST": ""},
		},
	}
	for _, sc := range tests {
		sc := sc
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()
			cluster, module, spec := lendScenarioTick(t, sc)
			tick, err := module.beginTick(nil, spec, liveScope(t), sc.dry)
			if err != nil {
				t.Fatalf("beginTick: %v", err)
			}
			outcomes, raised, err := runPhases(nil, module, tick, spec.Phases)
			if err != nil {
				t.Fatalf("runPhases: %v", err)
			}
			set, err := newConditionSet(tick, raised)
			if err != nil {
				t.Fatalf("newConditionSet: %v", err)
			}
			settled, err := settleTickNotices(tick, []*ConditionSet{set})
			if err != nil {
				t.Fatalf("settleTickNotices: %v", err)
			}
			var planned []string
			for _, phase := range spec.Phases {
				for _, action := range outcomes[phase.Name].Actions {
					if action.Kind == ActionResetFromPhase {
						planned = append(planned, string(phase.Name)+":"+action.Group)
					}
				}
			}
			facts := []struct {
				name      string
				got, want []string
			}{
				{"resets", callsWith(cluster, "reset_from:"), sc.resets},
				{"planned resets", planned, sc.planned},
				{"moves", callsWith(cluster, "move:"), sc.moves},
				{"launches", callsWith(cluster, "launch:"), sc.launches},
				{"raised", noticeKeys(raised, false), sc.raised},
				{"cleared", noticeKeys(settled, true), sc.cleared},
			}
			for _, fact := range facts {
				if !slices.Equal(fact.got, fact.want) {
					t.Errorf("%s = %q, want %q", fact.name, fact.got, fact.want)
				}
			}
			for _, reason := range sc.reasons {
				if !slices.ContainsFunc(raised, func(c NotificationCondition) bool { return strings.Contains(c.Reason, reason) }) {
					t.Errorf("no raise names %q; raised %+v", reason, raised)
				}
			}
			for key, want := range sc.records {
				host, phase, _ := strings.Cut(key, "@")
				var got []string
				for _, record := range cluster.recorded {
					if string(record.Phase) == phase && slices.Contains(hostnamesOf(record.Nodes), host) {
						got = append(got, string(record.TransitionType))
					}
				}
				if strings.Join(got, " ") != want {
					t.Errorf("records of %s = %q, want %q", key, got, want)
				}
			}
		})
	}
}
