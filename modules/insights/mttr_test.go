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

	"github.com/neilotoole/slogt"
)

func TestCalculateMTTRTimeSeries(t *testing.T) {
	ctx := t.Context()
	logger := slogt.New(t)
	historyModule := createTestModule(t, logger)
	mod := &Module{
		historyModule: historyModule,
		logger:        logger,
	}

	// Three breakfix cycles:
	//   1. node-001: 19 minutes, fully automated  → contributes to MTTR
	//   2. node-002: 30 minutes, engineer involved → excluded
	//   3. node-003: 22 minutes, fully automated  → contributes to MTTR
	// Buckets 1 and 3 land in the same hour bucket; expected mean = (19+22)/2
	// = 20.5 minutes = 1230 seconds.
	baseTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	err := historyModule.BatchInsert(ctx, []*history.NodeHistory{
		// node-001: fully-automated, 19m
		{
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			Hostname:   "node-001",
			BreakfixID: 1,
			EventType:  history.ENTERED_BREAKFIX,
		},
		{
			CreatedAt:  baseTime.Add(19 * time.Minute),
			OccurredAt: baseTime.Add(19 * time.Minute),
			Hostname:   "node-001",
			BreakfixID: 1,
			EventType:  history.EXITED_BREAKFIX,
		},
		// node-002: engineer assignment, 30m → excluded
		{
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			Hostname:   "node-002",
			BreakfixID: 2,
			EventType:  history.ENTERED_BREAKFIX,
		},
		{
			CreatedAt:  baseTime.Add(5 * time.Minute),
			OccurredAt: baseTime.Add(5 * time.Minute),
			Hostname:   "node-002",
			BreakfixID: 2,
			EventType:  history.ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"ticket": "OPS-1", "resolved": "false"},
		},
		{
			CreatedAt:  baseTime.Add(30 * time.Minute),
			OccurredAt: baseTime.Add(30 * time.Minute),
			Hostname:   "node-002",
			BreakfixID: 2,
			EventType:  history.EXITED_BREAKFIX,
		},
		// node-003: fully-automated, 22m
		{
			CreatedAt:  baseTime.Add(10 * time.Minute),
			OccurredAt: baseTime.Add(10 * time.Minute),
			Hostname:   "node-003",
			BreakfixID: 3,
			EventType:  history.ENTERED_BREAKFIX,
		},
		{
			CreatedAt:  baseTime.Add(32 * time.Minute),
			OccurredAt: baseTime.Add(32 * time.Minute),
			Hostname:   "node-003",
			BreakfixID: 3,
			EventType:  history.EXITED_BREAKFIX,
		},
	})
	if err != nil {
		t.Fatalf("failed to insert test data: %v", err)
	}

	from := baseTime
	to := baseTime.Add(2 * time.Hour)
	buckets, p95, err := mod.calculateMTTRTimeSeries(ctx, from, to, time.Hour)
	if err != nil {
		t.Fatalf("calculateMTTRTimeSeries: %v", err)
	}

	// P95 of [19m, 22m] (sorted) → index int(0.95*2)=1 → 22m.
	wantP95 := (22 * time.Minute).Seconds()
	if p95 == nil {
		t.Fatalf("p95 is nil, want %v", wantP95)
	}
	if *p95 != wantP95 {
		t.Errorf("p95 = %v, want %v", *p95, wantP95)
	}

	if len(buckets) != 2 {
		t.Fatalf("expected 2 buckets, got %d", len(buckets))
	}

	// First bucket should have both fully-automated repairs.
	got := buckets[0]
	if got.RepairCount != 2 {
		t.Errorf("bucket 0 RepairCount = %d, want 2", got.RepairCount)
	}
	if got.MeanSeconds == nil {
		t.Fatalf("bucket 0 MeanSeconds is nil")
	}
	wantMean := (19*time.Minute + 22*time.Minute).Seconds() / 2
	if *got.MeanSeconds != wantMean {
		t.Errorf("bucket 0 MeanSeconds = %v, want %v", *got.MeanSeconds, wantMean)
	}

	// Second bucket has no repairs at all.
	if buckets[1].RepairCount != 0 {
		t.Errorf("bucket 1 RepairCount = %d, want 0", buckets[1].RepairCount)
	}
	if buckets[1].MeanSeconds != nil {
		t.Errorf("bucket 1 MeanSeconds = %v, want nil", *buckets[1].MeanSeconds)
	}
}

func TestMTTRPercentile(t *testing.T) {
	t.Parallel()

	ptr := func(d time.Duration) *BreakFixEffectiveness {
		return &BreakFixEffectiveness{Success: true, RemediationDuration: d}
	}
	excluded := &BreakFixEffectiveness{Success: false, RemediationDuration: time.Hour}

	tests := []struct {
		name    string
		records []*BreakFixEffectiveness
		p       float64
		wantNil bool
		want    float64
	}{
		{
			name:    "nil records returns nil",
			records: nil,
			p:       0.95,
			wantNil: true,
		},
		{
			name:    "only unsuccessful records returns nil",
			records: []*BreakFixEffectiveness{excluded, excluded},
			p:       0.95,
			wantNil: true,
		},
		{
			name:    "single record returns that value",
			records: []*BreakFixEffectiveness{ptr(10 * time.Minute)},
			p:       0.95,
			want:    (10 * time.Minute).Seconds(),
		},
		{
			name: "p0 returns minimum",
			records: []*BreakFixEffectiveness{
				ptr(30 * time.Minute), ptr(10 * time.Minute), ptr(20 * time.Minute),
			},
			p:    0,
			want: (10 * time.Minute).Seconds(),
		},
		{
			name: "p1 returns maximum",
			records: []*BreakFixEffectiveness{
				ptr(30 * time.Minute), ptr(10 * time.Minute), ptr(20 * time.Minute),
			},
			p:    1,
			want: (30 * time.Minute).Seconds(),
		},
		{
			name: "p95 of two values picks the higher",
			records: []*BreakFixEffectiveness{
				ptr(19 * time.Minute), ptr(22 * time.Minute),
			},
			p:    0.95,
			want: (22 * time.Minute).Seconds(),
		},
		{
			name: "unsuccessful records are excluded from computation",
			records: []*BreakFixEffectiveness{
				ptr(10 * time.Minute), excluded, ptr(20 * time.Minute),
			},
			p:    0,
			want: (10 * time.Minute).Seconds(),
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := mttrPercentile(tt.records, tt.p)
			if tt.wantNil {
				if got != nil {
					t.Fatalf("expected nil, got %v", *got)
				}
				return
			}
			if got == nil {
				t.Fatalf("expected %v, got nil", tt.want)
			}
			if *got != tt.want {
				t.Errorf("mttrPercentile() = %v, want %v", *got, tt.want)
			}
		})
	}
}

func TestCalculateMTTRTimeSeries_RejectsZeroBucketSize(t *testing.T) {
	mod := &Module{logger: slogt.New(t)}
	_, _, err := mod.calculateMTTRTimeSeries(t.Context(), time.Now(), time.Now().Add(time.Hour), 0)
	if err == nil {
		t.Fatal("expected error for zero bucketSize, got nil")
	}
}
