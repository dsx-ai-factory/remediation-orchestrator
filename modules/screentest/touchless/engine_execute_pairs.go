// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Launch composition: lifting due launches out of their groups' batches into one dispatch per launch unit, or per set of them
package touchless

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// launchUnit is one launch-unit label and the due groups dispatching under it
type launchUnit struct {
	label  string
	groups []string
}

type launchAllocation struct {
	// planned keeps each ready group's launch planning, so it runs once a tick
	planned     map[string]plannedGroup
	due         map[string]*dueLaunches
	dispatches  []groupBatch
	waiting     []launchUnit
	partnerless string
	lent        []loan
	// lentMembers is lent's members by hostname
	lentMembers map[string]bool
}

// allocateLaunches lends to earlier waits before this phase records its own,
// so a waiting unit it lends records no wait
func (t *tickRun) allocateLaunches(ctx workflow.Context, selected *SelectResult) error {
	if err := t.enterStage(stageAllocateLaunches); err != nil {
		return err
	}
	allocation := launchAllocation{planned: map[string]plannedGroup{}, due: map[string]*dueLaunches{}, lentMembers: map[string]bool{}}
	var dueGroups []string
	labelOf := map[string]string{}
	for _, group := range selected.Ready {
		planned, err := t.planGroup(ctx, group)
		if err != nil {
			return err
		}
		allocation.planned[group.Group] = planned
		var waiting []NodeRef
		for _, snapshot := range planned.snapshots {
			if planned.verdicts[snapshot.Hostname].State == stateDue {
				waiting = append(waiting, snapshot.NodeRef)
			}
		}
		for _, action := range planned.launches {
			label, err := launchLabel(t.phase, group.Group, action.Nodes)
			if err != nil {
				return err
			}
			allocation.due[group.Group] = &dueLaunches{cohort: action.Nodes, waiting: waiting, launchReasons: action.LaunchReasons}
			labelOf[group.Group] = label
			dueGroups = append(dueGroups, group.Group)
		}
	}
	var err error
	if allocation.dispatches, allocation.waiting, err = planDispatches(t.phase, dueGroups, labelOf, allocation.due, t.tick.pipelineRunID); err != nil {
		return err
	}
	if err = t.lend(&allocation, t.tick.spec.Phases); err != nil {
		return err
	}
	allocation.waiting = trimLentFromWaits(allocation.waiting, allocation.due, allocation.lentMembers)
	if allocation.partnerless, err = t.partnerlessReason(allocation.waiting, allocation.dispatches); err != nil {
		return err
	}
	if allocation.partnerless != "" && len(t.phase.BorrowPassed) > 0 {
		t.tick.partnerWaits[t.phase.Name] = launchUnitLabels(allocation.waiting)
		if err = t.lend(&allocation, []phaseSpec{t.phase}); err != nil {
			return err
		}
	}
	t.allocation = allocation
	return nil
}

func (t *tickRun) lend(allocation *launchAllocation, borrowers []phaseSpec) error {
	var members []judgedMember
	var pinned map[string]bool
	for _, borrower := range borrowers {
		waiting, waits := t.tick.partnerWaits[borrower.Name]
		if !waits {
			continue
		}
		short := borrower.LaunchCombine - len(waiting) - t.resetBackCount(borrower)
		for _, lent := range allocation.lent {
			if lent.borrower == borrower.Name {
				short--
			}
		}
		if short < 1 {
			continue
		}
		if pinned == nil {
			var err error
			if members, pinned, err = t.lenderMembers(); err != nil {
				return err
			}
			maps.Copy(pinned, allocation.lentMembers)
			for _, dispatch := range allocation.dispatches {
				for _, action := range dispatch.actions {
					for _, node := range action.Nodes {
						pinned[node.Hostname] = true
					}
				}
			}
		}
		units, err := lendableUnits(t.phase, borrower, waiting, members, pinned)
		if err != nil {
			return err
		}
		for _, unit := range units[:min(short, len(units))] {
			allocation.lent = append(allocation.lent, unit)
			for _, node := range unit.nodes {
				allocation.lentMembers[node.Hostname] = true
				pinned[node.Hostname] = true
			}
		}
	}
	return nil
}

