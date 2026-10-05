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
	"testing"
)

// The store must keep root state blobs and run namespaces disjoint: listRuns
// never returns root blobs, deleteRun never touches them. (memStore is the
// test fixture; s3Store has the same contract.)
func TestMemStoreStateAndRuns(t *testing.T) {
	ctx := context.Background()
	cs := newMemStore()

	if data, err := cs.readState(ctx, "absent.json"); err != nil || data != nil {
		t.Fatalf("absent state: data=%v err=%v, want nil/nil", data, err)
	}
	if err := cs.writeState(ctx, "cdc_manifest.json", []byte(`{"run_id":"r1"}`)); err != nil {
		t.Fatal(err)
	}
	if data, err := cs.readState(ctx, "cdc_manifest.json"); err != nil || string(data) != `{"run_id":"r1"}` {
		t.Fatalf("state round-trip: %q err=%v", data, err)
	}

	// Two run namespaces with content.
	for _, run := range []string{"run-a", "run-b"} {
		cl, err := cs.changeLogFor(run)
		if err != nil {
			t.Fatal(err)
		}
		if err = cl.Put(ctx, "txn/00000001.json", []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := cs.listRuns(ctx)
	if err != nil || len(runs) != 2 {
		t.Fatalf("listRuns = %v err=%v, want the 2 runs (and never root blobs)", runs, err)
	}

	if err = cs.deleteRun(ctx, "run-a"); err != nil {
		t.Fatal(err)
	}
	runs, _ = cs.listRuns(ctx)
	if len(runs) != 1 || runs[0] != "run-b" {
		t.Fatalf("after deleteRun: %v, want [run-b]", runs)
	}
	if data, _ := cs.readState(ctx, "cdc_manifest.json"); data == nil {
		t.Fatal("deleteRun must not touch root state blobs")
	}

	// deleteState is idempotent.
	if err = cs.deleteState(ctx, "cdc_manifest.json"); err != nil {
		t.Fatal(err)
	}
	if err = cs.deleteState(ctx, "cdc_manifest.json"); err != nil {
		t.Fatalf("second delete must be a no-op, got %v", err)
	}

	// Run IDs that could escape the root are rejected.
	if err = cs.deleteRun(ctx, "../outside"); err == nil {
		t.Fatal("path-escaping runID must be rejected")
	}
}

// s3 key joining must preserve the STRING-prefix List semantics and
// keep run namespaces under the store prefix.
func TestS3StoreKeyJoin(t *testing.T) {
	s := &s3Store{bucket: "b", prefix: "cdc"}
	if got := s.key("cdc_manifest.json"); got != "cdc/cdc_manifest.json" {
		t.Fatalf("key with prefix = %q", got)
	}
	sNo := &s3Store{bucket: "b", prefix: ""}
	if got := sNo.key("cdc_manifest.json"); got != "cdc_manifest.json" {
		t.Fatalf("key without prefix = %q", got)
	}
	if _, err := s.changeLogFor("run/1"); err == nil {
		t.Fatal("slash in runID must be rejected")
	}
	cl, err := s.changeLogFor("20260709T000000Z")
	if err != nil {
		t.Fatal(err)
	}
	l := cl.(*s3Log)
	// String-prefix semantics: a partial object name is a valid List prefix.
	if got := l.full("txn/000000000000000001"); got != "cdc/20260709T000000Z/txn/000000000000000001" {
		t.Fatalf("full key = %q", got)
	}
}

// TestIsCDCRunID pins the run-namespace filter the real backends' listRuns
// apply (review 0fb6194a): only names this pipeline creates are runs — on a
// shared bucket with an empty prefix, anything else must never be handed to
// gcSupersededRuns for recursive deletion.
func TestIsCDCRunID(t *testing.T) {
	for _, ok := range []string{"20260824T185206Z", "19991231T235959Z"} {
		if !isCDCRunID(ok) {
			t.Errorf("isCDCRunID(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", "images", "team-data", "20260824", "20260824T185206", "20260824t185206z", "backup-20260824T185206Z", "20260824T185206Z/extra"} {
		if isCDCRunID(bad) {
			t.Errorf("isCDCRunID(%q) = true, want false", bad)
		}
	}
}
