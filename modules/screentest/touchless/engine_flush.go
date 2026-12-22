// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The tick's one send owner: condition netting and delivery — raise/clear
// pairing has a single owner, so nothing else talks to the notifier
package touchless

import (
	"errors"
	"fmt"
	"slices"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// flushNotifications is the tick's one send, so raise/clear pairing has a
// single owner. Failed sends continue and return in the result's errors —
// whether a tick stalls on lost messages is the script's call, not this owner's
func (m *Module) flushNotifications(ctx workflow.Context, tick *TickContext, sets []*ConditionSet) (*FlushResult, error) {
	if tick == nil {
		return nil, fmt.Errorf("notification flush is missing its tick context; refusing a producer bug")
	}
	// a dry tick legitimately carries run id 0, so it sends nothing rather
	// than tripping the same refusal a live tick would earn; it still
	// settles the notices to print what a live tick would send
	if tick.dryRun {
		result := &FlushResult{Memo: memoCounts(tick)}
		settled, settleErr := settleTickNotices(tick, sets)
		printFooter(ctx, tick, result, settled, settleErr)
		if settleErr != nil {
			return nil, settleErr
		}
		return result, nil
	}
	if tick.pipelineRunID < 1 {
		return nil, fmt.Errorf("notification flush got pipeline run id %d; refusing a producer bug", tick.pipelineRunID)
	}
	settled, err := settleTickNotices(tick, sets)
	if err != nil {
		return nil, err
	}
	result := &FlushResult{Memo: memoCounts(tick)}
	// stamp every condition before the one send, so a bad phase refuses the
	// flush with nothing sent
	for i, condition := range settled {
		phase, phaseErr := tick.spec.phaseByName(condition.Phase)
		if phaseErr != nil && !condition.Clearing() {
			return nil, phaseErr
		}
		// only a real domain associates with the domains summary, and a clear must
		// carry the domain its raise did: a domain-grouped phase's label, never a
		// rack, a hostname or an engine-minted one
		settled[i].groupIsDomain = phase.GroupingUnit == groupingUnitDomain && condition.Group != "" && !engineOwnedLabel(condition.Group)
	}
	failed := map[string]error{}
	if len(settled) > 0 {
		if err := tick.deps.Notifier.Send(ctx, tick.scope, tick.pipelineRunID, settled); err != nil {
			var failures *SendFailures
			if errors.As(err, &failures) {
				for _, failure := range failures.Failed {
					failed[failure.Key] = failure.Err
				}
			} else {
				for _, condition := range settled {
					failed[condition.key()] = err
				}
			}
		}
	}
	sent := make([]NotificationCondition, 0, len(settled))
	for _, condition := range settled {
		key := condition.key()
		if sendErr, ok := failed[key]; ok {
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", key, sendErr))
			// mirrors the touchless_launches_refused pattern: errors are tick
			// data a script may tolerate, the counter is what a dashboard watches
			if metricErr := tick.deps.Metrics.Increment(ctx, "touchless_notification_sends_failed",
				map[string]string{"phase": string(condition.Phase)}); metricErr != nil {
				result.Errors = append(result.Errors, metricErr.Error())
			}
			continue
		}
		sent = append(sent, condition)
		if condition.Clearing() {
			result.Cleared = append(result.Cleared, key)
			continue
		}
		result.Raised = append(result.Raised, key)
	}
	printFooter(ctx, tick, result, sent, nil)
	return result, nil
}

// settleTickNotices is the one netting behind the send and the dry run's
// preview, so the preview shows exactly what a live flush would send
func settleTickNotices(tick *TickContext, sets []*ConditionSet) ([]NotificationCondition, error) {
	var flat []NotificationCondition
	for _, set := range sets {
		if set == nil {
			return nil, fmt.Errorf("notification flush got a nil condition set; refusing a producer bug")
		}
		flat = append(flat, set.Conditions...)
	}
	for _, condition := range flat {
		if condition.Kind == "" {
			return nil, fmt.Errorf("notification condition for phase %s carries no kind; refusing a producer bug", condition.Phase)
		}
		// a raise's whole point is naming who is affected
		if !condition.Clearing() && len(condition.Hostnames) == 0 {
			return nil, fmt.Errorf("condition %s for group %s raises naming no hostnames; refusing a producer bug", condition.Kind, condition.Group)
		}
	}
	flat = dropFilledPartnerWaits(flat, tick.spec, tick.partnerWaits)
	flat = keepMovesBlocked(flat, tick.memo.standing)
	return settleNotices(tick.spec, mergeConditionsByKey(flat), tick.memo.standing, tick.memo.membersByPhase), nil
}

// dropFilledPartnerWaits nets at the flush because a borrowing phase raises
// its wait before the phases after it lend
func dropFilledPartnerWaits(flat []NotificationCondition, spec *pipelineSpec, waits map[pipeline.PhaseType][]string) []NotificationCondition {
	lent := map[pipeline.PhaseType]map[string]bool{}
	for _, condition := range flat {
		if condition.Kind == conditionLaunchPartnerPulledBack && !condition.Clearing() {
			if lent[condition.Phase] == nil {
				lent[condition.Phase] = map[string]bool{}
			}
			lent[condition.Phase][condition.Group] = true
		}
	}
	filled := map[pipeline.PhaseType]bool{}
	for _, phase := range spec.Phases {
		if waiting, recorded := waits[phase.Name]; recorded && len(lent[phase.Name]) >= phase.LaunchCombine-len(waiting) {
			filled[phase.Name] = true
		}
	}
	return slices.DeleteFunc(flat, func(condition NotificationCondition) bool {
		return condition.Kind == conditionNoLaunchPartner && !condition.Clearing() && filled[condition.Phase]
	})
}

// printFooter prints the tick's last batch; a failed print, like the
// header's, lands in the flush result's errors and nowhere else
func printFooter(ctx workflow.Context, tick *TickContext, result *FlushResult, settled []NotificationCondition, settleErr error) {
	result.Errors = append(result.Errors, tick.log.failed...)
	if err := printTick(ctx, tick, footerLines(tick, settled, settleErr, result.Errors)); err != nil {
		result.Errors = append(result.Errors, fmt.Sprintf("print tick footer: %v", err))
	}
}

// mergeConditionsByKey reduces the tick's raises and keeps to one per key,
// unioning their deduplicated hostnames and reasons, so a repeated reason
// never doubles the sent payload hash. A clear says only that its producer
// raises nothing, so it merges into nothing
func mergeConditionsByKey(flat []NotificationCondition) []NotificationCondition {
	order := make([]string, 0, len(flat))
	acc := make(map[string]*NotificationCondition, len(flat))
	hostSeen := make(map[string]map[string]bool, len(flat))
	reasonSeen := make(map[string]map[string]bool, len(flat))
	for _, condition := range flat {
		key := condition.key()
		current := acc[key]
		if condition.action == actionClear {
			continue
		}
		if current == nil {
			order = append(order, key)
			started := condition
			started.Hostnames = nil
			started.Reason = ""
			acc[key] = &started
			current = acc[key]
			hostSeen[key] = map[string]bool{}
			reasonSeen[key] = map[string]bool{}
		}
		for _, hostname := range condition.Hostnames {
			if !hostSeen[key][hostname] {
				hostSeen[key][hostname] = true
				current.Hostnames = append(current.Hostnames, hostname)
			}
		}
		if condition.Reason != "" && !reasonSeen[key][condition.Reason] {
			reasonSeen[key][condition.Reason] = true
			if current.Reason == "" {
				current.Reason = condition.Reason
			} else {
				current.Reason += "; " + condition.Reason
			}
		}
	}
	merged := make([]NotificationCondition, 0, len(order))
	for _, key := range order {
		final := *acc[key]
		slices.Sort(final.Hostnames)
		merged = append(merged, final)
	}
	return merged
}
