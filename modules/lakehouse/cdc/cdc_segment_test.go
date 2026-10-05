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

// Segment coalescing (stager), multi-transaction segment decoding and ordered
// prefetch (applier), the two-suffix key scheme that keeps a rolling upgrade
// safe, incremental listing bounds (both backends), bounded concurrent prune,
// and the rate-limited cap check. Everything runs against the in-memory memLog,
// wrapped where a test needs injected latency, failures, or call recording.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pglogrepl"
)

// --- fixtures -----------------------------------------------------------------

// mkTxn builds a one-table transaction whose changes carry the given row ids,
// so ingest order can be read back from the payloads.
func mkTxn(commit, end uint64, ids ...int) decodedTxn {
	t := decodedTxn{CommitLSN: pglogrepl.LSN(commit), EndLSN: pglogrepl.LSN(end)}
	for i, id := range ids {
		t.Changes = append(t.Changes, decodedChange{
			Op: opInsert, Table: "t", CommitLSN: pglogrepl.LSN(commit), ChangeIndex: i,
			New: map[string]any{"id": id},
		})
	}
	return t
}

// encodeSegment joins transactions exactly as segmentBuf does.
func encodeSegment(t *testing.T, txns ...decodedTxn) []byte {
	t.Helper()
	var parts [][]byte
	for _, txn := range txns {
		b, err := json.Marshal(txn)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		parts = append(parts, b)
	}
	return bytes.Join(parts, []byte{'\n'})
}

// putObject stages a data object under dataKey plus its marker.
func putObject(t *testing.T, cl changeLog, dataKey string, data []byte) {
	t.Helper()
	ctx := context.Background()
	if err := cl.Put(ctx, dataKey, data); err != nil {
		t.Fatalf("put %s: %v", dataKey, err)
	}
	if err := cl.Put(ctx, txnMarkerKeyFor(dataKey), nil); err != nil {
		t.Fatalf("put marker for %s: %v", dataKey, err)
	}
}

// putSegment stages a current-format (.jsonl) segment; putLegacy a
// pre-coalescing (.json) single-transaction object.
func putSegment(t *testing.T, cl changeLog, seq uint64, data []byte) {
	t.Helper()
	putObject(t, cl, txnSegmentKey(seq), data)
}

func putLegacy(t *testing.T, cl changeLog, seq uint64, txn decodedTxn) {
	t.Helper()
	data, err := json.Marshal(txn)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	putObject(t, cl, txnDataKey(seq), data)
}

// fakeStream records ingested payloads in call order.
type fakeStream struct {
	recs    []string
	flushed int
}

func (f *fakeStream) IngestRecordOffset(p interface{}) (int64, error) {
	f.recs = append(f.recs, p.(string))
	return int64(len(f.recs)), nil
}
func (f *fakeStream) Flush() error { f.flushed++; return nil }
func (f *fakeStream) Close() error { return nil }

// ids decodes the "id" column from each recorded payload, in ingest order.
func (f *fakeStream) ids(t *testing.T) []int {
	t.Helper()
	var out []int
	for _, r := range f.recs {
		var m map[string]any // the record also carries the string/bool CDC metadata columns
		dec := json.NewDecoder(strings.NewReader(r))
		dec.UseNumber()
		if err := dec.Decode(&m); err != nil {
			t.Fatalf("decode payload %q: %v", r, err)
		}
		num, ok := m["id"].(json.Number)
		if !ok {
			t.Fatalf("payload %q: id is %T, want json.Number", r, m["id"])
		}
		n, err := num.Int64()
		if err != nil {
			t.Fatalf("payload id %q: %v", num, err)
		}
		out = append(out, int(n))
	}
	return out
}

func newTestApplier(t *testing.T, cl changeLog) (*applier, *fakeStream) {
	t.Helper()
	fs := &fakeStream{}
	a := &applier{
		cl:     cl,
		plans:  map[string]*tablePlan{"t": {srcTable: "t", deltaTable: "t", keyKind: keyPK, keyCols: []string{"id"}}},
		logger: slog.Default(),
		openStream: func(deltaTable string) (ingestStream, error) {
			if deltaTable != "t" {
				return nil, fmt.Errorf("unexpected table %q", deltaTable)
			}
			return fs, nil
		},
		streams: map[string]ingestStream{},
		ensured: map[string]bool{"t": true}, // sm is nil: schema ensure must not be reached
	}
	return a, fs
}

// latencyLog adds random per-call latency to Read and Delete and tracks how
// many of them are in flight at once.
type latencyLog struct {
	changeLog
	maxDelay time.Duration
	inflight atomic.Int32
	peak     atomic.Int32
	failDel  string // Delete of this key fails
}

