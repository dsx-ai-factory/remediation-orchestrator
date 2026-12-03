// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

import "testing"

// The compaction read applies the job owner's day-sized thresholds in a fixed
// order: a held lock is RUNNING, no per-schema row is NOT_COVERED, an
// observation older than 36 h is STALE, no cutoff is WAITING, a hot table the
// last pass did not stamp is WINDOW_NOT_KEPT, otherwise OK; the age of the last
// rewrite alone never fails a schema.
func TestClassifyCompaction(t *testing.T) {
	cases := []struct {
		name string
		in   cdcCompactionStatus
		want string
	}{
		{"running", cdcCompactionStatus{Running: true, SchemaRow: true, UpdatedAgoHours: 1}, "RUNNING"},
		{"not covered", cdcCompactionStatus{SchemaRow: false}, "NOT_COVERED"},
		{"unreadable time", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: -1}, "UNKNOWN"},
		{"stale", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 40, CutoffLSN: 5}, "STALE"},
		{"waiting, no cutoff", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 0}, "WAITING"},
		{"waiting, reason", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 7, LastReason: "no table could answer for the window start"}, "WAITING"},
		{"window not kept", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 7, HotTablesMissedLast: []string{"datacenter_nodes"}}, "WINDOW_NOT_KEPT"},
		{"an empty hot table the job skips is not a missed pass", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 7, HotTables: []cdcCompactionHot{{Table: "kubernetes_nodes", LastReason: "empty table", MissedLastPass: false}}}, "OK"},
		{"a hot table with no row at all is absent, not missed", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 7, HotTablesAbsent: []string{"slurm_nodes", "slurm_nodes_partitions", "datacenter_nodes"}}, "OK"},
		{"old compacted_at alone is fine", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 7, LastCompactedAgoHours: 240}, "OK"},
		{"ok", cdcCompactionStatus{SchemaRow: true, UpdatedAgoHours: 2, CutoffLSN: 7, TablesVisited: 90, TablesCompactedLast: 12, RewritesTotal: 40, LastCompactedAgoHours: 5}, "OK"},
	}
	for _, c := range cases {
		if got, _ := classifyCompaction(&c.in); got != c.want {
			t.Errorf("%s: classifyCompaction = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestHotTableSkippedByDesign(t *testing.T) {
	if !hotTableSkippedByDesign(cdcCompactionHot{Table: "kubernetes_nodes", LastReason: "empty table", MissedLastPass: true}) {
		t.Fatal("an empty table the job skips before its statements run must not count as a missed pass")
	}
	for _, r := range []string{"no v_bg view (not a keyed pipeline table)", "singleton table (no key)"} {
		if !hotTableSkippedByDesign(cdcCompactionHot{Table: "x", LastReason: r, MissedLastPass: true}) {
			t.Fatalf("%q is a pre-statement outcome the job never re-stamps; it must not count as a missed pass", r)
		}
	}
	if hotTableSkippedByDesign(cdcCompactionHot{Table: "slurm_nodes", LastReason: "below threshold: ~0 of 783 rows below cutoff removable", MissedLastPass: true}) {
		t.Fatal("a table the pass visited and skipped on its threshold is stamped each pass; an old row there is a missed pass")
	}
}
