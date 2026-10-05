// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package monitor

import (
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

func TestFilterTableRows_NodeListSyntax(t *testing.T) {
	baseTime := time.Now()
	events := []*history.NodeHistory{
		{
			Hostname:   "node001",
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "test"},
		},
		{
			Hostname:   "node002",
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "test"},
		},
		{
			Hostname:   "node003",
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "test"},
		},
		{
			Hostname:   "compute001",
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "test"},
		},
		{
			Hostname:   "gpu005",
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "test"},
		},
	}

	tests := []struct {
		name         string
		filters      map[string]string
		wantCount    int
		wantHostname []string
	}{
		{
			name:         "no filter",
			filters:      map[string]string{},
			wantCount:    5,
			wantHostname: []string{"node001", "node002", "node003", "compute001", "gpu005"},
		},
		{
			name:         "node list range filter",
			filters:      map[string]string{"hostname": "node[001-003]"},
			wantCount:    3,
			wantHostname: []string{"node001", "node002", "node003"},
		},
		{
			name:         "node list single value",
			filters:      map[string]string{"hostname": "node[001]"},
			wantCount:    1,
			wantHostname: []string{"node001"},
		},
		{
			name:         "node list comma-separated",
			filters:      map[string]string{"hostname": "node[001,003]"},
			wantCount:    2,
			wantHostname: []string{"node001", "node003"},
		},
		{
			name:         "node list comma-separated with partial completion",
			filters:      map[string]string{"hostname": "de[001,003]"},
			wantCount:    2,
			wantHostname: []string{"node001", "node003"},
		},
		{
			name:         "simple substring filter",
			filters:      map[string]string{"hostname": "node"},
			wantCount:    3,
			wantHostname: []string{"node001", "node002", "node003"},
		},
		{
			name:         "substring filter matching multiple prefixes",
			filters:      map[string]string{"hostname": "0"},
			wantCount:    5,
			wantHostname: []string{"node001", "node002", "node003", "compute001", "gpu005"},
		},
		{
			name:         "no matches",
			filters:      map[string]string{"hostname": "node[999]"},
			wantCount:    0,
			wantHostname: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := filterTableRows(events, tt.filters)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(result) != tt.wantCount {
				t.Errorf("filterTableRows() count = %d, want %d", len(result), tt.wantCount)
			}

			var gotHostnames []string
			for _, e := range result {
				gotHostnames = append(gotHostnames, e.Hostname)
			}

			// Handle empty slice comparisons
			if len(gotHostnames) == 0 && len(tt.wantHostname) == 0 {
				return
			}

			sort.Strings(gotHostnames)
			sort.Strings(tt.wantHostname)

			if !reflect.DeepEqual(gotHostnames, tt.wantHostname) {
				t.Errorf("filterTableRows() hostnames = %v, want %v", gotHostnames, tt.wantHostname)
			}
		})
	}
}

func TestFilterTableRows_NodeListSyntax_MultipleFilters(t *testing.T) {
	baseTime := time.Now()
	events := []*history.NodeHistory{
		{
			Hostname:   "node001",
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "test", "ticket": "JIRA-123"},
		},
		{
			Hostname:   "node002",
			OccurredAt: baseTime,
			EventType:  history.DIAGNOSED,
			Tags:       map[string]string{"reason": "test", "ticket": "JIRA-124"},
		},
		{
			Hostname:   "node003",
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "test", "ticket": "JIRA-125"},
		},
	}

	tests := []struct {
		name         string
		filters      map[string]string
		wantCount    int
		wantHostname []string
	}{
		{
			name: "hostname node list + event type filter",
			filters: map[string]string{
				"hostname":   "node[001-003]",
				"event_type": history.ENTERED_BREAKFIX,
			},
			wantCount:    2,
			wantHostname: []string{"node001", "node003"},
		},
		{
			name: "hostname node list + ticket filter",
			filters: map[string]string{
				"hostname":   "node[001-002]",
				"ticket_key": "123",
			},
			wantCount:    1,
			wantHostname: []string{"node001"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := filterTableRows(events, tt.filters)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(result) != tt.wantCount {
				t.Errorf("filterTableRows() count = %d, want %d", len(result), tt.wantCount)
			}

			var gotHostnames []string
			for _, e := range result {
				gotHostnames = append(gotHostnames, e.Hostname)
			}

			// Handle empty slice comparisons
			if len(gotHostnames) == 0 && len(tt.wantHostname) == 0 {
				return
			}

			sort.Strings(gotHostnames)
			sort.Strings(tt.wantHostname)

			if !reflect.DeepEqual(gotHostnames, tt.wantHostname) {
				t.Errorf("filterTableRows() hostnames = %v, want %v", gotHostnames, tt.wantHostname)
			}
		})
	}
}

func TestDetermineOwnerFromEventType_Repair(t *testing.T) {
	owner := determineOwnerFromEventType(history.REPAIR)
	if owner != "automation" {
		t.Fatalf("expected owner automation for %s, got %s", history.REPAIR, owner)
	}
}

func TestDetermineOwnerFromEventType(t *testing.T) {
	tests := []struct {
		name      string
		eventType string
		want      string
	}{
		{name: "provider", eventType: history.ASSIGNED_TO_PROVIDER, want: "provider"},
		{name: "engineer", eventType: history.ASSIGNED_TO_ENGINEER, want: "engineer"},
		{name: "operator", eventType: history.ASSIGNED_TO_OPERATOR, want: "operator"},
		{name: "automation", eventType: history.DIAGNOSED, want: "automation"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := determineOwnerFromEventType(tt.eventType); got != tt.want {
				t.Errorf("determineOwnerFromEventType() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGenerateExpandedTimelineHTMLProviderLane(t *testing.T) {
	events := []*history.NodeHistory{{
		OccurredAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		EventType:  history.ASSIGNED_TO_PROVIDER,
	}}

	got := string(generateExpandedTimelineHTML(events))
	if !strings.Contains(got, `<expanded-timeline>`) {
		t.Errorf("expanded timeline opening tag missing: %s", got)
	}
	if strings.Contains(got, "provider-owner") {
		t.Errorf("expanded timeline contains removed provider-owner attribute: %s", got)
	}
	if !strings.Contains(got, `owner="provider"`) {
		t.Errorf("expanded timeline provider event has wrong lane identity: %s", got)
	}
	if strings.Contains(got, `color=`) {
		t.Errorf("expanded timeline overrides the timeline-event color: %s", got)
	}
}

func TestGenerateTimelineHTMLUsesTimelineEventColor(t *testing.T) {
	events := []*history.NodeHistory{{
		OccurredAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		EventType:  history.DIAGNOSED,
	}}

	got := string(generateTimelineHTML(events))
	if !strings.Contains(got, `event-type="DIAGNOSED"`) {
		t.Errorf("timeline event type missing: %s", got)
	}
	if strings.Contains(got, `color=`) {
		t.Errorf("timeline overrides the timeline-event color: %s", got)
	}
}