func (l *latencyLog) enter() {
	n := l.inflight.Add(1)
	for {
		p := l.peak.Load()
		if n <= p || l.peak.CompareAndSwap(p, n) {
			break
		}
	}
	if l.maxDelay > 0 {
		time.Sleep(time.Duration(rand.Int64N(int64(l.maxDelay))))
	}
}
func (l *latencyLog) leave() { l.inflight.Add(-1) }

func (l *latencyLog) Read(ctx context.Context, key string) ([]byte, error) {
	l.enter()
	defer l.leave()
	return l.changeLog.Read(ctx, key)
}

func (l *latencyLog) Delete(ctx context.Context, key string) error {
	l.enter()
	defer l.leave()
	if key == l.failDel {
		return errors.New("delete rejected")
	}
	return l.changeLog.Delete(ctx, key)
}

// listRecorder captures the bounds ListFrom is called with.
type listRecorder struct {
	changeLog
	startAfter []string
}

func (l *listRecorder) ListFrom(ctx context.Context, prefix, startAfter string) ([]string, error) {
	l.startAfter = append(l.startAfter, startAfter)
	return l.changeLog.ListFrom(ctx, prefix, startAfter)
}

// countingLog counts SizeBytes calls.
type countingLog struct {
	changeLog
	sizeCalls int
}

func (l *countingLog) SizeBytes(ctx context.Context) (int64, error) {
	l.sizeCalls++
	return l.changeLog.SizeBytes(ctx)
}

func newTestStager(t *testing.T, cl changeLog) (*stager, *[]pglogrepl.LSN) {
	t.Helper()
	st := newStager("", "slot", "pub", cl, 0, true, slog.Default())
	acks := &[]pglogrepl.LSN{}
	st.standby = func(_ context.Context, lsn pglogrepl.LSN) error {
		*acks = append(*acks, lsn)
		return nil
	}
	return st, acks
}

// stageOne pushes a transaction through addTxn and closes the segment.
func stageOne(t *testing.T, st *stager, txn decodedTxn) error {
	t.Helper()
	if err := st.addTxn(context.Background(), &txn); err != nil {
		return err
	}
	return st.closeSegment(context.Background())
}

func decodeAll(t *testing.T, data []byte) []decodedTxn {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	var out []decodedTxn
	for dec.More() {
		var txn decodedTxn
		if err := dec.Decode(&txn); err != nil {
			t.Fatalf("decode: %v", err)
		}
		out = append(out, txn)
	}
	return out
}

// --- key scheme: rolling-upgrade safety -----------------------------------------

// legacyParseTxnKey is the pre-coalescing parser, copied verbatim: it knows
// ".json" and ".done" only. An applier built from it must treat the current
// stager's ".jsonl" segments as foreign keys.
func legacyParseTxnKey(key string) (seq uint64, isMarker bool, ok bool) {
	base, found := strings.CutPrefix(key, txnKeyPrefix)
	if !found {
		return 0, false, false
	}
	switch {
	case strings.HasSuffix(base, ".json"):
		seq, ok = parseSeq(strings.TrimSuffix(base, ".json"))
		return seq, false, ok
	case strings.HasSuffix(base, ".done"):
		seq, ok = parseSeq(strings.TrimSuffix(base, ".done"))
		return seq, true, ok
	}
	return 0, false, false
}

// legacyMarkerGated mirrors the pre-coalescing markerGatedTxns over the legacy
// parser: gated = data keys the parser recognizes whose marker is present.
func legacyMarkerGated(keys []string) []uint64 {
	data := map[uint64]bool{}
	done := map[uint64]bool{}
	for _, k := range keys {
		seq, isMarker, ok := legacyParseTxnKey(k)
		if !ok {
			continue
		}
		if isMarker {
			done[seq] = true
		} else {
			data[seq] = true
		}
	}
	var out []uint64
	for seq := range data {
		if done[seq] {
			out = append(out, seq)
		}
	}
	return out
}

func TestLegacyApplierIgnoresSegmentKeys(t *testing.T) {
	if _, _, ok := legacyParseTxnKey(txnSegmentKey(1)); ok {
		t.Fatalf("legacy parser must not recognize %s", txnSegmentKey(1))
	}
	if seq, isMarker, ok := legacyParseTxnKey(txnMarkerKey(1)); !ok || !isMarker || seq != 1 {
		t.Fatalf("legacy parser must still read the shared marker key")
	}
	// A mixed backlog: seq 1 is a current-format segment, seq 2 a legacy object.
	keys := []string{txnMarkerKey(1), txnSegmentKey(1), txnMarkerKey(2), txnDataKey(2)}
	if got := legacyMarkerGated(keys); len(got) != 1 || got[0] != 2 {
		t.Fatalf("legacy gating = %v, want only seq 2 (the segment waits for a new applier)", got)
	}
	// The old orphan pruner keyed on the same parser: an unrecognized key is
	// never a candidate, so the waiting segment is not deleted either.
	orphans := 0
	for _, k := range keys {
		if _, isMarker, ok := legacyParseTxnKey(k); ok && !isMarker {
			orphans++ // only recognized data keys can ever be pruned
		}
	}
	if orphans != 1 {
		t.Fatalf("legacy prune candidates = %d, want 1 (the .json only)", orphans)
	}
	// The current parser reads both.
	gated, err := markerGatedTxns(keys)
	if err != nil {
		t.Fatalf("markerGatedTxns: %v", err)
	}
	if len(gated) != 2 || gated[0].dataKey != txnSegmentKey(1) || gated[1].dataKey != txnDataKey(2) {
		t.Fatalf("current gating = %+v", gated)
	}
}

