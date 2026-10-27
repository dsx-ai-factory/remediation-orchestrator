// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for result routing
package touchless

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// the resolved route to the fixtures' breakfix destination
func testFailureRole() failureRoute {
	return failureRoute{toRole: "breakfix", destination: role{class: roleClassAwaitedFailure, wait: time.Hour}, routed: true}
}

// decideDisposition and routeResult switch over the same vocabulary, and
// nothing but this test ties them together: every event class the disposition
// layer can send to routing must be accepted there, and every class it never
// sends must be refused there
func TestDispositionAndRoutingSwitchesAgree(t *testing.T) {
	phases := resolvedTestPhases(t)
	phase := phaseByName(t, phases, "SNST")

	for _, event := range allKnownEvents {
		everRouted := false
		for _, runs := range []int{0, 1, 3, 5} {
			disposition, err := decideDisposition(nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d1", Hostname: "n1"}, LatestEvent: event, NumberOfRuns: runs}, 3)
			if err != nil || (disposition != dispositionSettledPass && disposition != dispositionSettledExhausted) {
				continue
			}
			everRouted = true
			if _, err := routeResult(phase, nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: event, NumberOfRuns: runs}, "", testFailureRole(), false); err != nil {
				t.Errorf("disposition routes %q (runs=%d) but routeResult refuses it: %v", event, runs, err)
			}
		}
		if !everRouted {
			if _, err := routeResult(phase, nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: event}, "", testFailureRole(), false); err == nil {
				t.Errorf("routeResult accepts %q, which the disposition layer never routes", event)
			}
		}
	}
}

// a member whose retest failed is never routed: the ladder parks it, or holds
// it coming-in-flight, and neither verdict hands settlement the failure route,
// so its failure is recorded in place with no move
func TestRetestFailedNeverRoutes(t *testing.T) {
	phase := phaseByName(t, resolvedTestPhases(t), "SNST")
	snapshot := nodePhaseSnapshot{
		NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventFailed, NumberOfRuns: 3,
		RunsByEvent: map[history.EventType]int{EventFailed: 3}, Disposition: dispositionRetestFailed,
	}
	cases := map[string]memberFacts{
		"parked":    {Hostname: "n1", Discovered: true, Live: &NodeClassification{Launchability: Launchable}},
		"in flight": {Hostname: "n1", Discovered: true, Live: &NodeClassification{Launchability: Launchable}, Launched: true},
	}
	for name, facts := range cases {
		work := workAt{phase: phase.Name, here: true, evidence: dispositionRetestFailed, route: testFailureRole(), inRole: true}
		verdict, err := judgeWork(facts, work, time.Time{})
		if err != nil {
			t.Fatalf("%s: judgeWork: %v", name, err)
		}
		routed, err := routeResult(phase, snapshot, "", verdict.leavingRoute(testFailureRole()), false)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if hasAction(routed.actions, ActionMove) || recordWith(routed.actions, pipeline.NodeTransitionRoutedToBreakfix) != nil || routed.routedTo != "" {
			t.Errorf("%s: verdict %+v, actions = %+v, want the failure recorded in place and no routing", name, verdict, routed.actions)
		}
		if recordWith(routed.actions, pipeline.NodeTransitionPhaseFailed) == nil {
			t.Errorf("%s: actions = %+v, want the failure recorded", name, routed.actions)
		}
	}
}

func TestRouteResultPassSameRole(t *testing.T) {
	phases := resolvedTestPhases(t)
	routed, err := routeResult(phaseByName(t, phases, "SNST"), nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventPassed, NumberOfRuns: 1}, "", testFailureRole(), false)
	if err != nil {
		t.Fatalf("routeResult: %v", err)
	}
	actions := routed.actions
	if recordWith(actions, pipeline.NodeTransitionPhasePassed) == nil {
		t.Error("same-role pass did not record PHASE_PASSED")
	}
	if hasAction(actions, ActionMove) {
		t.Error("same-role graduation must not move")
	}
}

