// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pglogrepl"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	failurepb "go.temporal.io/api/failure/v1"
	workflowpb "go.temporal.io/api/workflow/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// The stager's error for a source TRUNCATE opens with the marker the status
// snapshot looks for; a reworded error would silently stop the snapshot from
// naming the block, so the two are pinned together here.
func TestTruncateErrorCarriesTheMarkerTheSnapshotReads(t *testing.T) {
	_, err := newDecoder().process(&pglogrepl.TruncateMessage{})
	if err == nil {
		t.Fatal("a TRUNCATE must fail closed")
	}
	if !strings.HasPrefix(err.Error(), cdcSourceTruncateMarker) {
		t.Errorf("error %q does not open with the marker %q", err.Error(), cdcSourceTruncateMarker)
	}
}

// A stager that failed on a source TRUNCATE fails on it again on every
// attempt, whatever its present state: the snapshot names the block as a fact.
// Any other failure text may be the previous attempt's and names nothing.
func TestStatusSnapshotNamesASourceTruncateBlock(t *testing.T) {
	withMemStore(t)
	ctx := context.Background()
	mod := &Service{cfg: &ModuleConfig{CDCEnabled: true, CDCAllTables: true, CDCSlotName: "slot", CDCPublicationName: "pub"}, tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeSingle)}
	running := map[string]enumspb.WorkflowExecutionStatus{
		cdcManagerWorkflowID: enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING,
		cdcStagerWorkflowID:  enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING,
		cdcApplierWorkflowID: enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING,
	}
	text := "decode: " + cdcSourceTruncateMarker + " — not replicable as row changes; fail closed"
	for _, state := range []enumspb.PendingActivityState{enumspb.PENDING_ACTIVITY_STATE_SCHEDULED, enumspb.PENDING_ACTIVITY_STATE_STARTED} {
		fd := fakeDescriber{statuses: running, pending: map[string][]*workflowpb.PendingActivityInfo{
			cdcStagerWorkflowID:  {{ActivityType: &commonpb.ActivityType{Name: "cdc_stream"}, State: state, Attempt: 13, LastFailure: &failurepb.Failure{Message: text}}},
			cdcApplierWorkflowID: {{ActivityType: &commonpb.ActivityType{Name: "cdc_apply"}, State: enumspb.PENDING_ACTIVITY_STATE_STARTED, Attempt: 22, LastFailure: &failurepb.Failure{Message: "Record decoder/encoder error"}}},
		}}
		snap, err := mod.statusSnapshot(ctx, fd)
		if err != nil {
			t.Fatalf("statusSnapshot: %v", err)
		}
		b := snap.StreamBlocked
		if b == nil {
			t.Fatalf("state %s: no block named", state)
		}
		if b.Reason != cdcBlockSourceTruncate || b.Workflow != cdcStagerWorkflowID || b.Activity != "cdc_stream" || b.Attempt != 13 || b.Detail != text {
			t.Errorf("state %s: block = %+v", state, b)
		}
	}
	fd := fakeDescriber{statuses: running, pending: map[string][]*workflowpb.PendingActivityInfo{
		cdcApplierWorkflowID: {{ActivityType: &commonpb.ActivityType{Name: "cdc_apply"}, State: enumspb.PENDING_ACTIVITY_STATE_SCHEDULED, Attempt: 22, LastFailure: &failurepb.Failure{Message: "dial tcp: i/o timeout"}}},
	}}
	snap, err := mod.statusSnapshot(ctx, fd)
	if err != nil {
		t.Fatalf("statusSnapshot: %v", err)
	}
	if snap.StreamBlocked != nil {
		t.Errorf("a retrying activity with another failure is not a block: %+v", snap.StreamBlocked)
	}
}

