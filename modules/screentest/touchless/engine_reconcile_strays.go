// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The stray reconciliation: nominating misplaced occupants, folding the
// prerequisite deferral, and planning what each one earns
package touchless

import (
	"fmt"

	"go.temporal.io/sdk/workflow"
)

type strayReconciliation struct {
	actions    []PlannedAction
	conditions []NotificationCondition
	moved      []string
	held       []string
}

// nominateStrays reads the record of each misplaced node the walk owes this
// phase, unless its prerequisite group still owes runs
func (m *Module) nominateStrays(ctx workflow.Context, tick *TickContext, phase phaseSpec, discovered *DiscoverResult, census *occupantCensus, marked map[string]string) ([]strayFacts, error) {
	members, err := m.members(ctx, tick, phase, discovered)
	if err != nil {
		return nil, err
	}
	strays := make([]strayFacts, 0)
	for _, hostname := range census.misplaced() {
		// a marked node is the marker pass's to decide
		if _, isMarked := marked[hostname]; isMarked {
			continue
		}
		f, member := members.facts[hostname]
		if !member {
			continue
		}
		verdict, err := members.verdict(tick.spec, hostname)
		if err != nil {
			return nil, err
		}
		// a node evidence advanced past this phase is never dragged back by a
		// lagging record — the projection catches up instead
		if !verdict.owedHere(phase) || verdict.State == stateMovedOn {
			continue
		}
		deferred, deferErr := m.strayPassDeferred(ctx, tick, phase, hostname, census)
		if deferErr != nil {
			return nil, deferErr
		}
		if deferred {
			continue
		}
		strays = append(strays, strayFacts{NodeRef: members.refs[hostname], Member: f, Verdict: verdict})
	}
	return strays, nil
}

// reconcileStrays plans what this phase may do about every nominated stray
func (m *Module) reconcileStrays(ctx workflow.Context, tick *TickContext, phase phaseSpec, discovered *DiscoverResult, census *occupantCensus, marked map[string]string) (*strayReconciliation, error) {
	strays, err := m.nominateStrays(ctx, tick, phase, discovered, census, marked)
	if err != nil {
		return nil, err
	}
	out := &strayReconciliation{}
	for i := range strays {
		strayActions, strayConditions, verdict, strayErr := planStrayActions(phase, strays[i])
		if strayErr != nil {
			return nil, strayErr
		}
		out.actions = append(out.actions, strayActions...)
		out.conditions = append(out.conditions, strayConditions...)
		switch verdict {
		case strayMoved:
			out.moved = append(out.moved, strays[i].Hostname)
		case strayHeld:
			out.held = append(out.held, strays[i].Hostname)
		case strayLeft:
			// deliberately untouched this tick; nothing to report
		default:
			return nil, fmt.Errorf("stray %s got unmapped verdict %q; refusing to reconcile over it", strays[i].Hostname, verdict)
		}
	}
	return out, nil
}

// strayPassDeferred reports whether a stray owes this phase only because its
// group-scoped prerequisite still owes runs; moving it here would front-run
// the prerequisite's own tick, which moves the node once its group settles
func (m *Module) strayPassDeferred(ctx workflow.Context, tick *TickContext, phase phaseSpec, hostname string, census *occupantCensus) (bool, error) {
	prerequisite, err := tick.spec.prerequisiteOf(phase)
	if err != nil {
		return false, err
	}
	if prerequisite == nil || prerequisite.GroupingUnit == groupingUnitNode || census.roleByHostname[hostname] != prerequisite.Role {
		return false, nil
	}
	members, err := m.prerequisiteMembers(ctx, tick, phase, *prerequisite, census)
	if err != nil {
		return false, err
	}
	group := members.facts[hostname].Group
	if group == "" {
		return false, fmt.Errorf("stray %s has no group label at unit %s; refusing to judge its group's %s as settled", hostname, prerequisite.GroupingUnit, prerequisite.Name)
	}
	return planGroupOwesPhase(tick.spec, members, members.inGroup(group), prerequisite.PrerequisitePhase)
}
