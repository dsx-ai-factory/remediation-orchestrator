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

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// launchUnit is one launch-unit label and the due groups dispatching under it
type launchUnit struct {
	label  string
	groups []string
}

// composeLaunches: only groups with due work dispatch, and a dispatch is one batch so it fails whole
func (t *tickRun) composeLaunches() error {
	if err := t.enterStage(stageComposeLaunches); err != nil {
		return err
	}
	labelOf := make(map[string]string, len(t.dueGroups))
	due := make(map[string]*dueLaunches, len(t.dueGroups))
	for _, group := range t.dueGroups {
		due[group] = t.group(group).due
		label, err := launchLabel(t.phase, group, due[group].cohort)
		if err != nil {
			return err
		}
		labelOf[group] = label
	}
	batches, waiting, err := planDispatches(t.phase, t.dueGroups, labelOf, due, t.tick.pipelineRunID)
	if err != nil {
		return err
	}
	partnerless, err := t.partnerlessReason(waiting, batches)
	if err != nil {
		return err
	}
	pulled, err := t.planPullBack(waiting, partnerless)
	if err != nil {
		return err
	}
	for _, waiter := range waiting {
		// the wait rides each waiting group's own batch, not another group's fate
		reason := fmt.Sprintf("%s launches groups %d at a time and %s has too few partner groups ready; waiting for them", t.phase.Name, t.phase.LaunchCombine, waiter.label)
		for _, group := range waiter.groups {
			index := t.group(group).batchIndex
			t.batches[index].actions = append(t.batches[index].actions, waitRecords(t.phase, due[group].waiting, pipeline.ReasonCodeNone, reason)...)
			if partnerless != "" {
				hostnames := slices.Sorted(slices.Values(hostnamesOf(due[group].waiting)))
				notice := raiseCondition(conditionNoLaunchPartner, t.phase.Name, group, hostnames, partnerless)
				if pulled {
					// held back: it rises only if the pull-back's reset fails
					t.pullBack.partnerless = append(t.pullBack.partnerless, notice)
					continue
				}
				t.conditions = append(t.conditions, notice)
			}
		}
	}
	t.batches = append(t.batches, batches...)
	return nil
}

// pullBackPlan is the tick's planned pull-back: each reset's batch and the
// notice it raises once performed, and the no_launch_partner raises it holds
// back until then
type pullBackPlan struct {
	batches     []int
	notices     []NotificationCondition
	partnerless []NotificationCondition
}

// planPullBack plans the reset of later units back to this phase where the
// partner notice would rise, each reset its own batch so its failure stays
// its own; it reports whether any was planned
func (t *tickRun) planPullBack(waiting []launchUnit, partnerless string) (bool, error) {
	if partnerless == "" || len(t.phase.BorrowPassed) == 0 {
		return false, nil
	}
	labels := make([]string, 0, len(waiting))
	for _, waiter := range waiting {
		labels = append(labels, waiter.label)
	}
	var chain []phaseSpec
	for phase, err := range t.tick.spec.passChainFrom(t.phase.Name) {
		if err != nil {
			return false, err
		}
		chain = append(chain, phase)
	}
	members, err := t.donorMembers()
	if err != nil {
		return false, err
	}
	units, err := pullBackUnits(t.phase, chain, labels, members)
	if err != nil || len(units) == 0 {
		return false, err
	}
	for _, unit := range units {
		batch, batchErr := newGroupBatch(unit.label, []PlannedAction{newResetFromPhaseAction(t.phase.Name, unit.label, unit.nodes)}, []string{unit.label})
		if batchErr != nil {
			return false, batchErr
		}
		t.pullBack.batches = append(t.pullBack.batches, len(t.batches))
		t.batches = append(t.batches, batch)
		t.pullBack.notices = append(t.pullBack.notices, raiseCondition(conditionLaunchPartnerPulledBack, t.phase.Name, unit.label,
			hostnamesOf(unit.nodes), pulledBackReason(t.phase, labels, unit)))
	}
	return true, nil
}

// donorMembers is this phase's members labelled at its launch unit, each in
// its state at the phase its walk owes: a member the walk carried past this
// phase is judged where it is due, any other by this phase
func (t *tickRun) donorMembers() ([]unitMember, error) {
	members := make([]unitMember, 0, len(t.members.facts))
	for _, hostname := range t.members.hostnames() {
		judge := t.members.verdict
		if t.members.facts[hostname].Walk.pastPhase(t.tick.spec, t.phase.Name) {
			judge = t.members.owedVerdict
		}
		verdict, err := judge(t.tick.spec, hostname)
		if err != nil {
			return nil, err
		}
		ref := t.members.refs[hostname]
		members = append(members, unitMember{hostname: hostname, label: groupOf(ref, t.phase.LaunchUnit), verdict: verdict, ref: ref})
	}
	return members, nil
}

// raisePullBack raises each planned pull-back's notice once its reset
// performed, or from the plan on a dry tick, which performs nothing; any
// reset that failed raises the held-back no_launch_partner, so a failed
// pull-back is never silent
func (t *tickRun) raisePullBack() {
	failed := false
	for i, index := range t.pullBack.batches {
		if t.tick.dryRun || (index < len(t.outcome.Executions) && t.outcome.Executions[index].Failed == nil &&
			slices.ContainsFunc(t.outcome.Executions[index].Performed, func(a PlannedAction) bool { return a.Kind == ActionResetFromPhase })) {
			t.conditions = append(t.conditions, t.pullBack.notices[i])
			continue
		}
		failed = true
	}
	if failed {
		t.conditions = append(t.conditions, t.pullBack.partnerless...)
	}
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
	launch.FrameworkName = test.FrameworkName
	return newGroupBatch(label, []PlannedAction{launch}, groups)
}