// A restart or a reschedule moves an activity to another worker with one
// heartbeat timeout. The snapshot names that kind, on the failure or on its
// cause, so a consumer can tell a lost worker from the activity's own failure.
func TestStatusSnapshotNamesTheTimeoutKindOfTheLastFailure(t *testing.T) {
	withMemStore(t)
	mod := &Service{cfg: &ModuleConfig{CDCEnabled: true, CDCAllTables: true, CDCSlotName: "slot", CDCPublicationName: "pub"}, tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeSingle)}
	heartbeat := &failurepb.Failure{Message: "activity Heartbeat timeout", FailureInfo: &failurepb.Failure_TimeoutFailureInfo{TimeoutFailureInfo: &failurepb.TimeoutFailureInfo{TimeoutType: enumspb.TIMEOUT_TYPE_HEARTBEAT}}}
	fd := fakeDescriber{
		statuses: map[string]enumspb.WorkflowExecutionStatus{cdcStagerWorkflowID: enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING, cdcApplierWorkflowID: enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING, cdcManagerWorkflowID: enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING},
		pending: map[string][]*workflowpb.PendingActivityInfo{
			cdcStagerWorkflowID:  {{ActivityType: &commonpb.ActivityType{Name: "cdc_stream"}, State: enumspb.PENDING_ACTIVITY_STATE_STARTED, Attempt: 5, LastFailure: heartbeat}},
			cdcApplierWorkflowID: {{ActivityType: &commonpb.ActivityType{Name: "cdc_apply"}, State: enumspb.PENDING_ACTIVITY_STATE_STARTED, Attempt: 3, LastFailure: &failurepb.Failure{Message: "activity error", Cause: heartbeat}}},
			cdcManagerWorkflowID: {{ActivityType: &commonpb.ActivityType{Name: "cdc_probe"}, State: enumspb.PENDING_ACTIVITY_STATE_SCHEDULED, Attempt: 2, LastFailure: &failurepb.Failure{Message: "dial tcp: i/o timeout"}}},
		},
	}
	snap, err := mod.statusSnapshot(context.Background(), fd)
	if err != nil {
		t.Fatalf("statusSnapshot: %v", err)
	}
	for label, want := range map[string]string{cdcStagerWorkflowID: "Heartbeat", cdcApplierWorkflowID: "Heartbeat", cdcManagerWorkflowID: ""} {
		got := snap.PendingActivities[label]
		if len(got) != 1 || got[0].LastFailureTimeout != want {
			t.Errorf("%s: last_failure_timeout = %+v, want %q", label, got, want)
		}
	}
}

// The backlog is the current run's change log, and only that run's: the
// stager confirms to the source once a change is staged, so an applier that
// is behind or failing shows here and not on the slot.
func TestChangeLogBacklogMeasuresTheCurrentRun(t *testing.T) {
	ms := newMemStore()
	ctx := context.Background()
	if n, run, err := changeLogBacklog(ctx, ms); err == nil || n != -1 || run != "" {
		t.Errorf("no manifest: got %d %q %v, want -1 and an error", n, run, err)
	}
	if err := writeManifest(ctx, ms, &cdcManifest{RunID: "run-2", ConsistentLSN: "0/10", SeedComplete: true}); err != nil {
		t.Fatal(err)
	}
	if n, run, err := changeLogBacklog(ctx, ms); err != nil || n != 0 || run != "run-2" {
		t.Errorf("empty log: got %d %q %v", n, run, err)
	}
	old, _ := ms.changeLogFor("run-1")
	_ = old.Put(ctx, "txn/0000000001.seg", make([]byte, 999))
	cur, _ := ms.changeLogFor("run-2")
	_ = cur.Put(ctx, "txn/0000000001.seg", make([]byte, 300))
	_ = cur.Put(ctx, "txn/0000000002.seg", make([]byte, 200))
	if n, run, err := changeLogBacklog(ctx, ms); err != nil || n != 500 || run != "run-2" {
		t.Errorf("backlog: got %d %q %v, want 500 of run-2", n, run, err)
	}
}

func TestColumnTypeMismatchesComparesTheMappedType(t *testing.T) {
	plan := map[string]string{"id": "bigint", "qty": "text", "price": "numeric", "at": "timestamp with time zone", "note": "character varying", "gone_from_raw": "integer", "_cdc_commit_lsn": "bigint"}
	src := []string{"at", "gone_from_raw", "id", "note", "price", "qty"}
	raw := map[string]string{"id": "bigint", "qty": "int", "price": "decimal(38,10)", "at": "timestamp", "note": "string", "_cdc_commit_lsn": "bigint", "dropped_at_source": "string"}
	got := columnTypeMismatches(src, plan, raw)
	want := []cdcColumnTypeMismatch{{Column: "qty", SourceType: "text", WantType: "STRING", RawType: "int"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("mismatches = %+v, want %+v", got, want)
	}
	if got := columnTypeMismatches(src, plan, nil); len(got) != 0 {
		t.Errorf("no described types, nothing to compare: %+v", got)
	}
	if !sameDeltaType("DECIMAL(38,10)", "decimal(38, 10)") || sameDeltaType("INT", "bigint") {
		t.Error("sameDeltaType must ignore case and spaces and nothing else")
	}
	known := map[string]bool{"id": true, "qty": true, "price": true, "at": true, "note": true, "_cdc_commit_lsn": true, "dropped_at_source": true}
	if got := extraColumns(plan, known); !reflect.DeepEqual(got, []string{"dropped_at_source"}) {
		t.Errorf("extra columns = %v", got)
	}
}
