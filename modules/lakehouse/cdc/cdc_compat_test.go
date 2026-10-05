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

// Review follow-ups: the prefetch window is bounded by consumer progress; the
// coalesce flag (off) reproduces the legacy object per transaction; ambiguous
// sequences fail closed; skipped segments are recovered at applier start; the
// stream loop confirms nothing when a PUT fails; a cancelled prefetch does not
// leak goroutines.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/jackc/pglogrepl"
)

// countingReadLog counts Reads (which complete instantly).
type countingReadLog struct {
	changeLog
	reads atomic.Int32
}

func (l *countingReadLog) Read(ctx context.Context, key string) ([]byte, error) {
	l.reads.Add(1)
	return l.changeLog.Read(ctx, key)
}

// blockingReadLog blocks every Read until its context ends.
type blockingReadLog struct {
	changeLog
	started atomic.Int32
}

func (l *blockingReadLog) Read(ctx context.Context, _ string) ([]byte, error) {
	l.started.Add(1)
	<-ctx.Done()
	return nil, ctx.Err()
}

// waitFor polls cond for up to 2 s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// settled reports the read count once it has stopped changing for 50 ms.
func settled(c *atomic.Int32) int32 {
	for {
		before := c.Load()
		time.Sleep(50 * time.Millisecond)
		if c.Load() == before {
			return before
		}
	}
}

// --- 1. prefetch window bounded by consumer progress -----------------------------

func TestPrefetchWindowFollowsConsumer(t *testing.T) {
	mem := newMemLog()
	cnt := &countingReadLog{changeLog: mem}
	a := &applier{cl: cnt, logger: slog.Default()}
	const n = 50
	var txns []gatedTxn
	for seq := uint64(1); seq <= n; seq++ {
		putSegment(t, mem, seq, []byte(fmt.Sprintf("seg-%d", seq)))
		txns = append(txns, gatedTxn{seq: seq, dataKey: txnSegmentKey(seq)})
	}
	p := a.prefetch(context.Background(), txns)
	defer p.stop()

	// Consumer stalled at index 0, reads instant: exactly one window is fetched.
	if got := settled(&cnt.reads); got != cdcApplierParallelism {
		t.Fatalf("reads with a stalled consumer = %d, want exactly %d", got, cdcApplierParallelism)
	}
	// Taking a payload drops the prefetcher's reference but admits nothing;
	// releasing it (after apply) admits exactly one more fetch.
	for i := 0; i < 3; i++ {
		data, err := p.get(i)
		if err != nil || string(data) != fmt.Sprintf("seg-%d", i+1) {
			t.Fatalf("get(%d) = %q, %v", i, data, err)
		}
		if p.results[i].data != nil {
			t.Fatalf("results[%d].data retained after get", i)
		}
		if got := settled(&cnt.reads); got != int32(cdcApplierParallelism+i) {
			t.Fatalf("reads after get(%d) without release = %d, want %d", i, got, cdcApplierParallelism+i)
		}
		p.release(i)
		want := int32(cdcApplierParallelism + i + 1)
		waitFor(t, "window to advance", func() bool { return cnt.reads.Load() >= want })
		if got := settled(&cnt.reads); got != want {
			t.Fatalf("reads after %d consumptions = %d, want %d", i+1, got, want)
		}
	}
	// Draining the rest still yields every segment in order.
	for i := 3; i < n; i++ {
		data, err := p.get(i)
		if err != nil || string(data) != fmt.Sprintf("seg-%d", i+1) {
			t.Fatalf("get(%d) = %q, %v", i, data, err)
		}
		p.release(i)
	}
	if got := cnt.reads.Load(); got != n {
		t.Fatalf("total reads = %d, want %d", got, n)
	}
}

// --- 3. cancellation while GETs are blocked: no leak --------------------------------

func TestPrefetchCancelWhileReadsBlockedDoesNotLeak(t *testing.T) {
	blk := &blockingReadLog{changeLog: newMemLog()}
	a := &applier{cl: blk, logger: slog.Default()}
	var txns []gatedTxn
	for seq := uint64(1); seq <= 30; seq++ {
		txns = append(txns, gatedTxn{seq: seq, dataKey: txnSegmentKey(seq)})
	}
	before := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	p := a.prefetch(ctx, txns)
	waitFor(t, "window of reads to start", func() bool { return blk.started.Load() == cdcApplierParallelism })
	cancel()
	done := make(chan struct{})
	go func() { p.stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stop() did not return with reads blocked")
	}
	if _, err := p.get(0); !errors.Is(err, context.Canceled) {
		t.Fatalf("get(0) after cancel = %v, want context.Canceled", err)
	}
	if _, err := p.get(len(txns) - 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("undispatched get = %v, want context.Canceled", err)
	}
	waitFor(t, "goroutines to settle", func() bool { return runtime.NumGoroutine() <= before })
}

