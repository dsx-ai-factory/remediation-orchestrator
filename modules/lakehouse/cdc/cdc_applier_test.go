// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

// Crash-window regression tests for the applier checkpoint (review finding C2):
// the sequence high-water must be durable BEFORE the transaction objects are
// pruned, and a failed hwm write must retain the objects. The recordingLog
// wrapper captures the mutating-operation order so the window is asserted
// deterministically, without a real store or a crash.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// recordingLog wraps a changeLog, records mutating-op order, and can inject a
// Put failure for a specific key. The prune runs deletes concurrently, so the
// op log is mutex-guarded.
type recordingLog struct {
	changeLog
	mu      sync.Mutex
	ops     []string
	failPut map[string]error
}

func (r *recordingLog) record(op string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ops = append(r.ops, op)
}

// snapshot returns a copy of the op log.
func (r *recordingLog) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.ops...)
}

func (r *recordingLog) Put(ctx context.Context, key string, data []byte) error {
	if err := r.failPut[key]; err != nil {
		r.record("put-fail:" + key)
		return err
	}
	r.record("put:" + key)
	return r.changeLog.Put(ctx, key, data)
}

func (r *recordingLog) Delete(ctx context.Context, key string) error {
	r.record("del:" + key)
	return r.changeLog.Delete(ctx, key)
}

func newCheckpointFixture(t *testing.T, seqs ...uint64) (*applier, *recordingLog, []gatedTxn) {
	t.Helper()
	cl, err := newMemStore().changeLogFor("20260101T000000Z")
	if err != nil {
		t.Fatalf("changeLogFor: %v", err)
	}
	rec := &recordingLog{changeLog: cl, failPut: map[string]error{}}
	var txns []gatedTxn
	for _, seq := range seqs {
		dataKey := txnDataKey(seq)
		for _, k := range []string{dataKey, txnMarkerKeyFor(dataKey)} {
			if err := cl.Put(context.Background(), k, []byte("x")); err != nil {
				t.Fatalf("seed %s: %v", k, err)
			}
		}
		txns = append(txns, gatedTxn{seq: seq, dataKey: dataKey})
	}
	return &applier{cl: rec, logger: slog.Default()}, rec, txns
}

func TestCheckpointPersistsHWMBeforePrune(t *testing.T) {
	a, rec, txns := newCheckpointFixture(t, 1, 2)
	if err := a.checkpoint(context.Background(), 2, txns); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	var sawHWM bool
	for _, op := range rec.ops {
		if op == "put:hwm" {
			sawHWM = true
		}
		if strings.HasPrefix(op, "del:") && !sawHWM {
			t.Fatalf("prune before hwm write — crash window reopened; ops=%v", rec.ops)
		}
	}
	if !sawHWM {
		t.Fatalf("hwm never persisted; ops=%v", rec.ops)
	}
	if data, err := a.cl.Read(context.Background(), "hwm"); err != nil || string(data) != "2" {
		t.Fatalf("hwm = %q, %v; want \"2\"", data, err)
	}
	if keys, _ := a.cl.List(context.Background(), txnKeyPrefix); len(keys) != 0 {
		t.Fatalf("txn objects survived prune: %v", keys)
	}
}

func TestCheckpointHWMFailureRetainsObjects(t *testing.T) {
	a, rec, txns := newCheckpointFixture(t, 7)
	boom := errors.New("store down")
	rec.failPut["hwm"] = boom
	if err := a.checkpoint(context.Background(), 7, txns); !errors.Is(err, boom) {
		t.Fatalf("checkpoint err = %v; want %v", err, boom)
	}
	for _, op := range rec.ops {
		if strings.HasPrefix(op, "del:") {
			t.Fatalf("objects pruned despite hwm write failure; ops=%v", rec.ops)
		}
	}
	if keys, _ := a.cl.List(context.Background(), txnKeyPrefix); len(keys) != 2 {
		t.Fatalf("expected data+marker retained, got %v", keys)
	}
}

