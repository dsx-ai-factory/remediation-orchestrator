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

// Second-pass review follow-ups: segment-buffer capacity is not pinned by an
// oversize transaction and is untouched with coalescing off; the prefetch
// window counts the payload being applied; the linger never stages or confirms
// a transaction still in flight; a failed standby send after a successful
// stage surfaces without re-confirming.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pglogrepl"
)

// --- 1. segment buffer capacity ------------------------------------------------------

func TestSegmentBufferReleasesOversizeCapacity(t *testing.T) {
	cl := newMemLog()
	st, _ := newTestStager(t, cl)
	st.segMaxBytes = 1024

	// Normal segments keep reusing their capacity.
	small := mkTxn(10, 15, 1)
	if err := stageOne(t, st, small); err != nil {
		t.Fatalf("stage small: %v", err)
	}
	if st.seg.buf.Cap() == 0 {
		t.Fatalf("normal-sized segment must keep its capacity for reuse")
	}
	if err := stageOne(t, st, small); err != nil {
		t.Fatalf("stage small again: %v", err)
	}

	// One oversize transaction (far beyond retainFactor × cap) forms its own
	// segment; after the close the backing array is gone.
	big := mkTxn(20, 25, 2)
	big.Changes[0].New["blob"] = strings.Repeat("x", 64*1024)
	if err := stageOne(t, st, big); err != nil {
		t.Fatalf("stage big: %v", err)
	}
	if got := st.seg.buf.Cap(); got > cdcSegmentRetainFactor*st.segMaxBytes {
		t.Fatalf("retained capacity %d after an oversize segment, want <= %d", got, cdcSegmentRetainFactor*st.segMaxBytes)
	}
	if st.seq != 3 {
		t.Fatalf("seq = %d, want 3 segments", st.seq)
	}
}

func TestStagerCoalesceOffNeverTouchesSegmentBuffer(t *testing.T) {
	cl := newMemLog()
	st := newStager("", "slot", "pub", cl, 0, false, slog.Default())
	acks := 0
	st.standby = func(context.Context, pglogrepl.LSN) error { acks++; return nil }
	ctx := context.Background()
	for i := uint64(1); i <= 5; i++ {
		txn := mkTxn(i*10, i*10+5, int(i))
		txn.Changes[0].New["blob"] = strings.Repeat("y", 8*1024)
		if err := st.addTxn(ctx, &txn); err != nil {
			t.Fatalf("addTxn: %v", err)
		}
		if !st.seg.empty() || st.seg.buf.Cap() != 0 || st.seg.buf.Len() != 0 {
			t.Fatalf("segment buffer touched with coalescing off: n=%d cap=%d", st.seg.n, st.seg.buf.Cap())
		}
	}
	if acks != 5 || st.seq != 5 || st.confirmedLSN != 55 {
		t.Fatalf("acks=%d seq=%d confirmed=%d", acks, st.seq, st.confirmedLSN)
	}
	if _, err := cl.Read(ctx, txnDataKey(5)); err != nil {
		t.Fatalf("legacy object missing: %v", err)
	}
}

// --- 2. prefetch budget counts the payload being applied ---------------------------------

// gatedStream blocks every ingest until gate is closed and reports when the
// first ingest is in progress.
type gatedStream struct {
	gate    chan struct{}
	inside  chan struct{}
	entered atomic.Bool
	recs    atomic.Int32
}

func (g *gatedStream) IngestRecordOffset(interface{}) (int64, error) {
	if g.entered.CompareAndSwap(false, true) {
		close(g.inside)
	}
	<-g.gate
	return int64(g.recs.Add(1)), nil
}
func (g *gatedStream) Flush() error { return nil }
func (g *gatedStream) Close() error { return nil }