// a group-owed pass records the same row graduation itself later mints, so
// the late-verdict rule collapses the two into one
func TestRouteResultGroupOwedPassDefersGraduation(t *testing.T) {
	phases := resolvedTestPhases(t)
	phase := phaseByName(t, phases, "MNST")
	snapshot := nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventPassed, NumberOfRuns: 1}

	routed, err := routeResult(phase, snapshot, "", testFailureRole(), true)
	if err != nil {
		t.Fatalf("routeResult: %v", err)
	}
	if !routed.graduationDeferred {
		t.Error("group-owed pass must set graduationDeferred")
	}

	graduation, err := graduationActions(phase, snapshot.NodeRef, pipeline.NodeTransitionPhasePassed, pipeline.PhaseStatusPassed, "passed "+string(phase.Name))
	if err != nil {
		t.Fatalf("graduationActions: %v", err)
	}
	want := []PlannedAction{graduation[0]}
	if !reflect.DeepEqual(routed.actions, want) {
		t.Errorf("group-owed plan = %+v, want [%+v] — byte-identical to graduation's own pass record", routed.actions, want)
	}
}

func TestRouteResultPassAcrossRoles(t *testing.T) {
	phases := resolvedTestPhases(t)
	routed, err := routeResult(phaseByName(t, phases, "MNST"), nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventPassed, NumberOfRuns: 1}, "", testFailureRole(), false)
	if err != nil {
		t.Fatalf("routeResult: %v", err)
	}
	actions := routed.actions
	if recordWith(actions, pipeline.NodeTransitionPhasePassed) == nil {
		t.Error("cross-role pass did not record PHASE_PASSED")
	}
	move := moveIn(actions)
	if move == nil {
		t.Fatal("cross-role graduation did not move")
	}
	if move.ToRole != "multirack" {
		t.Errorf("move.ToRole = %q, want multirack", move.ToRole)
	}
	if routed.routedTo != "multirack" {
		t.Errorf("routed.routedTo = %q, want multirack", routed.routedTo)
	}
	// the move's own reservation record must restate the pass record's
	// next_step, or its later write clobbers the pass record's with NONE
	reservation := recordWith(actions, pipeline.NodeTransitionMovedToNextPhaseReservation)
	if reservation == nil || reservation.NextPhase != "MRST" {
		t.Errorf("reservation record = %+v, want next_step MRST, matching the pass record", reservation)
	}
}

// an excluded member's held pass must carry the same next_step a normal
// pass would, or the projection stalls the node at its own phase forever
// once the hold clears
func TestPlanExcludedSettlementHeldPassCarriesNextPhase(t *testing.T) {
	phases := resolvedTestPhases(t)
	snapshot := nodePhaseSnapshot{
		NodeRef:      NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"},
		LatestEvent:  EventPassed,
		NumberOfRuns: 1,
		Disposition:  dispositionSettledPass,
	}
	routed, err := planExcludedSettlement(phaseByName(t, phases, "MNST"), snapshot, "", testFailureRole())
	if err != nil {
		t.Fatalf("planExcludedSettlement: %v", err)
	}
	record := recordWith(routed.actions, pipeline.NodeTransitionPhasePassed)
	if record == nil || record.NextPhase != "MRST" {
		t.Errorf("held-pass record = %+v, want next_step MRST like an ordinary pass record", record)
	}
}

func TestRouteResultPassTerminalPhase(t *testing.T) {
	phases := resolvedTestPhases(t)
	routed, err := routeResult(phaseByName(t, phases, "MRST"), nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventPassed, NumberOfRuns: 1}, "", testFailureRole(), false)
	if err != nil {
		t.Fatalf("routeResult: %v", err)
	}
	actions := routed.actions
	// the final phase's pass is history like any other: reconciliation derives
	// expected placement from furthest-passed, so skipping it would make the
	// node look un-passed forever
	if recordWith(actions, pipeline.NodeTransitionPhasePassed) == nil {
		t.Error("terminal pass did not record PHASE_PASSED")
	}
	completion := recordWith(actions, pipeline.NodeTransitionMovedToHealthy)
	if completion == nil {
		t.Error("terminal pass did not record the healthy handoff")
	} else if completion.ToRole != phaseByName(t, phases, "MRST").OnPassToGraduationRole {
		t.Errorf("healthy handoff names role %q, want the graduation target the recorder resolves", completion.ToRole)
	}
	if !hasAction(actions, ActionMove) {
		t.Error("terminal pass did not move to the terminal role")
	}
}

