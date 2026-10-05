// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package providerrecidivism

import (
	"testing"
	"time"
)

func TestComputeAggregates_Basic(t *testing.T) {
	now := time.Now().UTC()
	records := []historyRow{
		{Hostname: "node-a", Tags: map[string]string{"failure": "F1"}, OccurredAt: now.Add(-2 * time.Hour)},
		{Hostname: "node-a", Tags: map[string]string{"FAILURE": "F2"}, OccurredAt: now.Add(-1 * time.Hour)},
		{Hostname: "node-b", Tags: nil, OccurredAt: now.Add(-30 * time.Minute)},
	}

	agg, totals := computeAggregates(records)

	if totals.UniqueNodes != 2 {
		t.Fatalf("expected 2 unique nodes, got %d", totals.UniqueNodes)
	}
	if totals.TotalEvents != 3 {
		t.Fatalf("expected 3 total events, got %d", totals.TotalEvents)
	}

	a, ok := agg["node-a"]
	if !ok {
		t.Fatalf("missing node-a aggregate")
	}
	if a.count != 2 {
		t.Fatalf("node-a expected count 2, got %d", a.count)
	}
	if len(a.failures) != 2 {
		t.Fatalf("node-a expected 2 failures, got %d", len(a.failures))
	}
	if a.lastOccurred.Before(now.Add(-2 * time.Hour)) {
		t.Fatalf("node-a lastOccurred not updated correctly: %v", a.lastOccurred)
	}

	b, ok := agg["node-b"]
	if !ok || b.count != 1 {
		t.Fatalf("node-b expected count 1, got agg=%v ok=%v", b, ok)
	}
	if !b.lastOccurred.Equal(records[2].OccurredAt) {
		t.Fatalf("node-b lastOccurred mismatch: got %v want %v", b.lastOccurred, records[2].OccurredAt)
	}
}
