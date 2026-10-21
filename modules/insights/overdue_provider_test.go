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
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"

	"github.com/neilotoole/slogt"
)

func TestComputeOverdueProviderNodes(t *testing.T) {
	ctx := t.Context()
	logger := slogt.New(t)
	historyModule := createTestModule(t, logger)

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	tenWeeksAgo := now.Add(-10 * 7 * 24 * time.Hour)
	threeDaysAgo := now.Add(-3 * 24 * time.Hour)

	err := historyModule.BatchInsert(ctx, []*history.NodeHistory{
		// node-overdue: assigned to provider 10 weeks ago, unresolved → overdue
		{
			CreatedAt:  tenWeeksAgo,
			OccurredAt: tenWeeksAgo,
			Hostname:   "node-overdue",
			ClusterID:  "cluster-a",
			BreakfixID: 1,
			EventType:  history.ENTERED_BREAKFIX,
		},
		{
			CreatedAt:  tenWeeksAgo.Add(time.Hour),
			OccurredAt: tenWeeksAgo.Add(time.Hour),
			Hostname:   "node-overdue",
			ClusterID:  "cluster-a",
			BreakfixID: 1,
			EventType:  history.ASSIGNED_TO_PROVIDER,
			Tags:       map[string]string{"ticket": "PROV-100", "resolved": "false"},
		},

		// node-fresh: assigned to provider 3 days ago → within threshold
		{
			CreatedAt:  threeDaysAgo,
			OccurredAt: threeDaysAgo,
			Hostname:   "node-fresh",
			ClusterID:  "cluster-a",
			BreakfixID: 2,
			EventType:  history.ENTERED_BREAKFIX,
		},
		{
			CreatedAt:  threeDaysAgo.Add(time.Hour),
			OccurredAt: threeDaysAgo.Add(time.Hour),
			Hostname:   "node-fresh",
			ClusterID:  "cluster-a",
			BreakfixID: 2,
			EventType:  history.ASSIGNED_TO_PROVIDER,
			Tags:       map[string]string{"ticket": "PROV-200", "resolved": "false"},
		},

		// node-resolved: provider ticket was closed → excluded
		{
			CreatedAt:  tenWeeksAgo,
			OccurredAt: tenWeeksAgo,
			Hostname:   "node-resolved",
			ClusterID:  "cluster-a",
			BreakfixID: 3,
			EventType:  history.ENTERED_BREAKFIX,
		},
		{
			CreatedAt:  tenWeeksAgo.Add(time.Hour),
			OccurredAt: tenWeeksAgo.Add(time.Hour),
			Hostname:   "node-resolved",
			ClusterID:  "cluster-a",
			BreakfixID: 3,
			EventType:  history.ASSIGNED_TO_PROVIDER,
			Tags:       map[string]string{"ticket": "PROV-300", "resolved": "false"},
		},
		{
			CreatedAt:  now.Add(-time.Hour),
			OccurredAt: now.Add(-time.Hour),
			Hostname:   "node-resolved",
			ClusterID:  "cluster-a",
			BreakfixID: 3,
			EventType:  history.ASSIGNED_TO_PROVIDER,
			Tags:       map[string]string{"ticket": "PROV-300", "resolved": "true"},
		},

		// node-moved-on: was with provider long ago, later reassigned to engineer → excluded
		{
			CreatedAt:  tenWeeksAgo,
			OccurredAt: tenWeeksAgo,
			Hostname:   "node-moved-on",
			ClusterID:  "cluster-a",
			BreakfixID: 4,
			EventType:  history.ENTERED_BREAKFIX,
		},
		{
			CreatedAt:  tenWeeksAgo.Add(time.Hour),
			OccurredAt: tenWeeksAgo.Add(time.Hour),
			Hostname:   "node-moved-on",
			ClusterID:  "cluster-a",
			BreakfixID: 4,
			EventType:  history.ASSIGNED_TO_PROVIDER,
			Tags:       map[string]string{"ticket": "PROV-400", "resolved": "false"},
		},
		{
			CreatedAt:  now.Add(-time.Hour),
			OccurredAt: now.Add(-time.Hour),
			Hostname:   "node-moved-on",
			ClusterID:  "cluster-a",
			BreakfixID: 4,
			EventType:  history.ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"ticket": "OPS-500", "resolved": "false"},
		},

		// node-completed: EXITED_BREAKFIX → excluded by BrokenNodes filter
		{
			CreatedAt:  tenWeeksAgo,
			OccurredAt: tenWeeksAgo,
			Hostname:   "node-completed",
			ClusterID:  "cluster-a",
			BreakfixID: 5,
			EventType:  history.ENTERED_BREAKFIX,
		},
		{
			CreatedAt:  tenWeeksAgo.Add(time.Hour),
			OccurredAt: tenWeeksAgo.Add(time.Hour),
			Hostname:   "node-completed",
			ClusterID:  "cluster-a",
			BreakfixID: 5,
			EventType:  history.ASSIGNED_TO_PROVIDER,
			Tags:       map[string]string{"ticket": "PROV-500", "resolved": "false"},
		},
		{
			CreatedAt:  now.Add(-time.Hour),
			OccurredAt: now.Add(-time.Hour),
			Hostname:   "node-completed",
			ClusterID:  "cluster-a",
			BreakfixID: 5,
			EventType:  history.EXITED_BREAKFIX,
		},
	})
	if err != nil {
		t.Fatalf("failed to insert test data: %v", err)
	}

	twoWeeks := 14 * 24 * time.Hour
	brokenNodes, err := historyModule.BrokenNodes(ctx)
	if err != nil {
		t.Fatalf("BrokenNodes: %v", err)
	}
	overdue, withinThreshold, totalWithProvider := computeOverdueProviderNodes(brokenNodes, now, twoWeeks)

	if totalWithProvider != 2 {
		t.Errorf("totalWithProvider = %d, want 2", totalWithProvider)
	}
	if len(overdue) != 1 {
		t.Fatalf("expected 1 overdue node, got %d: %+v", len(overdue), overdue)
	}
	got := overdue[0]
	if got.Hostname != "node-overdue" {
		t.Errorf("Hostname = %q, want node-overdue", got.Hostname)
	}
	if got.Ticket != "PROV-100" {
		t.Errorf("Ticket = %q, want PROV-100", got.Ticket)
	}
	if got.Age < 9*7*24*time.Hour {
		t.Errorf("Age = %v, want > 9 weeks", got.Age)
	}
	if got.AgeText == "" {
		t.Error("AgeText is empty")
	}
	if len(withinThreshold) != 1 {
		t.Fatalf("expected 1 within-threshold node, got %d: %+v", len(withinThreshold), withinThreshold)
	}
	if withinThreshold[0].Hostname != "node-fresh" {
		t.Errorf("withinThreshold[0].Hostname = %q, want node-fresh", withinThreshold[0].Hostname)
	}
}

