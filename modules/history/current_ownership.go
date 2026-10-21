// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package history

import (
	"cmp"
	"slices"
	"strings"
)

// CurrentOwnershipEvent returns the newest unresolved assignment, or quarantine
// when it is the newest event, ordered by occurrence time and ID descending.
// It does not reorder the input. A nil result means there is no current assignment
// or quarantine.
func CurrentOwnershipEvent(events []*NodeHistory) *NodeHistory {
	events = slices.Clone(events)
	slices.SortStableFunc(events, func(a, b *NodeHistory) int {
		if order := b.OccurredAt.Compare(a.OccurredAt); order != 0 {
			return order
		}
		return cmp.Compare(b.ID, a.ID)
	})
	resolvedTickets := map[string]bool{}
	for i, event := range events {
		if i == 0 && event.EventType == QUARANTINE {
			return event
		}
		// Node detail history can span several breakfix cycles. An old assignment
		// cannot own a node after that cycle ends or a new one begins.
		if event.EventType == ENTERED_BREAKFIX || event.EventType == EXITED_BREAKFIX {
			return nil
		}
		if !event.IsAssignmentEvent() {
			continue
		}
		ticket := event.Tags["ticket"]
		resolved := event.Tags["resolved"]
		// Legacy records use status alone; an explicit resolved tag takes precedence.
		if strings.EqualFold(resolved, "true") || (resolved == "" && strings.EqualFold(event.Tags["status"], "CLOSED")) {
			resolvedTickets[ticket] = true
		} else if !resolvedTickets[ticket] {
			return event
		}
	}
	return nil
}
