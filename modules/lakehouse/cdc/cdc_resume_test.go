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

import (
	"context"
	"log/slog"
	"reflect"
	"testing"
)

func TestManifestRoundTrip(t *testing.T) {
	ctx := context.Background()
	cs := newMemStore()

	// No manifest yet: nil, no error.
	m, err := readManifest(ctx, cs)
	if err != nil || m != nil {
		t.Fatalf("empty store: m=%v err=%v, want nil/nil", m, err)
	}

	want := &cdcManifest{
		RunID:         "20260702T190000Z",
		ConsistentLSN: "0/53C82000",
		SlotName:      "lakehouse_cdc_m1",
		SavedAt:       "2026-07-02T19:00:00Z",
	}
	if werr := writeManifest(ctx, cs, want); werr != nil {
		t.Fatal(werr)
	}
	got, gerr := readManifest(ctx, cs)
	if gerr != nil {
		t.Fatal(gerr)
	}
	if got == nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("round-trip = %+v, want %+v", got, want)
	}
}

func TestReadManifestCorrupt(t *testing.T) {
	ctx := context.Background()
	cs := newMemStore()
	if err := writeManifest(ctx, cs, &cdcManifest{RunID: "x"}); err != nil {
		t.Fatal(err)
	}
	// Corrupt it in place: readManifest must error, not return a zero manifest.
	if err := cs.writeState(ctx, cdcManifestFile, []byte("not json")); err != nil {
		t.Fatal(err)
	}
	m, err := readManifest(ctx, cs)
	if err == nil || m != nil {
		t.Fatalf("corrupt manifest: m=%v err=%v, want nil + error", m, err)
	}
}

// Review thread 2ba05272: run GC is fenced by the manifest and lives ONLY in
// the bootstrap path — consumers never GC, and a superseded caller deletes
// nothing.
func TestGCSupersededRunsFencedByManifest(t *testing.T) {
	ctx := context.Background()
	cs := newMemStore()
	c := &cdcController{mc: &ModuleConfig{}, logger: slog.Default(), st: cs}

	if err := writeManifest(ctx, cs, &cdcManifest{RunID: "current"}); err != nil {
		t.Fatal(err)
	}
	for _, run := range []string{"stale-run", "current"} {
		if _, err := cs.changeLogFor(run); err != nil { // materialize the run namespace
			t.Fatal(err)
		}
	}

	// A STALE caller (its run no longer in the manifest) must delete nothing.
	if err := c.gcSupersededRuns(ctx, "stale-run"); err == nil {
		t.Fatal("superseded caller must be refused")
	}
	if runs, _ := cs.listRuns(ctx); len(runs) != 2 {
		t.Fatalf("superseded caller deleted something: runs=%v", runs)
	}

	// The current run's GC prunes the stale namespace and spares the manifest.
	if err := c.gcSupersededRuns(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if b, _ := cs.readState(ctx, cdcManifestFile); b == nil {
		t.Fatal("GC removed the manifest (root blob)")
	}
	runs, _ := cs.listRuns(ctx)
	if len(runs) != 1 || runs[0] != "current" {
		t.Fatalf("after GC runs=%v, want [current] (stale-run pruned)", runs)
	}

	// The consumer constructor never GCs: a stale consumer opening its old
	// namespace must not touch the current one.
	if _, err := cs.changeLogFor("stale-run"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.newChangeLog(ctx, "stale-run"); err != nil {
		t.Fatal(err)
	}
	if runs, _ := cs.listRuns(ctx); len(runs) != 2 {
		t.Fatalf("newChangeLog GC'd a sibling namespace: runs=%v", runs)
	}
}

func TestPruneOrphanObjects(t *testing.T) {
	ctx := context.Background()
	d := newMemLog()
	// Gated txn (kept) + orphan data object without marker (pruned).
	if perr := d.Put(ctx, "txn/00000000000000000001.json", []byte("a")); perr != nil {
		t.Fatal(perr)
	}
	if merr := d.Put(ctx, "txn/00000000000000000001.done", nil); merr != nil {
		t.Fatal(merr)
	}
	if perr := d.Put(ctx, "txn/00000000000000000002.json", []byte("b")); perr != nil {
		t.Fatal(perr)
	}
	keys, lerr := d.List(ctx, "txn/")
	if lerr != nil {
		t.Fatal(lerr)
	}
	if got := pruneOrphanObjects(ctx, d, keys); got != 1 {
		t.Fatalf("pruned %d, want 1", got)
	}
	after, _ := d.List(ctx, "txn/")
	if len(after) != 2 { // gated .json + .done survive
		t.Fatalf("keys after prune = %v, want the gated pair only", after)
	}
}

func TestMaxChangeLogSeq(t *testing.T) {
	if got := maxChangeLogSeq(nil); got != 0 {
		t.Fatalf("empty = %d, want 0", got)
	}
	keys := []string{
		"txn/00000000000000000001.json",
		"txn/00000000000000000001.done",
		"txn/00000000000000000007.json", // data without marker (crash window) still counts
		"txn/00000000000000000003.json",
		"txn/00000000000000000003.done",
		"txn/garbage",
	}
	if got := maxChangeLogSeq(keys); got != 7 {
		t.Fatalf("max = %d, want 7", got)
	}
}
