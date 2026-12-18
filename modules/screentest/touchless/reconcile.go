// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Placement reconciliation: what to do about nodes whose evidence and live
// placement disagree, and about the pipeline's own stale quiesces. Pure —
// facts in, actions out; the engine walks the evidence, fetches placements,
// and performs.
// This is the acting counterpart to the readiness gate: the gate holds a
// misplaced member's group this tick, reconciliation corrects the placement,
// and the next tick's discovery sees the result
package touchless

import (
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// strayReviewLabel is not a group name; it carries the engine marker so no
// real group can shadow it and mis-key its conditions and roll-up. Strays
// belong to no discovered group, so a group-keyed raise would collide with
// that group's own review and lose its clear
const strayReviewLabel = engineLabelMarker + "strays"

type strayVerdict string

const (
	strayMoved strayVerdict = "MOVED"
	strayHeld  strayVerdict = "HELD"
	// strayLeft is a stray deliberately not touched this tick: a node
	// mid-test stays where its run is, wherever that is
	strayLeft strayVerdict = "LEFT"
)

// strayFacts is everything reconciliation reads about one node found outside
// its phase's role; the planner must not fetch
type strayFacts struct {
	NodeRef
	// Member is the stray's one record and Verdict its state, the ones the
	// gate judges it by
	Member  memberFacts
	Verdict memberVerdict
}

// planStrayActions decides one misplaced node the walk owes this phase from
// its state: only a due one is the pipeline's to move
func planStrayActions(phase phaseSpec, stray strayFacts) ([]PlannedAction, []NotificationCondition, strayVerdict, error) {
	if stray.Member.Located == nil && !stray.Member.Unplaced {
		return nil, nil, "", fmt.Errorf("stray %s is in no role and not found unplaced; refusing a producer bug", stray.Hostname)
	}
	verdict := stray.Verdict
	nodes := []NodeRef{stray.NodeRef}
	where := stray.Member.where()
	held := func(reasonCode pipeline.ReasonCodeType, reason string) ([]PlannedAction, []NotificationCondition, strayVerdict, error) {
		return waitRecords(phase, nodes, reasonCode, reason), nil, strayHeld, nil
	}
	switch verdict.State {
	case stateIgnored:
		switch verdict.Ignored {
		case ignoredExcluded:
			live := *stray.Member.Live
			record := newRecordAction(phase.Name, nodes, pipeline.NodeTransitionExcluded, pipeline.PhaseStatusSkipped,
				exclusionReasonCode(live), fmt.Sprintf("excluded: %s, %s", where, nonLaunchableReason(live)))
			record.NextPhase = phase.Name
			return []PlannedAction{record}, nil, strayHeld, nil
		case ignoredWrittenOff:
			// the destination is unhealthy, so the record promises no return
			// and nothing here waits on it; it restates routing's receipt
			record := newRecordAction(phase.Name, nodes, pipeline.NodeTransitionRoutedToUnhealthy,
				pipeline.PhaseStatusFailed, pipeline.ReasonCodeNone, fmt.Sprintf("written off to %s", verdict.SentTo))
			record.ToRole = verdict.SentTo
			return []PlannedAction{record}, nil, strayLeft, nil
		case ignoredOverdue, ignoredHandedOff:
			// one still under repair is the overdue notice's to name; a handed-off
			// node is its owner's
			return nil, nil, strayLeft, nil
		case ignoredReturnedLate:
			return []PlannedAction{returnedLateRecord(phase, stray.NodeRef)}, nil, strayLeft, nil
		case ignoredVanished:
			return nil, nil, "", refuseState(stray.Hostname, verdict, "stray reconciliation")
		default:
			return nil, nil, "", fmt.Errorf("stray %s ignored for unmapped reason %q; refusing a producer bug", stray.Hostname, verdict.Ignored)
		}
	case stateHeldByOthers:
		if stray.Member.Lock != nil {
			return held(pipeline.ReasonCodeNodeLocked,
				fmt.Sprintf("held elsewhere: %s, locked by run %s", where, stray.Member.Lock.WorkflowID))
		}
		reason := stray.Member.Live.Reason
		if reason == "" {
			reason = "temporarily unavailable"
		}
		return held(pipeline.ReasonCodeNone, fmt.Sprintf("held elsewhere: %s, %s", where, reason))
	case stateComing:
		// our own work tells its story, and so does a routed exhaustion, a
		// returned one included; anything else coming back records its wait
		// while work here remains
		switch verdict.Coming {
		case comingRunning, comingInFlight, comingRouted, comingRetest, comingResetBack:
			return nil, nil, strayLeft, nil
		case comingRepairing, comingUpstream:
			return held(pipeline.ReasonCodeNone, fmt.Sprintf("held elsewhere: %s while %s work remains", where, phase.Name))
		}
		return nil, nil, "", refuseState(stray.Hostname, verdict, "stray reconciliation")
	case stateParked:
		switch verdict.Parked {
		case parkedCanceled:
			// a terminal-cancel record, else the projection keeps telling an in-progress story
			reason := fmt.Sprintf("parked after a canceled run, found %s; awaiting review", where)
			record := parkRecord(phase, nodes, recordShape{pipeline.NodeTransitionPhaseCanceled, pipeline.PhaseStatusCanceled, reason})
			review, reviewErr := strayReview(phase, stray)
			return []PlannedAction{record}, review, strayHeld, reviewErr
		case parkedUnrouted, parkedRetestFailed:
			// routing never reaches a node away from the phase's role, so the
			// failure is recorded byte-identically to routing's own unrouted record
			shape, shapeErr := exhaustedFailureShape(phase, stray.Member.Walk.Snapshot)
			if shapeErr != nil {
				return nil, nil, "", shapeErr
			}
			review, reviewErr := strayReview(phase, stray)
			return []PlannedAction{parkRecord(phase, nodes, shape)}, review, strayHeld, reviewErr
		default:
			return nil, nil, "", refuseState(stray.Hostname, verdict, "stray reconciliation")
		}
	case stateDue:
		// the move leads and its record follows, since a record planned after an
		// effect lands only when the effect succeeded
		moved := newRecordAction(phase.Name, nodes, pipeline.NodeTransitionMovedToNextPhaseReservation,
			pipeline.PhaseStatusDiscovered, pipeline.ReasonCodeNone,
			fmt.Sprintf("reconciled while %s: %s work remains", where, phase.Name))
		moved.NextPhase = phase.Name
		return []PlannedAction{
			newMoveAction(phase.Name, nodes, phase.Role, fmt.Sprintf("reconciling %s cohort", phase.Name)),
			moved,
		}, nil, strayMoved, nil
	case stateSettled, stateStranded, stateMovedOn:
		return nil, nil, "", fmt.Errorf("stray %s owing %s reached state %q; refusing a producer bug", stray.Hostname, phase.Name, verdict.State)
	default:
		return nil, nil, "", refuseState(stray.Hostname, verdict, "stray reconciliation")
	}
}

// strayReview is a parked stray's one review: a grouped stray is the
// readiness gate's to name under its group, so only a group-less one raises
// here, with the same sentence its park reason earns in a group
func strayReview(phase phaseSpec, stray strayFacts) ([]NotificationCondition, error) {
	if stray.Member.Group != "" {
		return nil, nil
	}
	sentence, err := parkReviewReason(phase, strayReviewLabel, stray.Verdict.Parked, []memberHold{{Hostname: stray.Hostname, Verdict: stray.Verdict, Where: stray.Member.where()}})
	if err != nil {
		return nil, err
	}
	return []NotificationCondition{reviewCondition(phase, strayReviewLabel, []string{stray.Hostname}, sentence)}, nil
}

// markerFacts is what decides one node under the engine's marker
type markerFacts struct {
	// destination is the class of the role the marker names, empty when the
	// marker names no declared role
	destination roleClass
	ownedHere   bool
	// inRole says discovery placed the node in the phase's own role
	inRole  bool
	running bool
	// planned says routing replays toward the marker's destination
	planned bool
}

type markerVerdict string

const (
	// markerLift frees the node from its drain; the ladder decides it next tick
	markerLift markerVerdict = "lift"
	// markerReplay finishes a delivery toward a routed destination
	markerReplay markerVerdict = "replay"
	// markerWait leaves the node drained: to the phase that owns it, to its run,
	// to routing when the node sits in its role and routing will deliver it,
	// or, out of role and unplanned, with no notice
	markerWait markerVerdict = "wait"
)

// classifyMarker decides one node under the marker; only the phase its walk
// sits at acts, so one lift covers it however many phases share its role
func classifyMarker(f markerFacts) markerVerdict {
	if !f.ownedHere || f.running {
		return markerWait
	}
	if f.inRole {
		if (f.destination == roleClassAwaitedFailure || f.destination == roleClassUnhealthyFailure) && f.planned {
			return markerWait
		}
		return markerLift
	}
	switch f.destination {
	case roleClassAwaitedFailure, roleClassUnhealthyFailure, roleClassGraduationTarget:
		if f.planned {
			return markerReplay
		}
		return markerWait
	default:
		return markerLift
	}
}

// replayDelivery is the plan an interrupted delivery was running toward the
// marker's destination: the owed phase's routing
func replayDelivery(phase phaseSpec, route failureRoute, owed owedWork, settlement, destination string) ([]PlannedAction, error) {
	routable := owed.Snapshot.Disposition == dispositionSettledExhausted ||
		owed.Snapshot.Disposition == dispositionSettledPass
	if !routable {
		return nil, nil
	}
	plan, err := routeResult(phase, owed.Snapshot, settlement, route, false)
	if err != nil {
		return nil, err
	}
	if plan.routedTo != destination {
		return nil, nil
	}
	return plan.actions, nil
}

// planStaleQuiesceResumes lifts the pipeline's own transient quiesces that
// outlived their operation — never another owner's quiesce
func planStaleQuiesceResumes(phase phaseSpec, stale []NodeRef) []PlannedAction {
	if len(stale) == 0 {
		return nil
	}
	return []PlannedAction{newResumeAction(phase.Name, stale,
		"lifting a transient quiesce that outlived its operation")}
}

// returnedLateRecord is the one record a member back from repair after its
// wait earns: the pipeline does not take it back
func returnedLateRecord(phase phaseSpec, node NodeRef) PlannedAction {
	record := newRecordAction(phase.Name, []NodeRef{node}, pipeline.NodeTransitionExcluded,
		pipeline.PhaseStatusSkipped, pipeline.ReasonCodeNone, "excluded: returned late, not taken back")
	record.NextPhase = phase.Name
	return record
}

// exclusionReasonCode types an exclusion record from the classification's
// own code — the producer (a platform wrapper, the manager check) names it,
// so this file stays platform-agnostic; a producer that named none records
// untyped rather than borrowing a platform's code
func exclusionReasonCode(classification NodeClassification) pipeline.ReasonCodeType {
	if classification.ReasonCode != "" {
		return classification.ReasonCode
	}
	return pipeline.ReasonCodeNone
}

// nonLaunchableReason names why a node cannot launch, preferring the
// classifier's explanation over the raw platform state
func nonLaunchableReason(classification NodeClassification) string {
	if classification.Reason != "" {
		return classification.Reason
	}
	if classification.PlatformState != "" {
		return "state " + classification.PlatformState
	}
	return "not launchable"
}
