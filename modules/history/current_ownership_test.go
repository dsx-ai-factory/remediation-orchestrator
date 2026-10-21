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
	"testing"
	"time"
)

type ownershipScenario struct {
	name      string
	events    []*NodeHistory
	wantIndex int
}

func currentOwnershipScenarios() []ownershipScenario {
	assignment := func(eventType, ticket, resolved, status string) *NodeHistory {
		tags := map[string]string{}
		for key, value := range map[string]string{"ticket": ticket, "resolved": resolved, "status": status} {
			if value != "" {
				tags[key] = value
			}
		}
		return &NodeHistory{EventType: eventType, Tags: tags}
	}
	activity := func(eventType string) *NodeHistory {
		return &NodeHistory{EventType: eventType}
	}
	scenarios := []ownershipScenario{
		{"validation retains engineer", []*NodeHistory{
			activity(VALIDATION), assignment(ASSIGNED_TO_ENGINEER, "TICKET-1", "false", "OPEN"),
		}, 1},
		{"diagnosis retains operator", []*NodeHistory{
			activity(DIAGNOSED), assignment(ASSIGNED_TO_OPERATOR, "TICKET-1", "false", "OPEN"),
		}, 1},
		{"remediation retains provider", []*NodeHistory{
			activity(AUTOMATED_REMEDIATION), assignment(ASSIGNED_TO_PROVIDER, "TICKET-1", "false", "OPEN"),
		}, 1},
		{"newest quarantine takes precedence", []*NodeHistory{
			assignment(QUARANTINE, "TICKET-2", "", ""), assignment(ASSIGNED_TO_ENGINEER, "TICKET-1", "false", "OPEN"),
		}, 0},
		{"historical quarantine is ignored", []*NodeHistory{
			activity(VALIDATION), activity(QUARANTINE), assignment(ASSIGNED_TO_ENGINEER, "TICKET-1", "false", "OPEN"),
		}, 2},
		{"resolved marker without closed status suppresses ticket", []*NodeHistory{
			activity(VALIDATION), assignment(ASSIGNED_TO_ENGINEER, "TICKET-2", "TrUe", "OPEN"),
			assignment(ASSIGNED_TO_ENGINEER, "TICKET-2", "false", "OPEN"), assignment(ASSIGNED_TO_PROVIDER, "TICKET-1", "false", "OPEN"),
		}, 3},
		{"legacy closed status suppresses ticket", []*NodeHistory{
			activity(DIAGNOSED), assignment(ASSIGNED_TO_ENGINEER, "TICKET-2", "", "cLoSeD"),
			assignment(ASSIGNED_TO_ENGINEER, "TICKET-2", "", "OPEN"), assignment(ASSIGNED_TO_OPERATOR, "TICKET-1", "", "OPEN"),
		}, 3},
		{"explicit resolved tag takes precedence over status", []*NodeHistory{
			activity(VALIDATION), assignment(ASSIGNED_TO_ENGINEER, "TICKET-1", "false", "CLOSED"),
		}, 1},
		{"assignment without resolution tags", []*NodeHistory{
			activity(VALIDATION), assignment(ASSIGNED_TO_OPERATOR, "TICKET-1", "", ""),
		}, 1},
		{"assignment without ticket", []*NodeHistory{
			activity(VALIDATION), assignment(ASSIGNED_TO_ENGINEER, "", "false", ""),
		}, 1},
		{"resolved assignment without ticket", []*NodeHistory{
			activity(VALIDATION), assignment(ASSIGNED_TO_ENGINEER, "", "true", ""), assignment(ASSIGNED_TO_ENGINEER, "", "false", ""),
		}, -1},
		{"reopened ticket is current", []*NodeHistory{
			activity(VALIDATION), assignment(ASSIGNED_TO_ENGINEER, "TICKET-1", "false", "OPEN"),
			assignment(ASSIGNED_TO_ENGINEER, "TICKET-1", "true", "CLOSED"), assignment(ASSIGNED_TO_ENGINEER, "TICKET-1", "false", "OPEN"),
		}, 1},
		{"all tickets resolved newest closure", []*NodeHistory{
			assignment(ASSIGNED_TO_ENGINEER, "TICKET-1", "true", "CLOSED"), assignment(ASSIGNED_TO_ENGINEER, "TICKET-1", "false", "OPEN"),
		}, -1},
		{"all tickets resolved latest validation", []*NodeHistory{
			activity(VALIDATION), assignment(ASSIGNED_TO_PROVIDER, "TICKET-1", "true", "CLOSED"), assignment(ASSIGNED_TO_PROVIDER, "TICKET-1", "false", "OPEN"),
		}, -1},
		{"no assignments", []*NodeHistory{activity(VALIDATION), activity(DIAGNOSED)}, -1},
		{"new breakfix ignores previous assignment", []*NodeHistory{
			activity(VALIDATION), activity(ENTERED_BREAKFIX), assignment(ASSIGNED_TO_ENGINEER, "TICKET-1", "false", "OPEN"),
		}, -1},
		{"closure at same occurrence time", []*NodeHistory{
			activity(VALIDATION), assignment(ASSIGNED_TO_ENGINEER, "TICKET-2", "true", ""),
			assignment(ASSIGNED_TO_ENGINEER, "TICKET-2", "false", "OPEN"), assignment(ASSIGNED_TO_PROVIDER, "TICKET-1", "false", "OPEN"),
		}, 3},
	}
	baseTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, scenario := range scenarios {
		for i, event := range scenario.events {
			event.ID = len(scenario.events) - i
			event.OccurredAt = baseTime.Add(time.Duration(event.ID) * time.Minute)
		}
		if scenario.name == "closure at same occurrence time" {
			scenario.events[1].OccurredAt = scenario.events[2].OccurredAt
		}
	}
	return scenarios
}

func TestCurrentOwnershipEvent(t *testing.T) {
	for _, scenario := range currentOwnershipScenarios() {
		t.Run(scenario.name, func(t *testing.T) {
			var want *NodeHistory
			if scenario.wantIndex >= 0 {
				want = scenario.events[scenario.wantIndex]
			}
			if got := CurrentOwnershipEvent(scenario.events); got != want {
				t.Fatalf("CurrentOwnershipEvent() = %+v, want %+v", got, want)
			}
		})
	}
	t.Run("empty history", func(t *testing.T) {
		if got := CurrentOwnershipEvent(nil); got != nil {
			t.Fatalf("CurrentOwnershipEvent(nil) = %+v, want nil", got)
		}
	})
	for _, boundary := range []string{ENTERED_BREAKFIX, EXITED_BREAKFIX} {
		t.Run(boundary+" bounds previous ownership", func(t *testing.T) {
			events := []*NodeHistory{
				{EventType: VALIDATION},
				{EventType: boundary},
				{EventType: ASSIGNED_TO_ENGINEER, Tags: map[string]string{"ticket": "TICKET-1", "resolved": "false"}},
			}
			if got := CurrentOwnershipEvent(events); got != nil {
				t.Fatalf("CurrentOwnershipEvent() = %+v, want no owner from the previous cycle", got)
			}
		})
	}
}
