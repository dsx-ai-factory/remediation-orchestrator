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

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
)

func TestHistory_ActivityRecordHistory(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)

	mod := &Module{
		pool:       pool,
		uiBasePath: "/",
	}
	_, err := mod.activityRecordHistory(ctx, activityRecordHistoryInputArgs{
		OccurredAt: time.Date(2025, time.March, 14, 10, 33, 1, 2000000, time.UTC), // Database supports only millisecond precision
		WorkflowID: "wf-0001",
		ClusterID:  "cluster-0001",
		Hostname:   "node-0001",
		EventType:  ENTERED_BREAKFIX,
		Tags: map[string]string{
			"reason": "just_because",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = mod.activityRecordHistory(ctx, activityRecordHistoryInputArgs{
		OccurredAt: time.Date(2025, time.March, 14, 10, 40, 1, 2000000, time.UTC),
		WorkflowID: "wf-0001",
		ClusterID:  "cluster-0001",
		Hostname:   "node-0001",
		EventType:  EXITED_BREAKFIX,
		Tags:       map[string]string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = mod.activityRecordHistory(ctx, activityRecordHistoryInputArgs{
		OccurredAt: time.Date(2025, time.March, 14, 10, 39, 1, 2000000, time.UTC), // 1 min before the previous event
		WorkflowID: "wf-0001",
		ClusterID:  "cluster-0001",
		Hostname:   "node-0001",
		EventType:  DIAGNOSED,
		Tags: map[string]string{
			"component": "GPU",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, records, err := mod.Query(ctx, QueryConditions{
		Limit: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 3 {
		t.Fatal("Expected 3 records")
	}
	// Records should be ordered by occurrence date
	expectedStates := []string{ENTERED_BREAKFIX, DIAGNOSED, EXITED_BREAKFIX}
	expectedOccurred := []time.Time{
		time.Date(2025, time.March, 14, 10, 33, 1, 2000000, time.UTC),
		time.Date(2025, time.March, 14, 10, 39, 1, 2000000, time.UTC),
		time.Date(2025, time.March, 14, 10, 40, 1, 2000000, time.UTC),
	}
	for i := range records {
		if records[i].EventType != expectedStates[i] {
			t.Errorf("Row %d: Expected state to be %s, got %s", i, expectedStates[i], records[i].EventType)
		}
		if records[i].OccurredAt.Compare(expectedOccurred[i]) != 0 {
			t.Errorf("Row %d: Expected occurred_at to be %v, got %v", i, expectedOccurred[i], records[i].OccurredAt)
		}
		if i > 0 && records[i-1].OccurredAt.After(records[i].OccurredAt) {
			t.Fatal("Node history should be sorted by occurrence time")
		}
	}
}

func TestHistory_ActivityRecordSeen(t *testing.T) {
	ctx := t.Context()
	mod := &Module{
		pool: dbtest.NewMaestroTestDB(t),
	}

	// 1 and 2 are newly seen
	res, err := mod.activityRecordSeenNodes(ctx, activityRecordSeenInputArgs{
		WorkflowID: "seen-0001",
		ClusterID:  "cluster-0001",
		Hostnames:  []string{"node-001", "node-002"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.CountSeen != 2 {
		t.Fatal("Expected 2 SEEN records to be created")
	}
	if res.CountUnseen != 0 {
		t.Fatal("Expected 0 UNSEEN records to be created")
	}

	// 1 and 2 are already seen
	// 3 is newly seen
	res, err = mod.activityRecordSeenNodes(ctx, activityRecordSeenInputArgs{
		WorkflowID: "seen-0001",
		ClusterID:  "cluster-0001",
		Hostnames:  []string{"node-001", "node-002", "node-003"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.CountSeen != 1 {
		t.Fatal("Expected 1 SEEN records to be created")
	}
	if res.CountUnseen != 0 {
		t.Fatal("Expected 0 UNSEEN records to be created")
	}

	// 1 and 3 are already seen
	// 2 disappears
	// 4 is newly seen
	res, err = mod.activityRecordSeenNodes(ctx, activityRecordSeenInputArgs{
		WorkflowID: "seen-0001",
		ClusterID:  "cluster-0001",
		Hostnames:  []string{"node-001", "node-003", "node-004"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.CountSeen != 1 {
		t.Fatal("Expected 1 SEEN records to be created")
	}
	if res.CountUnseen != 1 {
		t.Fatal("Expected 1 UNSEEN records to be created")
	}

	// 2 reappears
	// 1, 3 and 4 are already seen
	res, err = mod.activityRecordSeenNodes(ctx, activityRecordSeenInputArgs{
		WorkflowID: "seen-0001",
		ClusterID:  "cluster-0001",
		Hostnames:  []string{"node-001", "node-002", "node-003", "node-004"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.CountSeen != 1 {
		t.Fatal("Expected 1 SEEN records to be created")
	}
	if res.CountUnseen != 0 {
		t.Fatal("Expected 0 UNSEEN records to be created")
	}
}