func TestNodeListText(t *testing.T) {
	if got := nodeListText(nil); got != "" {
		t.Errorf("empty input: got %q, want \"\"", got)
	}
	nodes := []OverdueProviderNode{
		{Hostname: "node-a"},
		{Hostname: "node-b"},
	}
	want := "node-a, node-b"
	if got := nodeListText(nodes); got != want {
		t.Errorf("nodeListText = %q, want %q", got, want)
	}
}

func TestNodeListText_Truncation(t *testing.T) {
	nodes := make([]OverdueProviderNode, 15)
	for i := range nodes {
		nodes[i] = OverdueProviderNode{Hostname: fmt.Sprintf("node-%02d", i+1)}
	}
	got := nodeListText(nodes)
	if !strings.Contains(got, "+5 more") {
		t.Errorf("expected truncation suffix, got %q", got)
	}
}

// TestMostRecentUnresolvedProviderAssignment tests the core triage logic
// directly, including the P0 fix where non-assignment events must be skipped
// rather than treated as "node moved off provider".
func TestMostRecentUnresolvedProviderAssignment(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	t2 := t0.Add(2 * time.Hour)
	t3 := t0.Add(3 * time.Hour)

	providerAt := func(at time.Time, resolved string) *history.NodeHistory {
		return &history.NodeHistory{OccurredAt: at, EventType: history.ASSIGNED_TO_PROVIDER, Tags: map[string]string{"resolved": resolved}}
	}
	engineerAt := func(at time.Time) *history.NodeHistory {
		return &history.NodeHistory{OccurredAt: at, EventType: history.ASSIGNED_TO_ENGINEER}
	}
	operatorAt := func(at time.Time) *history.NodeHistory {
		return &history.NodeHistory{OccurredAt: at, EventType: history.ASSIGNED_TO_OPERATOR}
	}
	diagnosedAt := func(at time.Time) *history.NodeHistory {
		return &history.NodeHistory{OccurredAt: at, EventType: history.DIAGNOSED}
	}
	repairAt := func(at time.Time) *history.NodeHistory {
		return &history.NodeHistory{OccurredAt: at, EventType: history.REPAIR}
	}

	tests := []struct {
		name     string
		events   []*history.NodeHistory
		wantNil  bool
		wantTime time.Time
	}{
		{
			name:    "empty",
			events:  nil,
			wantNil: true,
		},
		{
			name:    "only non-assignment events",
			events:  []*history.NodeHistory{diagnosedAt(t0), repairAt(t1)},
			wantNil: true,
		},
		{
			// P0 bug regression: non-assignment events after ASSIGNED_TO_PROVIDER
			// must be skipped, not treated as "node moved off provider".
			name:     "provider with non-assignment events after",
			events:   []*history.NodeHistory{providerAt(t0, "false"), diagnosedAt(t1), repairAt(t2)},
			wantNil:  false,
			wantTime: t0,
		},
		{
			name:    "moved to engineer after provider",
			events:  []*history.NodeHistory{providerAt(t0, "false"), engineerAt(t1)},
			wantNil: true,
		},
		{
			name:    "moved to operator after provider",
			events:  []*history.NodeHistory{providerAt(t0, "false"), operatorAt(t1)},
			wantNil: true,
		},
		{
			name:    "resolved provider",
			events:  []*history.NodeHistory{providerAt(t0, "true")},
			wantNil: true,
		},
		{
			// Latest provider assignment wins; earlier resolved one is irrelevant.
			name:     "most recent provider wins over earlier resolved",
			events:   []*history.NodeHistory{providerAt(t0, "true"), providerAt(t1, "false")},
			wantNil:  false,
			wantTime: t1,
		},
		{
			// Events may arrive in any order; must find the latest by OccurredAt.
			name:     "out-of-order events",
			events:   []*history.NodeHistory{diagnosedAt(t3), providerAt(t0, "false"), repairAt(t2), providerAt(t1, "false")},
			wantNil:  false,
			wantTime: t1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := mostRecentUnresolvedProviderAssignment(tc.events)
			if tc.wantNil {
				if got != nil {
					t.Errorf("expected nil, got %+v", got)
				}
				return
			}
			if got == nil {
				t.Fatal("expected non-nil, got nil")
			}
			if !got.OccurredAt.Equal(tc.wantTime) {
				t.Errorf("OccurredAt = %v, want %v", got.OccurredAt, tc.wantTime)
			}
		})
	}
}

func TestComputeOverdueProviderNodes_EmptyWhenNothingStuck(t *testing.T) {
	ctx := t.Context()
	logger := slogt.New(t)
	historyModule := createTestModule(t, logger)

	brokenNodes, err := historyModule.BrokenNodes(ctx)
	if err != nil {
		t.Fatalf("BrokenNodes: %v", err)
	}
	overdue, withinThreshold, totalWithProvider := computeOverdueProviderNodes(brokenNodes, time.Now(), 14*24*time.Hour)
	if len(overdue) != 0 {
		t.Errorf("expected empty overdue, got %+v", overdue)
	}
	if len(withinThreshold) != 0 {
		t.Errorf("expected empty withinThreshold, got %+v", withinThreshold)
	}
	if totalWithProvider != 0 {
		t.Errorf("totalWithProvider = %d, want 0", totalWithProvider)
	}
}
