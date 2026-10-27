// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The readiness gate: whether each group may launch its phase this tick,
// judged over the participant accounting. Pure — facts in, verdicts out
package touchless

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

type selectReadyNodesInput struct {
	phase      phaseSpec
	discovered *DiscoverResult
	// verdicts holds every discovered member's state; owedReasons is the log
	// prose for one owing an earlier phase
	verdicts    map[string]memberVerdict
	owedReasons map[string]string
	// participants and absentHolds are the undiscovered members, each with
	// its verdict
	participants       map[string]string
	absentHolds        map[string]memberHold
	peersPast          map[string][]string
	upstreamComing     map[string]int
	parkedUpstream     map[string]int
	thresholdOverrides map[string]int
}

// selectReadyNodes judges each group's readiness for one phase from its
// members' states alone
func selectReadyNodes(in selectReadyNodesInput) (*SelectResult, []NotificationCondition, error) {
	// nil is a missing read, not an empty cohort
	if in.discovered == nil {
		return nil, nil, fmt.Errorf("phase %s readiness gate got no discovery result; refusing a producer bug", in.phase.Name)
	}
	classificationByHostname := in.discovered.byHostname()

	groups, err := groupMembers(in.discovered.Nodes, in.participants)
	if err != nil {
		return nil, nil, err
	}

	result := &SelectResult{Phase: in.phase.Name}
	var conditions []NotificationCondition
	for _, group := range groups {
		facts, err := tallyGroup(in, group.Members, classificationByHostname)
		if err != nil {
			return nil, nil, err
		}
		facts.parkedUpstream = facts.parkedUpstream || in.parkedUpstream[group.Group] > 0
		verdict, verdictErr := decideGroupReadiness(in.phase, group, facts,
			in.peersPast[group.Group], in.upstreamComing[group.Group], in.thresholdOverrides)
		if verdictErr != nil {
			return nil, nil, verdictErr
		}
		if verdict.readiness.Ready {
			result.Ready = append(result.Ready, verdict.readiness)
			result.Candidates = append(result.Candidates, verdict.readiness.Members...)
		} else {
			result.Withheld = append(result.Withheld, verdict.readiness)
		}
		result.HoldRecords = append(result.HoldRecords, verdict.holdRecords...)
		conditions = append(conditions, verdict.conditions...)
	}
	return result, conditions, nil
}

// groupTally is one group's members sorted by what their states do to it
type groupTally struct {
	counted  []string
	holds    []memberHold
	excluded []string
	// outOfCohort stays counted so settlement still judges it, but never
	// stands in for a due peer at quorum
	outOfCohort []string
	// parked holds the group whatever the count, as every park does;
	// reviewed is every member parked here, wherever it stands, which the
	// group's one review names
	parked   []string
	reviewed []memberHold
	// coming and dueAway are the members the quorum math counts beside the
	// counted ones: back on their own, or moved home by reconcile this tick
	coming int
	// retesting is the coming members whose own rerun is the unit's pending reset
	retesting int
	dueAway   []string
	// due counts the counted members due here
	due int
	// parkedUpstream: a member parked or stranded at an earlier phase blocks
	// the group; that phase's review is the one notice, so this group stays
	// silent
	parkedUpstream bool
	// owesWork: a counted member is due, or a hold still owes work
	owesWork bool
	// dueRefs are the counted due members: a wait row restated over a
	// settlement would alternate with it every tick, so waits name these only
	dueRefs []NodeRef
}