func TestParseTxnKeyBothSuffixes(t *testing.T) {
	for _, c := range []struct {
		key      string
		seq      uint64
		isMarker bool
		ok       bool
	}{
		{txnSegmentKey(7), 7, false, true},
		{txnDataKey(7), 7, false, true},
		{txnMarkerKey(7), 7, true, true},
		{"hwm", 0, false, false},
		{"txn/abc.jsonl", 0, false, false},
	} {
		seq, isMarker, ok := parseTxnKey(c.key)
		if seq != c.seq || isMarker != c.isMarker || ok != c.ok {
			t.Errorf("parseTxnKey(%q) = (%d,%v,%v), want (%d,%v,%v)", c.key, seq, isMarker, ok, c.seq, c.isMarker, c.ok)
		}
	}
	if got := txnMarkerKeyFor(txnSegmentKey(3)); got != txnMarkerKey(3) {
		t.Errorf("marker for segment key = %q", got)
	}
	if got := txnMarkerKeyFor(txnDataKey(3)); got != txnMarkerKey(3) {
		t.Errorf("marker for legacy key = %q", got)
	}
	// A restarted stager's floor and orphan sweep see both suffixes.
	if got := maxChangeLogSeq([]string{txnSegmentKey(9), txnDataKey(4)}); got != 9 {
		t.Errorf("maxChangeLogSeq = %d, want 9", got)
	}
	mem := newMemLog()
	mem.Put(context.Background(), txnSegmentKey(1), []byte("x")) // no marker: orphan
	putSegment(t, mem, 2, []byte("x"))
	keys, _ := mem.List(context.Background(), txnKeyPrefix)
	if n := pruneOrphanObjects(context.Background(), mem, keys); n != 1 {
		t.Errorf("orphans pruned = %d, want 1", n)
	}
}

// --- stager: coalescing ---------------------------------------------------------

func TestStagerCoalescesTxnsIntoOneSegment(t *testing.T) {
	cl := newMemLog()
	st, acks := newTestStager(t, cl)
	ctx := context.Background()
	txns := []decodedTxn{mkTxn(100, 110, 1), mkTxn(200, 210, 2, 3), mkTxn(300, 310, 4)}
	for i := range txns {
		if err := st.addTxn(ctx, &txns[i]); err != nil {
			t.Fatalf("addTxn: %v", err)
		}
	}
	// Under the caps and within the linger nothing is staged or confirmed yet.
	if keys, _ := cl.List(ctx, txnKeyPrefix); len(keys) != 0 || len(*acks) != 0 {
		t.Fatalf("premature stage/confirm: keys=%v acks=%v", keys, *acks)
	}
	if err := st.closeSegment(ctx); err != nil {
		t.Fatalf("closeSegment: %v", err)
	}
	keys, _ := cl.List(ctx, txnKeyPrefix)
	if want := []string{txnMarkerKey(1), txnSegmentKey(1)}; strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Fatalf("keys = %v, want %v", keys, want)
	}
	data, err := cl.Read(ctx, txnSegmentKey(1))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	got := decodeAll(t, data)
	if len(got) != 3 || got[0].CommitLSN != 100 || got[1].CommitLSN != 200 || got[2].CommitLSN != 300 {
		t.Fatalf("segment txns = %+v", got)
	}
	if len(got[1].Changes) != 2 {
		t.Fatalf("middle txn changes = %d, want 2", len(got[1].Changes))
	}
	// The slot is confirmed once, to the LAST transaction's end LSN.
	if len(*acks) != 1 || (*acks)[0] != 310 {
		t.Fatalf("acks = %v, want [310]", *acks)
	}
	if st.confirmedLSN != 310 || !st.seg.empty() {
		t.Fatalf("confirmedLSN=%d segEmpty=%v", st.confirmedLSN, st.seg.empty())
	}
}

