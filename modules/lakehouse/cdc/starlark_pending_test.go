// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

import (
	"context"
	"testing"
	"time"

	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	failurepb "go.temporal.io/api/failure/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// The status snapshot carries what each pipeline workflow is waiting on: a
// stager whose stream activity is on its fourteenth attempt with a timeout
// reads Running, and only these fields say it is stalling.
func TestStatusSnapshotCarriesPendingActivities(t *testing.T) {
	withMemStore(t)
	ctx := context.Background()
	mod := &Service{cfg: &ModuleConfig{CDCEnabled: true, CDCAllTables: true, CDCSlotName: "slot", CDCPublicationName: "pub"}, tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeSingle)}
	scheduled := timestamppb.New(time.Now().Add(-90 * time.Second))
	fd := fakeDescriber{
		statuses: map[string]enumspb.WorkflowExecutionStatus{
			cdcManagerWorkflowID: enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING,
			cdcStagerWorkflowID:  enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING,
		},
		pending: map[string][]*workflowpb.PendingActivityInfo{
			cdcStagerWorkflowID: {{
				ActivityType:    &commonpb.ActivityType{Name: "cdc_stream"},
				State:           enumspb.PENDING_ACTIVITY_STATE_SCHEDULED,
				Attempt:         14,
				MaximumAttempts: 0,
				LastFailure:     &failurepb.Failure{Message: "dial tcp 10.0.0.1:5432: i/o timeout"},
				ScheduledTime:   scheduled,
			}},
		},
	}
	snap, err := mod.statusSnapshot(ctx, fd)
	if err != nil {
		t.Fatalf("statusSnapshot: %v", err)
	}
	got := snap.PendingActivities[cdcStagerWorkflowID]
	if len(got) != 1 {
		t.Fatalf("stager pending activities = %+v, want one", got)
	}
	pa := got[0]
	if pa.Activity != "cdc_stream" || pa.Attempt != 14 || pa.State != "Scheduled" || pa.LastFailure != "dial tcp 10.0.0.1:5432: i/o timeout" {
		t.Errorf("pending activity = %+v", pa)
	}
	if pa.ScheduledAgoSeconds < 85 || pa.ScheduledAgoSeconds > 100 {
		t.Errorf("scheduled_ago_seconds = %d, want about 90", pa.ScheduledAgoSeconds)
	}
	if pa.LastStartedAgoSeconds != -1 || pa.LastHeartbeatAgoSeconds != -1 {
		t.Errorf("absent timestamps should read -1: started %d, heartbeat %d", pa.LastStartedAgoSeconds, pa.LastHeartbeatAgoSeconds)
	}
	if _, ok := snap.PendingActivities[cdcManagerWorkflowID]; ok {
		t.Errorf("a workflow with nothing pending must have no entry; got %+v", snap.PendingActivities[cdcManagerWorkflowID])
	}
	d, err := toDict(snap)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := d["pending_activities"].(map[string]any)[cdcStagerWorkflowID]; !ok {
		t.Errorf("the dict has no pending_activities for the stager: %v", d["pending_activities"])
	}
}