// A pipeline may end in place: a terminal to_role naming the phase's own role
// records completion without moving anything
func TestRouteResultTerminalInPlaceDoesNotMove(t *testing.T) {
	phases, err := resolveNextPhaseRoles([]phaseSpec{
		{Name: "SNST", Role: "screening", OnPassToGraduationRole: "screening"},
	})
	if err != nil {
		t.Fatalf("resolveNextPhaseRoles: %v", err)
	}
	routed, err := routeResult(phases[0], nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventPassed, NumberOfRuns: 1}, "", testFailureRole(), false)
	if err != nil {
		t.Fatalf("routeResult: %v", err)
	}
	actions := routed.actions
	if hasAction(actions, ActionMove) {
		t.Error("in-place terminal emitted a move")
	}
	if recordWith(actions, pipeline.NodeTransitionPhasePassed) == nil || recordWith(actions, pipeline.NodeTransitionMovedToHealthy) == nil {
		t.Error("in-place terminal must record both the pass and the completion")
	}
}

func TestRouteResultFailureRouted(t *testing.T) {
	phases := resolvedTestPhases(t)
	routed, err := routeResult(phaseByName(t, phases, "SNST"), nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventFailed, NumberOfRuns: 1}, "", testFailureRole(), false)
	if err != nil {
		t.Fatalf("routeResult: %v", err)
	}
	actions := routed.actions
	failed := recordWith(actions, pipeline.NodeTransitionPhaseFailed)
	if failed == nil {
		t.Error("routed failure did not record PHASE_FAILED")
	}
	if failed != nil && failed.NextPhase != "" {
		t.Errorf("routed exhaustion record next_step = %q, want empty: the routing record governs", failed.NextPhase)
	}
	move := moveIn(actions)
	if move == nil {
		t.Fatal("routed failure did not move")
	}
	if move.Reason == "" {
		t.Error("a failure route must carry its intake-facing reason")
	}
	if routed.routedTo != "breakfix" {
		t.Errorf("routed.routedTo = %q, want breakfix", routed.routedTo)
	}
	if receipt := recordWith(actions, pipeline.NodeTransitionRoutedToBreakfix); receipt == nil || receipt.ToRole != "breakfix" {
		t.Errorf("routed receipt = %+v, want it naming the failure destination", receipt)
	}
}

func TestRouteResultFailureHeldWhenUnrouted(t *testing.T) {
	phases := resolvedTestPhases(t)
	routed, err := routeResult(phaseByName(t, phases, "MNST"), nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventFailed, NumberOfRuns: 1}, "", failureRoute{}, false)
	if err != nil {
		t.Fatalf("routeResult: %v", err)
	}
	actions := routed.actions
	if len(actions) != 1 || actions[0].TransitionType != pipeline.NodeTransitionPhaseFailed {
		t.Errorf("unrouted failure actions = %+v, want only the PHASE_FAILED record", actions)
	}
	if actions[0].NextPhase != "MNST" {
		t.Errorf("unrouted exhaustion record next_step = %q, want the phase (MNST) so the node stays visible for review", actions[0].NextPhase)
	}
	if routed.routedTo != "" {
		t.Errorf("routed.routedTo = %q, want empty when unrouted", routed.routedTo)
	}
}