func TestPrefetchBudgetIncludesSegmentBeingApplied(t *testing.T) {
	mem := newMemLog()
	cnt := &countingReadLog{changeLog: mem}
	gs := &gatedStream{gate: make(chan struct{}), inside: make(chan struct{})}
	a := &applier{
		cl:         cnt,
		plans:      map[string]*tablePlan{"t": {srcTable: "t", deltaTable: "t", keyKind: keyPK, keyCols: []string{"id"}}},
		logger:     slog.Default(),
		openStream: func(string) (ingestStream, error) { return gs, nil },
		streams:    map[string]ingestStream{},
		ensured:    map[string]bool{"t": true},
	}
	const n = 40
	var todo []gatedTxn
	for seq := uint64(1); seq <= n; seq++ {
		putSegment(t, mem, seq, encodeSegment(t, mkTxn(seq*100, seq*100+1, int(seq))))
		todo = append(todo, gatedTxn{seq: seq, dataKey: txnSegmentKey(seq)})
	}
	type result struct {
		applied int
		err     error
	}
	done := make(chan result, 1)
	go func() {
		applied, _, _, err := a.applyTxns(context.Background(), todo)
		done <- result{applied, err}
	}()
	<-gs.inside // segment 1's payload is held inside applySegment
	if got := settled(&cnt.reads); got != cdcApplierParallelism {
		t.Fatalf("reads with one segment being applied = %d, want exactly %d (window includes the active payload)", got, cdcApplierParallelism)
	}
	close(gs.gate)
	select {
	case r := <-done:
		if r.err != nil || r.applied != n {
			t.Fatalf("applyTxns: applied=%d err=%v", r.applied, r.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("applyTxns did not finish")
	}
	if got := cnt.reads.Load(); got != n {
		t.Fatalf("total reads = %d, want %d", got, n)
	}
}

// --- 4a. linger with a transaction in flight ----------------------------------------------

// The linger closes the open segment with its COMMITTED transactions only; a
// transaction whose Begin has arrived but not its Commit is neither staged nor
// confirmed, and a requested keepalive reply in that state does not
// fast-forward past it. Once it commits it is staged in a later segment.
func TestStreamLoopLingerDoesNotStagePartialTxn(t *testing.T) {
	cl := newMemLog()
	st := newStager("", "slot", "pub", cl, 0, true, slog.Default())
	acks := &ackRecorder{}
	st.standby = acks.standby
	st.segLinger = 100 * time.Millisecond

	steps := []frameStep{{frame: xlogFrame(0, 0, pgoRelation("id", "v"))}}
	steps = append(steps, txnFrames(1000, 1, 0, "a")...) // committed: end 1008
	// Second transaction starts but its Commit is held back past the linger.
	steps = append(steps,
		frameStep{frame: xlogFrame(2000, 2000, pgoBegin(2008, 2))},
		frameStep{frame: xlogFrame(2002, 2002, pgoInsert("b", "v"))},
		// Keepalive asking for a reply while txn 2 is in flight (after the
		// linger has closed segment 1): must answer 1008, not 2500.
		frameStep{after: 300 * time.Millisecond, frame: keepaliveFrame(2500, true)},
		frameStep{after: 50 * time.Millisecond, frame: xlogFrame(2000, 2008, pgoCommit(2000, 2008))},
	)
	src := &scriptedRecv{steps: steps}
	st.recv = src.recv

	err := runStreamLoop(t, st, func() bool { return len(acks.snapshot()) >= 3 })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("loop err = %v", err)
	}
	got := acks.snapshot()
	want := []pglogrepl.LSN{1008, 1008, 2008}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("acks = %v, want %v (segment 1 at linger; ping mid-txn answered with the durable 1008; txn 2's own segment)", got, want)
	}
	if st.seq != 2 {
		t.Fatalf("seq = %d, want 2 (txn 2 staged only after its commit)", st.seq)
	}
	if c := segmentTxnCount(t, cl, 1); c != 1 {
		t.Fatalf("segment 1 holds %d txns, want 1 (the partial txn must not be in it)", c)
	}
	if c := segmentTxnCount(t, cl, 2); c != 1 {
		t.Fatalf("segment 2 holds %d txns, want 1", c)
	}
}

// --- 4b. standby-send failure after a successful stage ------------------------------------

func TestStagerStandbyFailureAfterStageSurfacesOnce(t *testing.T) {
	cl := newMemLog()
	st := newStager("", "slot", "pub", cl, 0, true, slog.Default())
	boom := errors.New("connection reset")
	sends := 0
	st.standby = func(context.Context, pglogrepl.LSN) error { sends++; return boom }
	ctx := context.Background()
	txns := []decodedTxn{mkTxn(100, 110, 1), mkTxn(200, 210, 2)}
	for i := range txns {
		if err := st.addTxn(ctx, &txns[i]); err != nil {
			t.Fatalf("addTxn: %v", err)
		}
	}
	err := st.closeSegment(ctx)
	if !errors.Is(err, boom) {
		t.Fatalf("closeSegment err = %v, want %v", err, boom)
	}
	if sends != 1 {
		t.Fatalf("standby sends = %d, want exactly 1 (no re-confirm on failure)", sends)
	}
	// Data and marker are durable; the position is recorded; the segment is
	// closed (the retry re-delivers from the last confirmed slot position and
	// the dedup views absorb the duplicate).
	if _, rerr := cl.Read(ctx, txnSegmentKey(1)); rerr != nil {
		t.Fatalf("segment missing: %v", rerr)
	}
	if _, rerr := cl.Read(ctx, txnMarkerKey(1)); rerr != nil {
		t.Fatalf("marker missing: %v", rerr)
	}
	if st.confirmedLSN != 210 || !st.seg.empty() {
		t.Fatalf("confirmedLSN=%d empty=%v; want 210 recorded and the segment closed", st.confirmedLSN, st.seg.empty())
	}
	// Same contract on the flag-off path.
	st2 := newStager("", "slot", "pub", newMemLog(), 0, false, slog.Default())
	sends2 := 0
	st2.standby = func(context.Context, pglogrepl.LSN) error { sends2++; return boom }
	txn := mkTxn(300, 310, 3)
	if err := st2.addTxn(ctx, &txn); !errors.Is(err, boom) || sends2 != 1 || st2.confirmedLSN != 310 {
		t.Fatalf("flag off: err=%v sends=%d confirmed=%d", err, sends2, st2.confirmedLSN)
	}
}