// tallyGroup files each member by its state alone; launchability decides
// only whether a present member counts toward the cohort
func tallyGroup(in selectReadyNodesInput, members []string, classificationByHostname map[string]NodeClassification) (groupTally, error) {
	tally := groupTally{
		counted: make([]string, 0, len(members)),
	}
	// standAside is what each state does to a group that does not count it
	standAside := func(h memberHold) error {
		switch h.Verdict.State {
		case stateDue:
			tally.dueAway = append(tally.dueAway, h.Hostname)
		case stateComing:
			tally.coming++
			if h.Verdict.retestsHere(in.phase) {
				tally.retesting++
			}
		case stateParked:
			if !h.Verdict.parkedHere(in.phase) {
				tally.parkedUpstream = true
			} else {
				tally.reviewed = append(tally.reviewed, h)
			}
		case stateHeldByOthers:
		case stateSettled:
			// a settled member rides along in its group's relaunch, so one
			// the cohort cannot count still holds the launch, owing no shortfall
			tally.holds = append(tally.holds, h)
			return nil
		case stateIgnored:
			if h.Verdict.Ignored == ignoredExcluded && h.Verdict.owedHere(in.phase) {
				tally.excluded = append(tally.excluded, h.Hostname)
			}
			return nil
		case stateMovedOn, stateStranded:
			// never reruns here, or its own phase owns it: nothing to wait for
			return nil
		default:
			return refuseState(h.Hostname, h.Verdict, "the readiness gate")
		}
		tally.holds = append(tally.holds, h)
		tally.owesWork = true
		return nil
	}
	for _, member := range members {
		classification, present := classificationByHostname[member]
		absent, accounted := in.absentHolds[member]
		verdict, known := in.verdicts[member]
		var err error
		switch {
		case !present && !accounted:
			return groupTally{}, fmt.Errorf("member %s is neither discovered nor accounted at %s; refusing a producer bug", member, in.phase.Name)
		case !present:
			err = standAside(absent)
		case !known:
			return groupTally{}, fmt.Errorf("discovered member %s carries no state at %s; refusing a producer bug", member, in.phase.Name)
		case !classification.Launchability.Valid():
			return groupTally{}, fmt.Errorf("node %s carries unknown launchability %q; refusing a producer bug", member, classification.Launchability)
		case classification.Launchability != Launchable:
			err = standAside(memberHold{Hostname: member, Verdict: verdict, Reason: resolvingReason(classification)})
		case !verdict.owedHere(in.phase) && verdict.State != stateSettled && verdict.State != stateMovedOn:
			err = standAside(memberHold{Hostname: member, Verdict: verdict, Reason: in.owedReasons[member]})
		default:
			tally.counted = append(tally.counted, member)
			switch verdict.State {
			case stateDue:
				tally.owesWork = true
				tally.due++
				tally.dueRefs = append(tally.dueRefs, classification.NodeRef)
			case stateSettled:
			case stateComing, stateParked, stateMovedOn, stateIgnored:
				tally.outOfCohort = append(tally.outOfCohort, member)
				if verdict.State == stateParked {
					tally.parked = append(tally.parked, member)
					tally.reviewed = append(tally.reviewed, memberHold{Hostname: member, Verdict: verdict})
				}
				if verdict.State == stateComing {
					tally.coming++
					if verdict.retestsHere(in.phase) {
						tally.retesting++
					}
				}
			default:
				err = refuseState(member, verdict, "the readiness gate")
			}
		}
		if err != nil {
			return groupTally{}, err
		}
	}
	return tally, nil
}

// resolvingReason prefers the classifier's explanation over the raw platform
// state; "unavailable" also covers shapes where nothing runs
func resolvingReason(classification NodeClassification) string {
	switch {
	case classification.Reason != "":
		return classification.Reason
	case classification.PlatformState != "":
		return fmt.Sprintf("temporarily unavailable (%s)", classification.PlatformState)
	default:
		return "temporarily unavailable"
	}
}

// owedWorkReason is the log prose for a member owing an earlier phase
func owedWorkReason(owing owedWork, prerequisite phaseSpec) string {
	if owing.Phase.Name != prerequisite.Name {
		return fmt.Sprintf("has not run %s", prerequisite.Name)
	}
	switch owing.Snapshot.Disposition {
	case dispositionSettledExhausted:
		return fmt.Sprintf("exhausted %s attempts without passing and has not been routed away", prerequisite.Name)
	case dispositionRetestFailed:
		return fmt.Sprintf("failed its %s rerun, awaiting review", prerequisite.Name)
	case dispositionSkipCanceled:
		return fmt.Sprintf("%s run canceled, awaiting review", prerequisite.Name)
	case dispositionWaitRunning:
		return fmt.Sprintf("still running %s", prerequisite.Name)
	case dispositionRetestPending:
		return fmt.Sprintf("returned from repair; %s reruns for its unit", prerequisite.Name)
	case dispositionRelaunch:
		return fmt.Sprintf("has not settled %s", prerequisite.Name)
	default:
		return fmt.Sprintf("has not run %s", prerequisite.Name)
	}
}

// gateOutcome is one group's readiness row plus the record and condition
// writes it owes
type gateOutcome struct {
	readiness   GroupReadiness
	holdRecords []PlannedAction
	conditions  []NotificationCondition
}

func appendScarcity(verdict *gateOutcome, input scarcityConditionsInput) error {
	scarcity, err := scarcityConditions(input)
	if err != nil {
		return err
	}
	verdict.conditions = append(verdict.conditions, scarcity...)
	return nil
}

