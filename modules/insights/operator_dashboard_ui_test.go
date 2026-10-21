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
)

func TestComputeNodeCounts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		determinations []*HostDetermination
		want           nodeCounts
	}{
		{
			name:           "empty input",
			determinations: nil,
			want:           nodeCounts{},
		},
		{
			name: "mixed determinations and subdeterminations",
			determinations: []*HostDetermination{
				{Determination: DeterminationBroken, Subdetermination: SubdeterminationBrokenProvider},
				{Determination: DeterminationBroken, Subdetermination: SubdeterminationBrokenOperator},
				{Determination: DeterminationBroken, Subdetermination: SubdeterminationBrokenUnassigned},
				{Determination: DeterminationBroken, Subdetermination: SubdeterminationBrokenProvider},
				{Determination: DeterminationHealthy, Subdetermination: "UTILIZED"},
			},
			want: nodeCounts{
				KnownNodes:        5,
				NodesInBreakfix:   4,
				NodesWithProvider: 2,
				NodesWithOperator: 1,
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := computeNodeCounts(tt.determinations)
			if got != tt.want {
				t.Fatalf("computeNodeCounts() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestComputeDashboardMetrics(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		determinations []*HostDetermination
		want           DashboardMetrics
	}{
		{
			name:           "empty input",
			determinations: nil,
			want:           DashboardMetrics{},
		},
		{
			name: "excludes unattended hosts from operational and numerators",
			determinations: []*HostDetermination{
				{Determination: DeterminationUnattended, Subdetermination: "MAINTENANCE"},
				{Determination: DeterminationUnattended, Subdetermination: "EXCLUDED"},
				{Determination: DeterminationHealthy, Subdetermination: "UTILIZED"},
				{Determination: DeterminationBroken, Subdetermination: SubdeterminationBrokenAutomation},
			},
			want: DashboardMetrics{OperationalCount: 2, HealthyCount: 1, AutomationCount: 1},
		},
		{
			name: "excludes provider subdetermination from operational and numerators",
			determinations: []*HostDetermination{
				{Determination: DeterminationBroken, Subdetermination: SubdeterminationBrokenProvider},
				{Determination: DeterminationBroken, Subdetermination: SubdeterminationBrokenOperator},
				{Determination: DeterminationBroken, Subdetermination: SubdeterminationBrokenAutomation},
				{Determination: DeterminationHealthy, Subdetermination: "UTILIZED"},
				{Determination: DeterminationHealthy, Subdetermination: "UNUTILIZED"},
			},
			want: DashboardMetrics{OperationalCount: 4, HealthyCount: 2, AutomationCount: 1},
		},
		{
			name: "all healthy",
			determinations: []*HostDetermination{
				{Determination: DeterminationHealthy, Subdetermination: "UTILIZED"},
				{Determination: DeterminationHealthy, Subdetermination: "UNUTILIZED"},
			},
			want: DashboardMetrics{OperationalCount: 2, HealthyCount: 2, AutomationCount: 0},
		},
		{
			name: "automation numerator requires BROKEN determination",
			determinations: []*HostDetermination{
				{Determination: DeterminationBroken, Subdetermination: SubdeterminationBrokenAutomation},
				{Determination: DeterminationHealthy, Subdetermination: SubdeterminationBrokenAutomation},
			},
			want: DashboardMetrics{OperationalCount: 2, HealthyCount: 1, AutomationCount: 1},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := computeDashboardMetrics(tt.determinations)
			if got != tt.want {
				t.Fatalf("computeDashboardMetrics() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestNodeRoutedGaugeFromBuckets(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		buckets []NodeRoutedBucket
		want    nodesRoutedGaugeData
	}{
		{
			name:    "empty buckets produce zero gauge",
			buckets: nil,
			want:    nodesRoutedGaugeData{},
		},
		{
			name: "sums all bucket counts",
			buckets: []NodeRoutedBucket{
				{RoutedCount: 10, ErrorCount: 2, NoDecisionCount: 1},
				{RoutedCount: 5, ErrorCount: 0, NoDecisionCount: 3},
				{RoutedCount: 0, ErrorCount: 1, NoDecisionCount: 0},
			},
			want: nodesRoutedGaugeData{RoutedCount: 15, ErrorCount: 3, NoDecisionCount: 4},
		},
		{
			name: "single bucket passes through unchanged",
			buckets: []NodeRoutedBucket{
				{RoutedCount: 7, ErrorCount: 1, NoDecisionCount: 2},
			},
			want: nodesRoutedGaugeData{RoutedCount: 7, ErrorCount: 1, NoDecisionCount: 2},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := nodeRoutedGaugeFromBuckets(tt.buckets)
			if got != tt.want {
				t.Fatalf("nodeRoutedGaugeFromBuckets() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestResolveRange(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		raw           string
		wantKey       string
		wantWindow    time.Duration
		wantBucket    time.Duration
		wantActiveKey string
	}{
		{"1d", "1d", "1d", 24 * time.Hour, time.Hour, "1d"},
		{"3d", "3d", "3d", 3 * 24 * time.Hour, time.Hour, "3d"},
		{"7d", "7d", "7d", 7 * 24 * time.Hour, time.Hour, "7d"},
		{"14d", "14d", "14d", 14 * 24 * time.Hour, 3 * time.Hour, "14d"},
		{"30d", "30d", "30d", 30 * 24 * time.Hour, 6 * time.Hour, "30d"},
		{"empty string falls back to default", "", "1d", 24 * time.Hour, time.Hour, "1d"},
		{"unknown value falls back to default", "bogus", "1d", 24 * time.Hour, time.Hour, "1d"},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			spec, key, options := resolveRange(tt.raw)
			if key != tt.wantKey {
				t.Errorf("key = %q, want %q", key, tt.wantKey)
			}
			if spec.window != tt.wantWindow {
				t.Errorf("window = %v, want %v", spec.window, tt.wantWindow)
			}
			if spec.bucketSize != tt.wantBucket {
				t.Errorf("bucketSize = %v, want %v", spec.bucketSize, tt.wantBucket)
			}
			if len(options) != len(chartRangeOrder) {
				t.Fatalf("got %d options, want %d", len(options), len(chartRangeOrder))
			}
			var activeCount int
			for _, o := range options {
				if o.Active {
					activeCount++
					if o.Key != tt.wantActiveKey {
						t.Errorf("active option = %q, want %q", o.Key, tt.wantActiveKey)
					}
				}
			}
			if activeCount != 1 {
				t.Errorf("active option count = %d, want 1", activeCount)
			}
		})
	}
}
