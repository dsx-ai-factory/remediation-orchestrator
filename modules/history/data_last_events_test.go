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

// TestLastEventsByType pins LastEventsByType against a real database: newest
// row per hostname per type, not per hostname overall, because a caller
// asking for two types needs both, no clusterID parameter because cluster
// identity is legacy
func TestLastEventsByType(t *testing.T) {
	ctx := t.Context()
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatalf("couldn't instantiate module: %v", err)
	}
	seed := []*NodeHistory{
		{Hostname: "batch-a", EventType: ENTERED_BREAKFIX, OccurredAt: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC)},
		{Hostname: "batch-a", EventType: EXITED_BREAKFIX, OccurredAt: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC)},
		{Hostname: "batch-b", EventType: ENTERED_BREAKFIX, OccurredAt: time.Date(2024, 1, 1, 9, 0, 0, 0, time.UTC)},
		// batch-c carries an event, but not one of the requested types
		{Hostname: "batch-c", EventType: SEEN, OccurredAt: time.Date(2024, 1, 1, 8, 0, 0, 0, time.UTC)},
		// batch-d carries two round trips: the newest ENTERED and the newest
		// EXITED must each win on their own, not the row order inserted
		{Hostname: "batch-d", EventType: ENTERED_BREAKFIX, OccurredAt: time.Date(2024, 1, 1, 1, 0, 0, 0, time.UTC)},
		{Hostname: "batch-d", EventType: EXITED_BREAKFIX, OccurredAt: time.Date(2024, 1, 1, 2, 0, 0, 0, time.UTC)},
		{Hostname: "batch-d", EventType: ENTERED_BREAKFIX, OccurredAt: time.Date(2024, 1, 1, 3, 0, 0, 0, time.UTC)},
		{Hostname: "batch-d", EventType: EXITED_BREAKFIX, OccurredAt: time.Date(2024, 1, 1, 4, 0, 0, 0, time.UTC)},
	}
	for _, rec := range seed {
		if insertErr := mod.Insert(ctx, rec); insertErr != nil {
			t.Fatalf("seed %+v: %v", rec, insertErr)
		}
	}

	events, err := mod.LastEventsByType(ctx, []string{"batch-a", "batch-b", "batch-c", "batch-d", "batch-missing"}, []string{ENTERED_BREAKFIX, EXITED_BREAKFIX})
	if err != nil {
		t.Fatalf("LastEventsByType: %v", err)
	}
	// the entry must survive beside the newer exit: a repair wait anchors on
	// the entry even after the exit that followed it is on record
	if got := events["batch-a"]; len(got) != 2 || got[ENTERED_BREAKFIX] == nil || got[EXITED_BREAKFIX] == nil {
		t.Errorf("batch-a = %+v, want the newest row of each requested type", got)
	} else if !got[ENTERED_BREAKFIX].OccurredAt.Equal(seed[0].OccurredAt) || !got[EXITED_BREAKFIX].OccurredAt.Equal(seed[1].OccurredAt) {
		t.Errorf("batch-a = %+v, want entry at %v and exit at %v", got, seed[0].OccurredAt, seed[1].OccurredAt)
	}
	if got := events["batch-b"]; len(got) != 1 || got[ENTERED_BREAKFIX] == nil {
		t.Errorf("batch-b = %+v, want only its ENTERED_BREAKFIX row", got)
	}
	if _, ok := events["batch-c"]; ok {
		t.Errorf("batch-c present in %+v, want absent: its only event does not match the include filter", events)
	}
	if got := events["batch-d"]; len(got) != 2 || got[ENTERED_BREAKFIX] == nil || got[EXITED_BREAKFIX] == nil {
		t.Errorf("batch-d = %+v, want the newest row of each requested type", got)
	} else if !got[ENTERED_BREAKFIX].OccurredAt.Equal(seed[6].OccurredAt) || !got[EXITED_BREAKFIX].OccurredAt.Equal(seed[7].OccurredAt) {
		t.Errorf("batch-d = %+v, want the newer entry at %v and the newer exit at %v, not the first round trip", got, seed[6].OccurredAt, seed[7].OccurredAt)
	}
	if _, ok := events["batch-missing"]; ok {
		t.Errorf("batch-missing present in %+v, want absent: no events on record at all", events)
	}
	if len(events) != 3 {
		t.Errorf("events = %+v, want exactly the three hostnames with a matching event", events)
	}
}