// A lone transaction is encoded exactly as before coalescing (json.Marshal's
// bytes) but written under the segment suffix, never the legacy one.
func TestStagerSingleTxnSegmentBytes(t *testing.T) {
	cl := newMemLog()
	st, acks := newTestStager(t, cl)
	ctx := context.Background()
	txn := mkTxn(100, 120, 7, 8)
	if err := stageOne(t, st, txn); err != nil {
		t.Fatalf("stage: %v", err)
	}
	want, _ := json.Marshal(txn)
	got, err := cl.Read(ctx, txnSegmentKey(1))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("object = %s (%v), want %s", got, err, want)
	}
	if _, err := cl.Read(ctx, txnDataKey(1)); !errors.Is(err, errChangeLogKeyNotFound) {
		t.Fatalf("legacy key written: %v", err)
	}
	if len(*acks) != 1 || (*acks)[0] != 120 {
		t.Fatalf("acks = %v, want [120]", *acks)
	}
}

func TestStagerCountCapClosesSegment(t *testing.T) {
	cl := newMemLog()
	st, acks := newTestStager(t, cl)
	st.segMaxTxns = 3
	ctx := context.Background()
	for i := uint64(1); i <= 7; i++ {
		txn := mkTxn(i*10, i*10+5, int(i))
		if err := st.addTxn(ctx, &txn); err != nil {
			t.Fatalf("addTxn %d: %v", i, err)
		}
	}
	if st.seq != 2 {
		t.Fatalf("seq = %d, want 2 closed segments", st.seq)
	}
	if got := fmt.Sprint(*acks); got != fmt.Sprint([]pglogrepl.LSN{35, 65}) {
		t.Fatalf("acks = %v, want [35 65]", *acks)
	}
	if st.seg.n != 1 {
		t.Fatalf("open segment holds %d txns, want 1", st.seg.n)
	}
	for seq, want := range map[uint64]int{1: 3, 2: 3} {
		data, _ := cl.Read(ctx, txnSegmentKey(seq))
		if got := len(decodeAll(t, data)); got != want {
			t.Fatalf("segment %d holds %d txns, want %d", seq, got, want)
		}
	}
}

func TestStagerByteCapClosesSegment(t *testing.T) {
	ctx := context.Background()
	sample, _ := json.Marshal(mkTxn(10, 15, 1))
	sz := len(sample)

	// Two transactions fit exactly (sz + '\n' + sz); the segment then closes
	// on reaching the cap, and the third opens a new one.
	cl := newMemLog()
	st, acks := newTestStager(t, cl)
	st.segMaxBytes = 2*sz + 1
	for i := uint64(1); i <= 3; i++ {
		txn := mkTxn(10, 15, 1) // identical size to sample
		txn.EndLSN = pglogrepl.LSN(i)
		if err := st.addTxn(ctx, &txn); err != nil {
			t.Fatalf("addTxn: %v", err)
		}
	}
	if st.seq != 1 || st.seg.n != 1 || len(*acks) != 1 || (*acks)[0] != 2 {
		t.Fatalf("seq=%d open=%d acks=%v; want one closed 2-txn segment confirmed at 2", st.seq, st.seg.n, *acks)
	}
	if data, _ := cl.Read(ctx, txnSegmentKey(1)); len(decodeAll(t, data)) != 2 {
		t.Fatalf("segment 1 should hold 2 txns")
	}

	// A transaction over the cap is never split: it forms its own segment.
	cl = newMemLog()
	st, acks = newTestStager(t, cl)
	st.segMaxBytes = sz - 1
	for i := uint64(1); i <= 2; i++ {
		txn := mkTxn(10, 15, 1)
		txn.EndLSN = pglogrepl.LSN(i)
		if err := st.addTxn(ctx, &txn); err != nil {
			t.Fatalf("addTxn: %v", err)
		}
	}
	if st.seq != 2 || !st.seg.empty() || len(*acks) != 2 {
		t.Fatalf("seq=%d empty=%v acks=%v; want each oversize txn in its own segment", st.seq, st.seg.empty(), *acks)
	}
}

// The durability boundary: a failed Put (data or marker) confirms nothing,
// leaves the segment open, and never writes a marker over missing data.
func TestStagerPutFailureConfirmsNothing(t *testing.T) {
	boom := errors.New("store down")
	for _, failKey := range []string{txnSegmentKey(1), txnMarkerKey(1)} {
		rec := &recordingLog{changeLog: newMemLog(), failPut: map[string]error{failKey: boom}}
		st, acks := newTestStager(t, rec)
		ctx := context.Background()
		for i := uint64(1); i <= 2; i++ {
			txn := mkTxn(i*10, i*10+5, int(i))
			if err := st.addTxn(ctx, &txn); err != nil {
				t.Fatalf("addTxn: %v", err)
			}
		}
		if err := st.closeSegment(ctx); !errors.Is(err, boom) {
			t.Fatalf("fail %s: closeSegment err = %v, want %v", failKey, err, boom)
		}
		if len(*acks) != 0 || st.confirmedLSN != 0 {
			t.Fatalf("fail %s: confirmed despite failed Put: acks=%v lsn=%d", failKey, *acks, st.confirmedLSN)
		}
		if st.seg.n != 2 {
			t.Fatalf("fail %s: segment lost (n=%d); the retry must re-stage it", failKey, st.seg.n)
		}
		if _, err := rec.Read(ctx, txnMarkerKey(1)); !errors.Is(err, errChangeLogKeyNotFound) {
			t.Fatalf("fail %s: marker present without a confirmed segment (err=%v)", failKey, err)
		}
	}
}

