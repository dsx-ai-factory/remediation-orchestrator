// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"go.temporal.io/sdk/client"
)

// Literal expectations survive package moves and apply in every composition.
func TestHistoricalScreenTestContracts(t *testing.T) {
	data, err := json.Marshal(singleNodeFailureRow{PrismReasoning: "evidence"})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["prismReasoning"] != "evidence" || len(fields) != 9 {
		t.Fatalf("failure JSON = %s", data)
	}
	headers := []string{"Summary", "Run ID", "Workflow", "Hostnames", "Test type", "Fails", "PRISM status", "Test timestamp", "Choice"}
	if !slices.Equal(prismRunsCSVHeaders, headers) {
		t.Fatalf("CSV headers = %v", prismRunsCSVHeaders)
	}
	if prismRunsBasePath != "/screen-test/prism-runs" {
		t.Fatalf("list route = %q", prismRunsBasePath)
	}
	found := false
	for _, group := range (&Module{}).RegisterUI().NavItems {
		for _, item := range group.Children {
			if item.ID == "prism-runs" {
				found = true
				if item.Path != "/screen-test/prism-runs" || item.Label != "PRISM Run Analysis" {
					t.Fatalf("navigation = %+v", item)
				}
			}
		}
	}
	if !found {
		t.Fatal("historical navigation ID missing")
	}
	m := &Module{config: &ModuleConfig{NodeLockCleanupInterval: time.Minute, SyncNodeHealthHistoryEnabled: true, SyncNodeHealthHistoryInterval: time.Hour, ThresholdGenerationCron: "0 * * * *"}}
	specs := m.ScheduleSpecs("test-queue")
	want := map[string]string{"schedule_screentest_clean_up_node_locks": "screentest_clean_up_node_locks", "schedule_screentest_sync_node_health_history": "screentest_sync_node_health_history", "schedule_screentest_regenerate_thresholds": "screentest_regenerate_thresholds"}
	if len(specs) != len(want) {
		t.Fatalf("schedules = %d", len(specs))
	}
	for _, spec := range specs {
		name, ok := want[spec.ID]
		action, typed := spec.Action.(*client.ScheduleWorkflowAction)
		if !ok || !typed || action.ID != spec.ID || action.Workflow != name || action.TaskQueue != "test-queue" {
			t.Fatalf("schedule = %+v", spec)
		}
	}
}
