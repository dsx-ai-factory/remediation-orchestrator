// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

type scarcityConditionsInput struct {
	phase      phaseSpec
	groupLabel string
	members    []string
	counted    []string
	// due counts the counted members due in the role; with none due here or
	// away, a shortfall has nothing of ours waiting on it
	due      int
	excluded []string
	quorum   int
	// dueAway names due members away from the role, which reconcile moves home this tick
	dueAway []string
	holds   []memberHold
	// coming counts the group's members that return on their own
	coming             int
	thresholdOverrides map[string]int
	parked             bool
	// noWorkOwed is true when no member of the group, counted or not, owes
	// this phase work; a shortfall or a hold over members with nothing left
	// to do is not scarcity, so it never raises
	noWorkOwed bool
	// needsReview reports a causing hold already carries its own
	// group_needs_review raise — a second, standing insufficient_nodes
	// would duplicate an ask the park already makes until an operator
	// resolves it
	needsReview bool
}

// scarcityConditions is the count-based scarcity verdict's one owner. A
// member still coming may yet fill the count, so the group is not short
// meanwhile
func scarcityConditions(in scarcityConditionsInput) ([]NotificationCondition, error) {
	// with nothing owed here a shortfall composes nothing anyone waits on,
	// and a park already asks the operator
	if in.noWorkOwed || in.parked {
		return nil, nil
	}
	counted := len(in.counted) + len(in.dueAway)
	if counted < in.quorum {
		if in.coming > 0 || in.needsReview || in.due+len(in.dueAway) == 0 {
			return nil, nil
		}
		cause := "the group is short of members"
		if len(in.excluded) > 0 {
			cause = "exclusions withheld the group"
		}
		if len(in.holds) > 0 {
			// notified reason: state, not prose -- a live platform-state
			// change on the hold must not change what gets sent
			cause = "waiting on " + describeHoldsStable(in.holds)
		}
		scarcity := fmt.Sprintf("%d launchable member(s) of required quorum %d; %s", counted, in.quorum, cause)
		if approved, governs := governingThresholdOverride(in.phase, in.groupLabel, in.thresholdOverrides); governs {
			scarcity += fmt.Sprintf("; an approved override lowers the quorum to %d and the group is still short", approved)
		}
		return []NotificationCondition{
			raiseCondition(conditionInsufficientNodes, in.phase.Name, in.groupLabel, slices.Concat(in.counted, in.dueAway), scarcity),
		}, nil
	}
	if len(in.excluded) > 0 {
		// a thinned group that still clears its bar proceeds, visibly: the
		// excluded members ride the raise
		return []NotificationCondition{
			raiseCondition(conditionCohortThinned, in.phase.Name, in.groupLabel, in.excluded,
				fmt.Sprintf("exclusions thinned the group to %d launchable member(s) of %d; still at or above quorum %d", counted, len(in.members), in.quorum)),
		}, nil
	}
	return nil, nil
}

// blockedGroupPark decides the cannot-compose park for a group withheld on
// holds: a shortfall past every coming hold, with settled-past peers in it,
// can never compose by waiting, whatever else the group is also excluded
// on, so it parks
func blockedGroupPark(phase phaseSpec, group string, counted []string, dueAway, quorum int, blocking []memberHold, coming int, past []string) *NotificationCondition {
	if len(counted)+dueAway+coming >= quorum {
		return nil
	}
	// a hold owed at an earlier phase is that phase's to name: naming it here
	// would be a second, false review for one node
	owing := slices.Clone(counted)
	for _, hold := range blocking {
		if hold.Verdict.owedHere(phase) {
			owing = append(owing, hold.Hostname)
		}
	}
	if len(owing) == 0 {
		return nil
	}
	return composeParkCondition(phase, group, owing, past)
}

// groupReview is the group's one needs-review decision at this phase: every
// member parked here and a cannot-compose park, left standing while a member
// is coming back, since that member may yet resolve it
func groupReview(phase phaseSpec, group string, parked []memberHold, compose *NotificationCondition, coming int) ([]NotificationCondition, error) {
	byReason := map[parkedReason][]memberHold{}
	for _, hold := range parked {
		byReason[hold.Verdict.Parked] = append(byReason[hold.Verdict.Parked], hold)
	}
	// an unlisted reason is refused by parkReviewReason
	reasons := slices.SortedFunc(maps.Keys(byReason), func(a, b parkedReason) int {
		return slices.Index(parkedReasons, a) - slices.Index(parkedReasons, b)
	})
	var subjects []NotificationCondition
	if compose != nil {
		subjects = append(subjects, *compose)
	}
	for _, reason := range reasons {
		holds := byReason[reason]
		slices.SortFunc(holds, func(a, b memberHold) int { return strings.Compare(a.Hostname, b.Hostname) })
		sentence, err := parkReviewReason(phase, group, reason, holds)
		if err != nil {
			return nil, err
		}
		subjects = append(subjects, reviewCondition(phase, group, holdHostnames(holds), sentence))
	}
	if len(subjects) > 0 && coming > 0 {
		return []NotificationCondition{keepCondition(conditionGroupNeedsReview, phase.Name, group)}, nil
	}
	return mergeConditionsByKey(subjects), nil
}