// --- stager: rate-limited cap check ---------------------------------------------

func TestStagerSizeCheckIsRateLimited(t *testing.T) {
	cnt := &countingLog{changeLog: newMemLog()}
	st, acks := newTestStager(t, cnt)
	st.maxBytes = 1 << 30
	st.sizeRefresh = time.Hour
	for i := uint64(1); i <= 50; i++ {
		if err := stageOne(t, st, mkTxn(i*10, i*10+5, int(i))); err != nil {
			t.Fatalf("stage %d: %v", i, err)
		}
	}
	if cnt.sizeCalls != 1 {
		t.Fatalf("SizeBytes calls = %d over 50 segments, want 1 (measured once, estimated after)", cnt.sizeCalls)
	}
	if len(*acks) != 50 || st.seq != 50 {
		t.Fatalf("acks=%d seq=%d", len(*acks), st.seq)
	}
	// With the refresh interval elapsed every write is measured again.
	st.sizeRefresh = 0
	for i := uint64(51); i <= 55; i++ {
		if err := stageOne(t, st, mkTxn(i*10, i*10+5, int(i))); err != nil {
			t.Fatalf("stage %d: %v", i, err)
		}
	}
	if cnt.sizeCalls != 6 {
		t.Fatalf("SizeBytes calls = %d, want 6 (1 + one per segment once the interval elapsed)", cnt.sizeCalls)
	}
}

// The estimate is an upper bound: it must trip a re-measure on an apparent
// breach, admit the write when the applier has in fact drained, and still
// fail closed (nothing written, nothing confirmed) when it has not.
func TestStagerCapBreachFailsClosed(t *testing.T) {
	ctx := context.Background()
	txn := mkTxn(10, 15, 1)
	data, _ := json.Marshal(txn)
	sz := int64(len(data))

	mem := newMemLog()
	cnt := &countingLog{changeLog: mem}
	st, acks := newTestStager(t, cnt)
	st.maxBytes = 3*sz + 1 // room for exactly three segments
	st.sizeRefresh = time.Hour
	st.graceTicks, st.graceTick = 1, time.Millisecond
	for i := 0; i < 3; i++ {
		if err := stageOne(t, st, txn); err != nil {
			t.Fatalf("stage %d: %v", i, err)
		}
	}
	if cnt.sizeCalls != 1 {
		t.Fatalf("SizeBytes calls = %d, want 1 before any apparent breach", cnt.sizeCalls)
	}
	// Apparent breach (estimate 3*sz + pending > cap) after the applier pruned
	// everything: the forced re-measure sees an empty log and admits.
	for seq := uint64(1); seq <= 3; seq++ {
		mem.Delete(ctx, txnSegmentKey(seq))
		mem.Delete(ctx, txnMarkerKey(seq))
	}
	if err := stageOne(t, st, txn); err != nil {
		t.Fatalf("stage after prune: %v", err)
	}
	if cnt.sizeCalls != 2 {
		t.Fatalf("SizeBytes calls = %d, want 2 (one forced re-measure on the apparent breach)", cnt.sizeCalls)
	}
	// Real breach: three more fill the cap, the seventh cannot be admitted,
	// the grace expires, and the stager fails closed with nothing acked.
	for i := 0; i < 2; i++ {
		if err := stageOne(t, st, txn); err != nil {
			t.Fatalf("refill %d: %v", i, err)
		}
	}
	acked := len(*acks)
	err := stageOne(t, st, txn)
	if err == nil || !strings.Contains(err.Error(), "fail-closed") {
		t.Fatalf("over-cap stage err = %v, want fail-closed", err)
	}
	if len(*acks) != acked || st.seq != 6 {
		t.Fatalf("acks=%d (was %d) seq=%d: an over-cap segment must not be written or confirmed", len(*acks), acked, st.seq)
	}
	if keys, _ := mem.List(ctx, txnKeyPrefix); len(keys) != 6 {
		t.Fatalf("objects = %d, want 6 (three segments)", len(keys))
	}
	// The pending-alone check needs no measurement at all.
	cnt2 := &countingLog{changeLog: newMemLog()}
	st2, _ := newTestStager(t, cnt2)
	st2.maxBytes = sz - 1
	if err := stageOne(t, st2, txn); err == nil || !strings.Contains(err.Error(), "exceeds the change-log cap") {
		t.Fatalf("oversize segment err = %v", err)
	}
	if cnt2.sizeCalls != 0 {
		t.Fatalf("SizeBytes called %d times for a segment that can never fit", cnt2.sizeCalls)
	}
}