func TestCheckpointNoopWithoutProcessed(t *testing.T) {
	a, rec, _ := newCheckpointFixture(t)
	if err := a.checkpoint(context.Background(), 99, nil); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	if len(rec.ops) != 0 {
		t.Fatalf("expected no ops, got %v", rec.ops)
	}
}

func TestPersistHWMMonotonic(t *testing.T) {
	a, _, _ := newCheckpointFixture(t)
	ctx := context.Background()
	read := func() string {
		data, err := a.cl.Read(ctx, "hwm")
		if err != nil {
			t.Fatalf("read hwm: %v", err)
		}
		return string(data)
	}
	if err := a.persistHWM(ctx, 5); err != nil {
		t.Fatalf("persistHWM(5): %v", err)
	}
	if got := read(); got != "5" {
		t.Fatalf("hwm = %q, want 5", got)
	}
	// A stale/lower writer must not regress the floor.
	if err := a.persistHWM(ctx, 3); err != nil {
		t.Fatalf("persistHWM(3): %v", err)
	}
	if got := read(); got != "5" {
		t.Fatalf("hwm regressed to %q; want 5", got)
	}
	if err := a.persistHWM(ctx, 9); err != nil {
		t.Fatalf("persistHWM(9): %v", err)
	}
	if got := read(); got != "9" {
		t.Fatalf("hwm = %q, want 9", got)
	}
}

// Stream-side mirror of the seed's NULL-key exclusion: a change whose
// dedup-key component is NULL (or absent) is skipped, not ingested — seed and
// stream must agree on which rows exist.
func TestChangeNullKeyCol(t *testing.T) {
	uq := &tablePlan{keyKind: keyUnique, keyCols: []string{"node_id", "part"}, nullableKeyCols: []string{"node_id", "part"}}
	pk := &tablePlan{keyKind: keyPK, keyCols: []string{"id"}} // no nullableKeyCols: always passes

	cases := []struct {
		name string
		plan *tablePlan
		ch   decodedChange
		col  string
		null bool
	}{
		{"pk immune", pk, decodedChange{Op: opInsert, New: map[string]any{"id": nil}}, "", false},
		{"insert null", uq, decodedChange{Op: opInsert, New: map[string]any{"node_id": nil, "part": "gpu"}}, "node_id", true},
		{"insert absent", uq, decodedChange{Op: opInsert, New: map[string]any{"node_id": "n1"}}, "part", true},
		{"insert ok", uq, decodedChange{Op: opInsert, New: map[string]any{"node_id": "n1", "part": "gpu"}}, "", false},
		{"delete null key", uq, decodedChange{Op: opDelete, Key: map[string]any{"node_id": "n1", "part": nil}}, "part", true},
		{"delete ok", uq, decodedChange{Op: opDelete, Key: map[string]any{"node_id": "n1", "part": "gpu"}}, "", false},
	}
	for _, c := range cases {
		col, isNull := changeNullKeyCol(c.plan, c.ch)
		if isNull != c.null || col != c.col {
			t.Errorf("%s: got (%q,%v), want (%q,%v)", c.name, col, isNull, c.col, c.null)
		}
	}
}

