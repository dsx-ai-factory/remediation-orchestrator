// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// overdueParticipant is one node's repair that outlived its wait: the
// hostname and the absolute window it missed, which the reason narrates
// instead; absolute times so a notification reads as a fixed window, not a
// distance that grows stale
type overdueParticipant struct {
	Hostname    string
	WindowStart time.Time
	WindowEnd   time.Time
}

// memberAccounting is the absent members as the gate reads them: holds per
// hostname, plus peers past this phase, and counts of members coming from,
// or parked or stranded at, an earlier phase
type memberAccounting struct {
	participants   map[string]string
	holds          map[string]memberHold
	peersPast      map[string][]string
	upstreamComing map[string]int
	parkedUpstream map[string]int
}

// planParticipantAccounting files every member outside the phase's role by
// its state; a member owing an earlier phase is that phase's to name
func planParticipantAccounting(spec *pipelineSpec, phase phaseSpec, prerequisite *phaseSpec, absent []memberFacts, now time.Time) (memberAccounting, error) {
	out := memberAccounting{
		participants:   map[string]string{},
		holds:          map[string]memberHold{},
		peersPast:      map[string][]string{},
		upstreamComing: map[string]int{},
		parkedUpstream: map[string]int{},
	}
	var owedAgainst pipeline.PhaseType
	if prerequisite != nil {
		owedAgainst = prerequisite.Name
	}
	for _, facts := range absent {
		if facts.Hostname == "" {
			return memberAccounting{}, fmt.Errorf("absent member carries no hostname; refusing a producer bug")
		}
		if facts.Discovered {
			return memberAccounting{}, fmt.Errorf("member %s in the phase's own role reached the absent accounting; refusing a producer bug", facts.Hostname)
		}
		verdict, err := classifyMember(spec, phase, facts, now)
		if err != nil {
			return memberAccounting{}, err
		}
		// an ignored member files nowhere
		if facts.Group == "" && verdict.State != stateIgnored {
			return memberAccounting{}, unlabeled(facts, phase)
		}
		near := owedNear(verdict.Owed, phase.Name, owedAgainst)
		switch verdict.State {
		case stateMovedOn:
			// waiting can never bring it back; the compose park names it
			out.peersPast[facts.Group] = append(out.peersPast[facts.Group], facts.Hostname)
			continue
		case stateIgnored:
			switch verdict.Ignored {
			case ignoredOverdue, ignoredReturnedLate, ignoredExcluded, ignoredVanished, ignoredWrittenOff, ignoredHandedOff:
			default:
				return memberAccounting{}, fmt.Errorf("member %s ignored for unmapped reason %q; refusing a producer bug", facts.Hostname, verdict.Ignored)
			}
			continue
		case stateStranded:
			// the phase it owes names it; every later phase stays silent
			out.parkedUpstream[facts.Group]++
			continue
		case stateComing:
			if !near {
				out.upstreamComing[facts.Group]++
				continue
			}
		case stateParked:
			if !near {
				out.parkedUpstream[facts.Group]++
				continue
			}
		case stateDue, stateHeldByOthers, stateSettled:
			if !near {
				continue
			}
		default:
			return memberAccounting{}, refuseState(facts.Hostname, verdict, "participant accounting")
		}
		out.participants[facts.Hostname] = facts.Group
		out.holds[facts.Hostname] = memberHold{Hostname: facts.Hostname, Verdict: verdict, Reason: absentReason(phase, facts, verdict.Repairing), Where: facts.where()}
	}
	return out, nil
}

// unlabeled refuses a member its group would file under no label
func unlabeled(f memberFacts, phase phaseSpec) error {
	return fmt.Errorf("member %s has no group label at unit %s; refusing to file it under none", f.Hostname, phase.GroupingUnit)
}

