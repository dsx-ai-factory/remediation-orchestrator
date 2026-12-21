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

// launchAllocation is who launches with whom and who is lent this tick.
// It is data only: settlement reads the pick, and composeLaunches writes it
type launchAllocation struct {
	// planned is each ready group's launch planning, so it runs once a tick
	planned map[string]plannedGroup
	due     map[string]*dueLaunches
	// dispatches are the formed sets' launch batches
	dispatches  []groupBatch
	waiting     []launchUnit
	partnerless string
	lent        []lentUnit
	// picked names every member the lent units take
	picked map[string]bool
}

// lentUnit is one unit a phase resets back to the borrowing phase whose wait
// it fills
type lentUnit struct {
	pulledUnit
	borrower phaseSpec
}

// allocateLaunches plans the ready groups' launches, pairs them, and lends
// units to the tick's partner waits before any member settles: earlier waits
// first, this phase's own wait last
func (t *tickRun) allocateLaunches(ctx workflow.Context, selected *SelectResult) error {
	if err := t.enterStage(stageAllocateLaunches); err != nil {
		return err
	}
	allocation := launchAllocation{planned: map[string]plannedGroup{}, due: map[string]*dueLaunches{}, picked: map[string]bool{}}
	var dueGroups []string
	labelOf := map[string]string{}
	for _, group := range selected.Ready {
		planned, err := t.planGroup(ctx, group)
		if err != nil {
			return err
		}
		allocation.planned[group.Group] = planned
		// the group's one launch, if any, lifts out for composition
		for _, action := range planned.launches {
			// a wait names the cohort's due members only
			var waiting []NodeRef
			for _, snapshot := range planned.snapshots {
				if planned.verdicts[snapshot.Hostname].State == stateDue {
					waiting = append(waiting, snapshot.NodeRef)
				}
			}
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
	allocation.waiting = withoutLent(allocation.waiting, allocation.due, allocation.picked)
	if allocation.partnerless, err = t.partnerlessReason(allocation.waiting, allocation.dispatches); err != nil {
		return err
	}
	if allocation.partnerless != "" && len(t.phase.BorrowPassed) > 0 {
		t.tick.memo.partnerWaits[t.phase.Name] = launchUnitLabels(allocation.waiting)
		if err = t.lend(&allocation, []phaseSpec{t.phase}); err != nil {
			return err
		}
	}
	t.allocation = allocation
	return nil
}

// lend plans, borrower by borrower in the given order, this phase's lendable
// units to each partner wait until its set would seat or the phase has none
// left; a phase with no wait recorded borrows nothing
func (t *tickRun) lend(allocation *launchAllocation, borrowers []phaseSpec) error {
	var members []unitMember
	read := false
	for _, borrower := range borrowers {
		waiting, waits := t.tick.memo.partnerWaits[borrower.Name]
		if !waits {
			continue
		}
		short := borrower.LaunchCombine - len(waiting) - t.resetBackUnits(borrower)
		for _, lent := range allocation.lent {
			if lent.borrower.Name == borrower.Name {
				short--
			}
		}
		if short < 1 {
			continue
		}
		if !read {
			var err error
			if members, err = t.lenderMembers(); err != nil {
				return err
			}
			read = true
		}
		taken := maps.Clone(allocation.picked)
		for _, dispatch := range allocation.dispatches {
			for _, action := range dispatch.actions {
				for _, node := range action.Nodes {
					taken[node.Hostname] = true
				}
			}
		}
		units, err := lendableUnits(t.phase, borrower, waiting, members, taken)
		if err != nil {
			return err
		}
		for _, unit := range units[:min(short, len(units))] {
			allocation.lent = append(allocation.lent, lentUnit{pulledUnit: unit, borrower: borrower})
			for _, node := range unit.nodes {
				allocation.picked[node.Hostname] = true
			}
		}
	}
	return nil
}

// resetBackUnits counts the units a performed reset sent back to the borrower
// this tick, each labelled at its launch unit; a lent unit has runs, and every
// run participant is a member here wherever it sits
func (t *tickRun) resetBackUnits(borrower phaseSpec) int {
	labels := map[string]bool{}
	for _, hostname := range t.members.hostnames() {
		for _, acted := range t.tick.actedOn(hostname) {
			if acted.kind == ActionResetFromPhase && acted.phase == borrower.Name {
				labels[groupOf(t.members.refs[hostname], borrower.LaunchUnit)] = true
			}
		}
	}
	return len(labels)
}

// lenderMembers is this phase's members in its own verdicts; whether a member
// is its own, and whether it can launch, come from this phase's discovery
func (t *tickRun) lenderMembers() ([]unitMember, error) {
	members := make([]unitMember, 0, len(t.members.facts))
	for _, hostname := range t.members.hostnames() {
		verdict, err := t.members.verdict(t.tick.spec, hostname)
		if err != nil {
			return nil, err
		}
		classification, own := t.classificationByHostname[hostname]
		members = append(members, unitMember{
			hostname: hostname, verdict: verdict, ref: t.members.refs[hostname],
			own: own, cannotLaunch: classification.Launchability != Launchable,
		})
	}
	return members, nil
}

// withoutLent takes the members lent this tick out of the wait: a unit lent
// whole waits no more, so it records no wait and raises no notice
func withoutLent(waiting []launchUnit, due map[string]*dueLaunches, picked map[string]bool) []launchUnit {
	if len(picked) == 0 {
		return waiting
	}
	kept := make([]launchUnit, 0, len(waiting))
	for _, unit := range waiting {
		var groups []string
		for _, group := range unit.groups {
			plan := due[group]
			left := slices.DeleteFunc(slices.Clone(plan.waiting), func(node NodeRef) bool { return picked[node.Hostname] })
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

// composeLaunches: only groups with due work dispatch, and a dispatch is one batch so it fails whole
func (t *tickRun) composeLaunches() error {
	if err := t.enterStage(stageComposeLaunches); err != nil {
		return err
	}
	allocation := t.allocation
	if err := t.planPullBack(allocation.lent); err != nil {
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

// plannedLend is one planned reset's batch and the notice it raises once
// performed
type plannedLend struct {
	batch  int
	notice NotificationCondition
}

func launchUnitLabels(units []launchUnit) []string {
	labels := make([]string, 0, len(units))
	for _, unit := range units {
		labels = append(labels, unit.label)
	}
	return labels
}

// planPullBack plans the lent units' resets, each its own batch so its
// failure stays its own
func (t *tickRun) planPullBack(units []lentUnit) error {
	for _, unit := range units {
		batch, batchErr := newGroupBatch(unit.label, []PlannedAction{newResetFromPhaseAction(unit.borrower.Name, unit.label, unit.nodes)}, []string{unit.label})
		if batchErr != nil {
			return batchErr
		}
		t.pullBack = append(t.pullBack, plannedLend{
			batch: len(t.batches),
			notice: raiseCondition(conditionLaunchPartnerPulledBack, unit.borrower.Name, unit.label,
				hostnamesOf(unit.nodes), pulledBackReason(unit.borrower, t.tick.memo.partnerWaits[unit.borrower.Name], unit.pulledUnit)),
		})
		t.batches = append(t.batches, batch)
	}
	return nil
}

// raisePullBack raises each lend's notice once its reset performed, or from
// the plan on a dry tick, which performs nothing; a failed reset raises
// nothing and fills nothing, so a later phase may still lend
func (t *tickRun) raisePullBack() {
	for _, lent := range t.pullBack {
		if t.tick.dryRun || (lent.batch < len(t.outcome.Executions) && t.outcome.Executions[lent.batch].Failed == nil &&
			slices.ContainsFunc(t.outcome.Executions[lent.batch].Performed, func(a PlannedAction) bool { return a.Kind == ActionResetFromPhase })) {
			t.conditions = append(t.conditions, lent.notice)
		}
	}
}

// dropFilledPartnerWaits leaves a borrowing phase's no_launch_partner raises
// out of the send once the tick's pulled-back raises seat its set: the phase
// raised in its own turn, before the phases after it lent
func dropFilledPartnerWaits(flat []NotificationCondition, spec *pipelineSpec, waits map[pipeline.PhaseType][]string) []NotificationCondition {
	pulled := map[pipeline.PhaseType]map[string]bool{}
	for _, condition := range flat {
		if condition.Kind == conditionLaunchPartnerPulledBack && !condition.Clearing() {
			if pulled[condition.Phase] == nil {
				pulled[condition.Phase] = map[string]bool{}
			}
			pulled[condition.Phase][condition.Group] = true
		}
	}
	filled := map[pipeline.PhaseType]bool{}
	for _, phase := range spec.Phases {
		if waiting, recorded := waits[phase.Name]; recorded && len(pulled[phase.Name]) >= phase.LaunchCombine-len(waiting) {
			filled[phase.Name] = true
		}
	}
	return slices.DeleteFunc(flat, func(condition NotificationCondition) bool {
		return condition.Kind == conditionNoLaunchPartner && !condition.Clearing() && filled[condition.Phase]
	})
}

// partnerlessReason is the no_launch_partner reason when units wait and no
// partner is on its way, else empty. A formed set means the waiter is the
// rotation's leftover, which pairs on a later round by itself
func (t *tickRun) partnerlessReason(waiting []launchUnit, batches []groupBatch) (string, error) {
	if len(waiting) == 0 || len(batches) > 0 || !t.tick.noLaunchPartnerChange {
		return "", nil
	}
	labels := make([]string, 0, len(waiting))
	for _, waiter := range waiting {
		labels = append(labels, waiter.label)
	}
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
	launch.DispatchFramework = test.DispatchFramework
	return newGroupBatch(label, []PlannedAction{launch}, groups)
}