// A staged txn consisting solely of NULL-key changes is consumed (processed,
// prunable, hwm-advancing) without ever opening a Zerobus stream.
func TestDrainSkipsNullKeyChanges(t *testing.T) {
	cl, err := newMemStore().changeLogFor("20260101T000000Z")
	if err != nil {
		t.Fatalf("changeLogFor: %v", err)
	}
	txn := decodedTxn{CommitLSN: 100, Changes: []decodedChange{{
		Op: opInsert, Table: "slurm_nodes_partitions", CommitLSN: 100,
		New: map[string]any{"node_id": nil, "part": "gpu"},
	}}}
	data, _ := json.Marshal(txn)
	ctx := context.Background()
	if perr := cl.Put(ctx, txnDataKey(1), data); perr != nil {
		t.Fatalf("stage txn: %v", perr)
	}
	if perr := cl.Put(ctx, txnMarkerKey(1), nil); perr != nil {
		t.Fatalf("stage marker: %v", perr)
	}
	a := &applier{
		cl: cl,
		plans: map[string]*tablePlan{"slurm_nodes_partitions": {
			keyKind: keyUnique, keyCols: []string{"node_id", "part"}, nullableKeyCols: []string{"node_id", "part"},
			deltaTable: "slurm_nodes_partitions",
		}},
		logger: slog.Default(),
		// zb and sm are nil: reaching the stream/ensure path would panic,
		// which is exactly what this test guards against.
	}
	applied, lastSeq, processed, err := a.drain(ctx, 0)
	if err != nil {
		t.Fatalf("drain: %v", err)
	}
	if applied != 0 {
		t.Fatalf("applied = %d, want 0 (change must be skipped)", applied)
	}
	if lastSeq != 1 || len(processed) != 1 {
		t.Fatalf("txn not consumed: lastSeq=%d processed=%v", lastSeq, processed)
	}
}

// TestCoveredBySeedBoundary pins the cFloor gate's strictness: a txn committing
// exactly at C is streamed by PostgreSQL but not provably present in the seed
// snapshot, so it MUST be applied. (A `<=` gate here silently loses it — the
// is_seed view tiebreaker exists precisely for the == C duplicate case.)
func TestCoveredBySeedBoundary(t *testing.T) {
	if !cdcCoveredBySeed(99, 100) {
		t.Fatal("commit below C must be covered by the seed (skipped)")
	}
	if cdcCoveredBySeed(100, 100) {
		t.Fatal("commit exactly at C must be applied, not skipped")
	}
	if cdcCoveredBySeed(101, 100) {
		t.Fatal("commit after C must be applied")
	}
}

// noSchemaEnsure is the schemaEnsurer for tests that do not exercise the
// Delta schema path: every record's columns count as present.
type noSchemaEnsure struct{}

func (noSchemaEnsure) ensureTableAndColumns(context.Context, string, map[string]interface{}, map[string]string) (bool, error) {
	return false, nil
}

// recordingEnsurer records the records ensureTableAndColumns is called with,
// logs each call into a shared op log, and returns a scripted error.
type recordingEnsurer struct {
	ops   *[]string
	calls []map[string]any
	err   error
}

func (e *recordingEnsurer) ensureTableAndColumns(_ context.Context, table string, rec map[string]interface{}, _ map[string]string) (bool, error) {
	e.calls = append(e.calls, rec)
	*e.ops = append(*e.ops, "ensure:"+table)
	return false, e.err
}

// opStream is an ingestStream that logs its calls into the shared op log.
type opStream struct {
	name     string
	ops      *[]string
	payloads []string
}

func (s *opStream) IngestRecordOffset(payload interface{}) (int64, error) {
	s.payloads = append(s.payloads, payload.(string))
	*s.ops = append(*s.ops, "ingest:"+s.name)
	return int64(len(s.payloads)), nil
}

func (s *opStream) Flush() error { *s.ops = append(*s.ops, "flush:"+s.name); return nil }
func (s *opStream) Close() error { *s.ops = append(*s.ops, "close:"+s.name); return nil }

// newSchemaFixture builds an applier whose stream opens and schema checks land
// in one op log, so their order can be asserted. Every open returns a new
// stream, named s1, s2, ... in order.
func newSchemaFixture(ens *recordingEnsurer) (*applier, *[]string, *[]*opStream) {
	ops := &[]string{}
	ens.ops = ops
	streams := &[]*opStream{}
	a := &applier{
		plans:   map[string]*tablePlan{"t": {srcTable: "t", deltaTable: "t", keyKind: keyPK, keyCols: []string{"id"}}},
		sm:      ens,
		logger:  slog.Default(),
		streams: map[string]ingestStream{},
		openStream: func(table string) (ingestStream, error) {
			*ops = append(*ops, "open:"+table)
			s := &opStream{name: "s" + strconv.Itoa(len(*streams)+1), ops: ops}
			*streams = append(*streams, s)
			return s, nil
		},
	}
	return a, ops, streams
}

