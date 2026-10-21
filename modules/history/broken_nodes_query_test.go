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

func TestBrokenNodesPagesCurrentOwnership(t *testing.T) {
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	scenarios := currentOwnershipScenarios()
	wantEvents := map[string]*NodeHistory{}
	wantReasons := map[string]string{}
	wantGroups := map[string]int{}
	baseTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for i, scenario := range scenarios {
		hostname := "node-" + string(rune('a'+i))
		reason := "original failure"
		records := []*NodeHistory{{
			Hostname: hostname, EventType: ENTERED_BREAKFIX, OccurredAt: baseTime,
			Tags: map[string]string{"reason": reason},
		}}
		for j := len(scenario.events) - 1; j >= 0; j-- {
			event := scenario.events[j]
			event.Hostname = hostname
			event.WorkflowID = "workflow-" + hostname
			event.RunID = "run-" + hostname
			if event.Tags == nil {
				event.Tags = map[string]string{}
			}
			if event.EventType == ENTERED_BREAKFIX {
				reason = "new failure"
				event.Tags["reason"] = reason
			}
			if j == 0 {
				event.Tags["serial"] = "serial-" + hostname
			}
			records = append(records, event)
		}
		if insertErr := mod.BatchInsert(t.Context(), records); insertErr != nil {
			t.Fatalf("insert %s: %v", scenario.name, insertErr)
		}
		wantIndex := scenario.wantIndex
		if wantIndex < 0 {
			wantIndex = 0
		}
		wantEvents[hostname] = scenario.events[wantIndex]
		wantReasons[hostname] = reason
		wantGroups[scenario.events[wantIndex].EventType]++
	}
	checkRows := func(rows []*BrokenNodeRow) {
		t.Helper()
		if len(rows) != len(wantEvents) {
			t.Fatalf("rows = %d, want %d", len(rows), len(wantEvents))
		}
		seen := map[string]bool{}
		for _, row := range rows {
			want, ok := wantEvents[row.Hostname]
			if !ok || seen[row.Hostname] {
				t.Fatalf("unexpected or duplicate row: %+v", row)
			}
			seen[row.Hostname] = true
			if row.EventType != want.EventType || !row.OccurredAt.Equal(want.OccurredAt) || row.Tags["ticket"] != want.Tags["ticket"] || row.Tags["resolved"] != want.Tags["resolved"] {
				t.Errorf("%s current status = %+v, want %+v", row.Hostname, row, want)
			}
			if row.Reason != wantReasons[row.Hostname] || row.Serial != "serial-"+row.Hostname {
				t.Errorf("%s supplementary data = reason %q serial %q", row.Hostname, row.Reason, row.Serial)
			}
			if row.WorkflowID != want.WorkflowID || row.RunID != want.RunID {
				t.Errorf("%s workflow = %q/%q, want %q/%q", row.Hostname, row.WorkflowID, row.RunID, want.WorkflowID, want.RunID)
			}
		}
	}
	q := BrokenNodesQuery{Page: 1, PageSize: 100}
	total, rows, err := mod.BrokenNodesPage(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	if total != len(wantEvents) {
		t.Errorf("total = %d, want %d", total, len(wantEvents))
	}
	checkRows(rows)
	q.GroupBy = "event_type"
	summaries, groupedRows, err := mod.BrokenNodesGroupedPage(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	checkRows(groupedRows)
	if len(summaries) != len(wantGroups) {
		t.Fatalf("groups = %+v, want %+v", summaries, wantGroups)
	}
	for _, summary := range summaries {
		if summary.TotalRows != wantGroups[summary.Value] {
			t.Errorf("group %+v, want %d rows", summary, wantGroups[summary.Value])
		}
	}
	q.EventType = ASSIGNED_TO_ENGINEER
	total, filteredRows, err := mod.BrokenNodesPage(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	if total != wantGroups[ASSIGNED_TO_ENGINEER] || len(filteredRows) != total {
		t.Fatalf("engineer filter total=%d rows=%d, want %d", total, len(filteredRows), wantGroups[ASSIGNED_TO_ENGINEER])
	}
	for _, row := range filteredRows {
		if row.EventType != ASSIGNED_TO_ENGINEER {
			t.Errorf("engineer filter returned %+v", row)
		}
	}
}
