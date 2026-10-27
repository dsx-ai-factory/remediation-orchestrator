// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sniff

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

// coverageRow is an observation the way the dispatcher builds one: hosts
// prefixed "known-" carry the registry id the tick looked up, the rest carry
// none, the way the registry answers only for nodes it has a row for.
func coverageRow(hostname string, disposition Disposition) CoverageRow {
	row := CoverageRow{Hostname: hostname, Disposition: disposition, Bucket: "fresh_pass"}
	if strings.HasPrefix(hostname, "known-") {
		row.DatacenterNodeID = "S" + hostname
	}
	return row
}

type storedEvent struct {
	Type     EventType
	Hostname *string
	Details  map[string]any
}

func readEvent(t *testing.T, pool *pgxpool.Pool, id int64) storedEvent {
	t.Helper()
	var e storedEvent
	if err := pool.QueryRow(t.Context(), `
		SELECT event_type, hostname, details FROM screentest_sniff_dispatcher_events WHERE id = @id
	`, pgx.NamedArgs{"id": id}).Scan(&e.Type, &e.Hostname, &e.Details); err != nil {
		t.Fatalf("read event %d: %v", id, err)
	}
	return e
}

func countEvents(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM screentest_sniff_dispatcher_events`).Scan(&n); err != nil {
		t.Fatalf("count events: %v", err)
	}
	return n
}

func TestRecordCoverage(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	acts := NewActivities(pool)
	now := time.Now().UTC().Truncate(time.Millisecond)
	const test = "sniff_nccl"

	record := func(t *testing.T, rows []CoverageRow, launches []LaunchOutcome) *RecordCoverageResult {
		t.Helper()
		res, err := acts.RecordCoverage(t.Context(), RecordCoverageArgs{
			TestName: test, OccurredAt: now, Rows: rows, Launches: launches,
		})
		if err != nil {
			t.Fatalf("RecordCoverage: %v", err)
		}
		return res
	}
	snapshot := func(t *testing.T) map[NodeTestKey]*NodeTestState {
		t.Helper()
		got, err := GetNodeTestStates(t.Context(), pool)
		if err != nil {
			t.Fatalf("GetNodeTestStates: %v", err)
		}
		return got
	}
	key := func(host string) NodeTestKey { return NodeTestKey{Hostname: host, TestName: test} }

	t.Run("FirstTickWritesRowsAndNoEvents", func(t *testing.T) {
		cleanupTables(t, pool)
		res := record(t, []CoverageRow{
			coverageRow("known-a", DispositionEligible),
			coverageRow("known-b", DispositionDrained),
			coverageRow("stray-c", DispositionNotInRegistry),
		}, nil)
		if res.RowsWritten != 3 || res.EventsWritten != 0 {
			t.Fatalf("first tick: rows=%d events=%d, want 3/0", res.RowsWritten, res.EventsWritten)
		}
		got := snapshot(t)
		if len(got) != 3 {
			t.Fatalf("snapshot has %d rows, want 3", len(got))
		}
		if a := got[key("known-a")]; a.DatacenterNodeID == nil || *a.DatacenterNodeID != "Sknown-a" {
			t.Errorf("known-a datacenter_node_id = %v, want the id the tick carried", a.DatacenterNodeID)
		}
		if c := got[key("stray-c")]; c.DatacenterNodeID != nil {
			t.Errorf("stray-c datacenter_node_id = %q, want NULL for a node the tick had no id for", *c.DatacenterNodeID)
		}
	})

	t.Run("DispositionChangeWritesOneEventAndLinksTheRow", func(t *testing.T) {
		cleanupTables(t, pool)
		record(t, []CoverageRow{coverageRow("known-a", DispositionEligible), coverageRow("known-b", DispositionEligible)}, nil)

		drained := coverageRow("known-a", DispositionDrained)
		drained.EligibilityReason = "DRAIN"
		res := record(t, []CoverageRow{drained, coverageRow("known-b", DispositionEligible)}, nil)
		if res.EventsWritten != 1 || res.RowsWritten != 1 {
			t.Fatalf("drain tick: events=%d rows=%d, want 1/1 (known-b unchanged)", res.EventsWritten, res.RowsWritten)
		}
		a := snapshot(t)[key("known-a")]
		if a.LastEventID == nil {
			t.Fatal("drained row has no last_event_id")
		}
		e := readEvent(t, pool, *a.LastEventID)
		if e.Type != EventTypeDispositionChanged || e.Hostname == nil || *e.Hostname != "known-a" ||
			e.Details["from"] != "eligible" || e.Details["to"] != "drained" || e.Details["reason"] != "DRAIN" {
			t.Errorf("event = %+v, want DISPOSITION_CHANGED eligible->drained on known-a", e)
		}
	})

	t.Run("ReplayingTheSameTickWritesNothing", func(t *testing.T) {
		cleanupTables(t, pool)
		rows := []CoverageRow{coverageRow("known-a", DispositionEligible), coverageRow("known-b", DispositionReserved)}
		launches := []LaunchOutcome{
			{Hostname: "known-a", WorkflowID: "wf-a", RunID: "run-a"},
			{Hostname: "known-b", Error: "rejected"},
		}
		record(t, rows, launches)
		before := snapshot(t)
		eventsBefore := countEvents(t, pool)

		// A Temporal retry after a committed transaction lands here with the
		// identical arguments, launches included.
		res := record(t, rows, launches)
		if res.EventsWritten != 0 || res.RowsWritten != 0 {
			t.Fatalf("replay: events=%d rows=%d, want 0/0", res.EventsWritten, res.RowsWritten)
		}
		if n := countEvents(t, pool); n != eventsBefore {
			t.Errorf("replay grew the event log from %d to %d", eventsBefore, n)
		}
		after := snapshot(t)
		for k, b := range before {
			if !after[k].UpdatedAt.Equal(b.UpdatedAt) {
				t.Errorf("%s: replay moved updated_at", k.Hostname)
			}
			if *after[k].LastEventID != *b.LastEventID {
				t.Errorf("%s: replay moved last_event_id from %d to %d", k.Hostname, *b.LastEventID, *after[k].LastEventID)
			}
		}

		// The same launch on a later tick is a new launch, not a replay.
		later := RecordCoverageArgs{TestName: test, OccurredAt: now.Add(15 * time.Minute), Rows: rows, Launches: launches}
		res2, err := acts.RecordCoverage(t.Context(), later)
		if err != nil {
			t.Fatalf("later tick: %v", err)
		}
		if res2.EventsWritten != 2 {
			t.Errorf("later tick wrote %d events, want 2 new launch events", res2.EventsWritten)
		}
	})

	t.Run("VerdictSurvivesATickThatCarriesNone", func(t *testing.T) {
		cleanupTables(t, pool)
		verdictAt := now.Add(-6 * time.Hour)
		withVerdict := coverageRow("known-a", DispositionEligible)
		withVerdict.LatestVerdict = VerdictPassed
		withVerdict.LatestVerdictAt = &verdictAt
		record(t, []CoverageRow{withVerdict}, nil)

		// Next tick the latest event is the RUNNING the launch wrote, so the
		// dispatcher's single read carries no verdict for the pair.
		res := record(t, []CoverageRow{coverageRow("known-a", DispositionEligible)}, nil)
		if res.RowsWritten != 0 {
			t.Errorf("rows=%d, want 0: a hidden verdict is not a change", res.RowsWritten)
		}
		a := snapshot(t)[key("known-a")]
		if a.LatestVerdict == nil || *a.LatestVerdict != VerdictPassed || a.LatestVerdictAt == nil || !a.LatestVerdictAt.Equal(verdictAt) {
			t.Errorf("verdict after a verdict-less tick = %v %v, want PASSED at %v", a.LatestVerdict, a.LatestVerdictAt, verdictAt)
		}

		// A new verdict does replace it.
		newAt := now.Add(-1 * time.Hour)
		failed := coverageRow("known-a", DispositionEligible)
		failed.LatestVerdict = VerdictFailed
		failed.LatestVerdictAt = &newAt
		record(t, []CoverageRow{failed}, nil)
		if a := snapshot(t)[key("known-a")]; a.LatestVerdict == nil || *a.LatestVerdict != VerdictFailed {
			t.Errorf("new verdict not stored: %v", a.LatestVerdict)
		}
	})

	t.Run("RowCapIsEnforcedBeforeWriting", func(t *testing.T) {
		cleanupTables(t, pool)
		rows := make([]CoverageRow, CoverageChunkMaxRows+1)
		for i := range rows {
			rows[i] = coverageRow(fmt.Sprintf("known-%05d", i), DispositionEligible)
		}
		_, err := acts.RecordCoverage(t.Context(), RecordCoverageArgs{TestName: test, OccurredAt: now, Rows: rows})
		if err == nil || !strings.Contains(err.Error(), "row limit") {
			t.Fatalf("error = %v, want the row limit rejection", err)
		}
		if got := snapshot(t); len(got) != 0 {
			t.Errorf("rejected call wrote %d rows", len(got))
		}
	})

	t.Run("LaunchesWriteEventsAndLinkRows", func(t *testing.T) {
		cleanupTables(t, pool)
		res := record(t,
			[]CoverageRow{coverageRow("known-a", DispositionEligible), coverageRow("known-b", DispositionEligible)},
			[]LaunchOutcome{
				{Hostname: "known-a", WorkflowID: "wf-a", RunID: "run-a", DryRun: true},
				{Hostname: "known-b", Error: "node not current in registry"},
			})
		if res.EventsWritten != 2 {
			t.Fatalf("events=%d, want 2", res.EventsWritten)
		}
		got := snapshot(t)
		a := readEvent(t, pool, *got[key("known-a")].LastEventID)
		if a.Type != EventTypeLaunched || a.Details["workflow_id"] != "wf-a" || a.Details["run_id"] != "run-a" || a.Details["dry_run"] != true {
			t.Errorf("known-a event = %+v, want LAUNCHED wf-a/run-a dry_run", a)
		}
		b := readEvent(t, pool, *got[key("known-b")].LastEventID)
		if b.Type != EventTypeLaunchFailed || b.Details["error"] != "node not current in registry" {
			t.Errorf("known-b event = %+v, want LAUNCH_FAILED with the rejection", b)
		}
	})

	t.Run("UndrainAndLaunchInOneTickPointAtTheLaunch", func(t *testing.T) {
		cleanupTables(t, pool)
		record(t, []CoverageRow{coverageRow("known-a", DispositionDrained)}, nil)
		res := record(t,
			[]CoverageRow{coverageRow("known-a", DispositionEligible)},
			[]LaunchOutcome{{Hostname: "known-a", WorkflowID: "wf-a", RunID: "run-a"}})
		if res.EventsWritten != 2 {
			t.Fatalf("events=%d, want DISPOSITION_CHANGED plus LAUNCHED", res.EventsWritten)
		}
		last := readEvent(t, pool, *snapshot(t)[key("known-a")].LastEventID)
		if last.Type != EventTypeLaunched {
			t.Errorf("last_event_id points at %s, want LAUNCHED", last.Type)
		}
	})

	t.Run("KeepsStoredNodeIDWhenTickHasNone", func(t *testing.T) {
		cleanupTables(t, pool)
		withID := coverageRow("stray-c", DispositionEligible)
		withID.DatacenterNodeID = "S-from-status"
		record(t, []CoverageRow{withID}, nil)

		// Next tick the status row is gone and the registry no longer answers
		// for the host; the id we already stored is still true of that node.
		res := record(t, []CoverageRow{coverageRow("stray-c", DispositionEligible)}, nil)
		if res.RowsWritten != 0 {
			t.Errorf("rows=%d, want 0: carrying the id forward is not a change", res.RowsWritten)
		}
		if c := snapshot(t)[key("stray-c")]; c.DatacenterNodeID == nil || *c.DatacenterNodeID != "S-from-status" {
			t.Errorf("datacenter_node_id = %v, want the stored S-from-status", c.DatacenterNodeID)
		}
	})

	t.Run("RejectsBadInputBeforeWriting", func(t *testing.T) {
		cleanupTables(t, pool)
		cases := map[string]RecordCoverageArgs{
			"no test name":   {OccurredAt: now, Rows: []CoverageRow{coverageRow("known-a", DispositionEligible)}},
			"no occurred_at": {TestName: test, Rows: []CoverageRow{coverageRow("known-a", DispositionEligible)}},
			"duplicate host": {TestName: test, OccurredAt: now, Rows: []CoverageRow{coverageRow("known-a", DispositionEligible), coverageRow("known-a", DispositionDrained)}},
			"unknown disposition": {TestName: test, OccurredAt: now, Rows: []CoverageRow{
				{Hostname: "known-a", Disposition: "on-vacation", Bucket: "fresh_pass"},
			}},
			"verdict without time": {TestName: test, OccurredAt: now, Rows: []CoverageRow{
				{Hostname: "known-a", Disposition: DispositionEligible, Bucket: "fresh_pass", LatestVerdict: VerdictPassed},
			}},
			"launch for host not in tick": {
				TestName: test, OccurredAt: now,
				Rows:     []CoverageRow{coverageRow("known-a", DispositionEligible)},
				Launches: []LaunchOutcome{{Hostname: "known-z", WorkflowID: "wf"}},
			},
			"duplicate launch host": {
				TestName: test, OccurredAt: now,
				Rows:     []CoverageRow{coverageRow("known-a", DispositionEligible)},
				Launches: []LaunchOutcome{{Hostname: "known-a", WorkflowID: "wf-1"}, {Hostname: "known-a", WorkflowID: "wf-2"}},
			},
		}
		for name, args := range cases {
			if _, err := acts.RecordCoverage(t.Context(), args); err == nil {
				t.Errorf("%s: accepted", name)
			}
		}
		if n := countEvents(t, pool); n != 0 {
			t.Errorf("rejected calls wrote %d events", n)
		}
		if got := snapshot(t); len(got) != 0 {
			t.Errorf("rejected calls wrote %d rows", len(got))
		}
	})

	t.Run("TickSummaryIsTickScoped", func(t *testing.T) {
		cleanupTables(t, pool)
		res, err := acts.RecordTickSummary(t.Context(), RecordTickSummaryArgs{
			OccurredAt: now,
			Details:    map[string]any{"launched": 3, "held_back": 12, "dry_run": true},
		})
		if err != nil {
			t.Fatalf("RecordTickSummary: %v", err)
		}
		e := readEvent(t, pool, res.EventID)
		if e.Type != EventTypeTickSummary || e.Hostname != nil || e.Details["held_back"] != float64(12) {
			t.Errorf("event = %+v, want a TICK_SUMMARY with no hostname and held_back=12", e)
		}
	})

	t.Run("TickSummaryReplayWritesNothing", func(t *testing.T) {
		cleanupTables(t, pool)
		args := RecordTickSummaryArgs{OccurredAt: now, Details: map[string]any{"launched": 3}}
		first, err := acts.RecordTickSummary(t.Context(), args)
		if err != nil {
			t.Fatalf("RecordTickSummary: %v", err)
		}
		// A Temporal retry after the insert committed arrives with the same
		// arguments and must hand back the row it already wrote.
		again, err := acts.RecordTickSummary(t.Context(), args)
		if err != nil {
			t.Fatalf("RecordTickSummary replay: %v", err)
		}
		if n := countEvents(t, pool); again.EventID != first.EventID || n != 1 {
			t.Errorf("replay: event ids %d then %d with %d events, want the same id and one event", first.EventID, again.EventID, n)
		}
		// The next tick is a new summary.
		later, err := acts.RecordTickSummary(t.Context(), RecordTickSummaryArgs{OccurredAt: now.Add(15 * time.Minute), Details: args.Details})
		if err != nil {
			t.Fatalf("RecordTickSummary later tick: %v", err)
		}
		if n := countEvents(t, pool); later.EventID == first.EventID || n != 2 {
			t.Errorf("later tick: event id %d after %d with %d events, want a new id and two events", later.EventID, first.EventID, n)
		}
	})

	t.Run("ManyRowsCrossTheWriteChunkBoundary", func(t *testing.T) {
		cleanupTables(t, pool)
		// Past the store's write chunk, under the activity's row cap.
		n := MaxWriteBatchSize + 7
		rows := make([]CoverageRow, n)
		for i := range rows {
			rows[i] = coverageRow(fmt.Sprintf("known-%04d", i), DispositionEligible)
		}
		if res := record(t, rows, nil); res.RowsWritten != n {
			t.Fatalf("rows=%d, want %d", res.RowsWritten, n)
		}
		for i := range rows {
			rows[i].Disposition = DispositionDrained
		}
		if res := record(t, rows, nil); res.EventsWritten != n {
			t.Fatalf("events=%d, want one DISPOSITION_CHANGED per row", res.EventsWritten)
		}
	})
}