// TestApplyChangesChecksColumnsBeforeOpeningTheStream: the Delta table is
// made to hold the record's columns BEFORE the stream for it is opened — a
// stream created against the old table rejects a column the check adds a
// moment later.
func TestApplyChangesChecksColumnsBeforeOpeningTheStream(t *testing.T) {
	ens := &recordingEnsurer{}
	a, ops, _ := newSchemaFixture(ens)
	n, err := a.applyChanges(context.Background(), []decodedChange{
		{Op: opInsert, Table: "t", CommitLSN: 10, New: map[string]any{"id": json.Number("1"), "v": "a"}},
	})
	if err != nil || n != 1 {
		t.Fatalf("applyChanges = %d, %v; want 1, nil", n, err)
	}
	if want := "ensure:t open:t ingest:s1"; strings.Join(*ops, " ") != want {
		t.Fatalf("ops = %v; want %q", *ops, want)
	}
}

// TestApplyChangesReopensTheStreamWhenALaterRecordAddsAColumn: a batch that
// straddles a source schema migration — a delete tombstone (key columns only)
// first, then rows carrying a new column. The second record runs the schema
// check again with the wider record, and the stream opened against the old
// table is flushed and closed so the next record opens a fresh one. A third
// record with the same columns adds neither a check nor a stream.
func TestApplyChangesReopensTheStreamWhenALaterRecordAddsAColumn(t *testing.T) {
	ens := &recordingEnsurer{}
	a, ops, streams := newSchemaFixture(ens)
	n, err := a.applyChanges(context.Background(), []decodedChange{
		{Op: opDelete, Table: "t", CommitLSN: 10, Key: map[string]any{"id": json.Number("1")}},
		{Op: opInsert, Table: "t", CommitLSN: 11, New: map[string]any{"id": json.Number("2"), "v": "a", "added": "x"}},
		{Op: opInsert, Table: "t", CommitLSN: 12, New: map[string]any{"id": json.Number("3"), "v": "b", "added": "y"}},
	})
	if err != nil || n != 3 {
		t.Fatalf("applyChanges = %d, %v; want 3, nil", n, err)
	}
	want := "ensure:t open:t ingest:s1 ensure:t flush:s1 close:s1 open:t ingest:s2 ingest:s2"
	if strings.Join(*ops, " ") != want {
		t.Fatalf("ops = %v; want %q", *ops, want)
	}
	if len(ens.calls) != 2 || ens.calls[1]["added"] != "x" {
		t.Fatalf("schema checks = %v; want two, the second with the new column", ens.calls)
	}
	if len(*streams) != 2 || len((*streams)[0].payloads) != 1 || len((*streams)[1].payloads) != 2 {
		t.Fatalf("payload routing wrong: %d streams", len(*streams))
	}
	if a.streams["t"] != (*streams)[1] {
		t.Fatalf("the applier must keep the new stream for the table")
	}
}

// TestApplyChangesSchemaErrorOpensNoStream: a failed schema check fails the
// segment before any stream is opened or any record ingested.
func TestApplyChangesSchemaErrorOpensNoStream(t *testing.T) {
	boom := errors.New("warehouse down")
	ens := &recordingEnsurer{err: boom}
	a, ops, _ := newSchemaFixture(ens)
	_, err := a.applyChanges(context.Background(), []decodedChange{
		{Op: opInsert, Table: "t", CommitLSN: 10, New: map[string]any{"id": json.Number("1")}},
	})
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "ensure delta table t") {
		t.Fatalf("err = %v; want the schema error, naming the table", err)
	}
	if strings.Join(*ops, " ") != "ensure:t" {
		t.Fatalf("ops = %v; want only the schema check", *ops)
	}
}