// parkReviewReason is the review sentence for members parked on one reason; the
// physical move is offered only where the phase declares a failure route, whose
// destination's intake takes over
func parkReviewReason(phase phaseSpec, group string, reason parkedReason, holds []memberHold) (string, error) {
	var inRole, away []memberHold
	for _, hold := range holds {
		if hold.Where == "" {
			inRole = append(inRole, hold)
		} else {
			away = append(away, hold)
		}
	}
	var lines []string
	var physicalMoves []string
	switch reason {
	case parkedCanceled:
		// the engine cannot tell an operator's cancel from a platform one, so
		// it never relaunches over one; every exit is an operator's move
		if len(inRole) > 0 {
			lines = append(lines, fmt.Sprintf("run canceled at phase %s on %s; the park awaits operator review", phase.Name, strings.Join(holdHostnames(inRole), ", ")))
		}
		if len(away) > 0 {
			lines = append(lines, fmt.Sprintf("run canceled at phase %s on %s away from the phase's role; the park awaits operator review", phase.Name, awayNames(away)))
		}
	case parkedUnrouted:
		if len(inRole) > 0 {
			lines = append(lines, fmt.Sprintf("%s attempts exhausted on %s with no failure route; the park awaits operator review", phase.Name, strings.Join(holdHostnames(inRole), ", ")))
		}
		if len(away) > 0 {
			ending := "it waits on an operator"
			if _, routed := phase.nodeFailEdge(); routed {
				ending = "routing needs an operator"
				for _, hold := range away {
					physicalMoves = append(physicalMoves, fmt.Sprintf("• move %s physically to the declared failure destination — its intake takes over", hold.Hostname))
				}
			}
			lines = append(lines, fmt.Sprintf("%s attempts exhausted on %s away from the phase's role; the failure is recorded and %s", phase.Name, awayNames(away), ending))
		}
	case parkedRetestFailed:
		for _, hold := range holds {
			lines = append(lines, fmt.Sprintf("%s failed its rerun at %s after the reset at %s following its return at %s; it waits for review instead of another remediation trip",
				hold.Hostname, phase.Name, hold.Verdict.RetestResetAt.UTC().Format(time.RFC3339), hold.Verdict.RetestReturnedAt.UTC().Format(time.RFC3339)))
		}
		if len(away) > 0 {
			lines = append(lines, fmt.Sprintf("%s sits away from the phase's role", awayNames(away)))
		}
	default:
		return "", fmt.Errorf("member %s is parked for unlisted reason %q; refusing a producer bug", holds[0].Hostname, reason)
	}
	return strings.Join(lines, "\n") + "\n" + operatorResolutionMenu(phase, group, strings.Join(holdHostnames(holds), ", "), true, physicalMoves...), nil
}

// awayNames names each member with where it sits
func awayNames(away []memberHold) string {
	names := make([]string, 0, len(away))
	for _, hold := range away {
		names = append(names, fmt.Sprintf("%s (%s)", hold.Hostname, hold.Where))
	}
	return strings.Join(names, ", ")
}

// holdHostnames names the held members, in order
func holdHostnames(holds []memberHold) []string {
	out := make([]string, 0, len(holds))
	for _, hold := range holds {
		out = append(out, hold.Hostname)
	}
	return out
}

// memberHold is one member holding its group: its verdict, and prose for
// hold records and logs
type memberHold struct {
	Hostname string
	Verdict  memberVerdict
	Reason   string
	// Where says where a member sits when it is away from the phase's own role, as a
	// locative phrase for prose; "" means in role
	Where string
}

// describedHoldsBudget bounds the reason prose in bytes, so no group shape
// is baked in
const describedHoldsBudget = 512

// describeHolds renders each hold's own prose reason, for hold records and
// logs — free to carry volatile live-platform detail no one dedupes against
func describeHolds(holds []memberHold) string {
	return describeHoldsBy(holds, func(hold memberHold) string { return hold.Reason })
}