// resetBackCount reads this phase's members alone: a lent unit has runs, and
// every run participant is a member here wherever it sits
func (t *tickRun) resetBackCount(borrower phaseSpec) int {
	labels := map[string]bool{}
	for _, hostname := range t.members.hostnames() {
		for _, acted := range t.tick.performedOn(hostname) {
			if acted.kind == ActionResetFromPhase && acted.phase == borrower.Name {
				labels[groupOf(t.members.refs[hostname], borrower.LaunchUnit)] = true
			}
		}
	}
	return len(labels)
}

func (t *tickRun) lenderMembers() ([]judgedMember, map[string]bool, error) {
	members := make([]judgedMember, 0, len(t.members.facts))
	pinned := map[string]bool{}
	for _, hostname := range t.members.hostnames() {
		verdict, err := t.members.verdict(t.tick.spec, hostname)
		if err != nil {
			return nil, nil, err
		}
		members = append(members, judgedMember{ref: t.members.refs[hostname], verdict: verdict})
		// a member outside this phase's role has no launchable classification
		// here; resetting one that cannot launch cuts its pass and still leaves
		// the wait without a partner
		if t.classificationByHostname[hostname].Launchability != Launchable {
			pinned[hostname] = true
		}
	}
	return members, pinned, nil
}

// trimLentFromWaits also trims each kept group's plan in due, since a lent
// member waits no more
func trimLentFromWaits(waiting []launchUnit, due map[string]*dueLaunches, lent map[string]bool) []launchUnit {
	kept := make([]launchUnit, 0, len(waiting))
	for _, unit := range waiting {
		var groups []string
		for _, group := range unit.groups {
			plan := due[group]
			left := slices.DeleteFunc(slices.Clone(plan.waiting), func(node NodeRef) bool { return lent[node.Hostname] })
			// a group lent whole waits no more, so it records no wait and raises no notice
			if len(left) == 0 && len(plan.waiting) > 0 {
				continue
			}
			plan.waiting = left
			groups = append(groups, group)
		}
		if len(groups) > 0 {
			kept = append(kept, launchUnit{label: unit.label, groups: groups})
		}
	}
	return kept
}

// composeLaunches turns the allocation into batches; a dispatch is one batch so it fails whole
func (t *tickRun) composeLaunches() error {
	if err := t.enterStage(stageComposeLaunches); err != nil {
		return err
	}
	allocation := t.allocation
	if err := t.planLends(); err != nil {
		return err
	}
	var notices []NotificationCondition
	for _, waiter := range allocation.waiting {
		// the wait rides each waiting group's own batch, not another group's fate
		reason := fmt.Sprintf("%s launches groups %d at a time and %s has too few partner groups ready; waiting for them", t.phase.Name, t.phase.LaunchCombine, waiter.label)
		for _, group := range waiter.groups {
			index := t.group(group).batchIndex
			waiting := allocation.due[group].waiting
			t.batches[index].actions = append(t.batches[index].actions, waitRecords(t.phase, waiting, pipeline.ReasonCodeNone, reason)...)
			if allocation.partnerless != "" {
				hostnames := slices.Sorted(slices.Values(hostnamesOf(waiting)))
				notices = append(notices, raiseCondition(conditionNoLaunchPartner, t.phase.Name, group, hostnames, allocation.partnerless))
			}
		}
	}
	t.conditions = append(t.conditions, notices...)
	t.batches = append(t.batches, allocation.dispatches...)
	return nil
}

func launchUnitLabels(units []launchUnit) []string {
	labels := make([]string, 0, len(units))
	for _, unit := range units {
		labels = append(labels, unit.label)
	}
	return labels
}

