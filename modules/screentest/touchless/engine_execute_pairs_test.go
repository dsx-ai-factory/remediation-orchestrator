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
	cluster := newFakeCluster()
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

func launchCalls(cluster *fakeCluster) []string {
	var calls []string
	for _, call := range cluster.calls {
		if strings.HasPrefix(call, "launch:") {
			calls = append(calls, call)
		}
	}
	return calls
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
	if got, want := launchCalls(cluster), []string{"launch:n1,n2,n3:st/snst", "launch:n4:st/snst"}; !slices.Equal(got, want) {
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
	if got, want := launchCalls(cluster), []string{"launch:n3:st/snst"}; !slices.Equal(got, want) {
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

// pullBackPipelineDict is the three-phase pipeline with every phase combining
// domains in twos, SNST borrowing a pass at any phase, so a unit idle at MNST
// or MRST, or passed MRST and not yet released, can be pulled back to SNST
func pullBackPipelineDict() map[string]any {
	dict := multiPhaseRootDict()
	for _, phase := range dict["phases"].([]any) {
		phase.(map[string]any)["launch"] = map[string]any{"unit": "domain", "combine": 2}
	}
	dict["phases"].([]any)[0].(map[string]any)["launch"].(map[string]any)["borrow_passed"] = []any{"MRST", "SNST", "MNST"}
	return dict
}

// pullBackCluster has dom1's n1 due at SNST alone, and one donor per entry of
// donors: a hostname, its domain, its role and the tests it passed
func pullBackCluster(donors ...pullBackDonor) *fakeCluster {
	passed := nodeTestStatus{LatestEvent: EventPassed, NumberOfRuns: 1}
	cluster := newFakeCluster().withRole("screening", "n1")
	cluster.nodeIDs["n1"] = "d-n1"
	cluster.groups["n1"] = "dom1"
	for _, donor := range donors {
		cluster.withRole(donor.role, donor.hostname).seedParticipant(donor.hostname, donor.domain, time.Now().Add(-time.Hour))
		cluster.groups[donor.hostname] = donor.domain
		for _, test := range donor.passed {
			cluster.withTestStatus(test, "d-"+donor.hostname, passed)
		}
	}
	return cluster
}

type pullBackDonor struct {
	hostname, domain, role string
	passed                 []string
}

// a donor idle at MNST, the phase after SNST
var nextPhaseDonor = pullBackDonor{"n2", "dom2", "screening", []string{"st/snst"}}

// pullBackTick runs every phase's primitives in pass order, as run_pipeline
// does, and answers the conditions the tick's flush settles
func pullBackTick(t *testing.T, module *Module, tick *TickContext) []NotificationCondition {
	t.Helper()
	_, conditions := pullBackTickOutcomes(t, module, tick)
	return conditions
}

// pullBackTickOutcomes is pullBackTick keeping each phase's outcome
func pullBackTickOutcomes(t *testing.T, module *Module, tick *TickContext) (map[pipeline.PhaseType]*PhaseOutcome, []NotificationCondition) {
	t.Helper()
	outcomes, raised := runPullBackPhases(t, module, tick)
	return outcomes, flushedConditions(t, tick, raised)
}

// runPullBackPhases runs the phases and answers what each primitive raised,
// before the flush settles it
func runPullBackPhases(t *testing.T, module *Module, tick *TickContext) (map[pipeline.PhaseType]*PhaseOutcome, []NotificationCondition) {
	t.Helper()
	outcomes := map[pipeline.PhaseType]*PhaseOutcome{}
	var conditions []NotificationCondition
	for _, phase := range tick.spec.Phases {
		discovered, discovering, err := module.discoverAndClassify(nil, tick, phase)
		if err != nil {
			t.Fatalf("discoverAndClassify(%s): %v", phase.Name, err)
		}
		selected, selecting, err := module.selectReady(nil, tick, phase, discovered)
		if err != nil {
			t.Fatalf("selectReady(%s): %v", phase.Name, err)
		}
		_, reconciling, err := module.reconcilePlacement(nil, tick, phase, discovered)
		if err != nil {
			t.Fatalf("reconcilePlacement(%s): %v", phase.Name, err)
		}
		outcome, executing, err := module.executeTestRounds(nil, tick, phase, discovered, selected)
		if err != nil {
			t.Fatalf("executeTestRounds(%s): %v", phase.Name, err)
		}
		outcomes[phase.Name] = outcome
		conditions = slices.Concat(conditions, discovering, selecting, reconciling, executing)
	}
	return outcomes, conditions
}

// flushedConditions settles the tick's raises as the flush does, which leaves
// out a filled partner wait's notice
func flushedConditions(t *testing.T, tick *TickContext, conditions []NotificationCondition) []NotificationCondition {
	t.Helper()
	set, err := newConditionSet(tick, conditions)
	if err != nil {
		t.Fatalf("newConditionSet: %v", err)
	}
	settled, err := settleTickNotices(tick, []*ConditionSet{set})
	if err != nil {
		t.Fatalf("settleTickNotices: %v", err)
	}
	return settled
}

// resetCalls names the tick's reset effects in order
func resetCalls(cluster *fakeCluster) []string {
	var got []string
	for _, call := range cluster.calls {
		if strings.HasPrefix(call, "reset_from:") {
			got = append(got, call)
		}
	}
	return got
}

// resetStore applies a performed reset to the fake store, as the real one
// does: the node's runs from the phase on are cut and its story is the reset
func resetStore(cluster *fakeCluster, nodeID string, phase pipeline.PhaseType, tests ...string) {
	for _, test := range tests {
		delete(cluster.statusesByTest[test], nodeID)
	}
	cluster.stories[nodeID] = RecordedStory{Transition: pipeline.NodeTransitionReset, Phase: phase}
}

func raisedOf(conditions []NotificationCondition, kind notificationConditionKind) []NotificationCondition {
	raised := make([]NotificationCondition, 0)
	for _, condition := range conditionsByKind(conditions, kind) {
		if !condition.Clearing() {
			raised = append(raised, condition)
		}
	}
	return raised
}

func pullBackModule(t *testing.T, cluster *fakeCluster) (*Module, *pipelineSpec) {
	t.Helper()
	module := New(cluster.deps())
	spec, err := module.resolveSpec(pullBackPipelineDict())
	if err != nil {
		t.Fatalf("resolveSpec: %v", err)
	}
	return module, spec
}

// a lend whose reset fails is never silent: it fills nothing, so the phase
// after it, which shares the role and so holds the same unit due, lends it
// again, and when that fails too the partner notice rises exactly as before
// and the pull-back's own notice does not
func TestPullBackFallsBackToThePartnerNotice(t *testing.T) {
	t.Parallel()
	cluster := pullBackCluster(nextPhaseDonor)
	cluster.fromPhaseResetErr = errBoom
	module, spec := pullBackModule(t, cluster)
	conditions := pullBackTick(t, module, mustTick(t, module, spec))
	if got := resetCalls(cluster); !slices.Equal(got, []string{"reset_from:n2:SNST", "reset_from:n2:SNST"}) {
		t.Errorf("resets = %v, want SNST's and MNST's failed attempts", got)
	}
	if pulled := raisedOf(conditions, conditionLaunchPartnerPulledBack); len(pulled) != 0 {
		t.Errorf("pull-back notices = %+v, want none", pulled)
	}
	want := raiseCondition(conditionNoLaunchPartner, "SNST", "dom1", []string{"n1"},
		"SNST launches 2 domains at a time; 1 ready (dom1), 1 more needed and none is on its way")
	if partnerless := raisedOf(conditions, conditionNoLaunchPartner); len(partnerless) != 1 || !reflect.DeepEqual(partnerless[0], want) {
		t.Errorf("partner notices = %+v, want %+v", partnerless, want)
	}
}

// a dry tick performs nothing, so the executor remembers no reset: SNST plans
// dom2's reset, and MNST, which shares the role and so holds dom2 too, plans
// it again, as a dry tick shows no later phase an earlier phase's
// planned launch. The pulled-back notice rises from the plan and the partner
// notice is left out
func TestPullBackDryTickResetsNothing(t *testing.T) {
	t.Parallel()
	cluster := pullBackCluster(nextPhaseDonor)
	module, spec := pullBackModule(t, cluster)
	tick, err := module.beginTick(nil, spec, liveScope(t), true)
	if err != nil {
		t.Fatalf("beginTick: %v", err)
	}
	outcomes, conditions := pullBackTickOutcomes(t, module, tick)
	if len(cluster.fromPhaseResets) != 0 {
		t.Errorf("resets = %+v, want none on a dry tick", cluster.fromPhaseResets)
	}
	planned := map[pipeline.PhaseType]int{}
	for name, outcome := range outcomes {
		for _, action := range outcome.Actions {
			if action.Kind == ActionResetFromPhase {
				planned[name]++
			}
		}
	}
	if !maps.Equal(planned, map[pipeline.PhaseType]int{"SNST": 1, "MNST": 1}) {
		t.Errorf("planned resets by phase = %v, want SNST's and MNST's of the one unit", planned)
	}
	if pulled := raisedOf(conditions, conditionLaunchPartnerPulledBack); len(pulled) != 1 || pulled[0].Group != "dom2" {
		t.Errorf("pull-back notices = %+v, want dom2's from the plan", pulled)
	}
	if partnerless := raisedOf(conditions, conditionNoLaunchPartner); len(partnerless) != 0 {
		t.Errorf("partner notices = %+v, want none", partnerless)
	}
}

// a unit lent while its move to a later phase is still owed is left where it
// is: the lending phase records its pass and holds the move, so the reset
// stays its newest story and the next tick launches the pair with a receipt
// on both
func TestPullBackConvergesThroughReconcile(t *testing.T) {
	t.Parallel()
	cluster := pullBackCluster(pullBackDonor{"n4", "dom4", "screening", []string{"st/snst", "st/mnst"}})
	module, spec := pullBackModule(t, cluster)
	wantCalls := [][]string{{"reset_from:n4:SNST"}, {"launch:n1,n4:st/snst"}}
	for tick, want := range wantCalls {
		before, recorded := len(cluster.calls), len(cluster.recorded)
		conditions := pullBackTick(t, module, mustTick(t, module, spec))
		var got []string
		for _, call := range cluster.calls[before:] {
			if strings.HasPrefix(call, "reset_from:") || strings.HasPrefix(call, "move:") || strings.HasPrefix(call, "launch:") {
				got = append(got, call)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("tick %d effects = %v, want %v", tick+1, got, want)
		}
		if partnerless := raisedOf(conditions, conditionNoLaunchPartner); len(partnerless) != 0 {
			t.Errorf("tick %d partner notices = %+v, want none", tick+1, partnerless)
		}
		if tick == 0 {
			// MNST lends n4: it records the pass that settles and holds the move
			var past []string
			for _, record := range cluster.recorded[recorded:] {
				if record.Phase != "SNST" && slices.Contains(hostnamesOf(record.Nodes), "n4") {
					past = append(past, string(record.Phase)+" "+string(record.TransitionType))
				}
			}
			if !slices.Equal(past, []string{"MNST PHASE_PASSED"}) {
				t.Errorf("tick 1 recorded %v for n4 past SNST, want MNST's pass alone", past)
			}
			resetStore(cluster, "d-n4", "SNST", "st/snst", "st/mnst")
			continue
		}
		var started []string
		for _, record := range cluster.recorded[recorded:] {
			if record.Phase == "SNST" && record.TransitionType == pipeline.NodeTransitionPhaseStarted {
				started = append(started, hostnamesOf(record.Nodes)...)
			}
		}
		if slices.Sort(started); !slices.Equal(started, []string{"n1", "n4"}) {
			t.Errorf("tick %d SNST PHASE_STARTED covers %v, want n1 and n4", tick+1, started)
		}
	}
}

// a pull-back cascades no further: with A waiting at SNST, B alone at MNST
// and C alone at MRST, the tick resets B only, MNST records nothing for B or
// C, and C is never reset
func TestPullBackTakesOneUnitAndLeavesTheNextPhaseAlone(t *testing.T) {
	t.Parallel()
	cluster := pullBackCluster(nextPhaseDonor, pullBackDonor{"n3", "dom3", "multirack", []string{"st/snst", "st/mnst"}})
	module, spec := pullBackModule(t, cluster)
	conditions := pullBackTick(t, module, mustTick(t, module, spec))
	if len(cluster.fromPhaseResets) != 1 || !slices.Equal(hostnamesOf(cluster.fromPhaseResets[0].Nodes), []string{"n2"}) {
		t.Fatalf("resets = %+v, want B's n2 alone", cluster.fromPhaseResets)
	}
	for _, record := range cluster.recorded {
		if record.Phase == "MNST" {
			t.Errorf("MNST recorded %s for %v, want nothing", record.TransitionType, hostnamesOf(record.Nodes))
		}
	}
	for _, condition := range conditions {
		if !condition.Clearing() && condition.Phase == "MNST" {
			t.Errorf("MNST raised %s for %s, want nothing", condition.Kind, condition.Group)
		}
	}
}

// a unit that passed the terminal phase and is not yet released is lent back
// in place of its release when the terminal phase is borrowed: the terminal
// phase records the pass that settles and plans no release
func TestPullBackTakesAUnitAwaitingRelease(t *testing.T) {
	t.Parallel()
	cluster := pullBackCluster(pullBackDonor{"n5", "dom5", "multirack", []string{"st/snst", "st/mnst", "st/mrst"}})
	module, spec := pullBackModule(t, cluster)
	conditions := pullBackTick(t, module, mustTick(t, module, spec))
	if len(cluster.fromPhaseResets) != 1 || !slices.Equal(hostnamesOf(cluster.fromPhaseResets[0].Nodes), []string{"n5"}) {
		t.Fatalf("resets = %+v, want n5 back to SNST", cluster.fromPhaseResets)
	}
	if pulled := raisedOf(conditions, conditionLaunchPartnerPulledBack); len(pulled) != 1 || !strings.Contains(pulled[0].Reason, "reset back from MRST") {
		t.Errorf("pull-back notices = %+v, want dom5's, naming MRST", pulled)
	}
	for _, call := range cluster.calls {
		if strings.HasPrefix(call, "move:n5") {
			t.Errorf("effects include %s, want no release for the unit reset back", call)
		}
	}
	if got := transitionsAt(cluster, "MRST", "n5"); !slices.Equal(got, []pipeline.NodeTransitionType{pipeline.NodeTransitionPhasePassed}) {
		t.Errorf("MRST recorded %v for n5, want its pass alone", got)
	}
}

// selfBorrowCase is a phase listing itself in borrow_passed: its role, its
// index in the pipeline and the tests a member passed before reaching it
type selfBorrowCase struct {
	name, phase, role string
	index             int
	before            []string
}

var selfBorrowCases = []selfBorrowCase{
	{"terminal phase listing itself", "MRST", "multirack", 2, []string{"st/snst", "st/mnst"}},
	{"via move phase listing itself", "MNST", "screening", 1, []string{"st/snst"}},
}

// selfBorrowCluster has dom1's n1 failed once at the phase and every other
// host in its own domain, passed there; extra hosts join dom2 by name
func selfBorrowCluster(tt selfBorrowCase, hosts map[string]string) (*fakeCluster, *pipelineSpec, *Module, error) {
	passed := nodeTestStatus{LatestEvent: EventPassed, NumberOfRuns: 1}
	dict := multiPhaseRootDict()
	for _, phase := range dict["phases"].([]any) {
		phase.(map[string]any)["launch"] = map[string]any{"unit": "domain", "combine": 2}
	}
	dict["phases"].([]any)[tt.index].(map[string]any)["launch"].(map[string]any)["borrow_passed"] = []any{tt.phase}
	test := "st/" + strings.ToLower(tt.phase)
	cluster := newFakeCluster()
	hosts["n1"] = "dom1"
	for _, host := range slices.Sorted(maps.Keys(hosts)) {
		cluster.withRole(tt.role, host).seedParticipant(host, hosts[host], time.Now().Add(-time.Hour))
		cluster.groups[host] = hosts[host]
		for _, earlier := range tt.before {
			cluster.withTestStatus(earlier, "d-"+host, passed)
		}
		cluster.withTestStatus(test, "d-"+host, passed)
	}
	cluster.withTestStatus(test, "d-n1", nodeTestStatus{LatestEvent: EventFailed, NumberOfRuns: 1})
	module := New(cluster.deps())
	spec, err := module.resolveSpec(dict)
	return cluster, spec, module, err
}

// transitionsAt names the transitions recorded for hostname at phase, in order
func transitionsAt(cluster *fakeCluster, phase pipeline.PhaseType, hostname string) []pipeline.NodeTransitionType {
	var got []pipeline.NodeTransitionType
	for _, record := range cluster.recorded {
		if record.Phase == phase && slices.Contains(hostnamesOf(record.Nodes), hostname) {
			got = append(got, record.TransitionType)
		}
	}
	return got
}

func movesOf(cluster *fakeCluster, hostname string) []string {
	var got []string
	for _, call := range cluster.calls {
		if strings.HasPrefix(call, "move:"+hostname+">") {
			got = append(got, call)
		}
	}
	return got
}

// a unit the phase borrows this tick is not moved on by it that tick: its
// pass records, the reset applies, and nothing graduates it
func TestSamePhaseBorrowRecordsThePassAndHoldsTheMove(t *testing.T) {
	t.Parallel()
	for _, tt := range selfBorrowCases {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cluster, spec, module, err := selfBorrowCluster(tt, map[string]string{"n2": "dom2"})
			if err != nil {
				t.Fatalf("resolveSpec: %v", err)
			}
			phase := pipeline.PhaseType(tt.phase)
			outcomes, conditions := pullBackTickOutcomes(t, module, mustTick(t, module, spec))
			if got := transitionsAt(cluster, phase, "n2"); !slices.Equal(got, []pipeline.NodeTransitionType{pipeline.NodeTransitionPhasePassed}) {
				t.Errorf("%s recorded %v for n2, want its pass alone", tt.phase, got)
			}
			if len(cluster.fromPhaseResets) != 1 || !slices.Equal(hostnamesOf(cluster.fromPhaseResets[0].Nodes), []string{"n2"}) {
				t.Errorf("resets = %+v, want n2's", cluster.fromPhaseResets)
			}
			if moves := movesOf(cluster, "n2"); len(moves) != 0 {
				t.Errorf("effects include %v, want no move for the unit borrowed", moves)
			}
			outcome := outcomes[phase]
			if !slices.Contains(outcome.Passed, "n2") || slices.Contains(outcome.Graduated, "n2") {
				t.Errorf("passed = %v, graduated = %v, want n2 passed and not graduated", outcome.Passed, outcome.Graduated)
			}
			if partnerless := raisedOf(conditions, conditionNoLaunchPartner); len(partnerless) != 0 {
				t.Errorf("partner notices = %+v, want none while the pull-back lands", partnerless)
			}
			if pulled := raisedOf(conditions, conditionLaunchPartnerPulledBack); len(pulled) != 1 || pulled[0].Group != "dom2" {
				t.Errorf("pull-back notices = %+v, want dom2's", pulled)
			}
			if countSkipsWithReason(cluster.recorded, "d-n1", "too few partner groups ready") != 1 {
				t.Errorf("recorded = %+v, want dom1's partner wait", cluster.recorded)
			}
		})
	}
}

// a unit with a member live state keeps from launching is never borrowed: a
// reset would cost its pass and still leave the wait without a partner, so it
// settles as if nothing borrowed and the wait raises its partner notice
func TestSamePhaseBorrowSkipsAUnitThatCannotLaunch(t *testing.T) {
	t.Parallel()
	tt := selfBorrowCases[0]
	cluster, spec, module, specErr := selfBorrowCluster(tt, map[string]string{"n2": "dom2", "n3": "dom2"})
	if specErr != nil {
		t.Fatalf("resolveSpec: %v", specErr)
	}
	// a settled member the cohort cannot count holds dom2 back
	cluster.launchabilityByHost["n3"] = NonLaunchable
	tick := mustTick(t, module, spec)
	var outcome *PhaseOutcome
	var raised []NotificationCondition
	for _, phase := range spec.Phases {
		discovered, _, err := module.discoverAndClassify(nil, tick, phase)
		if err != nil {
			t.Fatalf("discoverAndClassify(%s): %v", phase.Name, err)
		}
		selected, _, err := module.selectReady(nil, tick, phase, discovered)
		if err != nil {
			t.Fatalf("selectReady(%s): %v", phase.Name, err)
		}
		if _, _, err = module.reconcilePlacement(nil, tick, phase, discovered); err != nil {
			t.Fatalf("reconcilePlacement(%s): %v", phase.Name, err)
		}
		if phase.Name == "MRST" && (len(selected.Withheld) != 1 || !slices.Contains(selected.Withheld[0].Members, "n2")) {
			t.Fatalf("withheld = %+v, want dom2 holding n2", selected.Withheld)
		}
		executed, executing, err := module.executeTestRounds(nil, tick, phase, discovered, selected)
		if err != nil {
			t.Fatalf("executeTestRounds(%s): %v", phase.Name, err)
		}
		outcome, raised = executed, append(raised, executing...)
	}
	conditions := flushedConditions(t, tick, raised)
	if len(cluster.fromPhaseResets) != 0 {
		t.Fatalf("resets = %+v, want none", cluster.fromPhaseResets)
	}
	// the settlement the tick gives dom2 with no borrow_passed at all
	if got := transitionsAt(cluster, "MRST", "n2"); !slices.Equal(got, []pipeline.NodeTransitionType{pipeline.NodeTransitionPhasePassed, pipeline.NodeTransitionMovedToHealthy}) {
		t.Errorf("MRST recorded %v for n2, want its pass and its move", got)
	}
	if moves := movesOf(cluster, "n2"); len(moves) != 1 {
		t.Errorf("n2 moves = %v, want its release", moves)
	}
	if !slices.Contains(outcome.Graduated, "n2") {
		t.Errorf("graduated = %v, want n2", outcome.Graduated)
	}
	if pulled := raisedOf(conditions, conditionLaunchPartnerPulledBack); len(pulled) != 0 {
		t.Errorf("pull-back notices = %+v, want none", pulled)
	}
	if partnerless := raisedOf(conditions, conditionNoLaunchPartner); len(partnerless) != 1 || partnerless[0].Group != "dom1" {
		t.Errorf("partner notices = %+v, want dom1's", partnerless)
	}
}

// a unit eligible to borrow but not picked still moves on the tick it passes
func TestSamePhaseBorrowGraduatesTheUnitNotPicked(t *testing.T) {
	t.Parallel()
	cluster, spec, module, err := selfBorrowCluster(selfBorrowCases[0], map[string]string{"n2": "dom2", "n3": "dom3"})
	if err != nil {
		t.Fatalf("resolveSpec: %v", err)
	}
	outcomes, _ := pullBackTickOutcomes(t, module, mustTick(t, module, spec))
	if len(cluster.fromPhaseResets) != 1 || !slices.Equal(hostnamesOf(cluster.fromPhaseResets[0].Nodes), []string{"n2"}) {
		t.Fatalf("resets = %+v, want dom2's n2 alone", cluster.fromPhaseResets)
	}
	if moves := movesOf(cluster, "n3"); len(moves) != 1 {
		t.Errorf("n3 moves = %v, want its release", moves)
	}
	if !slices.Contains(outcomes["MRST"].Graduated, "n3") || slices.Contains(outcomes["MRST"].Graduated, "n2") {
		t.Errorf("graduated = %v, want n3 and not n2", outcomes["MRST"].Graduated)
	}
}

// lendCluster has dom1's n1 waiting at MNST, which borrows its own pass, and
// one unit per hostname of extras due at MRST in the multirack role, each
// passed MNST; MRST combines too, so a lone due unit there waits
func lendCluster(t *testing.T, extras map[string]string) (*fakeCluster, *Module, *pipelineSpec) {
	t.Helper()
	passed := nodeTestStatus{LatestEvent: EventPassed, NumberOfRuns: 1}
	dict := multiPhaseRootDict()
	phases := dict["phases"].([]any)
	phases[1].(map[string]any)["launch"] = map[string]any{"unit": "domain", "combine": 2, "borrow_passed": []any{"MNST"}}
	phases[2].(map[string]any)["launch"] = map[string]any{"unit": "domain", "combine": 2}
	cluster := newFakeCluster().withRole("screening", "n1").seedParticipant("n1", "dom1", time.Now().Add(-time.Hour))
	cluster.groups["n1"] = "dom1"
	cluster.withTestStatus("st/snst", "d-n1", passed)
	for _, host := range slices.Sorted(maps.Keys(extras)) {
		cluster.withRole("multirack", host).seedParticipant(host, extras[host], time.Now().Add(-time.Hour))
		cluster.groups[host] = extras[host]
		cluster.withTestStatus("st/snst", "d-"+host, passed).withTestStatus("st/mnst", "d-"+host, passed)
	}
	module := New(cluster.deps())
	spec, err := module.resolveSpec(dict)
	if err != nil {
		t.Fatalf("resolveSpec: %v", err)
	}
	return cluster, module, spec
}

// a later phase in another role lends its waiting due unit to the earlier
// wait before its own: the unit records no wait there, and the tick sends one
// pulled-back notice under the borrower and no partner notice, which the
// borrower raised in its own turn
func TestLaterPhaseLendsItsWaitingUnit(t *testing.T) {
	t.Parallel()
	cluster, module, spec := lendCluster(t, map[string]string{"n2": "dom2"})
	tick := mustTick(t, module, spec)
	_, raised := runPullBackPhases(t, module, tick)
	if partnerless := raisedOf(raised, conditionNoLaunchPartner); len(partnerless) != 1 || partnerless[0].Phase != "MNST" {
		t.Errorf("primitives raised partner notices %+v, want MNST's", partnerless)
	}
	conditions := flushedConditions(t, tick, raised)
	if got := resetCalls(cluster); !slices.Equal(got, []string{"reset_from:n2:MNST"}) {
		t.Fatalf("resets = %v, want n2 back to MNST", got)
	}
	if got := transitionsAt(cluster, "MRST", "n2"); len(got) != 0 {
		t.Errorf("MRST recorded %v for n2, want no wait for the unit it lent", got)
	}
	if partnerless := raisedOf(conditions, conditionNoLaunchPartner); len(partnerless) != 0 {
		t.Errorf("partner notices = %+v, want none", partnerless)
	}
	want := raiseCondition(conditionLaunchPartnerPulledBack, "MNST", "dom2", []string{"n2"},
		"MNST launches 2 domains at a time; dom2 was reset back from MRST to pair with dom1")
	if pulled := raisedOf(conditions, conditionLaunchPartnerPulledBack); len(pulled) != 1 || !reflect.DeepEqual(pulled[0], want) {
		t.Errorf("pull-back notices = %+v, want %+v", pulled, want)
	}
}

// the ruled example: the unit waiting at MRST that passed MNST is lent back
// on tick 1, MNST's reconcile moves it into MNST's role on tick 2, and the
// two launch together at MNST on tick 3
func TestLentUnitMergesThroughReconcile(t *testing.T) {
	t.Parallel()
	cluster, module, spec := lendCluster(t, map[string]string{"n2": "dom2"})
	wantCalls := [][]string{{"reset_from:n2:MNST"}, {"move:n2>screening"}, {"launch:n1,n2:st/mnst"}}
	for tick, want := range wantCalls {
		before := len(cluster.calls)
		conditions := pullBackTick(t, module, mustTick(t, module, spec))
		var got []string
		for _, call := range cluster.calls[before:] {
			if strings.HasPrefix(call, "reset_from:") || strings.HasPrefix(call, "move:") || strings.HasPrefix(call, "launch:") {
				got = append(got, call)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("tick %d effects = %v, want %v", tick+1, got, want)
		}
		if partnerless := raisedOf(conditions, conditionNoLaunchPartner); len(partnerless) != 0 {
			t.Errorf("tick %d partner notices = %+v, want none", tick+1, partnerless)
		}
		if tick == 0 {
			resetStore(cluster, "d-n2", "MNST", "st/mnst")
		}
	}
}

// a lender that seats a set keeps its members and lends the leftover
func TestLenderLendsTheLeftoverOfItsSet(t *testing.T) {
	t.Parallel()
	cluster, module, spec := lendCluster(t, map[string]string{"n3": "dom3", "n4": "dom4", "n5": "dom5"})
	pullBackTick(t, module, mustTick(t, module, spec))
	if len(cluster.fromPhaseResets) != 1 || len(cluster.fromPhaseResets[0].Nodes) != 1 {
		t.Fatalf("resets = %+v, want one unit", cluster.fromPhaseResets)
	}
	lent := cluster.fromPhaseResets[0].Nodes[0].Hostname
	launched := cluster.launched()
	if len(launched) != 2 || slices.Contains(launched, lent) {
		t.Errorf("launched = %v with %s lent, want the other two as MRST's set", launched, lent)
	}
}

// a partner notice already standing for a unit the tick lends clears at the
// flush, since its phase raises nothing for it
func TestLentUnitClearsItsStandingPartnerNotice(t *testing.T) {
	t.Parallel()
	cluster, _, _ := lendCluster(t, map[string]string{"n2": "dom2"})
	cluster.seedStanding(raiseCondition(conditionNoLaunchPartner, "MRST", "dom2", []string{"n2"}, "earlier"))
	dict := multiPhaseRootDict()
	phases := dict["phases"].([]any)
	phases[1].(map[string]any)["launch"] = map[string]any{"unit": "domain", "combine": 2, "borrow_passed": []any{"MNST"}}
	phases[2].(map[string]any)["launch"] = map[string]any{"unit": "domain", "combine": 2}
	inWorkflow(t, func(ctx workflow.Context) error {
		_, err := runPipelineDict(New(cluster.deps()), ctx, dict, liveScope(t), false)
		return err
	})
	if got := countConditionSends(cluster.sentConditions, conditionNoLaunchPartner, "dom2", true); got != 1 {
		t.Errorf("clears of MRST's dom2 notice = %d, want 1; sent %+v", got, cluster.sentConditions)
	}
	if got := countConditionSends(cluster.sentConditions, conditionNoLaunchPartner, "dom2", false); got != 0 {
		t.Errorf("raises of dom2's notice = %d, want 0", got)
	}
}

// laterLendersDict has SNST combining combine domains and borrowing a pass at
// MNST or MRST, the two phases after it
func laterLendersDict(combine int) map[string]any {
	dict := multiPhaseRootDict()
	dict["phases"].([]any)[0].(map[string]any)["launch"] = map[string]any{"unit": "domain", "combine": combine, "borrow_passed": []any{"MNST", "MRST"}}
	return dict
}

// laterLendersCluster has dom1's n1 due at SNST alone, n2 passed MNST and not
// yet moved on, and, with terminal set, n3 passed MRST and not yet released
func laterLendersCluster(t *testing.T, combine int, terminal bool) (*fakeCluster, *Module, *pipelineSpec) {
	t.Helper()
	cluster := pullBackCluster(pullBackDonor{"n2", "dom2", "screening", []string{"st/snst", "st/mnst"}})
	if terminal {
		cluster = pullBackCluster(pullBackDonor{"n2", "dom2", "screening", []string{"st/snst", "st/mnst"}},
			pullBackDonor{"n3", "dom3", "multirack", []string{"st/snst", "st/mnst", "st/mrst"}})
	}
	module := New(cluster.deps())
	spec, err := module.resolveSpec(laterLendersDict(combine))
	if err != nil {
		t.Fatalf("resolveSpec: %v", err)
	}
	return cluster, module, spec
}

// with a need of one and two later phases able to lend, only the nearest
// resets, and the farther one releases its unit as it would have
func TestNearestLaterPhaseLends(t *testing.T) {
	t.Parallel()
	cluster, module, spec := laterLendersCluster(t, 2, true)
	conditions := pullBackTick(t, module, mustTick(t, module, spec))
	if got := resetCalls(cluster); !slices.Equal(got, []string{"reset_from:n2:SNST"}) {
		t.Errorf("resets = %v, want MNST's n2 alone", got)
	}
	if moves := movesOf(cluster, "n3"); len(moves) != 1 {
		t.Errorf("n3 moves = %v, want its release", moves)
	}
	if partnerless := raisedOf(conditions, conditionNoLaunchPartner); len(partnerless) != 0 {
		t.Errorf("partner notices = %+v, want none", partnerless)
	}
}

// a need of two fills piecewise: the nearest lender gives the one unit it has
// and the next gives one more
func TestNeedFillsAcrossLenders(t *testing.T) {
	t.Parallel()
	cluster, module, spec := laterLendersCluster(t, 3, true)
	conditions := pullBackTick(t, module, mustTick(t, module, spec))
	if got := resetCalls(cluster); !slices.Equal(got, []string{"reset_from:n2:SNST", "reset_from:n3:SNST"}) {
		t.Errorf("resets = %v, want n2 from MNST then n3 from MRST", got)
	}
	if moves := slices.Concat(movesOf(cluster, "n2"), movesOf(cluster, "n3")); len(moves) != 0 {
		t.Errorf("moves = %v, want none for the units lent", moves)
	}
	if partnerless := raisedOf(conditions, conditionNoLaunchPartner); len(partnerless) != 0 {
		t.Errorf("partner notices = %+v, want none once the need is met", partnerless)
	}
	if pulled := raisedOf(conditions, conditionLaunchPartnerPulledBack); len(pulled) != 2 {
		t.Errorf("pull-back notices = %+v, want dom2's and dom3's", pulled)
	}
}

// a wait still short after every later phase sends its partner notice beside
// the pulled-back notice of the lend that did land
func TestShortNeedSendsBothNotices(t *testing.T) {
	t.Parallel()
	cluster, module, spec := laterLendersCluster(t, 3, false)
	conditions := pullBackTick(t, module, mustTick(t, module, spec))
	if got := resetCalls(cluster); !slices.Equal(got, []string{"reset_from:n2:SNST"}) {
		t.Errorf("resets = %v, want n2's", got)
	}
	want := raiseCondition(conditionNoLaunchPartner, "SNST", "dom1", []string{"n1"},
		"SNST launches 3 domains at a time; 1 ready (dom1), 2 more needed and none is on its way")
	if partnerless := raisedOf(conditions, conditionNoLaunchPartner); len(partnerless) != 1 || !reflect.DeepEqual(partnerless[0], want) {
		t.Errorf("partner notices = %+v, want %+v", partnerless, want)
	}
	if pulled := raisedOf(conditions, conditionLaunchPartnerPulledBack); len(pulled) != 1 || pulled[0].Group != "dom2" {
		t.Errorf("pull-back notices = %+v, want dom2's", pulled)
	}
}

// a failed reset fills nothing: the next phase still lends, and when every
// lend fails the partner notice rises
func TestFailedLendLeavesTheNeedOpen(t *testing.T) {
	t.Parallel()
	cluster, module, spec := laterLendersCluster(t, 2, true)
	cluster.fromPhaseResetErr = errBoom
	conditions := pullBackTick(t, module, mustTick(t, module, spec))
	if got := resetCalls(cluster); !slices.Equal(got, []string{"reset_from:n2:SNST", "reset_from:n3:SNST"}) {
		t.Errorf("resets = %v, want MNST's failed attempt, then MRST's", got)
	}
	if pulled := raisedOf(conditions, conditionLaunchPartnerPulledBack); len(pulled) != 0 {
		t.Errorf("pull-back notices = %+v, want none", pulled)
	}
	if partnerless := raisedOf(conditions, conditionNoLaunchPartner); len(partnerless) != 1 || partnerless[0].Group != "dom1" {
		t.Errorf("partner notices = %+v, want dom1's", partnerless)
	}
}

// two needs in one tick: a lender serves the earlier first, and the later one
// stays short
func TestEarlierNeedIsServedFirst(t *testing.T) {
	t.Parallel()
	dict := multiPhaseRootDict()
	phases := dict["phases"].([]any)
	phases[0].(map[string]any)["launch"] = map[string]any{"unit": "domain", "combine": 2, "borrow_passed": []any{"MNST"}}
	phases[1].(map[string]any)["launch"] = map[string]any{"unit": "domain", "combine": 2, "borrow_passed": []any{"MNST"}}
	// judged per node, so n1b launches without the n1 that still owes SNST
	phases[1].(map[string]any)["grouping"] = map[string]any{"unit": "node"}
	phases[2].(map[string]any)["launch"] = map[string]any{"unit": "domain", "combine": 2}
	// dom1 waits at SNST through n1 and at MNST through n1b, so neither
	// phase's waiter is the other's partner; n3 waits at MRST
	cluster := pullBackCluster(pullBackDonor{"n1b", "dom1", "screening", []string{"st/snst"}},
		pullBackDonor{"n3", "dom3", "multirack", []string{"st/snst", "st/mnst"}})
	module := New(cluster.deps())
	spec, err := module.resolveSpec(dict)
	if err != nil {
		t.Fatalf("resolveSpec: %v", err)
	}
	tick := mustTick(t, module, spec)
	conditions := pullBackTick(t, module, tick)
	if waits := slices.Sorted(maps.Keys(tick.memo.partnerWaits)); !slices.Equal(waits, []pipeline.PhaseType{"MNST", "SNST"}) {
		t.Fatalf("partner waits = %v, want SNST's and MNST's", waits)
	}
	if got := resetCalls(cluster); !slices.Equal(got, []string{"reset_from:n3:SNST"}) {
		t.Errorf("resets = %v, want n3 back to SNST", got)
	}
	if pulled := raisedOf(conditions, conditionLaunchPartnerPulledBack); len(pulled) != 1 || pulled[0].Phase != "SNST" {
		t.Errorf("pull-back notices = %+v, want SNST's", pulled)
	}
	if partnerless := raisedOf(conditions, conditionNoLaunchPartner); len(partnerless) != 1 || partnerless[0].Phase != "MNST" {
		t.Errorf("partner notices = %+v, want MNST's alone", partnerless)
	}
}