// --- applier: segment decoding --------------------------------------------------

func TestApplySegmentLegacyAndMultiTxn(t *testing.T) {
	a, fs := newTestApplier(t, newMemLog())
	ctx := context.Background()

	legacy, _ := json.Marshal(mkTxn(100, 110, 1, 2)) // pre-coalescing object: exactly one JSON value
	if n, err := a.applySegment(ctx, "k1", legacy); err != nil || n != 2 {
		t.Fatalf("legacy segment: n=%d err=%v", n, err)
	}
	multi := encodeSegment(t, mkTxn(200, 210, 3), mkTxn(300, 310, 4, 5), mkTxn(400, 410, 6))
	if n, err := a.applySegment(ctx, "k2", multi); err != nil || n != 4 {
		t.Fatalf("multi segment: n=%d err=%v", n, err)
	}
	if got := fmt.Sprint(fs.ids(t)); got != "[1 2 3 4 5 6]" {
		t.Fatalf("ingest order = %s", got)
	}
	if _, err := a.applySegment(ctx, "k3", nil); err == nil || !strings.Contains(err.Error(), "empty segment") {
		t.Fatalf("empty segment: err = %v, want empty-segment error", err)
	}
	if _, err := a.applySegment(ctx, "k4", []byte(`{"CommitLSN":`)); err == nil {
		t.Fatal("truncated segment must error")
	}
}

// The seed floor applies per transaction inside a segment, not per segment.
func TestApplySegmentSeedFloorPerTxn(t *testing.T) {
	a, fs := newTestApplier(t, newMemLog())
	a.cFloor = 300
	seg := encodeSegment(t, mkTxn(200, 210, 1), mkTxn(300, 310, 2), mkTxn(400, 410, 3))
	if n, err := a.applySegment(context.Background(), "k", seg); err != nil || n != 2 {
		t.Fatalf("n=%d err=%v, want 2 (commit < C skipped, == C applied)", n, err)
	}
	if got := fmt.Sprint(fs.ids(t)); got != "[2 3]" {
		t.Fatalf("ingest order = %s", got)
	}
}

// --- applier: mixed formats, ordered prefetch -------------------------------------

// A backlog interleaving legacy .json objects and .jsonl segments (what a
// rolling upgrade leaves behind) is applied in sequence order under
// concurrent, randomly delayed reads, and both kinds are pruned.
func TestDrainMixedFormatsInSeqOrderUnderConcurrentPrefetch(t *testing.T) {
	mem := newMemLog()
	lat := &latencyLog{changeLog: mem, maxDelay: 3 * time.Millisecond}
	a, fs := newTestApplier(t, lat)
	ctx := context.Background()

	const segments = 40
	next, total, legacyCount := 1, 0, 0
	for seq := uint64(1); seq <= segments; seq++ {
		var txns []decodedTxn
		for k := 0; k < 1+rand.IntN(3); k++ {
			var ids []int
			for c := 0; c < 1+rand.IntN(2); c++ {
				ids = append(ids, next)
				next++
			}
			txns = append(txns, mkTxn(seq*100+uint64(k), seq*100+uint64(k)+1, ids...))
			total += len(ids)
		}
		switch {
		case len(txns) == 1 && seq%2 == 0: // an older stager's object
			putLegacy(t, mem, seq, txns[0])
			legacyCount++
		default:
			putSegment(t, mem, seq, encodeSegment(t, txns...))
		}
	}
	if legacyCount == 0 {
		t.Skip("random layout produced no legacy objects; rerun")
	}
	applied, lastSeq, processed, err := a.drain(ctx, 0)
	if err != nil {
		t.Fatalf("drain: %v", err)
	}
	if applied != total || lastSeq != segments || len(processed) != segments {
		t.Fatalf("applied=%d/%d lastSeq=%d processed=%d", applied, total, lastSeq, len(processed))
	}
	ids := fs.ids(t)
	for i, id := range ids {
		if id != i+1 {
			t.Fatalf("out of order at %d: %v", i, ids)
		}
	}
	for i, g := range processed {
		if g.seq != uint64(i+1) {
			t.Fatalf("processed out of order: %v", processed)
		}
	}
	if p := lat.peak.Load(); p > cdcApplierParallelism || p < 2 {
		t.Fatalf("peak in-flight reads = %d, want 2..%d", p, cdcApplierParallelism)
	}
	if err := a.checkpoint(ctx, lastSeq, processed); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	if keys, _ := mem.List(ctx, txnKeyPrefix); len(keys) != 0 {
		t.Fatalf("survivors after prune (both suffixes must go): %v", keys)
	}
}

