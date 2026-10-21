// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

// OverdueProviderNode is one node whose most recent open ASSIGNED_TO_PROVIDER
// event is older than the configured threshold. AssignedAt is when the node
// was handed off to provider; the list sorts on AssignedAt ascending so the
// worst offenders surface first.
type OverdueProviderNode struct {
	Hostname   string
	Ticket     string
	AssignedAt time.Time
	Age        time.Duration
	AgeText    string
}

// computeOverdueProviderNodes walks every currently-open breakfix cycle in
// brokenNodes and returns:
//   - overdue: nodes whose latest unresolved ASSIGNED_TO_PROVIDER event is
//     older than threshold, sorted worst-offender-first.
//   - withinThreshold: nodes currently with provider whose assignment is still
//     within threshold, sorted oldest-first.
//   - totalWithProvider: len(overdue) + len(withinThreshold).
func computeOverdueProviderNodes(
	brokenNodes map[int][]*history.NodeHistory,
	now time.Time,
	threshold time.Duration,
) (overdue []OverdueProviderNode, withinThreshold []OverdueProviderNode, totalWithProvider int) {
	overdue = []OverdueProviderNode{}
	withinThreshold = []OverdueProviderNode{}
	for _, events := range brokenNodes {
		stuck := mostRecentUnresolvedProviderAssignment(events)
		if stuck == nil {
			continue
		}
		totalWithProvider++
		age := now.Sub(stuck.OccurredAt)
		node := OverdueProviderNode{
			Hostname:   stuck.Hostname,
			Ticket:     stuck.Tags["ticket"],
			AssignedAt: stuck.OccurredAt.UTC(),
			Age:        age,
			AgeText:    htmlutil.FormatDuration(age),
		}
		if age <= threshold {
			withinThreshold = append(withinThreshold, node)
		} else {
			overdue = append(overdue, node)
		}
	}

	sort.Slice(overdue, func(i, j int) bool {
		return overdue[i].AssignedAt.Before(overdue[j].AssignedAt)
	})
	sort.Slice(withinThreshold, func(i, j int) bool {
		return withinThreshold[i].AssignedAt.Before(withinThreshold[j].AssignedAt)
	})
	return overdue, withinThreshold, totalWithProvider
}

const nodeListMaxDisplay = 10

// nodeListText formats a list of provider nodes as comma-separated hostnames
// for use in gauge segment tooltips. Truncates to nodeListMaxDisplay entries
// and appends "+N more" when the list is longer. Returns "" when empty.
func nodeListText(nodes []OverdueProviderNode) string {
	if len(nodes) == 0 {
		return ""
	}
	display := nodes
	var suffix string
	if len(nodes) > nodeListMaxDisplay {
		display = nodes[:nodeListMaxDisplay]
		suffix = fmt.Sprintf(", +%d more", len(nodes)-nodeListMaxDisplay)
	}
	parts := make([]string, len(display))
	for i, n := range display {
		parts[i] = n.Hostname
	}
	return strings.Join(parts, ", ") + suffix
}

// mostRecentUnresolvedProviderAssignment sorts events by OccurredAt descending
// and returns the first assignment event if it is an unresolved
// ASSIGNED_TO_PROVIDER. Returns nil for all other cases (node moved to
// engineer/operator, resolved, or no assignment events at all).
func mostRecentUnresolvedProviderAssignment(events []*history.NodeHistory) *history.NodeHistory {
	sorted := make([]*history.NodeHistory, len(events))
	copy(sorted, events)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].OccurredAt.After(sorted[j].OccurredAt)
	})
	for _, ev := range sorted {
		if !ev.IsAssignmentEvent() {
			continue
		}
		if ev.EventType == history.ASSIGNED_TO_PROVIDER && ev.Tags["resolved"] != "true" {
			return ev
		}
		return nil
	}
	return nil
}