// planLends gives each lent unit its own batch, so its failure stays its own
func (t *tickRun) planLends() error {
	for i, unit := range t.allocation.lent {
		batch, err := newGroupBatch(unit.label, []PlannedAction{newResetFromPhaseAction(unit.borrower, unit.label, unit.nodes)}, []string{unit.label})
		if err != nil {
			return err
		}
		t.allocation.lent[i].batch = len(t.batches)
		t.batches = append(t.batches, batch)
	}
	return nil
}

// raiseLends raises from the plan on a dry tick, which performs nothing
func (t *tickRun) raiseLends() error {
	for _, lent := range t.allocation.lent {
		if !t.tick.dryRun && (lent.batch >= len(t.outcome.Executions) || t.outcome.Executions[lent.batch].Failed != nil ||
			!slices.ContainsFunc(t.outcome.Executions[lent.batch].Performed, func(a PlannedAction) bool { return a.Kind == ActionResetFromPhase })) {
			continue
		}
		borrower, err := t.tick.spec.phaseByName(lent.borrower)
		if err != nil {
			return err
		}
		t.conditions = append(t.conditions, raiseCondition(conditionLaunchPartnerPulledBack, lent.borrower, lent.label,
			hostnamesOf(lent.nodes), lendReason(borrower, t.tick.partnerWaits[lent.borrower], lent)))
	}
	return nil
}

// partnerlessReason is the no_launch_partner reason when units wait and no
// partner is on its way, else empty. A formed set means the waiter is the
// rotation's leftover, which pairs on a later round by itself
func (t *tickRun) partnerlessReason(waiting []launchUnit, batches []groupBatch) (string, error) {
	if len(waiting) == 0 || len(batches) > 0 || !t.tick.noLaunchPartnerChange {
		return "", nil
	}
	labels := launchUnitLabels(waiting)
	partners, err := t.unitMembers(nil, t.members)
	if err != nil {
		return "", err
	}
	// a unit that never ran here is not this phase's member, so its partners
	// may still be working through the phases before this one, judged there
	// earlier this tick
	for _, earlier := range t.tick.spec.Phases {
		if !t.tick.spec.phaseAdvancesTo(earlier.Name, t.phase.Name) {
			continue
		}
		members, judged := t.tick.memo.membersByPhase[membersKey{judged: earlier.Name, at: earlier.Name}]
		if !judged {
			// an unjudged earlier phase could hold the partner, and a false
			// notice asks an operator to pull a passed unit back
			return "", nil
		}
		if partners, err = t.unitMembers(partners, members); err != nil {
			return "", err
		}
	}
	expected, err := partnerExpected(labels, partners)
	if err != nil || expected {
		return "", err
	}
	return noLaunchPartnerReason(t.phase, labels), nil
}

// unitMembers appends a phase's members to into, each in the state its own
// phase gave it and labelled at this phase's launch unit, the label
// launchLabel derives
func (t *tickRun) unitMembers(into []unitMember, members *phaseMembers) ([]unitMember, error) {
	for _, hostname := range members.hostnames() {
		verdict, err := members.verdict(t.tick.spec, hostname)
		if err != nil {
			return nil, err
		}
		into = append(into, unitMember{
			hostname: hostname,
			label:    groupOf(members.refs[hostname], t.phase.LaunchUnit),
			verdict:  verdict,
		})
	}
	return into, nil
}

// launchLabel names the launch unit a due group dispatches under
func launchLabel(phase phaseSpec, group string, cohort []NodeRef) (string, error) {
	if phase.LaunchUnit == phase.GroupingUnit {
		return group, nil
	}
	label := ""
	for i, node := range cohort {
		nodeLabel := groupOf(node, phase.LaunchUnit)
		// the load keeps a launch unit at least as coarse as the group
		if i > 0 && nodeLabel != label {
			return "", fmt.Errorf("phase %s group %s spans launch units %q and %q; refusing a producer bug", phase.Name, group, label, nodeLabel)
		}
		label = nodeLabel
	}
	if label == "" {
		return "", fmt.Errorf("phase %s group %s has no %s label to launch under; the cluster's naming gives the unit nothing", phase.Name, group, phase.LaunchUnit)
	}
	return label, nil
}

