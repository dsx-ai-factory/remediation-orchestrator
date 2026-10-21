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
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

func TestDetectAllOutcomes(t *testing.T) {
	t.Parallel()

	mc := &ModuleConfig{NodeRoutedConfig: NodeRoutedConfig{TimeoutHours: 12}}
	mc.InitDefaults()
	cfg := mc.NodeRoutedConfig

	t0 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name    string
		events  []*history.NodeHistory
		endTime time.Time
		want    []Outcome
	}{
		{
			name: "routed via operator and exited breakfix",
			events: []*history.NodeHistory{
				{EventType: history.ENTERED_BREAKFIX, OccurredAt: t0},
				{EventType: history.ASSIGNED_TO_OPERATOR, OccurredAt: t0.Add(1 * time.Hour)},
			},
			endTime: t0.Add(2 * time.Hour),
			want: []Outcome{
				{Category: OutcomeRouted, OccurredAt: t0.Add(1 * time.Hour)},
			},
		},
		{
			name: "error when assigned to engineer",
			events: []*history.NodeHistory{
				{EventType: history.ENTERED_BREAKFIX, OccurredAt: t0},
				{EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: t0.Add(2 * time.Hour)},
			},
			endTime: t0.Add(3 * time.Hour),
			want: []Outcome{
				{Category: OutcomeError, OccurredAt: t0.Add(2 * time.Hour)},
			},
		},
		{
			name: "no_decision when initial event has no terminate within timeout",
			events: []*history.NodeHistory{
				{EventType: history.ENTERED_BREAKFIX, OccurredAt: t0},
			},
			endTime: t0.Add(24 * time.Hour),
			want: []Outcome{
				{Category: OutcomeNoDecision, OccurredAt: t0.Add(24 * time.Hour)},
			},
		},
		{
			name:    "no initial event yields no outcomes",
			events:  []*history.NodeHistory{},
			endTime: t0.Add(1 * time.Hour),
			want:    nil,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := DetectAllOutcomes(tt.events, cfg, tt.endTime)
			if len(got) != len(tt.want) {
				t.Fatalf("got %d outcomes, want %d: %+v", len(got), len(tt.want), got)
			}
			for i := range got {
				if got[i].Category != tt.want[i].Category {
					t.Errorf("outcome %d: got category %q, want %q", i, got[i].Category, tt.want[i].Category)
				}
				if !got[i].OccurredAt.Equal(tt.want[i].OccurredAt) {
					t.Errorf("outcome %d: got OccurredAt %v, want %v", i, got[i].OccurredAt, tt.want[i].OccurredAt)
				}
			}
		})
	}
}

func TestBucketsToSeriesPoints(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	hour := time.Hour

	pct := func(v float64) *float64 { return &v }

	tests := []struct {
		name    string
		buckets []NodeRoutedBucket
		want    []nodeRoutedSeriesPoint
	}{
		{
			name:    "empty input produces empty output",
			buckets: nil,
			want:    []nodeRoutedSeriesPoint{},
		},
		{
			name: "buckets with totals produce percentages",
			buckets: []NodeRoutedBucket{
				{BucketStart: t0, RoutedCount: 3, ErrorCount: 1, NoDecisionCount: 0},
				{BucketStart: t0.Add(hour), RoutedCount: 0, ErrorCount: 1, NoDecisionCount: 1},
			},
			want: []nodeRoutedSeriesPoint{
				{BucketStart: t0, Percentage: pct(75)},
				{BucketStart: t0.Add(hour), Percentage: pct(0)},
			},
		},
		{
			name: "buckets with no events get nil percentage",
			buckets: []NodeRoutedBucket{
				{BucketStart: t0},
				{BucketStart: t0.Add(hour), RoutedCount: 1},
			},
			want: []nodeRoutedSeriesPoint{
				{BucketStart: t0, Percentage: nil},
				{BucketStart: t0.Add(hour), Percentage: pct(100)},
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := bucketsToSeriesPoints(tt.buckets)
			if len(got) != len(tt.want) {
				t.Fatalf("got %d points, want %d", len(got), len(tt.want))
			}
			for i := range got {
				if !got[i].BucketStart.Equal(tt.want[i].BucketStart) {
					t.Errorf("point %d: BucketStart got %v, want %v", i, got[i].BucketStart, tt.want[i].BucketStart)
				}
				switch {
				case got[i].Percentage == nil && tt.want[i].Percentage != nil:
					t.Errorf("point %d: got nil percentage, want %v", i, *tt.want[i].Percentage)
				case got[i].Percentage != nil && tt.want[i].Percentage == nil:
					t.Errorf("point %d: got %v, want nil percentage", i, *got[i].Percentage)
				case got[i].Percentage != nil && *got[i].Percentage != *tt.want[i].Percentage:
					t.Errorf("point %d: got %v, want %v", i, *got[i].Percentage, *tt.want[i].Percentage)
				}
			}
		})
	}
}
