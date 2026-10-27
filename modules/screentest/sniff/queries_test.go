// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sniff

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

const otherTenantUUID = "00000000-0000-0000-0000-000000000002"

func ptr[T any](v T) *T { return &v }

func cleanupTables(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	// State first: it holds the FK into the events table.
	for _, table := range []string{"screentest_sniff_node_test_state", "screentest_sniff_dispatcher_events"} {
		if _, err := pool.Exec(t.Context(), "DELETE FROM "+table); err != nil {
			t.Fatalf("cleanup %s: %v", table, err)
		}
	}
}

func nodeEvent(hostname, test string, seq int) *DispatcherEvent {
	return &DispatcherEvent{
		OccurredAt:       time.Now().UTC(),
		WorkflowID:       "sniff-dispatcher-wf",
		RunID:            "run-1",
		Hostname:         ptr(hostname),
		TestName:         ptr(test),
		DatacenterNodeID: ptr("S" + hostname),
		EventType:        EventTypeLaunched,
		Details:          map[string]any{"seq": seq},
	}
}

func eligibleState(hostname, test string) *NodeTestState {
	return &NodeTestState{
		Hostname:         hostname,
		TestName:         test,
		DatacenterNodeID: ptr("S" + hostname),
		Disposition:      DispositionEligible,
		Bucket:           "fresh_pass",
	}
}

