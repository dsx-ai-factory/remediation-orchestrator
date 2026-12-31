// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package episode

import (
	"cmp"
	"slices"
	"strings"

	historysdk "github.com/dsx-ai-factory/remediation-orchestrator/sdk/history"
)

// CurrentOwnershipEvent returns the newest unresolved assignment, or quarantine
// when it is the newest event in its episode, ordered by occurrence time and ID descending.
// It does not reorder the input. A nil result means there is no current assignment
// or quarantine.
func CurrentOwnershipEvent(events []*historysdk.Record) *historysdk.Record {
	events = slices.Clone(events)
	slices.SortStableFunc(events, func(a, b *historysdk.Record) int {
		if order := b.OccurredAt.Compare(a.OccurredAt); order != 0 {
			return order
		}
		return cmp.Compare(b.ID, a.ID)
	})
	type ticketKey struct {
		breakfixID int
		ticket     string
	}
	resolvedTickets := map[ticketKey]bool{}
	seenEpisodes := map[int]bool{}
	for _, event := range events {
		// A late receipt from an older episode must not displace a newer quarantine.
		newestInEpisode := !seenEpisodes[event.BreakfixID]
		seenEpisodes[event.BreakfixID] = true
		if newestInEpisode && event.EventType == QUARANTINE {
			return event
		}
		// Node detail history can span several breakfix cycles. An old assignment
		// cannot own a node after that cycle ends or a new one begins.
		if event.EventType == ENTERED_BREAKFIX || event.EventType == EXITED_BREAKFIX {
			return nil
		}
		if !IsAssignmentEvent(event.EventType) {
			continue
		}
		key := ticketKey{breakfixID: event.BreakfixID, ticket: event.Tags["ticket"]}
		if isTicketResolved(event.Tags) {
			resolvedTickets[key] = true
		} else if !resolvedTickets[key] {
			return event
		}
	}
	return nil
}

func isTicketResolved(tags map[string]string) bool {
	// Legacy records use status alone; a nonempty resolved value takes precedence.
	if resolved := tags["resolved"]; resolved != "" {
		return strings.EqualFold(resolved, "true")
	}
	return strings.EqualFold(tags["status"], "CLOSED")
}
