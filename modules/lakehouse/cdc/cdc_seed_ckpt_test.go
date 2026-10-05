// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cdc

// cdc_seed_ckpt_test.go — the per-table/per-chunk seed checkpoints
// (cdc_seed_ckpt.go) against the in-memory store fixture:
//
//  1. resume skips done tables;
//  2. resume of an in-progress table starts strictly after the recorded
//     boundary (the cursor round-trips exactly, so no earlier chunk re-reads);
//  3. corrupt/missing/mismatched checkpoint state ⇒ full re-seed, NO error
//     (fail-open — correctness always rests on the dedup views);
//  4. a fresh run namespace carries no stale checkpoints.

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
)

func testCheckpointer(t *testing.T, runID string) (*seedCheckpointer, changeLog) {
	t.Helper()
	cs := newMemStore()
	cl, err := cs.changeLogFor(runID)
	if err != nil {
		t.Fatal(err)
	}
	return newSeedCheckpointer(cl, slogt.New(t)), cl
}

// (1) Done markers: finished tables are skipped on resume, unfinished ones run.
func TestSeedCheckpointSkipsDoneTables(t *testing.T) {
	ctx := context.Background()
	ck, cl := testCheckpointer(t, "20260909T000000Z")

	plans := []*tablePlan{
		{srcTable: "script_workflow_events", keyCols: []string{"id"}},
		{srcTable: "script_workflow_runs", keyCols: []string{"id"}},
		{srcTable: "db_version"},
	}
	ck.markDone(ctx, "script_workflow_events", 1234567)
	ck.markDone(ctx, "db_version", 1)

	done := ck.doneTables(ctx)
	todo := seedPlansToRun(plans, done)
	if len(todo) != 1 || todo[0].srcTable != "script_workflow_runs" {
		t.Fatalf("plans to run = %v, want only script_workflow_runs", todo)
	}

	// markDone also drops the table's obsolete hwm.
	ck.saveHWM(ctx, plans[1], []any{int64(5)}, 5)
	ck.markDone(ctx, "script_workflow_runs", 10)
	keys, err := cl.List(ctx, seedCkptPrefix)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if k == seedHWMKey("script_workflow_runs") {
			t.Fatalf("hwm survived markDone: %v", keys)
		}
	}
	if got := ck.doneTables(ctx); len(got) != 3 {
		t.Fatalf("doneTables = %v, want all 3", got)
	}
}

// (2) The chunk boundary round-trips EXACTLY across a restart — every key
// component type the seeder's keyset cursor can carry (bigint, text,
// timestamptz, uuid, and the rest) — so the resumed keyset predicate
// `(k...) > (cursor...)` starts strictly after the last flushed chunk and
// never re-reads earlier ones. Also: a later chunk's hwm supersedes an
// earlier one.
func TestSeedCheckpointResumeAfterBoundary(t *testing.T) {
	ctx := context.Background()
	ck, _ := testCheckpointer(t, "20260909T000000Z")

	at := time.Date(2026, 9, 8, 23, 42, 7, 123456000, time.UTC)
	uid := [16]byte{0xde, 0xad, 0xbe, 0xef, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 0xa, 0xb}
	p := &tablePlan{
		srcTable: "script_workflow_events",
		keyCols:  []string{"id", "name", "created_at", "tenant_uuid", "score", "ok", "blob"},
	}
	first := []any{int64(1_000_000), "chunk-1", at.Add(-time.Hour), uid, 1.5, false, []byte{1}}
	ck.saveHWM(ctx, p, first, 1_000_000)
	boundary := []any{int64(2_500_000), "wf/name with spaces", at, uid, 2.75, true, []byte{0xff, 0x00}}
	ck.saveHWM(ctx, p, boundary, 2_500_000)

	cur, rows, ok := ck.loadHWM(ctx, p)
	if !ok {
		t.Fatal("loadHWM not ok, want a resumable cursor")
	}
	if rows != 2_500_000 {
		t.Fatalf("rows = %d, want the LATEST boundary's 3900000", rows)
	}
	if len(cur) != len(p.keyCols) {
		t.Fatalf("cursor len %d != key cols %d — would not slot into the keyset predicate", len(cur), len(p.keyCols))
	}
	for i := range boundary {
		// time.Time compares by instant (internal representations may differ
		// harmlessly across a format/parse round-trip); everything else exactly.
		if bt, isTime := boundary[i].(time.Time); isTime {
			ct, ok := cur[i].(time.Time)
			if !ok || !ct.Equal(bt) {
				t.Fatalf("cursor[%d] time round-trip: got %#v, want %v", i, cur[i], bt)
			}
			continue
		}
		if !reflect.DeepEqual(cur[i], boundary[i]) {
			t.Fatalf("cursor[%d] round-trip: got %#v, want %#v", i, cur[i], boundary[i])
		}
	}
	// The resumed cursor drives the SAME predicate shape the in-memory loop uses.
	if got := seedChunkWhere(p, true); got == "" || got == seedChunkWhere(p, false) {
		t.Fatalf("cursor chunk WHERE missing keyset predicate: %q", got)
	}
}