// --- 2a. coalesce flag off = legacy object per transaction ------------------------------

func TestStagerCoalesceOffWritesLegacyObjects(t *testing.T) {
	cl := newMemLog()
	st := newStager("", "slot", "pub", cl, 0, false, slog.Default())
	var acks []pglogrepl.LSN
	st.standby = func(_ context.Context, lsn pglogrepl.LSN) error { acks = append(acks, lsn); return nil }
	ctx := context.Background()
	txns := []decodedTxn{mkTxn(100, 110, 1), mkTxn(200, 210, 2, 3), mkTxn(300, 310, 4)}
	for i := range txns {
		// No linger, no caps: each addTxn stages and confirms on its own.
		if err := st.addTxn(ctx, &txns[i]); err != nil {
			t.Fatalf("addTxn: %v", err)
		}
		if !st.seg.empty() {
			t.Fatalf("segment left open with coalescing off")
		}
	}
	keys, _ := cl.List(ctx, txnKeyPrefix)
	want := []string{txnMarkerKey(1), txnDataKey(1), txnMarkerKey(2), txnDataKey(2), txnMarkerKey(3), txnDataKey(3)}
	if fmt.Sprint(keys) != fmt.Sprint(want) {
		t.Fatalf("keys = %v, want legacy layout %v", keys, want)
	}
	for i, txn := range txns {
		wantBytes, _ := json.Marshal(txn)
		got, err := cl.Read(ctx, txnDataKey(uint64(i+1)))
		if err != nil || string(got) != string(wantBytes) {
			t.Fatalf("object %d = %s (%v), want json.Marshal bytes", i+1, got, err)
		}
		if _, _, ok := legacyParseTxnKey(txnDataKey(uint64(i + 1))); !ok {
			t.Fatalf("legacy parser must read %s", txnDataKey(uint64(i+1)))
		}
	}
	if fmt.Sprint(acks) != fmt.Sprint([]pglogrepl.LSN{110, 210, 310}) {
		t.Fatalf("acks = %v, want one per transaction", acks)
	}
}

// With the flag off the stream loop confirms each transaction as it arrives —
// keepalives in between never stage anything (there is nothing open).
func TestStreamLoopCoalesceOffConfirmsPerTxn(t *testing.T) {
	cl := newMemLog()
	st := newStager("", "slot", "pub", cl, 0, false, slog.Default())
	acks := &ackRecorder{}
	st.standby = acks.standby
	st.segLinger = time.Hour // must be irrelevant
	steps := []frameStep{{frame: xlogFrame(0, 0, pgoRelation("id", "v"))}}
	for i := 0; i < 3; i++ {
		base := uint64(7000 + 100*i)
		steps = append(steps, txnFrames(base, uint32(30+i), 5*time.Millisecond, string(rune('a'+i)))...)
		steps = append(steps, frameStep{frame: keepaliveFrame(base+8, false)})
	}
	src := &scriptedRecv{steps: steps}
	st.recv = src.recv
	if err := runStreamLoop(t, st, func() bool { return len(acks.snapshot()) >= 3 }); !errors.Is(err, context.Canceled) {
		t.Fatalf("loop err = %v", err)
	}
	if fmt.Sprint(acks.snapshot()) != fmt.Sprint([]pglogrepl.LSN{7008, 7108, 7208}) {
		t.Fatalf("acks = %v", acks.snapshot())
	}
	keys, _ := cl.List(context.Background(), txnKeyPrefix)
	if len(keys) != 6 || keys[1] != txnDataKey(1) || keys[5] != txnDataKey(3) {
		t.Fatalf("keys = %v, want three legacy objects", keys)
	}
}

// --- config: coalescing is on unless explicitly disabled ----------------------------------

func TestCoalesceDefaultsOnAndTOMLFalseDisables(t *testing.T) {
	// Absent key: InitDefaults turns it on; the accessor agrees before and after.
	mc := ModuleConfig{}
	mc.CDCEnabled = true
	if !mc.coalesceEnabled() {
		t.Fatal("nil must read as on even before InitDefaults")
	}
	mc.InitDefaults()
	if mc.CDCChangeLogCoalesce == nil || !*mc.CDCChangeLogCoalesce || !mc.coalesceEnabled() {
		t.Fatalf("absent key after InitDefaults = %v, want on", mc.CDCChangeLogCoalesce)
	}
	// Explicit false survives InitDefaults.
	off := false
	mc2 := ModuleConfig{CDCChangeLogCoalesce: &off}
	mc2.CDCEnabled = true
	mc2.InitDefaults()
	if mc2.coalesceEnabled() {
		t.Fatal("explicit false must survive InitDefaults")
	}
	// Through the TOML decoder the module config is actually loaded with.
	for _, c := range []struct {
		src  string
		want bool
	}{
		{"cdc_enabled = true\n", true},
		{"cdc_enabled = true\ncdc_changelog_coalesce = false\n", false},
		{"cdc_enabled = true\ncdc_changelog_coalesce = true\n", true},
	} {
		var parsed ModuleConfig
		if _, err := toml.Decode(c.src, &parsed); err != nil {
			t.Fatalf("decode %q: %v", c.src, err)
		}
		parsed.InitDefaults()
		if parsed.coalesceEnabled() != c.want {
			t.Errorf("%q: coalesce = %v, want %v", c.src, parsed.coalesceEnabled(), c.want)
		}
	}
}