// planOverdue files every member overdue at this phase under its group,
// wherever it sits, so a late return keeps the notice its repair raised
func planOverdue(spec *pipelineSpec, phase phaseSpec, members []memberFacts, now time.Time) (map[string][]overdueParticipant, error) {
	out := map[string][]overdueParticipant{}
	for _, facts := range members {
		verdict, err := classifyMember(spec, phase, facts, now)
		if err != nil {
			return nil, err
		}
		if verdict.State != stateIgnored || (verdict.Ignored != ignoredOverdue && verdict.Ignored != ignoredReturnedLate) || !verdict.owedHere(phase) {
			continue
		}
		if facts.Group == "" {
			return nil, unlabeled(facts, phase)
		}
		out[facts.Group] = append(out[facts.Group], overdueParticipant{
			Hostname:    facts.Hostname,
			WindowStart: facts.RepairWindowStart,
			WindowEnd:   facts.RepairWindowStart.Add(verdict.Wait),
		})
	}
	return out, nil
}

// withRepairWindow anchors a participant's repair window from the remediation events
func withRepairWindow(participant runParticipant, events remediationEvents) runParticipant {
	// an entry older than the last run is an earlier trip (or a reused
	// hostname's) and anchors nothing; a slow manual routing must not spend
	// the window before repair actually starts
	fresh := events.EnteredAt.After(participant.LastActiveAt)
	participant.RepairWindowStart = participant.LastActiveAt
	if fresh {
		participant.RepairWindowStart = events.EnteredAt
	}
	if events.exited() {
		participant.ReturnedAt = events.ExitedAt
	}
	participant.OpenRemediationEntry = events.remediating() && fresh
	return participant
}

// absentReason is a hold's log prose, naming where the member sits
func absentReason(phase phaseSpec, f memberFacts, repairing bool) string {
	switch {
	case repairing && f.Participated:
		return fmt.Sprintf("%s participant under repair %s", f.Walk.Phase.Name, f.where())
	case repairing:
		return fmt.Sprintf("owes %s, under repair %s", phase.Name, f.where())
	case f.Located == nil:
		return fmt.Sprintf("owes %s but sits %s", phase.Name, f.where())
	case !f.Participated:
		return fmt.Sprintf("owes %s but is held by role %s", phase.Name, f.Located.name)
	default:
		return fmt.Sprintf("still at %s %s", f.Walk.Phase.Name, f.where())
	}
}

// participantOverdueConditions raises each group's overdue participants
func participantOverdueConditions(phase phaseSpec, overdueByGroup map[string][]overdueParticipant) []NotificationCondition {
	conditions := make([]NotificationCondition, 0, len(overdueByGroup))
	for _, group := range slices.Sorted(maps.Keys(overdueByGroup)) {
		overdue := overdueByGroup[group]
		slices.SortFunc(overdue, func(a, b overdueParticipant) int { return strings.Compare(a.Hostname, b.Hostname) })
		var hostnames, windows []string
		for _, participant := range overdue {
			hostnames = append(hostnames, participant.Hostname)
			windows = append(windows, fmt.Sprintf("%s from %s to %s",
				participant.Hostname,
				participant.WindowStart.UTC().Format(time.RFC3339),
				participant.WindowEnd.UTC().Format(time.RFC3339)))
		}
		// missed windows ride the reason, not Hostnames, so a re-judged
		// window never changes the sent payload hash
		reason := fmt.Sprintf("%s nodes outlived the repair wait (%s); the group proceeds without them",
			phase.Name, strings.Join(windows, ", "))
		conditions = append(conditions, raiseCondition(conditionParticipantOverdue, phase.Name, group, hostnames, reason))
	}
	return conditions
}

// owedNear says owed work lands at this phase or at its prerequisite, the
// band one gate answers for; prerequisite is empty at a first phase
func owedNear(owed, phase, prerequisite pipeline.PhaseType) bool {
	return owed == phase || (prerequisite != "" && owed == prerequisite)
}

// planGroupOwesPhase reports whether any of the hostnames still owes the
// judged phase or its prerequisite a resolution, from one state per member
func planGroupOwesPhase(spec *pipelineSpec, members *phaseMembers, hostnames []string, prerequisite pipeline.PhaseType) (bool, error) {
	for _, hostname := range hostnames {
		verdict, err := members.verdict(spec, hostname)
		if err != nil {
			return false, err
		}
		if !owedNear(verdict.Owed, members.phase.Name, prerequisite) {
			continue
		}
		open, err := verdict.keepsCampaignOpen(hostname)
		if err != nil || open {
			return open, err
		}
	}
	return false, nil
}