func TestRouteResultVanishedRunRoutesAsFailure(t *testing.T) {
	phases := resolvedTestPhases(t)
	routed, err := routeResult(phaseByName(t, phases, "SNST"), nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventUnknown, NumberOfRuns: 1}, "", testFailureRole(), false)
	if err != nil {
		t.Fatalf("routeResult: %v", err)
	}
	if !hasAction(routed.actions, ActionMove) {
		t.Error("vanished run on a routing phase did not route")
	}
}

// Routing refuses phases the resolve/validate sequence never prepared
func TestRouteResultFailsClosedOnUnpreparedPhases(t *testing.T) {
	unresolved := testPhases()[1] // move edge, NextPhaseRole never resolved
	if _, err := routeResult(unresolved, nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventPassed, NumberOfRuns: 1}, "", testFailureRole(), false); err == nil {
		t.Error("unresolved next-phase role accepted; a role-less move would have been emitted")
	}
	bogus := phaseSpec{Name: "A", Role: "r1", OnPassTo: "B", OnPassMechanism: "teleportation"}
	if _, err := routeResult(bogus, nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventPassed, NumberOfRuns: 1}, "", testFailureRole(), false); err == nil {
		t.Error("unknown mechanism accepted; it would have silently graduated via history")
	}
}

func TestRouteResultRejectsNonTerminalEvent(t *testing.T) {
	phases := resolvedTestPhases(t)
	if _, err := routeResult(phaseByName(t, phases, "SNST"), nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventRunning}, "", testFailureRole(), false); err == nil {
		t.Error("routeResult accepted a non-terminal event instead of failing closed")
	}
}

// Failure history is written as failures happen, not only at exhaustion; the
// store's conflict key dedups re-emission within a tick, and the engine's
// delta rule guards across ticks
func TestUnderCapFailureRecord(t *testing.T) {
	phases := resolvedTestPhases(t)
	phase := phaseByName(t, phases, "SNST")

	actions, err := underCapFailureRecord(phase, nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventFailed, NumberOfRuns: 1}, pipeline.NodeTransitionPhaseFailed, pipeline.PhaseStatusFailed)
	if err != nil {
		t.Fatalf("underCapFailureRecord: %v", err)
	}
	if len(actions) != 1 || actions[0].TransitionType != pipeline.NodeTransitionPhaseFailed {
		t.Errorf("under-cap failure actions = %+v, want one PHASE_FAILED record", actions)
	}
	// incomplete classes write nothing until they settle
	if got, err := underCapFailureRecord(phase, nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventUnknown, NumberOfRuns: 1}, pipeline.NodeTransitionPhaseFailed, pipeline.PhaseStatusFailed); got != nil || err != nil {
		t.Errorf("under-cap unknown actions = %+v, want none", got)
	}
}

// the at-cap reason extends the under-cap base, so the delta rule lands exactly one new row and never alternates
func TestAtCapFailureRecordExtendsUnderCapReason(t *testing.T) {
	phases := resolvedTestPhases(t)
	phase := phaseByName(t, phases, "SNST")

	under, err := underCapFailureRecord(phase, nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventFailed, NumberOfRuns: 1}, pipeline.NodeTransitionPhaseFailed, pipeline.PhaseStatusFailed)
	if err != nil {
		t.Fatalf("underCapFailureRecord: %v", err)
	}
	atCapRoute, err := routeResult(phase, nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventFailed, NumberOfRuns: 3, RunsByEvent: map[history.EventType]int{EventFailed: 2}}, "", testFailureRole(), false)
	if err != nil {
		t.Fatalf("routeResult: %v", err)
	}
	atCap := atCapRoute.actions
	capRecord := recordWith(atCap, pipeline.NodeTransitionPhaseFailed)
	if capRecord == nil || len(under) != 1 {
		t.Fatal("missing failure records to compare")
	}
	if want := under[0].Reason + "; exhausted: 2 failures in 3 runs (cap 3)"; capRecord.Reason != want {
		t.Errorf("at-cap reason = %q, want %q extending the under-cap base", capRecord.Reason, want)
	}
	if under[0].TransitionType != capRecord.TransitionType || under[0].ReasonCode != capRecord.ReasonCode {
		t.Errorf("under-cap record %+v and at-cap record %+v state different transitions", under[0], *capRecord)
	}
}