// decideGroupReadiness runs the verdict ladder over one group's collected
// facts: only a group past every rung proceeds — reordering the rungs
// changes verdicts, not just prose
func decideGroupReadiness(
	phase phaseSpec,
	group groupMembership,
	facts groupTally,
	peersPast []string,
	upstreamComing int,
	thresholdOverrides map[string]int,
) (gateOutcome, error) {
	quorum := effectiveQuorum(phase, group.Group, thresholdOverrides)
	// activeCounted excludes outOfCohort members from the quorum count;
	// Members still carries them whole so their own park or routing record
	// still lands
	activeCounted := make([]string, 0, len(facts.counted))
	for _, hostname := range facts.counted {
		if !slices.Contains(facts.outOfCohort, hostname) {
			activeCounted = append(activeCounted, hostname)
		}
	}
	active := len(activeCounted)
	// a running peer is out of cohort but not gone: its own coming verdict
	// joins scarcity's and the compose-park's math, the two places that judge
	// quorum against a shortfall; the bare active<quorum rung keeps the raw
	// total, since nothing is due there
	coming := upstreamComing + facts.coming
	// a member parked here, or upstream, already owns the operator surface
	scarcityBase := scarcityConditionsInput{
		phase: phase, groupLabel: group.Group, members: group.Members,
		counted: activeCounted, due: facts.due, excluded: facts.excluded, quorum: quorum, dueAway: facts.dueAway,
		coming: coming, thresholdOverrides: thresholdOverrides,
		noWorkOwed: !facts.owesWork, needsReview: len(facts.reviewed) > 0 || facts.parkedUpstream,
	}
	verdict := gateOutcome{}
	readiness := GroupReadiness{
		Group:           group.Group,
		EffectiveQuorum: quorum,
		Members:         facts.counted,
		Waiting:         coming - facts.retesting,
	}
	var compose *NotificationCondition
	switch {
	case len(facts.holds) > 0:
		described := describeHolds(facts.holds)
		readiness.Summary = fmt.Sprintf("waiting on %d member(s): %s", len(facts.holds), described)
		readiness.HoldReasons = make(map[string]string, len(facts.holds))
		for _, hold := range facts.holds {
			readiness.Blockers = append(readiness.Blockers, hold.Hostname)
			readiness.HoldReasons[hold.Hostname] = hold.Reason
		}
		verdict.readiness = readiness
		verdict.holdRecords = waitRecords(phase, facts.dueRefs, pipeline.ReasonCodeNone, readiness.Summary)
		// the cannot-compose park applies here too: when the shortfall past
		// every coming hold is the settled-past peers, no amount of waiting
		// composes the unit, so the group parks instead of raising
		compose = blockedGroupPark(phase, group.Group, activeCounted, len(facts.dueAway), quorum, facts.holds, coming, peersPast)
		// scarcity keeps its own verdict while members hold — a hold
		// interlude must not preserve a stale raise the counts no longer
		// support
		heldScarcity := scarcityBase
		heldScarcity.holds, heldScarcity.parked = facts.holds, compose != nil
		if err := appendScarcity(&verdict, heldScarcity); err != nil {
			return gateOutcome{}, err
		}
	// a member still coming owes work whatever this phase's evidence says
	case active < quorum && (facts.owesWork || upstreamComing > 0):
		readiness.Summary = fmt.Sprintf("%d launchable member(s) of quorum %d", active, quorum)
		readiness.Blockers = []string{readiness.Summary}
		verdict.readiness = readiness
		verdict.holdRecords = waitRecords(phase, facts.dueRefs, pipeline.ReasonCodeNone, readiness.Summary)
		// a multi-node group short because its peers already settled past
		// this phase can never compose by waiting, so the shortfall parks for
		// a human instead — unless an upstream-coming member can still fill
		// it; an excluded member owes nothing here, so it never joins this set
		compose = blockedGroupPark(phase, group.Group, activeCounted, 0, quorum, nil, coming, peersPast)
		scarcityBase.parked = compose != nil
		if err := appendScarcity(&verdict, scarcityBase); err != nil {
			return gateOutcome{}, err
		}
	case len(facts.parked) > 0:
		// a park holds its group whatever the count
		readiness.Summary = "waiting on review of " + strings.Join(facts.parked, ", ")
		readiness.Blockers = facts.parked
		verdict.readiness = readiness
		verdict.holdRecords = waitRecords(phase, facts.dueRefs, pipeline.ReasonCodeNone, readiness.Summary)
		if err := appendScarcity(&verdict, scarcityBase); err != nil {
			return gateOutcome{}, err
		}
	case active < quorum:
		// nothing owed here: a shortfall withholds no launch, so the group
		// proceeds with nothing due and raises nothing
		readiness.Ready = true
		verdict.readiness = readiness
	default:
		readiness.Ready = true
		verdict.readiness = readiness
		if err := appendScarcity(&verdict, scarcityBase); err != nil {
			return gateOutcome{}, err
		}
	}
	review, err := groupReview(phase, group.Group, facts.reviewed, compose, coming)
	if err != nil {
		return gateOutcome{}, err
	}
	verdict.conditions = append(verdict.conditions, review...)
	return verdict, nil
}
