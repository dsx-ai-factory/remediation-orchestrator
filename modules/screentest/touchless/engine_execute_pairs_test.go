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
// does, and answers the tick's conditions
func pullBackTick(t *testing.T, module *Module, tick *TickContext) []NotificationCondition {
	t.Helper()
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
		_, executing, err := module.executeTestRounds(nil, tick, phase, discovered, selected)
		if err != nil {
			t.Fatalf("executeTestRounds(%s): %v", phase.Name, err)
		}
		conditions = slices.Concat(conditions, discovering, selecting, reconciling, executing)
	}
	return conditions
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

// a pull-back whose reset fails is never silent: the partner notice rises
// exactly as before, and the pull-back's own notice does not
func TestPullBackFallsBackToThePartnerNotice(t *testing.T) {
	t.Parallel()
	cluster := pullBackCluster(nextPhaseDonor)
	cluster.fromPhaseResetErr = errBoom
	module, spec := pullBackModule(t, cluster)
	conditions := pullBackTick(t, module, mustTick(t, module, spec))
	if len(cluster.fromPhaseResets) == 0 {
		t.Errorf("resets = %+v, want the failed attempt", cluster.fromPhaseResets)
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

// a dry tick plans the pull-back and raises its notice from the plan, and
// performs no reset
func TestPullBackDryTickResetsNothing(t *testing.T) {
	t.Parallel()
	cluster := pullBackCluster(nextPhaseDonor)
	module, spec := pullBackModule(t, cluster)
	tick, err := module.beginTick(nil, spec, liveScope(t), true)
	if err != nil {
		t.Fatalf("beginTick: %v", err)
	}
	conditions := pullBackTick(t, module, tick)
	if len(cluster.fromPhaseResets) != 0 {
		t.Errorf("resets = %+v, want none on a dry tick", cluster.fromPhaseResets)
	}
	if pulled := raisedOf(conditions, conditionLaunchPartnerPulledBack); len(pulled) != 1 || pulled[0].Group != "dom2" {
		t.Errorf("pull-back notices = %+v, want dom2's from the plan", pulled)
	}
	if partnerless := raisedOf(conditions, conditionNoLaunchPartner); len(partnerless) != 0 {
		t.Errorf("partner notices = %+v, want none", partnerless)
	}
}

// a unit pulled back while its move to a later phase is still owed is left
// where it is by the phases after this one that tick: none records it, moves
// it on or reconciles it, so the reset stays its newest story and the next
// tick launches the pair with a receipt on both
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
			for _, record := range cluster.recorded[recorded:] {
				if record.Phase != "SNST" && slices.Contains(hostnamesOf(record.Nodes), "n4") {
					t.Errorf("tick 1 recorded %s %s for n4 after its reset, want nothing past SNST", record.Phase, record.TransitionType)
				}
			}
			// the store's reset cuts n4's passes from SNST on
			delete(cluster.statusesByTest["st/snst"], "d-n4")
			delete(cluster.statusesByTest["st/mnst"], "d-n4")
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

// a unit that passed the terminal phase and is not yet released is reset back
// in place of its release when the terminal phase is borrowed, and the
// terminal phase plans no release or record for it that tick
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
	for _, record := range cluster.recorded {
		if record.Phase == "MRST" && slices.Contains(hostnamesOf(record.Nodes), "n5") {
			t.Errorf("MRST recorded %s for n5 after its reset, want nothing", record.TransitionType)
		}
	}
}