// the executor flushes pending records before each effect, so list order is
// semantic: evidence records precede the move they explain, receipts follow
// the move they confirm
func TestRoutingActionOrderIsEvidenceMoveReceipt(t *testing.T) {
	phases := resolvedTestPhases(t)

	failedRoute, err := routeResult(phaseByName(t, phases, "SNST"),
		nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventFailed, NumberOfRuns: 3}, "", testFailureRole(), false)
	if err != nil {
		t.Fatalf("routeResult: %v", err)
	}
	failed := failedRoute.actions
	if len(failed) != 3 ||
		failed[0].Kind != ActionRecord || failed[0].TransitionType != pipeline.NodeTransitionPhaseFailed ||
		failed[1].Kind != ActionMove ||
		failed[2].Kind != ActionRecord || failed[2].TransitionType != pipeline.NodeTransitionRoutedToBreakfix {
		t.Errorf("failure routing order = %+v, want [PHASE_FAILED record, move, ROUTED record]", failed)
	}

	graduatedRoute, err := routeResult(phaseByName(t, phases, "MNST"),
		nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventPassed, NumberOfRuns: 1}, "", testFailureRole(), false)
	if err != nil {
		t.Fatalf("routeResult: %v", err)
	}
	graduated := graduatedRoute.actions
	if len(graduated) != 3 ||
		graduated[0].Kind != ActionRecord || graduated[0].TransitionType != pipeline.NodeTransitionPhasePassed ||
		graduated[1].Kind != ActionMove ||
		graduated[2].Kind != ActionRecord || graduated[2].TransitionType != pipeline.NodeTransitionMovedToNextPhaseReservation {
		t.Errorf("graduation order = %+v, want [PHASE_PASSED record, move, MOVED record]", graduated)
	}
}

// the pass record carries the projection's next_step: the successor the spec
// chose, snapshotted at write time; a terminal pass carries NONE
func TestPassRecordCarriesNextPhase(t *testing.T) {
	phases := resolvedTestPhases(t)

	midRoute, err := routeResult(phaseByName(t, phases, "MNST"),
		nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventPassed, NumberOfRuns: 1}, "", testFailureRole(), false)
	if err != nil {
		t.Fatalf("routeResult: %v", err)
	}
	passRecord := recordWith(midRoute.actions, pipeline.NodeTransitionPhasePassed)
	if passRecord == nil || passRecord.NextPhase != "MRST" {
		t.Errorf("mid-pipeline pass NextPhase = %v, want MRST", passRecord)
	}

	terminalRoute, err := routeResult(phaseByName(t, phases, "MRST"),
		nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventPassed, NumberOfRuns: 1}, "", testFailureRole(), false)
	if err != nil {
		t.Fatalf("routeResult: %v", err)
	}
	passRecord = recordWith(terminalRoute.actions, pipeline.NodeTransitionPhasePassed)
	if passRecord == nil || passRecord.NextPhase != pipeline.PhaseNone {
		t.Errorf("terminal pass NextPhase = %v, want NONE", passRecord)
	}
}

// the per-test settlement rides only the once-fired records; the collapsed
// failure record carries the run breakdown and stays byte-stable per
// standing situation — its counts move only when runs move
func TestRouteResultSettlementDetail(t *testing.T) {
	phases := resolvedTestPhases(t)
	routed, err := routeResult(phaseByName(t, phases, "SNST"),
		nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventFailed, NumberOfRuns: 3, RunsByEvent: map[history.EventType]int{EventFailed: 3}},
		"st/snst: FAILED after 3 run(s)", testFailureRole(), false)
	if err != nil {
		t.Fatalf("routeResult: %v", err)
	}
	actions := routed.actions
	failure := recordWith(actions, pipeline.NodeTransitionPhaseFailed)
	if failure == nil || failure.Reason != "failed SNST; exhausted: 3 failures in 3 runs (cap 3)" {
		t.Errorf("failure record = %+v, want the failure reason carrying the run breakdown", failure)
	}
	routedRecord := recordWith(actions, pipeline.NodeTransitionRoutedToBreakfix)
	if routedRecord == nil || !strings.Contains(routedRecord.Reason, "st/snst: FAILED after 3 run(s)") {
		t.Errorf("routed record = %+v, want the per-test breakdown on the once-fired exit", routedRecord)
	}
}