// (3) Fail-open: corrupt, missing, or mismatched checkpoint state means
// "re-seed from row 0" — never an error, never a crash.
func TestSeedCheckpointCorruptOrMissingFailsOpen(t *testing.T) {
	ctx := context.Background()
	ck, cl := testCheckpointer(t, "20260909T000000Z")
	p := &tablePlan{srcTable: "events", keyCols: []string{"id"}}

	// Missing hwm (the common fresh-table case).
	if _, _, ok := ck.loadHWM(ctx, p); ok {
		t.Fatal("missing hwm must not resume")
	}
	// Unparseable JSON.
	if err := cl.Put(ctx, seedHWMKey("events"), []byte("not json")); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := ck.loadHWM(ctx, p); ok {
		t.Fatal("corrupt hwm must not resume")
	}
	// Version mismatch.
	if err := cl.Put(ctx, seedHWMKey("events"),
		[]byte(`{"version":99,"key_cols":["id"],"cursor":[{"t":"i","v":"5"}],"rows":5}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := ck.loadHWM(ctx, p); ok {
		t.Fatal("future-version hwm must not resume")
	}
	// Key-shape mismatch (table re-planned with a different key).
	ck.saveHWM(ctx, &tablePlan{srcTable: "events", keyCols: []string{"a", "b"}}, []any{int64(1), "x"}, 1)
	if _, _, ok := ck.loadHWM(ctx, p); ok {
		t.Fatal("key-cols mismatch must not resume")
	}
	// Undecodable cursor component.
	if err := cl.Put(ctx, seedHWMKey("events"),
		[]byte(`{"version":1,"key_cols":["id"],"cursor":[{"t":"i","v":"not-a-number"}],"rows":5}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := ck.loadHWM(ctx, p); ok {
		t.Fatal("undecodable cursor must not resume")
	}
	// Unsupported boundary type: saveHWM declines to write (fail-open), so the
	// pre-existing junk still doesn't resume and nothing panics.
	ck.saveHWM(ctx, p, []any{struct{ X int }{1}}, 7)
	if _, _, ok := ck.loadHWM(ctx, p); ok {
		t.Fatal("unsupported cursor type must not produce a resumable hwm")
	}
	// Junk under seed/ must not confuse the done-marker listing.
	if err := cl.Put(ctx, seedCkptPrefix+"garbage", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := cl.Put(ctx, seedCkptPrefix+".done", []byte("x")); err != nil { // empty table name
		t.Fatal(err)
	}
	if done := ck.doneTables(ctx); len(done) != 0 {
		t.Fatalf("doneTables = %v, want none from junk keys", done)
	}

	// A nil checkpointer (change-log unavailable) no-ops everywhere.
	var nilCk *seedCheckpointer
	if done := nilCk.doneTables(ctx); done != nil {
		t.Fatalf("nil checkpointer doneTables = %v, want nil", done)
	}
	if _, _, ok := nilCk.loadHWM(ctx, p); ok {
		t.Fatal("nil checkpointer must not resume")
	}
	nilCk.saveHWM(ctx, p, []any{int64(1)}, 1) // must not panic
	nilCk.markDone(ctx, "events", 1)          // must not panic
}

// (4) Checkpoints are run-namespaced: a fresh run (new runID namespace) sees
// none of the previous run's markers, and run GC deletes them wholesale.
func TestSeedCheckpointFreshRunNamespaceIsClean(t *testing.T) {
	ctx := context.Background()
	cs := newMemStore()
	p := &tablePlan{srcTable: "events", keyCols: []string{"id"}}

	clA, err := cs.changeLogFor("20260908T164200Z")
	if err != nil {
		t.Fatal(err)
	}
	ckA := newSeedCheckpointer(clA, slogt.New(t))
	ckA.markDone(ctx, "script_workflow_runs", 42)
	ckA.saveHWM(ctx, p, []any{int64(2_500_000)}, 2_500_000)

	clB, err := cs.changeLogFor("20260909T000000Z")
	if err != nil {
		t.Fatal(err)
	}
	ckB := newSeedCheckpointer(clB, slogt.New(t))
	if done := ckB.doneTables(ctx); len(done) != 0 {
		t.Fatalf("fresh run sees stale done markers: %v", done)
	}
	if _, _, ok := ckB.loadHWM(ctx, p); ok {
		t.Fatal("fresh run sees a stale hwm")
	}

	// Run GC (deleteRun) removes the old run's checkpoints with the namespace.
	if derr := cs.deleteRun(ctx, "20260908T164200Z"); derr != nil {
		t.Fatal(derr)
	}
	runs, err := cs.listRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0] != "20260909T000000Z" {
		t.Fatalf("runs after GC = %v", runs)
	}
}