func TestPrefetchOrderAndBound(t *testing.T) {
	mem := newMemLog()
	lat := &latencyLog{changeLog: mem, maxDelay: 2 * time.Millisecond}
	a := &applier{cl: lat, logger: slog.Default()}
	var txns []gatedTxn
	for seq := uint64(1); seq <= 50; seq++ {
		putSegment(t, mem, seq, []byte(fmt.Sprintf("seg-%d", seq)))
		txns = append(txns, gatedTxn{seq: seq, dataKey: txnSegmentKey(seq)})
	}
	p := a.prefetch(context.Background(), txns)
	defer p.stop()
	for i := range txns {
		data, err := p.get(i)
		if err != nil || string(data) != fmt.Sprintf("seg-%d", i+1) {
			t.Fatalf("get(%d) = %q, %v", i, data, err)
		}
		p.release(i)
	}
	if p := lat.peak.Load(); p > cdcApplierParallelism {
		t.Fatalf("peak in-flight = %d > %d", p, cdcApplierParallelism)
	}
}

// A read failure surfaces at its position; stop() must return (no leaked or
// blocked workers) even though later reads were never consumed.
func TestPrefetchStopAfterError(t *testing.T) {
	mem := newMemLog()
	a := &applier{cl: mem, logger: slog.Default()}
	var txns []gatedTxn
	for seq := uint64(1); seq <= 20; seq++ {
		if seq != 3 { // seq 3 has no data object
			putSegment(t, mem, seq, []byte("x"))
		}
		txns = append(txns, gatedTxn{seq: seq, dataKey: txnSegmentKey(seq)})
	}
	p := a.prefetch(context.Background(), txns)
	for i := 0; i < 2; i++ { // consume in order up to the failing slot
		if _, err := p.get(i); err != nil {
			t.Fatalf("get(%d) err = %v", i, err)
		}
		p.release(i)
	}
	if _, err := p.get(2); !errors.Is(err, errChangeLogKeyNotFound) {
		t.Fatalf("get(2) err = %v", err)
	}
	done := make(chan struct{})
	go func() { p.stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stop() did not return")
	}
}

// --- applier: incremental listing -----------------------------------------------

func TestDrainListsFromLastSeq(t *testing.T) {
	mem := newMemLog()
	rec := &listRecorder{changeLog: mem}
	a, fs := newTestApplier(t, rec)
	ctx := context.Background()
	putLegacy(t, mem, 1, mkTxn(100, 101, 1))
	putSegment(t, mem, 2, encodeSegment(t, mkTxn(200, 201, 2)))
	putLegacy(t, mem, 3, mkTxn(300, 301, 3))
	applied, lastSeq, processed, err := a.drain(ctx, 2)
	if err != nil {
		t.Fatalf("drain: %v", err)
	}
	if applied != 1 || lastSeq != 3 || len(processed) != 1 || processed[0].seq != 3 {
		t.Fatalf("applied=%d lastSeq=%d processed=%v", applied, lastSeq, processed)
	}
	if got := fmt.Sprint(fs.ids(t)); got != "[3]" {
		t.Fatalf("ingested %s, want [3]", got)
	}
	if _, _, _, err := a.drain(ctx, 0); err != nil {
		t.Fatalf("drain(0): %v", err)
	}
	if want := []string{txnListStartAfter(2), ""}; fmt.Sprint(rec.startAfter) != fmt.Sprint(want) {
		t.Fatalf("ListFrom bounds = %q, want %q", rec.startAfter, want)
	}
}

// The bound must exclude every key of consumed sequences — whichever data
// suffix they carry — and keep every key of later ones, across the
// ".done" < ".json" < ".jsonl" suffix order and across digit boundaries
// (which the zero padding is there for).
func TestTxnListStartAfterBound(t *testing.T) {
	if txnListStartAfter(0) != "" {
		t.Fatal("lastSeq 0 must list the whole prefix")
	}
	keysOf := func(seq uint64) []string {
		return []string{txnMarkerKey(seq), txnDataKey(seq), txnSegmentKey(seq)}
	}
	for _, last := range []uint64{1, 9, 10, 99, 100, 1 << 40} {
		bound := txnListStartAfter(last)
		for _, seq := range []uint64{last - 1, last} {
			if seq == 0 {
				continue
			}
			for _, k := range keysOf(seq) {
				if k > bound {
					t.Errorf("last=%d: consumed key %s sorts after bound %s", last, k, bound)
				}
			}
		}
		for _, seq := range []uint64{last + 1, last * 10, last*10 + 1} {
			for _, k := range keysOf(seq) {
				if k <= bound {
					t.Errorf("last=%d: unconsumed key %s does not sort after bound %s", last, k, bound)
				}
			}
		}
	}
}