// the exhaustion breakdown states the settled arithmetic on every shape arm,
// pluralized per count so the row reads as a sentence
func TestExhaustedFailureShapeStatesBreakdown(t *testing.T) {
	phases := resolvedTestPhases(t)
	phase := phaseByName(t, phases, "SNST")
	node := NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}
	tests := []struct {
		name string
		tick nodePhaseSnapshot
		want string
	}{
		{
			name: "failed extends the under-cap base",
			tick: nodePhaseSnapshot{NodeRef: node, LatestEvent: EventFailed, NumberOfRuns: 3, RunsByEvent: map[history.EventType]int{EventFailed: 1}},
			want: "failed SNST; exhausted: 1 failure in 3 runs (cap 3)",
		},
		{
			name: "no verdict names its class and the spend",
			tick: nodePhaseSnapshot{NodeRef: node, LatestEvent: EventUnknown, NumberOfRuns: 1},
			want: "exhausted SNST attempts without a verdict (last run UNKNOWN): 0 failures in 1 run (cap 3)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			shape, err := exhaustedFailureShape(phase, tt.tick)
			if err != nil {
				t.Fatalf("exhaustedFailureShape: %v", err)
			}
			if shape.reason != tt.want {
				t.Errorf("reason = %q, want %q", shape.reason, tt.want)
			}
		})
	}
}

// vocabulary tripwire, routing side: the routed-transition switch meets
// every role class deliberately — each failure class routes on its own
// transition, every other class is refused by name — so a new class cannot
// land without a verdict here
func TestRoleClassSwitchesAreTotal(t *testing.T) {
	phases := resolvedTestPhases(t)
	snapshot := nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventFailed, NumberOfRuns: 3}
	wants := map[roleClass]pipeline.NodeTransitionType{
		roleClassUnhealthyFailure: pipeline.NodeTransitionRoutedToUnhealthy,
		roleClassAwaitedFailure:   pipeline.NodeTransitionRoutedToBreakfix,
	}
	for _, class := range allRoleClasses {
		destination := role{class: class}
		if class == roleClassAwaitedFailure {
			destination.wait = time.Hour
		}
		route := failureRoute{toRole: "breakfix", destination: destination, routed: true}
		routed, err := routeResult(phaseByName(t, phases, "SNST"), snapshot, "", route, false)
		if want, routes := wants[class]; routes {
			if err != nil || recordWith(routed.actions, want) == nil {
				t.Errorf("class %s: (%+v, %v), want the %s route", class, routed.actions, err, want)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), string(class)) {
			t.Errorf("class %s: err = %v, want the class refused by name", class, err)
		}
	}
	// the zero record is a routed phase that lost its record: the
	// fail-closed default refuses it rather than guessing a transition
	if _, err := routeResult(phaseByName(t, phases, "SNST"), snapshot, "",
		failureRoute{toRole: "breakfix", routed: true}, false); err == nil ||
		!strings.Contains(err.Error(), "refusing a producer bug") {
		t.Errorf("err = %v, want the class-free record refused", err)
	}
}