func TestSniffCoverageQueries(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)

	t.Run("InsertDispatcherEventsReturnsIDsInInputOrder", func(t *testing.T) {
		cleanupTables(t, pool)
		ctx := t.Context()

		// Two chunks plus a remainder, so chunk boundaries are exercised.
		n := MaxWriteBatchSize + 7
		events := make([]*DispatcherEvent, n)
		for i := range events {
			events[i] = nodeEvent(fmt.Sprintf("node-%04d", i), "sniff_nccl", i)
		}
		ids, err := InsertDispatcherEvents(ctx, pool, events)
		if err != nil {
			t.Fatalf("InsertDispatcherEvents: %v", err)
		}
		if len(ids) != n {
			t.Fatalf("got %d ids, want %d", len(ids), n)
		}
		if !slices.IsSorted(ids) {
			t.Fatal("ids are not ascending")
		}

		// The id at position i must belong to the event at position i: read the
		// seq marker back for a few positions spanning both chunks.
		for _, i := range []int{0, MaxWriteBatchSize - 1, MaxWriteBatchSize, n - 1} {
			var seq int
			err := pool.QueryRow(ctx, `
				SELECT (details->>'seq')::int FROM screentest_sniff_dispatcher_events WHERE id = @id
			`, pgx.NamedArgs{"id": ids[i]}).Scan(&seq)
			if err != nil {
				t.Fatalf("read back seq for position %d: %v", i, err)
			}
			if seq != i {
				t.Errorf("id at position %d maps to seq %d", i, seq)
			}
		}
	})

	t.Run("InsertDispatcherEventsRoundTripsAllColumns", func(t *testing.T) {
		cleanupTables(t, pool)
		ctx := t.Context()

		occurred := time.Now().UTC().Truncate(time.Millisecond)
		event := &DispatcherEvent{
			OccurredAt:       occurred,
			WorkflowID:       "sniff-dispatcher-wf",
			RunID:            "run-42",
			Hostname:         ptr("node-1"),
			TestName:         ptr("sniff_cuda_bw"),
			DatacenterNodeID: ptr("S12345"),
			EventType:        EventTypeLaunched,
			Details:          map[string]any{"reason": "overdue"},
			OrchestrationID:  ptr(int64(9001)),
		}
		tick := &DispatcherEvent{
			OccurredAt: occurred,
			WorkflowID: "sniff-dispatcher-wf",
			RunID:      "run-42",
			EventType:  EventTypeTickSummary,
			Details:    map[string]any{"launched": 1},
		}
		ids, err := InsertDispatcherEvents(ctx, pool, []*DispatcherEvent{event, tick})
		if err != nil {
			t.Fatalf("InsertDispatcherEvents: %v", err)
		}

		var (
			gotOccurred                       time.Time
			gotWorkflowID, gotRunID, gotEvent string
			gotHostname, gotTest, gotNode     *string
			gotReason                         string
			gotOrchestrationID                *int64
		)
		err = pool.QueryRow(ctx, `
			SELECT occurred_at, workflow_id, run_id, event_type, hostname, test_name,
			       datacenter_node_id, details->>'reason', orchestration_id
			FROM screentest_sniff_dispatcher_events WHERE id = @id
		`, pgx.NamedArgs{"id": ids[0]}).Scan(&gotOccurred, &gotWorkflowID, &gotRunID, &gotEvent,
			&gotHostname, &gotTest, &gotNode, &gotReason, &gotOrchestrationID)
		if err != nil {
			t.Fatalf("read back event: %v", err)
		}
		if !gotOccurred.Equal(occurred) || gotWorkflowID != "sniff-dispatcher-wf" || gotRunID != "run-42" ||
			gotEvent != string(EventTypeLaunched) || gotHostname == nil || *gotHostname != "node-1" ||
			gotTest == nil || *gotTest != "sniff_cuda_bw" || gotNode == nil || *gotNode != "S12345" ||
			gotReason != "overdue" || gotOrchestrationID == nil || *gotOrchestrationID != 9001 {
			t.Errorf("round trip mismatch: occurred=%v workflow=%q run=%q event=%q host=%v test=%v node=%v reason=%q orch=%v",
				gotOccurred, gotWorkflowID, gotRunID, gotEvent, gotHostname, gotTest, gotNode, gotReason, gotOrchestrationID)
		}

		var tickHostname *string
		if err := pool.QueryRow(ctx, `
			SELECT hostname FROM screentest_sniff_dispatcher_events WHERE id = @id
		`, pgx.NamedArgs{"id": ids[1]}).Scan(&tickHostname); err != nil {
			t.Fatalf("read back tick event: %v", err)
		}
		if tickHostname != nil {
			t.Errorf("tick-scoped event has hostname %q, want NULL", *tickHostname)
		}
	})

	t.Run("InsertDispatcherEventsDefaultsNilDetails", func(t *testing.T) {
		cleanupTables(t, pool)
		ctx := t.Context()

		e := nodeEvent("node-1", "sniff_nccl", 0)
		e.Details = nil
		ids, err := InsertDispatcherEvents(ctx, pool, []*DispatcherEvent{e})
		if err != nil {
			t.Fatalf("InsertDispatcherEvents: %v", err)
		}
		var details string
		if err := pool.QueryRow(ctx, `
			SELECT details::text FROM screentest_sniff_dispatcher_events WHERE id = @id
		`, pgx.NamedArgs{"id": ids[0]}).Scan(&details); err != nil {
			t.Fatalf("read back details: %v", err)
		}
		if details != "{}" {
			t.Errorf("nil Details stored as %q, want {}", details)
		}
	})

	t.Run("EmptyBatchesAreNoOps", func(t *testing.T) {
		cleanupTables(t, pool)
		ctx := t.Context()

		// The write activity hits this on any tick with no transitions.
		ids, err := InsertDispatcherEvents(ctx, pool, nil)
		if err != nil || len(ids) != 0 {
			t.Errorf("empty insert: ids=%v err=%v", ids, err)
		}
		if err := UpsertNodeTestStates(ctx, pool, nil); err != nil {
			t.Errorf("empty upsert: %v", err)
		}
	})

	t.Run("UpsertNodeTestStatesInsertAndReadBack", func(t *testing.T) {
		cleanupTables(t, pool)
		ctx := t.Context()

		verdictAt := time.Now().UTC().Truncate(time.Millisecond)
		states := []*NodeTestState{
			{
				Hostname: "node-1", TestName: "sniff_nccl", DatacenterNodeID: ptr("S1"),
				Disposition: DispositionEligible, Bucket: "fresh_pass",
				LatestVerdict: ptr(VerdictPassed), LatestVerdictAt: &verdictAt,
			},
			{
				// A node Slurm reports but the registry does not know has no
				// datacenter node id; the row must still be representable.
				Hostname: "node-2", TestName: "sniff_nccl",
				Disposition: DispositionNotInRegistry, EligibilityReason: ptr("no registry row"),
				Bucket: "overdue",
			},
		}
		if err := UpsertNodeTestStates(ctx, pool, states); err != nil {
			t.Fatalf("UpsertNodeTestStates: %v", err)
		}

		got, err := GetNodeTestStates(ctx, pool)
		if err != nil {
			t.Fatalf("GetNodeTestStates: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("got %d states, want 2", len(got))
		}
		s1 := got[NodeTestKey{Hostname: "node-1", TestName: "sniff_nccl"}]
		if s1 == nil || s1.DatacenterNodeID == nil || *s1.DatacenterNodeID != "S1" ||
			s1.LatestVerdict == nil || *s1.LatestVerdict != VerdictPassed ||
			s1.LatestVerdictAt == nil || !s1.LatestVerdictAt.Equal(verdictAt) || s1.UpdatedAt.IsZero() {
			t.Errorf("node-1 state mismatch: %+v", s1)
		}
		s2 := got[NodeTestKey{Hostname: "node-2", TestName: "sniff_nccl"}]
		if s2 == nil || s2.DatacenterNodeID != nil || s2.Disposition != DispositionNotInRegistry ||
			s2.EligibilityReason == nil || *s2.EligibilityReason != "no registry row" ||
			s2.LatestVerdict != nil || s2.LatestVerdictAt != nil {
			t.Errorf("node-2 state mismatch: %+v", s2)
		}
	})

	t.Run("UpsertNodeTestStatesUpdatesEveryColumn", func(t *testing.T) {
		cleanupTables(t, pool)
		ctx := t.Context()

		if err := UpsertNodeTestStates(ctx, pool, []*NodeTestState{eligibleState("node-1", "sniff_nccl")}); err != nil {
			t.Fatalf("initial upsert: %v", err)
		}
		eventIDs, err := InsertDispatcherEvents(ctx, pool, []*DispatcherEvent{nodeEvent("node-1", "sniff_nccl", 0)})
		if err != nil {
			t.Fatalf("insert event: %v", err)
		}

		// Change every mutable column. A column added to the INSERT list but
		// missing from ON CONFLICT DO UPDATE SET fails here.
		verdictAt := time.Now().UTC().Truncate(time.Millisecond)
		changed := &NodeTestState{
			Hostname: "node-1", TestName: "sniff_nccl", DatacenterNodeID: ptr("S-reassigned"),
			Disposition: DispositionWrongPartition, EligibilityReason: ptr("moved to debug partition"),
			Bucket: "overdue", LatestVerdict: ptr(VerdictFailed), LatestVerdictAt: &verdictAt,
			LastEventID: &eventIDs[0],
		}
		if err = UpsertNodeTestStates(ctx, pool, []*NodeTestState{changed}); err != nil {
			t.Fatalf("updating upsert: %v", err)
		}

		got, err := GetNodeTestStates(ctx, pool)
		if err != nil {
			t.Fatalf("GetNodeTestStates: %v", err)
		}
		s := got[NodeTestKey{Hostname: "node-1", TestName: "sniff_nccl"}]
		if s == nil {
			t.Fatal("state row missing after update")
		}
		if s.DatacenterNodeID == nil || *s.DatacenterNodeID != "S-reassigned" ||
			s.Disposition != DispositionWrongPartition ||
			s.EligibilityReason == nil || *s.EligibilityReason != "moved to debug partition" ||
			s.Bucket != "overdue" || s.LatestVerdict == nil || *s.LatestVerdict != VerdictFailed ||
			s.LatestVerdictAt == nil || !s.LatestVerdictAt.Equal(verdictAt) ||
			s.LastEventID == nil || *s.LastEventID != eventIDs[0] {
			t.Errorf("column not updated by upsert: %+v", s)
		}
	})

	t.Run("UpsertNodeTestStatesSkipsNoOpRows", func(t *testing.T) {
		cleanupTables(t, pool)
		ctx := t.Context()

		state := eligibleState("node-1", "sniff_nccl")
		if err := UpsertNodeTestStates(ctx, pool, []*NodeTestState{state}); err != nil {
			t.Fatalf("initial upsert: %v", err)
		}
		first, err := GetNodeTestStates(ctx, pool)
		if err != nil {
			t.Fatalf("GetNodeTestStates: %v", err)
		}
		firstUpdatedAt := first[state.Key()].UpdatedAt
		firstCreatedAt := first[state.Key()].CreatedAt
		if firstCreatedAt.IsZero() {
			t.Fatal("created_at not populated on insert")
		}

		// Identical content must not touch the row, updated_at included.
		if err = UpsertNodeTestStates(ctx, pool, []*NodeTestState{eligibleState("node-1", "sniff_nccl")}); err != nil {
			t.Fatalf("no-op upsert: %v", err)
		}
		second, err := GetNodeTestStates(ctx, pool)
		if err != nil {
			t.Fatalf("GetNodeTestStates: %v", err)
		}
		if !second[state.Key()].UpdatedAt.Equal(firstUpdatedAt) {
			t.Error("no-op upsert moved updated_at")
		}

		// A real change must move it.
		bucketChanged := eligibleState("node-1", "sniff_nccl")
		bucketChanged.Bucket = "due"
		if err = UpsertNodeTestStates(ctx, pool, []*NodeTestState{bucketChanged}); err != nil {
			t.Fatalf("changing upsert: %v", err)
		}
		third, err := GetNodeTestStates(ctx, pool)
		if err != nil {
			t.Fatalf("GetNodeTestStates: %v", err)
		}
		if !third[state.Key()].UpdatedAt.After(firstUpdatedAt) {
			t.Error("content change did not move updated_at")
		}
		// First-seen must survive the update.
		if !third[state.Key()].CreatedAt.Equal(firstCreatedAt) {
			t.Error("content change moved created_at")
		}
	})

	t.Run("UpsertNodeTestStatesAcrossChunks", func(t *testing.T) {
		cleanupTables(t, pool)
		ctx := t.Context()

		n := MaxWriteBatchSize + 7
		states := make([]*NodeTestState, n)
		for i := range states {
			states[i] = eligibleState(fmt.Sprintf("node-%04d", i), "sniff_nccl")
		}
		if err := UpsertNodeTestStates(ctx, pool, states); err != nil {
			t.Fatalf("UpsertNodeTestStates: %v", err)
		}
		got, err := GetNodeTestStates(ctx, pool)
		if err != nil {
			t.Fatalf("GetNodeTestStates: %v", err)
		}
		if len(got) != n {
			t.Fatalf("got %d states, want %d", len(got), n)
		}
	})

	t.Run("DuplicatePairInBatchFails", func(t *testing.T) {
		cleanupTables(t, pool)
		ctx := t.Context()

		// Inside one chunk.
		err := UpsertNodeTestStates(ctx, pool, []*NodeTestState{
			eligibleState("node-1", "sniff_nccl"),
			eligibleState("node-1", "sniff_nccl"),
		})
		if err == nil {
			t.Fatal("duplicate pair in one chunk did not error")
		}

		// Split across two chunks, where ON CONFLICT alone would silently
		// last-write-win instead of erroring.
		split := []*NodeTestState{eligibleState("node-dup", "sniff_nccl")}
		for i := 1; i < MaxWriteBatchSize; i++ {
			split = append(split, eligibleState(fmt.Sprintf("filler-%04d", i), "sniff_nccl"))
		}
		split = append(split, eligibleState("node-dup", "sniff_nccl"))
		if err = UpsertNodeTestStates(ctx, pool, split); err == nil {
			t.Fatal("duplicate pair split across chunks did not error")
		}

		// Nothing from either rejected batch may have landed.
		got, err := GetNodeTestStates(ctx, pool)
		if err != nil {
			t.Fatalf("GetNodeTestStates: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("rejected batches wrote %d rows", len(got))
		}
	})

	t.Run("TenantIsolation", func(t *testing.T) {
		cleanupTables(t, pool)
		defaultCtx := t.Context()
		otherCtx := tenantcontext.WithTenantUUIDInContext(context.Background(), otherTenantUUID)

		if _, err := InsertDispatcherEvents(otherCtx, pool, []*DispatcherEvent{nodeEvent("node-b", "sniff_nccl", 0)}); err != nil {
			t.Fatalf("insert events for other tenant: %v", err)
		}
		if err := UpsertNodeTestStates(otherCtx, pool, []*NodeTestState{eligibleState("node-b", "sniff_nccl")}); err != nil {
			t.Fatalf("upsert states for other tenant: %v", err)
		}
		if err := UpsertNodeTestStates(defaultCtx, pool, []*NodeTestState{eligibleState("node-a", "sniff_nccl")}); err != nil {
			t.Fatalf("upsert states for default tenant: %v", err)
		}

		defaultStates, err := GetNodeTestStates(defaultCtx, pool)
		if err != nil {
			t.Fatalf("GetNodeTestStates default tenant: %v", err)
		}
		if len(defaultStates) != 1 || defaultStates[NodeTestKey{Hostname: "node-a", TestName: "sniff_nccl"}] == nil {
			t.Errorf("default tenant sees %d states, want only node-a", len(defaultStates))
		}
		otherStates, err := GetNodeTestStates(otherCtx, pool)
		if err != nil {
			t.Fatalf("GetNodeTestStates other tenant: %v", err)
		}
		if len(otherStates) != 1 || otherStates[NodeTestKey{Hostname: "node-b", TestName: "sniff_nccl"}] == nil {
			t.Errorf("other tenant sees %d states, want only node-b", len(otherStates))
		}
	})

	t.Run("GetNodeTestStatesByTestAndHostsReadsOnlyTheChunk", func(t *testing.T) {
		cleanupTables(t, pool)
		ctx := t.Context()
		if err := UpsertNodeTestStates(ctx, pool, []*NodeTestState{
			eligibleState("node-1", "sniff_nccl"),
			eligibleState("node-2", "sniff_nccl"),
			eligibleState("node-3", "sniff_nccl"),
			eligibleState("node-1", "sniff_hpl"),
		}); err != nil {
			t.Fatalf("seed: %v", err)
		}
		// The same pair under another tenant must not leak into the chunk read.
		otherCtx := tenantcontext.WithTenantUUIDInContext(context.Background(), otherTenantUUID)
		if err := UpsertNodeTestStates(otherCtx, pool, []*NodeTestState{eligibleState("node-1", "sniff_nccl")}); err != nil {
			t.Fatalf("seed other tenant: %v", err)
		}

		got, err := GetNodeTestStatesByTestAndHosts(ctx, pool, "sniff_nccl", []string{"node-1", "node-3", "node-absent"})
		if err != nil {
			t.Fatalf("GetNodeTestStatesByTestAndHosts: %v", err)
		}
		if len(got) != 2 || got[NodeTestKey{Hostname: "node-1", TestName: "sniff_nccl"}] == nil || got[NodeTestKey{Hostname: "node-3", TestName: "sniff_nccl"}] == nil {
			t.Errorf("got %d rows %v, want exactly node-1 and node-3 for sniff_nccl", len(got), got)
		}

		empty, err := GetNodeTestStatesByTestAndHosts(ctx, pool, "sniff_nccl", nil)
		if err != nil || len(empty) != 0 {
			t.Errorf("no hosts: got %v %v, want an empty map without a query", empty, err)
		}
		if _, err := GetNodeTestStatesByTestAndHosts(ctx, pool, "", []string{"node-1"}); err == nil {
			t.Error("empty test name accepted")
		}
	})

	t.Run("GetDispatcherEventsByIDs", func(t *testing.T) {
		cleanupTables(t, pool)
		ctx := t.Context()
		ids, err := InsertDispatcherEvents(ctx, pool, []*DispatcherEvent{
			nodeEvent("node-1", "sniff_nccl", 0), nodeEvent("node-2", "sniff_nccl", 1),
		})
		if err != nil {
			t.Fatalf("InsertDispatcherEvents: %v", err)
		}
		// An id another tenant owns is a real row, so only the tenant
		// predicate keeps it out; the launch dedupe relies on that.
		otherCtx := tenantcontext.WithTenantUUIDInContext(context.Background(), otherTenantUUID)
		otherIDs, err := InsertDispatcherEvents(otherCtx, pool, []*DispatcherEvent{nodeEvent("node-9", "sniff_nccl", 9)})
		if err != nil {
			t.Fatalf("InsertDispatcherEvents other tenant: %v", err)
		}
		got, err := GetDispatcherEventsByIDs(ctx, pool, []int64{ids[1], otherIDs[0], ids[0] + 100_000})
		if err != nil {
			t.Fatalf("GetDispatcherEventsByIDs: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("got %d events %v, want only the tenant's existing id", len(got), got)
		}
		e := got[ids[1]]
		if e == nil || e.Hostname == nil || *e.Hostname != "node-2" || e.EventType != EventTypeLaunched || e.Details["seq"] != float64(1) {
			t.Errorf("event = %+v, want node-2 LAUNCHED with seq 1", e)
		}
		empty, err := GetDispatcherEventsByIDs(ctx, pool, nil)
		if err != nil || len(empty) != 0 {
			t.Errorf("nil ids: got %v %v, want an empty map", empty, err)
		}
	})

	t.Run("GetTickSummaryEventID", func(t *testing.T) {
		cleanupTables(t, pool)
		ctx := t.Context()
		at := time.Now().UTC().Truncate(time.Second)
		summary := &DispatcherEvent{
			OccurredAt: at, WorkflowID: "sniff-dispatcher-wf", RunID: "run-1",
			EventType: EventTypeTickSummary, Details: map[string]any{"exit": "complete"},
		}
		none, err := GetTickSummaryEventID(ctx, pool, "sniff-dispatcher-wf", "run-1", at)
		if err != nil || none != 0 {
			t.Fatalf("before any write: got %d %v, want 0 without an error", none, err)
		}
		ids, err := InsertDispatcherEvents(ctx, pool, []*DispatcherEvent{summary, nodeEvent("node-1", "sniff_nccl", 0)})
		if err != nil {
			t.Fatalf("seed: %v", err)
		}
		// The same tuple under another tenant is a different tick summary.
		otherCtx := tenantcontext.WithTenantUUIDInContext(context.Background(), otherTenantUUID)
		if _, err = InsertDispatcherEvents(otherCtx, pool, []*DispatcherEvent{summary}); err != nil {
			t.Fatalf("seed other tenant: %v", err)
		}

		got, err := GetTickSummaryEventID(ctx, pool, "sniff-dispatcher-wf", "run-1", at)
		if err != nil || got != ids[0] {
			t.Errorf("same run and tick: got %d %v, want the tenant's summary %d", got, err, ids[0])
		}
		otherRun, err := GetTickSummaryEventID(ctx, pool, "sniff-dispatcher-wf", "run-2", at)
		if err != nil || otherRun != 0 {
			t.Errorf("other run: got %d %v, want 0", otherRun, err)
		}
		otherTick, err := GetTickSummaryEventID(ctx, pool, "sniff-dispatcher-wf", "run-1", at.Add(-15*time.Minute))
		if err != nil || otherTick != 0 {
			t.Errorf("other tick: got %d %v, want 0", otherTick, err)
		}
	})

	t.Run("GetLatestTickSummary", func(t *testing.T) {
		cleanupTables(t, pool)
		ctx := t.Context()
		tickSummary := func(at time.Time, exit string) *DispatcherEvent {
			return &DispatcherEvent{
				OccurredAt: at, WorkflowID: "sniff-dispatcher-wf", RunID: "run-1",
				EventType: EventTypeTickSummary, Details: map[string]any{"exit": exit},
			}
		}
		none, err := GetLatestTickSummary(ctx, pool)
		if err != nil || none != nil {
			t.Fatalf("empty log: got %v %v, want nil without an error", none, err)
		}

		newest := time.Now().UTC().Truncate(time.Second)
		// The LAUNCHED event is newer than every tick summary and must not win.
		launched := nodeEvent("node-1", "sniff_nccl", 0)
		launched.OccurredAt = newest.Add(time.Minute)
		if _, err = InsertDispatcherEvents(ctx, pool, []*DispatcherEvent{
			tickSummary(newest.Add(-30*time.Minute), "older"),
			tickSummary(newest, "newest"),
			launched,
		}); err != nil {
			t.Fatalf("seed: %v", err)
		}
		otherCtx := tenantcontext.WithTenantUUIDInContext(context.Background(), otherTenantUUID)
		if _, err = InsertDispatcherEvents(otherCtx, pool, []*DispatcherEvent{tickSummary(newest.Add(time.Hour), "other tenant")}); err != nil {
			t.Fatalf("seed other tenant: %v", err)
		}

		got, err := GetLatestTickSummary(ctx, pool)
		if err != nil {
			t.Fatalf("GetLatestTickSummary: %v", err)
		}
		if got == nil || !got.OccurredAt.Equal(newest) || got.Details["exit"] != "newest" {
			t.Errorf("got %+v, want the tenant's newest TICK_SUMMARY at %v", got, newest)
		}
	})

	t.Run("GetLatestLaunchTimesPicksNewestLaunchPerPair", func(t *testing.T) {
		cleanupTables(t, pool)
		ctx := t.Context()

		base := time.Now().UTC().Truncate(time.Second)
		since := base.Add(-24 * time.Hour)
		none, err := GetLatestLaunchTimes(ctx, pool, nil, since)
		if err != nil || len(none) != 0 {
			t.Fatalf("no pairs: got %v %v, want an empty map without a query", none, err)
		}

		at := func(hostname, test string, eventType EventType, ago time.Duration) *DispatcherEvent {
			e := nodeEvent(hostname, test, 0)
			e.EventType = eventType
			e.OccurredAt = base.Add(-ago)
			return e
		}
		if _, err = InsertDispatcherEvents(ctx, pool, []*DispatcherEvent{
			at("node-1", "sniff_nccl", EventTypeLaunched, 2*time.Hour),
			at("node-1", "sniff_nccl", EventTypeLaunched, time.Hour),
			// Newer than every launch, but not a launch: must not win.
			at("node-1", "sniff_nccl", EventTypeDispositionChanged, 30*time.Minute),
			// Same node, other test: keyed apart.
			at("node-1", "sniff_dcgm", EventTypeLaunched, 10*time.Minute),
			at("node-2", "sniff_nccl", EventTypeLaunched, 3*time.Hour),
			// Launched before the window: a run that old is relaunched, not queued.
			at("node-4", "sniff_nccl", EventTypeLaunched, 48*time.Hour),
		}); err != nil {
			t.Fatalf("seed: %v", err)
		}
		otherCtx := tenantcontext.WithTenantUUIDInContext(context.Background(), otherTenantUUID)
		if _, err = InsertDispatcherEvents(otherCtx, pool, []*DispatcherEvent{at("node-1", "sniff_nccl", EventTypeLaunched, time.Minute)}); err != nil {
			t.Fatalf("seed other tenant: %v", err)
		}

		got, err := GetLatestLaunchTimes(ctx, pool, []NodeTestKey{
			{Hostname: "node-1", TestName: "sniff_nccl"},
			{Hostname: "node-2", TestName: "sniff_nccl"},
			{Hostname: "node-3", TestName: "sniff_nccl"}, // never launched
			{Hostname: "node-4", TestName: "sniff_nccl"}, // launched outside the window
		}, since)
		if err != nil {
			t.Fatalf("GetLatestLaunchTimes: %v", err)
		}
		want := map[NodeTestKey]time.Time{
			{Hostname: "node-1", TestName: "sniff_nccl"}: base.Add(-time.Hour),
			{Hostname: "node-2", TestName: "sniff_nccl"}: base.Add(-3 * time.Hour),
		}
		if len(got) != len(want) {
			t.Fatalf("got %d pairs %v, want %d: the unlaunched pair, the out-of-window launch and the unrequested test must be absent", len(got), got, len(want))
		}
		for key, wantAt := range want {
			if !got[key].Equal(wantAt) {
				t.Errorf("%v: got %v, want %v", key, got[key], wantAt)
			}
		}
	})

	t.Run("WriteWithinSingleTransaction", func(t *testing.T) {
		cleanupTables(t, pool)
		ctx := t.Context()

		// The MR that wires the dispatcher writes both tables in one
		// transaction; this pins the pgConn seam it relies on.
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		defer tx.Rollback(ctx)

		ids, err := InsertDispatcherEvents(ctx, tx, []*DispatcherEvent{nodeEvent("node-1", "sniff_nccl", 0)})
		if err != nil {
			t.Fatalf("insert events in tx: %v", err)
		}
		state := eligibleState("node-1", "sniff_nccl")
		state.LastEventID = &ids[0]
		if err = UpsertNodeTestStates(ctx, tx, []*NodeTestState{state}); err != nil {
			t.Fatalf("upsert states in tx: %v", err)
		}
		if err = tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}

		got, err := GetNodeTestStates(ctx, pool)
		if err != nil {
			t.Fatalf("GetNodeTestStates: %v", err)
		}
		s := got[state.Key()]
		if s == nil || s.LastEventID == nil || *s.LastEventID != ids[0] {
			t.Errorf("state not linked to event written in the same transaction: %+v", s)
		}
	})
}