func TestMemLogListFromIsExclusive(t *testing.T) {
	mem := newMemLog()
	putLegacy(t, mem, 1, mkTxn(1, 2, 1))
	putSegment(t, mem, 2, []byte("x"))
	putSegment(t, mem, 3, []byte("x"))
	mem.Put(context.Background(), "hwm", []byte("1"))
	keys, _ := mem.ListFrom(context.Background(), txnKeyPrefix, txnListStartAfter(2))
	if want := []string{txnMarkerKey(3), txnSegmentKey(3)}; fmt.Sprint(keys) != fmt.Sprint(want) {
		t.Fatalf("ListFrom = %v, want %v", keys, want)
	}
	all, _ := mem.List(context.Background(), txnKeyPrefix)
	if len(all) != 6 {
		t.Fatalf("List = %v, want 6 txn keys", all)
	}
}

func TestGCSListQueryBounds(t *testing.T) {
	l := &gcsLog{bucket: "b", prefix: "cdc/run1"}
	q := l.listQuery(txnKeyPrefix, "")
	if q.Prefix != "cdc/run1/txn/" || q.StartOffset != "" {
		t.Fatalf("unbounded query = %+v", q)
	}
	q = l.listQuery(txnKeyPrefix, txnListStartAfter(5))
	if q.Prefix != "cdc/run1/txn/" || q.StartOffset != "cdc/run1/"+txnSegmentKey(5) {
		t.Fatalf("bounded query = %+v", q)
	}
}

func TestS3ListInputBounds(t *testing.T) {
	l := &s3Log{bucket: "b", prefix: "cdc/run1"}
	in := l.listInput(txnKeyPrefix, "")
	if *in.Bucket != "b" || *in.Prefix != "cdc/run1/txn/" || in.StartAfter != nil {
		t.Fatalf("unbounded input = %+v", in)
	}
	in = l.listInput(txnKeyPrefix, txnListStartAfter(5))
	if *in.Prefix != "cdc/run1/txn/" || in.StartAfter == nil || *in.StartAfter != "cdc/run1/"+txnSegmentKey(5) {
		t.Fatalf("bounded input = %+v", in)
	}
}

// --- applier: concurrent prune ---------------------------------------------------

func TestPruneDeletesBothSuffixesWithBoundedConcurrency(t *testing.T) {
	mem := newMemLog()
	lat := &latencyLog{changeLog: mem, maxDelay: 2 * time.Millisecond}
	a := &applier{cl: lat, logger: slog.Default()}
	var txns []gatedTxn
	for seq := uint64(1); seq <= 60; seq++ {
		key := txnSegmentKey(seq)
		if seq%3 == 0 {
			key = txnDataKey(seq)
		}
		putObject(t, mem, key, []byte("x"))
		txns = append(txns, gatedTxn{seq: seq, dataKey: key})
	}
	if err := a.prune(context.Background(), txns); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if keys, _ := mem.List(context.Background(), txnKeyPrefix); len(keys) != 0 {
		t.Fatalf("survivors after prune: %v", keys)
	}
	if p := lat.peak.Load(); p > cdcApplierParallelism || p < 2 {
		t.Fatalf("peak in-flight deletes = %d, want 2..%d", p, cdcApplierParallelism)
	}
}

func TestPruneErrorPropagatesAfterAllDeletes(t *testing.T) {
	mem := newMemLog()
	lat := &latencyLog{changeLog: mem, failDel: txnMarkerKey(4)}
	a := &applier{cl: lat, logger: slog.Default()}
	var txns []gatedTxn
	for seq := uint64(1); seq <= 10; seq++ {
		putSegment(t, mem, seq, []byte("x"))
		txns = append(txns, gatedTxn{seq: seq, dataKey: txnSegmentKey(seq)})
	}
	err := a.prune(context.Background(), txns)
	if err == nil || !strings.Contains(err.Error(), txnMarkerKey(4)) {
		t.Fatalf("prune err = %v, want failure naming %s", err, txnMarkerKey(4))
	}
	keys, _ := mem.List(context.Background(), txnKeyPrefix)
	if len(keys) != 1 || keys[0] != txnMarkerKey(4) {
		t.Fatalf("survivors = %v, want only the rejected key", keys)
	}
}

// End-to-end checkpoint with many segments: the hwm write still precedes the
// first (now concurrent) delete, and the mutex-guarded recorder sees every op.
func TestCheckpointHWMBeforeConcurrentPrune(t *testing.T) {
	var seqs []uint64
	for seq := uint64(1); seq <= 30; seq++ {
		seqs = append(seqs, seq)
	}
	a, rec, txns := newCheckpointFixture(t, seqs...)
	if err := a.checkpoint(context.Background(), 30, txns); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	ops := rec.snapshot()
	if ops[0] != "put:hwm" {
		t.Fatalf("first op = %q, want put:hwm; ops=%v", ops[0], ops)
	}
	if dels := len(ops) - 1; dels != 60 {
		t.Fatalf("deletes = %d, want 60", dels)
	}
}