// the routed transition derives from the destination's declared hold
// policy at route time: an awaited destination hands the node to
// remediation, an unhealthy one parts with it, and anything else is a
// producer bug the route refuses
func TestRouteResultFailureTransitionDerivesFromPolicy(t *testing.T) {
	phases := resolvedTestPhases(t)
	phase := phaseByName(t, phases, "SNST")
	settled := nodePhaseSnapshot{NodeRef: NodeRef{DatacenterNodeID: "d-n1", Hostname: "n1"}, LatestEvent: EventFailed, NumberOfRuns: 3}

	awaitedRoute, err := routeResult(phase, settled, "", testFailureRole(), false)
	if err != nil {
		t.Fatalf("routeResult: %v", err)
	}
	if recordWith(awaitedRoute.actions, pipeline.NodeTransitionRoutedToBreakfix) == nil {
		t.Errorf("awaited-destination route = %+v, want ROUTED_TO_BREAKFIX stamped at route time", awaitedRoute.actions)
	}

	unhealthyRoute, err := routeResult(phase, settled, "",
		failureRoute{toRole: "breakfix", destination: role{class: roleClassUnhealthyFailure}, routed: true}, false)
	if err != nil {
		t.Fatalf("routeResult: %v", err)
	}
	unhealthy := unhealthyRoute.actions
	routed := recordWith(unhealthy, pipeline.NodeTransitionRoutedToUnhealthy)
	if routed == nil || routed.Reason != "routed to breakfix" {
		t.Errorf("unhealthy route = %+v, want ROUTED_TO_UNHEALTHY with the routed reason", unhealthy)
	}
	if recordWith(unhealthy, pipeline.NodeTransitionRoutedToBreakfix) != nil {
		t.Error("an unhealthy destination was stamped as a remediation handoff")
	}

	if _, err := routeResult(phase, settled, "", failureRoute{toRole: "breakfix", routed: true}, false); err == nil {
		t.Error("a routed failure with a class-free record was accepted; the destination's record is load-validated data")
	}
}

// failureRouteRole resolves through the spec's one role table: an unrouted
// phase takes the zero record, a routed one its destination's
func TestFailureRouteRoleResolvesFromTheSpec(t *testing.T) {
	raw := handoffSpec()
	raw["hold_policy"] = coveredPolicy()
	spec, err := parseTestSpec(raw)
	if err != nil {
		t.Fatalf("parsePipelineSpec: %v", err)
	}
	routedPhase, err := spec.phaseByName("SNST")
	if err != nil {
		t.Fatalf("phaseByName: %v", err)
	}
	route, err := failureRouteRole(spec, routedPhase)
	if err != nil {
		t.Fatalf("failureRouteRole: %v", err)
	}
	if !route.routed || route.toRole == "" || route.destination.class != roleClassAwaitedFailure || route.destination.wait <= 0 {
		t.Errorf("route = %+v, want the destination's declared record resolved", route)
	}
	unrouted := phaseSpec{Name: "WLST", Role: "r"}
	zero, err := failureRouteRole(spec, unrouted)
	if err != nil || zero != (failureRoute{}) {
		t.Errorf("unrouted route = (%+v, %v), want the zero route", zero, err)
	}
}

// graduationActions is a vocabulary switch like every other: an unknown
// mechanism refuses instead of silently graduating via history
func TestGraduationActionsFailsClosedOnUnknownMechanism(t *testing.T) {
	phase := phaseSpec{Name: "A", Role: "r1", OnPassTo: "B", OnPassMechanism: "teleportation", NextPhaseRole: "r2"}
	if _, err := graduationActions(phase, NodeRef{DatacenterNodeID: "d1", Hostname: "n1"}, pipeline.NodeTransitionPhasePassed, pipeline.PhaseStatusPassed, "passed A"); err == nil {
		t.Error("an unknown pass mechanism was accepted at the emission site")
	}
}

// failedReason is the shared base of the under-cap row and the at-cap row's
// extended reason: the store collapses identical records and the delta rule
// compares recorded stories, so its bytes are pinned — edit deliberately,
// with both consumers in view
func TestFailedReasonBytesArePinned(t *testing.T) {
	if got := failedReason(phaseSpec{Name: "SNST"}); got != "failed SNST" {
		t.Errorf("failedReason = %q, want the pinned shape %q", got, "failed SNST")
	}
}