// planDispatches turns due groups into dispatches by launch-unit label: a
// label dispatches its groups together, or in combine mode labels join
// round-robin in sets and a label without a full set waits. Labels are opaque here, so any
// unit composes the same way. Pure — no workflow.Context, no capability calls
func planDispatches(phase phaseSpec, dueGroups []string, labelOf map[string]string, due map[string]*dueLaunches, round int64) (batches []groupBatch, waiting []launchUnit, err error) {
	groupsByLabel := map[string][]string{}
	for _, group := range dueGroups {
		label := labelOf[group]
		if label == "" {
			return nil, nil, fmt.Errorf("phase %s due group %s has no launch label; refusing a producer bug", phase.Name, group)
		}
		groupsByLabel[label] = append(groupsByLabel[label], group)
	}
	labels := slices.Sorted(maps.Keys(groupsByLabel))
	for _, label := range labels {
		slices.Sort(groupsByLabel[label])
	}
	stagger := int(phase.Stagger / time.Second)
	switch {
	case phase.LaunchCombine == 1:
		for _, label := range labels {
			batch, batchErr := planDispatch(phase, []string{label}, groupsByLabel[label], due, stagger)
			if batchErr != nil {
				return nil, nil, batchErr
			}
			batches = append(batches, batch)
		}
	case phase.LaunchCombine > 1:
		sets, unset, setErr := planLaunchSets(labels, phase.LaunchCombine, round)
		if setErr != nil {
			return nil, nil, setErr
		}
		for _, label := range unset {
			waiting = append(waiting, launchUnit{label: label, groups: groupsByLabel[label]})
		}
		for _, set := range sets {
			var groups []string
			for _, label := range set {
				groups = append(groups, groupsByLabel[label]...)
			}
			batch, batchErr := planDispatch(phase, set, groups, due, stagger)
			if batchErr != nil {
				return nil, nil, batchErr
			}
			batches = append(batches, batch)
		}
	default:
		return nil, nil, fmt.Errorf("phase %s launch combine %d has no composition rule; refusing to dispatch over it", phase.Name, phase.LaunchCombine)
	}
	return batches, waiting, nil
}

// planDispatch decides one dispatch of the phase's test over the due groups
// of its launch units: every due group owes the test, so the dispatch runs
// over all of them, and the launch reasons merge from the groups' disjoint
// maps. Pure — no workflow.Context, no capability calls
func planDispatch(phase phaseSpec, labels, groups []string, due map[string]*dueLaunches, stagger int) (groupBatch, error) {
	// the dispatch launches whole and fails whole — one batch, one flat
	// node list (the platform re-derives groups from hostnames)
	label := strings.Join(labels, engineLabelMarker)
	// a run carries at most MaxTagsPerRun tags, which one rack tag per
	// combined launch unit would overflow; the dispatch label names the racks
	tagUnit := phase.LaunchUnit
	if phase.LaunchCombine > 1 {
		tagUnit = groupingUnitDomain
	}
	var cohort []NodeRef
	reasons := map[string]string{}
	for _, group := range groups {
		plan := due[group]
		cohort = append(cohort, plan.cohort...)
		maps.Copy(reasons, plan.launchReasons)
	}
	floor, err := launchFloor(phase.LaunchMode, len(cohort))
	if err != nil {
		return groupBatch{}, err
	}
	test := phase.Suite
	launch := newLaunchAction(phase.Name, tagUnit, cohort,
		test.ScriptName, test.WorkflowName, label, floor, stagger, reasons, test.Tags, test.Invocations)
	launch.FrameworkConfig = slices.Clone(test.FrameworkConfig)
	launch.FrameworkName = test.FrameworkName
	return newGroupBatch(label, []PlannedAction{launch}, groups)
}
