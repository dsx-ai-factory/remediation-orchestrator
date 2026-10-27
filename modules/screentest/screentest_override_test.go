// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func overrideCtx() context.Context {
	return tenantcontext.WithTenantUUIDInContext(context.Background(), tenant.DefaultTenantUUID.String())
}

func strptr(s string) *string { return &s }

type seedNode struct {
	hostname  string
	dcn       string
	eventType history.EventType
}

// seedRun inserts a screentest_runs row plus one group-level history event per node
// so override tests have a real failed/passed run to act on.
func seedRun(t *testing.T, ctx context.Context, db *pgxpool.Pool, runID, scriptName, workflowName string, orchestrationID int64, nodes []seedNode) {
	t.Helper()
	if _, err := db.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests, requested_by)
		VALUES (@tenant_uuid, @wf, @run_id, @script, @entry, '{}'::jsonb, 1, 'seed')`,
		pgx.NamedArgs{
			"tenant_uuid": tenant.DefaultTenantUUID, "wf": "wf-" + runID,
			"run_id": runID, "script": scriptName, "entry": workflowName,
		}); err != nil {
		t.Fatalf("seed run: %v", err)
	}
	// GetLatestHistoryEventsByRun resolves orchestration_id for a run via an
	// orchestration-level row (no PhaseNumber/GroupID -> entity_type='orchestration');
	// without it the node-level rows below are unreachable by run_id.
	if err := history.Insert(ctx, db, &history.ScreenTestHistory{
		OccurredAt:      time.Now().UTC().Add(-time.Minute),
		OrchestrationID: orchestrationID,
		TestKind:        "single_node",
		EventType:       history.EventTypeRunning,
		WorkflowID:      "wf-" + runID,
		RunID:           runID,
	}); err != nil {
		t.Fatalf("seed orchestration event: %v", err)
	}
	phase := 1
	group := "g1"
	for _, n := range nodes {
		hn, dcn := n.hostname, n.dcn
		rec := &history.ScreenTestHistory{
			OccurredAt:       time.Now().UTC(),
			OrchestrationID:  orchestrationID,
			PhaseNumber:      &phase,
			PhaseName:        strptr("phase1"),
			GroupID:          &group,
			Hostname:         &hn,
			DatacenterNodeID: &dcn,
			TestKind:         "single_node",
			EventType:        n.eventType,
			WorkflowID:       "wf-" + runID,
			RunID:            runID,
			Tags:             map[string]string{},
		}
		if err := history.Insert(ctx, db, rec); err != nil {
			t.Fatalf("seed history %s: %v", n.hostname, err)
		}
	}
}

// overrideEventCount returns how many manual_override-tagged events exist for a dcn.
func overrideEventCount(t *testing.T, ctx context.Context, db *pgxpool.Pool, dcn string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(ctx, `
		SELECT count(*) FROM screentest_history
		WHERE tenant_uuid = @tenant_uuid AND datacenter_node_id = @dcn
		  AND tags->>'manual_override' = 'true'`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "dcn": dcn}).Scan(&n); err != nil {
		t.Fatalf("count override events for %s: %v", dcn, err)
	}
	return n
}

func TestOverrideRun_FlipsOnlyFailedNodes(t *testing.T) {
	t.Parallel()
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := identity.WithIdentity(overrideCtx(), identity.ForUser("op@example.com", ""))

	seedRun(t, ctx, db, "run-1", "screen_test_v2.star", "snst_phase", 1001, []seedNode{
		{"node01", "dcn-01", history.EventTypeFailed},
		{"node02", "dcn-02", history.EventTypePassed},
	})

	res, err := newOverrideActivities(db).OverrideRun(ctx, OverrideRunArgs{
		RunID: "run-1", Reason: "validated offline", Result: "PASSED",
	})
	if err != nil {
		t.Fatalf("OverrideRun: %v", err)
	}
	if res.NodesOverridden != 1 {
		t.Fatalf("NodesOverridden = %d, want 1", res.NodesOverridden)
	}
	if overrideEventCount(t, ctx, db, "dcn-01") != 1 {
		t.Errorf("dcn-01 should have 1 override event")
	}
	if overrideEventCount(t, ctx, db, "dcn-02") != 0 {
		t.Errorf("dcn-02 already passed; should have 0 override events")
	}

	got, err := history.GetHistoryEventsByDatacenterNodeIDs(ctx, db, "screen_test_v2.star", "snst_phase", []string{"dcn-01"}, nil, 0, false, "", "")
	if err != nil {
		t.Fatalf("get_status: %v", err)
	}
	if len(got["dcn-01"]) == 0 || got["dcn-01"][0].EventType != history.EventTypePassed {
		t.Errorf("dcn-01 latest should be PASSED after override")
	}
	// Provenance on the override event.
	ev := got["dcn-01"][0]
	if ev.Tags["created_by"] != "op@example.com" || ev.Tags["reason"] != "validated offline" || ev.Tags["manual_override"] != "true" {
		t.Errorf("override event tags = %v, want manual_override/created_by/reason set", ev.Tags)
	}
}

func TestOverrideRun_Subset(t *testing.T) {
	t.Parallel()
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := overrideCtx()

	seedRun(t, ctx, db, "run-2", "screen_test_v2.star", "snst_phase", 1002, []seedNode{
		{"node01", "dcn-01", history.EventTypeFailed},
		{"node02", "dcn-02", history.EventTypeFailed},
	})

	res, err := newOverrideActivities(db).OverrideRun(ctx, OverrideRunArgs{
		RunID: "run-2", Reason: "only 01 checked", Nodes: "node01", Result: "PASSED",
	})
	if err != nil {
		t.Fatalf("OverrideRun: %v", err)
	}
	if res.NodesOverridden != 1 {
		t.Fatalf("NodesOverridden = %d, want 1", res.NodesOverridden)
	}
	if overrideEventCount(t, ctx, db, "dcn-01") != 1 || overrideEventCount(t, ctx, db, "dcn-02") != 0 {
		t.Errorf("only node01 should be overridden")
	}
}

func TestOverrideRun_FailedResultFlipsPassed(t *testing.T) {
	t.Parallel()
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := overrideCtx()

	seedRun(t, ctx, db, "run-3", "screen_test_v2.star", "snst_phase", 1003, []seedNode{
		{"node01", "dcn-01", history.EventTypePassed},
	})
	res, err := newOverrideActivities(db).OverrideRun(ctx, OverrideRunArgs{
		RunID: "run-3", Reason: "flaky", Result: "FAILED",
	})
	if err != nil {
		t.Fatalf("OverrideRun: %v", err)
	}
	if res.NodesOverridden != 1 {
		t.Fatalf("NodesOverridden = %d, want 1", res.NodesOverridden)
	}
}

func TestOverrideRun_Errors(t *testing.T) {
	t.Parallel()
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := overrideCtx()

	acts := newOverrideActivities(db)

	// Permanent input/state errors must be non-retryable so an operator's mistake
	// surfaces immediately instead of retrying until ScheduleToClose.
	assertNonRetryable := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s: expected error, got nil", name)
			return
		}
		var appErr *temporal.ApplicationError
		if !errors.As(err, &appErr) {
			t.Errorf("%s: expected *temporal.ApplicationError, got %T: %v", name, err, err)
			return
		}
		if !appErr.NonRetryable() {
			t.Errorf("%s: expected NonRetryable, got retryable: %v", name, appErr)
		}
	}

	_, err := acts.OverrideRun(ctx, OverrideRunArgs{RunID: "missing", Reason: "x", Result: "PASSED"})
	assertNonRetryable("unknown run_id", err)
	_, err = acts.OverrideRun(ctx, OverrideRunArgs{RunID: "run-x", Reason: "x", Result: "MAYBE"})
	assertNonRetryable("bad result", err)
	_, err = acts.OverrideRun(ctx, OverrideRunArgs{RunID: "run-x", Reason: "   ", Result: "PASSED"})
	assertNonRetryable("empty reason", err)

	seedRun(t, ctx, db, "run-4", "screen_test_v2.star", "snst_phase", 1004, []seedNode{
		{"node01", "dcn-01", history.EventTypePassed},
	})
	_, err = acts.OverrideRun(ctx, OverrideRunArgs{RunID: "run-4", Reason: "x", Nodes: "node99", Result: "FAILED"})
	assertNonRetryable("subset node unknown to the run", err)
}

// TestOverrideRun_AlreadyAtTargetIsNoop covers the idempotency contract: overriding
// nodes that already hold the target result writes nothing and reports success. This
// is what makes the activity safe to retry after a committed override, since the
// retry re-reads the overridden rows as latest and finds nothing to flip.
func TestOverrideRun_AlreadyAtTargetIsNoop(t *testing.T) {
	t.Parallel()
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := overrideCtx()

	seedRun(t, ctx, db, "run-noop", "screen_test_v2.star", "snst_phase", 1005, []seedNode{
		{"node01", "dcn-01", history.EventTypePassed},
		{"node02", "dcn-02", history.EventTypePassed},
	})
	acts := newOverrideActivities(db)

	res, err := acts.OverrideRun(ctx, OverrideRunArgs{RunID: "run-noop", Reason: "x", Result: "PASSED"})
	if err != nil {
		t.Fatalf("all-at-target override should succeed as no-op: %v", err)
	}
	if res.NodesOverridden != 0 {
		t.Fatalf("NodesOverridden = %d, want 0", res.NodesOverridden)
	}

	res, err = acts.OverrideRun(ctx, OverrideRunArgs{RunID: "run-noop", Reason: "x", Nodes: "node01", Result: "PASSED"})
	if err != nil {
		t.Fatalf("subset already-at-target override should succeed as no-op: %v", err)
	}
	if res.NodesOverridden != 0 {
		t.Fatalf("subset NodesOverridden = %d, want 0", res.NodesOverridden)
	}
	if overrideEventCount(t, ctx, db, "dcn-01") != 0 || overrideEventCount(t, ctx, db, "dcn-02") != 0 {
		t.Error("no override events should be written for already-at-target nodes")
	}
}

func TestOverrideRun_MissingDatacenterNodeIDErrors(t *testing.T) {
	t.Parallel()
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := overrideCtx()

	// A failed node whose group event has no datacenter_node_id: an override event
	// for it would be invisible to get_status, so the activity must fail loudly
	// rather than report a no-op success.
	seedRun(t, ctx, db, "run-6", "screen_test_v2.star", "snst_phase", 1006, []seedNode{
		{"node01", "", history.EventTypeFailed},
	})
	res, err := newOverrideActivities(db).OverrideRun(ctx, OverrideRunArgs{
		RunID: "run-6", Reason: "x", Result: "PASSED",
	})
	if err == nil {
		t.Fatalf("expected error for node without datacenter_node_id, got result %+v", res)
	}
	if !strings.Contains(err.Error(), "datacenter_node_id") {
		t.Errorf("error should mention datacenter_node_id, got: %v", err)
	}
}

func TestOverrideRun_StampsRunTag(t *testing.T) {
	t.Parallel()
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()
	ctx := overrideCtx()

	seedRun(t, ctx, db, "run-5", "screen_test_v2.star", "snst_phase", 1005, []seedNode{
		{"node01", "dcn-01", history.EventTypeFailed},
	})
	if _, err := newOverrideActivities(db).OverrideRun(ctx, OverrideRunArgs{RunID: "run-5", Reason: "x", Result: "PASSED"}); err != nil {
		t.Fatalf("OverrideRun: %v", err)
	}
	var n int
	if err := db.QueryRow(ctx, `
		SELECT count(*) FROM screentest_run_tag rt
		JOIN screentest_tags t ON rt.tag_id = t.id AND t.tenant_uuid = rt.tenant_uuid
		WHERE rt.tenant_uuid = @tenant_uuid AND rt.run_id = 'run-5' AND t.value = 'manual_override'`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID}).Scan(&n); err != nil {
		t.Fatalf("query run tag: %v", err)
	}
	if n != 1 {
		t.Errorf("run should be tagged manual_override once, got %d", n)
	}
}