// --- 2b. ambiguous sequence fails closed ------------------------------------------------

func TestMarkerGatedTxnsRejectsAmbiguousSeq(t *testing.T) {
	keys := []string{txnMarkerKey(1), txnDataKey(1), txnMarkerKey(2), txnDataKey(2), txnSegmentKey(2), txnMarkerKey(3), txnSegmentKey(3)}
	_, err := markerGatedTxns(keys)
	if err == nil || !strings.Contains(err.Error(), "sequence 2 ") || !strings.Contains(err.Error(), "fail-closed") {
		t.Fatalf("err = %v, want ambiguity error naming sequence 2", err)
	}
	// Even an unmarked duplicate (marker missing for the seq) is ambiguous.
	if _, dupErr := markerGatedTxns([]string{txnDataKey(5), txnSegmentKey(5)}); dupErr == nil {
		t.Fatal("duplicate data objects without a marker must still be rejected")
	}
	// The drain surfaces it and applies nothing.
	mem := newMemLog()
	for _, k := range keys {
		mem.Put(context.Background(), k, []byte("x"))
	}
	a, fs := newTestApplier(t, mem)
	if _, _, processed, derr := a.drain(context.Background(), 0); derr == nil || processed != nil || len(fs.recs) != 0 {
		t.Fatalf("drain on ambiguous backlog: err=%v processed=%v recs=%d; want error and nothing applied", derr, processed, len(fs.recs))
	}
	// Unambiguous mixed layouts are fine.
	gated, err := markerGatedTxns([]string{txnMarkerKey(1), txnDataKey(1), txnMarkerKey(2), txnSegmentKey(2)})
	if err != nil || len(gated) != 2 {
		t.Fatalf("mixed layout: gated=%v err=%v", gated, err)
	}
}

// --- 2c. start-up recovery of segments below the hwm -----------------------------------