// describeHoldsStable renders each hold by state instead of prose, so a
// live platform-state change can never change a notified condition's hash
func describeHoldsStable(holds []memberHold) string {
	return describeHoldsBy(holds, func(hold memberHold) string { return string(hold.Verdict.State) })
}

func describeHoldsBy(holds []memberHold, detail func(memberHold) string) string {
	var described strings.Builder
	for i, hold := range holds {
		entry := hostnameWithDetail(hold.Hostname, detail(hold))
		separator := ""
		if described.Len() > 0 {
			separator = ", "
		}
		if described.Len()+len(separator)+len(entry) > describedHoldsBudget {
			fmt.Fprintf(&described, "%sand %d more", separator, len(holds)-i)
			break
		}
		described.WriteString(separator)
		described.WriteString(entry)
	}
	return described.String()
}

// operatorResolutionMenu is the one menu every stuck-node raise shares
func operatorResolutionMenu(phase phaseSpec, group string, named string, hasRun bool, extra ...string) string {
	rerun := fmt.Sprintf("• rerun %s manually with the e2e tag", named)
	if hasRun {
		rerun = fmt.Sprintf("• screentest.override_run %s at %s — flips its run to a terminal result, tagged manual_override\n%s",
			named, phase.Name, rerun)
	}
	// rack_name narrows the reset to a rack, so a rack-grouped phase names its
	// rack; a group with no real label falls back to the whole domain
	reset := fmt.Sprintf("• screentest.pipeline_reset_domain hostname=<any of %s> — rerun the whole domain together", named)
	if phase.GroupingUnit == groupingUnitRack && !engineOwnedLabel(group) {
		reset = fmt.Sprintf("• screentest.pipeline_reset_domain hostname=<any of %s> rack_name=%s — rerun the rack together", named, group)
	}
	levers := fmt.Sprintf("%s\n%s (nodes already moved to the graduation target must be moved back by you first; the pipeline never moves nodes out of a graduation target or a failure destination)\n• exclude %s from eligible nodes — group proceeds (approve the threshold override if it thins below minimum)",
		rerun, reset, named)
	if len(extra) > 0 {
		levers = strings.Join(extra, "\n") + "\n" + levers
	}
	return "resolve by one of:\n" + levers
}

// composeParkCondition builds the cannot-compose park for a multi-node group
// whose missing members settled past this phase, or nil when the shape does
// not apply. Every resolution lever is an operator's move, which is why this
// parks under group_needs_review instead of the override raise
func composeParkCondition(phase phaseSpec, group string, owing, past []string) *NotificationCondition {
	if phase.GroupingUnit == groupingUnitNode || len(past) == 0 || len(owing) == 0 {
		return nil
	}
	sorted := slices.Clone(owing)
	slices.Sort(sorted)
	named := strings.Join(sorted, ", ")
	owes := "owes"
	if len(sorted) > 1 {
		owes = "owe"
	}
	// owing members wait on quorum, not on a run of their own: no member
	// here is guaranteed one to override
	reason := fmt.Sprintf(
		"%s held at %s: %s %s %s and some members have already passed beyond this phase — the multi-node test needs the whole %s to run together\n%s",
		group, phase.Name, named, owes, phase.Name, phase.GroupingUnit, operatorResolutionMenu(phase, group, named, false))
	condition := reviewCondition(phase, group, sorted, reason)
	return &condition
}

// settleNotices applies the deciders' word: a raise posts, a keep leaves its
// standing notice alone, and a standing notice no decider spoke for clears
// once its phase was judged or left the spec; a kind only an operator clears
// stands either way
func settleNotices(spec *pipelineSpec, merged, standing []NotificationCondition, judged map[membersKey]*phaseMembers) []NotificationCondition {
	settled := make([]NotificationCondition, 0, len(merged))
	spoken := make(map[string]bool, len(merged))
	for _, condition := range merged {
		if disposition, classified := conditionDispositions[condition.Kind]; classified && !disposition.notified {
			continue
		}
		spoken[condition.key()] = true
		if condition.action != actionKeep {
			settled = append(settled, condition)
		}
	}
	for _, condition := range standing {
		_, read := judged[membersKey{judged: condition.Phase, at: condition.Phase}]
		_, removed := spec.phaseByName(condition.Phase)
		disposition := conditionDispositions[condition.Kind]
		if disposition.notified && !disposition.operatorCleared && !spoken[condition.key()] && (read || removed != nil) {
			settled = append(settled, clearCondition(condition.Kind, condition.Phase, condition.Group))
		}
	}
	return settled
}