func TestRecoverSkippedSegmentsBelowHWM(t *testing.T) {
	mem := newMemLog()
	ctx := context.Background()
	// Layout left by the mixed-version scenario: seq 5 is a .jsonl segment an
	// old applier could not see; it applied legacy seq 6 and persisted hwm=6
	// (and pruned 6). seq 7 is fresh work above the hwm.
	putSegment(t, mem, 5, encodeSegment(t, mkTxn(500, 510, 1), mkTxn(520, 530, 2)))
	putLegacy(t, mem, 7, mkTxn(700, 710, 3))
	mem.Put(ctx, "hwm", []byte("6"))

	a, fs := newTestApplier(t, mem)
	if err := a.recoverSkippedSegments(ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if got := fmt.Sprint(fs.ids(t)); got != "[1 2]" {
		t.Fatalf("recovered ids = %s, want [1 2] (only the skipped segment)", got)
	}
	if fs.flushed != 1 {
		t.Fatalf("flushed = %d, want 1", fs.flushed)
	}
	keys, _ := mem.List(ctx, txnKeyPrefix)
	if want := []string{txnMarkerKey(7), txnDataKey(7)}; fmt.Sprint(keys) != fmt.Sprint(want) {
		t.Fatalf("keys after recovery = %v, want the skipped segment pruned and seq 7 kept: %v", keys, want)
	}
	if hwm, _ := a.readHWM(ctx); hwm != 6 {
		t.Fatalf("hwm = %d, want unchanged 6", hwm)
	}
	// Nothing to do: no hwm, or no segment at/below it.
	a2, fs2 := newTestApplier(t, newMemLog())
	if err := a2.recoverSkippedSegments(ctx); err != nil || len(fs2.recs) != 0 {
		t.Fatalf("empty log: err=%v recs=%d", err, len(fs2.recs))
	}
	mem3 := newMemLog()
	putSegment(t, mem3, 9, encodeSegment(t, mkTxn(900, 910, 9)))
	mem3.Put(ctx, "hwm", []byte("6"))
	a3, fs3 := newTestApplier(t, mem3)
	if err := a3.recoverSkippedSegments(ctx); err != nil || len(fs3.recs) != 0 {
		t.Fatalf("segment above hwm must be left to the drain: err=%v recs=%d", err, len(fs3.recs))
	}
}

// --- prune: data before marker, per segment --------------------------------------------

// A failed data delete must leave that segment's marker in place (the pair
// stays marker-gated and is re-applied + re-pruned by the next drain), while
// the other segments are fully pruned.
func TestPruneKeepsMarkerWhenDataDeleteFails(t *testing.T) {
	mem := newMemLog()
	lat := &latencyLog{changeLog: mem, maxDelay: 2 * time.Millisecond, failDel: txnSegmentKey(3)}
	a, fs := newTestApplier(t, lat)
	ctx := context.Background()
	const n = 6
	for seq := uint64(1); seq <= n; seq++ {
		putSegment(t, mem, seq, encodeSegment(t, mkTxn(seq*100, seq*100+1, int(seq))))
	}
	applied, lastSeq, processed, err := a.drain(ctx, 0)
	if err != nil || applied != n || lastSeq != n {
		t.Fatalf("drain: applied=%d lastSeq=%d err=%v", applied, lastSeq, err)
	}
	err = a.checkpoint(ctx, lastSeq, processed)
	if err == nil || !strings.Contains(err.Error(), txnSegmentKey(3)) {
		t.Fatalf("checkpoint err = %v, want the failed data delete of seq 3", err)
	}
	keys, _ := mem.List(ctx, txnKeyPrefix)
	if want := []string{txnMarkerKey(3), txnSegmentKey(3)}; fmt.Sprint(keys) != fmt.Sprint(want) {
		t.Fatalf("survivors = %v, want seq 3 intact (marker kept) and all others pruned: %v", keys, want)
	}
	// The next drain re-gates exactly that segment and re-applies it.
	lat.failDel = ""
	applied, lastSeq, processed, err = a.drain(ctx, 0)
	if err != nil || applied != 1 || lastSeq != 3 || len(processed) != 1 || processed[0].seq != 3 {
		t.Fatalf("re-drain: applied=%d lastSeq=%d processed=%v err=%v; want seq 3 only", applied, lastSeq, processed, err)
	}
	if got := fmt.Sprint(fs.ids(t)); got != "[1 2 3 4 5 6 3]" {
		t.Fatalf("ingest sequence = %s, want seq 3 replayed once (dedup views absorb it)", got)
	}
	if err := a.checkpoint(ctx, lastSeq, processed); err != nil {
		t.Fatalf("re-checkpoint: %v", err)
	}
	if keys, _ := mem.List(ctx, txnKeyPrefix); len(keys) != 0 {
		t.Fatalf("survivors after re-prune: %v", keys)
	}
}

// --- 3. stream-loop durability with failing PUTs -----------------------------------------

func TestStreamLoopFailedPutConfirmsNothing(t *testing.T) {
	boom := errors.New("store down")
	for _, failKey := range []string{txnSegmentKey(1), txnMarkerKey(1)} {
		rec := &recordingLog{changeLog: newMemLog(), failPut: map[string]error{failKey: boom}}
		st := newStager("", "slot", "pub", rec, 0, true, slog.Default())
		acks := &ackRecorder{}
		st.standby = acks.standby
		st.segLinger = 50 * time.Millisecond
		steps := []frameStep{{frame: xlogFrame(0, 0, pgoRelation("id", "v"))}}
		for i := 0; i < 2; i++ {
			base := uint64(8000 + 100*i)
			steps = append(steps, txnFrames(base, uint32(40+i), 5*time.Millisecond, string(rune('a'+i)))...)
			steps = append(steps, frameStep{frame: keepaliveFrame(base+8, false)})
		}
		src := &scriptedRecv{steps: steps}
		st.recv = src.recv
		// The linger expiry tries to stage, the PUT fails, the loop returns.
		err := st.streamLoop(context.Background())
		if !errors.Is(err, boom) {
			t.Fatalf("fail %s: loop err = %v, want %v", failKey, err, boom)
		}
		if n := len(acks.snapshot()); n != 0 {
			t.Fatalf("fail %s: %d confirmations despite failed PUT", failKey, n)
		}
		if st.seg.n != 2 || st.confirmedLSN != 0 {
			t.Fatalf("fail %s: segment n=%d confirmed=%d; want the 2 txns retained and nothing confirmed", failKey, st.seg.n, st.confirmedLSN)
		}
		if _, rerr := rec.Read(context.Background(), txnMarkerKey(1)); !errors.Is(rerr, errChangeLogKeyNotFound) {
			t.Fatalf("fail %s: marker present (%v)", failKey, rerr)
		}
	}
}
