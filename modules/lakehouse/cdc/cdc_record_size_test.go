// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

// Tests for the per-record size cap (cdc_record_size.go): what fitRecord drops,
// what it never drops, and that an oversized streamed change reaches the
// ingest stream shrunk instead of failing the segment for ever.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
)

// oversizeSink is an ingestStream that keeps every payload it receives.
type oversizeSink struct {
	payloads []string
}

func (o *oversizeSink) IngestRecordOffset(payload interface{}) (int64, error) {
	o.payloads = append(o.payloads, payload.(string))
	return int64(len(o.payloads)), nil
}
func (o *oversizeSink) Flush() error { return nil }
func (o *oversizeSink) Close() error { return nil }

// oversizeRecord is a raw row with a big and a mid-sized droppable column.
func oversizeRecord(big, mid int) map[string]any {
	return map[string]any{
		"id":              json.Number("7"),
		"event_type":      "FunctionReturn",
		"event_data":      strings.Repeat("x", big),
		"timing_info":     strings.Repeat("y", mid),
		cdcColOp:          string(opInsert),
		cdcColCommitLSN:   int64(100),
		cdcColChangeIndex: 0,
		cdcColIsSeed:      false,
	}
}

func decodeRecordPayload(t *testing.T, payload []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(payload, &out); err != nil {
		t.Fatalf("payload is not JSON: %v", err)
	}
	return out
}

func TestFitRecordUnderLimitIsUnchanged(t *testing.T) {
	rec := oversizeRecord(100, 10)
	want, _ := json.Marshal(rec)
	got, ov, err := fitRecord(rec, []string{"id"}, 1<<20)
	if err != nil || ov != nil {
		t.Fatalf("fitRecord: ov=%+v err=%v, want untouched", ov, err)
	}
	if string(got) != string(want) {
		t.Fatalf("payload changed under the limit")
	}
}

func TestFitRecordZeroLimitDisablesTheCap(t *testing.T) {
	_, ov, err := fitRecord(oversizeRecord(5000, 10), []string{"id"}, 0)
	if err != nil || ov != nil {
		t.Fatalf("limit 0 must not shrink: ov=%+v err=%v", ov, err)
	}
}

func TestFitRecordDropsTheLargestNonKeyColumnFirst(t *testing.T) {
	rec := oversizeRecord(5000, 1000)
	payload, ov, err := fitRecord(rec, []string{"id"}, 2000)
	if err != nil {
		t.Fatalf("fitRecord: %v", err)
	}
	if ov == nil || strings.Join(ov.dropped, ",") != "event_data" {
		t.Fatalf("dropped = %+v, want [event_data]", ov)
	}
	if int64(len(payload)) > 2000 {
		t.Fatalf("payload %d B still over the limit", len(payload))
	}
	out := decodeRecordPayload(t, payload)
	if out["event_data"] != nil {
		t.Fatalf("event_data not NULL: %v", out["event_data"])
	}
	if s, _ := out["timing_info"].(string); len(s) != 1000 {
		t.Fatalf("timing_info disturbed: %d chars", len(s))
	}
	if out["id"] != float64(7) || out["event_type"] != "FunctionReturn" {
		t.Fatalf("key or small column disturbed: id=%v event_type=%v", out["id"], out["event_type"])
	}
	if out[cdcColOp] != string(opInsert) || out[cdcColIsSeed] != false || out[cdcColCommitLSN] != float64(100) {
		t.Fatalf("metadata disturbed: %v %v %v", out[cdcColOp], out[cdcColIsSeed], out[cdcColCommitLSN])
	}
	if rec["event_data"] == nil {
		t.Fatalf("fitRecord mutated the caller's record")
	}
}

func TestFitRecordDropsSeveralColumnsLargestFirst(t *testing.T) {
	payload, ov, err := fitRecord(oversizeRecord(5000, 1000), []string{"id"}, 300)
	if err != nil {
		t.Fatalf("fitRecord: %v", err)
	}
	if ov == nil || strings.Join(ov.dropped, ",") != "event_data,timing_info" {
		t.Fatalf("dropped = %+v, want [event_data timing_info]", ov)
	}
	if int64(len(payload)) > 300 {
		t.Fatalf("payload %d B still over the limit", len(payload))
	}
	if ov.bytes < 6000 {
		t.Fatalf("original size not recorded: %d", ov.bytes)
	}
}

func TestFitRecordBreaksSizeTiesByName(t *testing.T) {
	rec := map[string]any{
		"id":     json.Number("1"),
		"b_col":  strings.Repeat("x", 500),
		"a_col":  strings.Repeat("x", 500),
		cdcColOp: string(opInsert),
	}
	_, ov, err := fitRecord(rec, []string{"id"}, 600)
	if err != nil || ov == nil || strings.Join(ov.dropped, ",") != "a_col" {
		t.Fatalf("dropped = %+v err=%v, want [a_col] (name order on a size tie)", ov, err)
	}
}

func TestFitRecordNeverDropsKeyOrMetadata(t *testing.T) {
	rec := map[string]any{
		"id":              strings.Repeat("k", 2000),
		"small":           "v",
		cdcColOp:          string(opInsert),
		cdcColCommitLSN:   int64(1),
		cdcColChangeIndex: 0,
		cdcColIsSeed:      false,
	}
	_, ov, err := fitRecord(rec, []string{"id"}, 500)
	if err == nil {
		t.Fatalf("a record whose key alone exceeds the limit must fail closed (ov=%+v)", ov)
	}
	if !strings.Contains(err.Error(), "limit 500 B") {
		t.Fatalf("error should name the limit: %v", err)
	}
}

// TestDrainShrinksOversizedChange: a streamed change whose record exceeds the
// cap reaches the stream shrunk (largest non-key value NULL), counts as
// applied, and the transaction is consumed — the segment is not failed.
func TestDrainShrinksOversizedChange(t *testing.T) {
	cl, err := newMemStore().changeLogFor("20260101T000000Z")
	if err != nil {
		t.Fatalf("changeLogFor: %v", err)
	}
	txn := decodedTxn{CommitLSN: 100, Changes: []decodedChange{{
		Op: opInsert, Table: "script_workflow_events", CommitLSN: 100,
		New: map[string]any{"id": json.Number("7"), "event_type": "FunctionReturn", "event_data": strings.Repeat("x", 5000)},
	}}}
	data, _ := json.Marshal(txn)
	ctx := context.Background()
	if perr := cl.Put(ctx, txnDataKey(1), data); perr != nil {
		t.Fatalf("stage txn: %v", perr)
	}
	if perr := cl.Put(ctx, txnMarkerKey(1), nil); perr != nil {
		t.Fatalf("stage marker: %v", perr)
	}
	sink := &oversizeSink{}
	a := &applier{
		cl: cl,
		plans: map[string]*tablePlan{"script_workflow_events": {
			srcTable: "script_workflow_events", deltaTable: "script_workflow_events",
			keyKind: keyPK, keyCols: []string{"id"},
		}},
		openStream:     func(string) (ingestStream, error) { return sink, nil },
		streams:        map[string]ingestStream{},
		ensured:        map[string]bool{"script_workflow_events": true}, // sm is nil: the schema path must not run
		maxRecordBytes: 2000,
		logger:         slogt.New(t),
	}
	applied, lastSeq, processed, err := a.drain(ctx, 0)
	if err != nil {
		t.Fatalf("drain: %v", err)
	}
	if applied != 1 || lastSeq != 1 || len(processed) != 1 {
		t.Fatalf("applied=%d lastSeq=%d processed=%d, want 1/1/1", applied, lastSeq, len(processed))
	}
	if len(sink.payloads) != 1 {
		t.Fatalf("stream got %d payloads, want 1", len(sink.payloads))
	}
	out := decodeRecordPayload(t, []byte(sink.payloads[0]))
	if out["event_data"] != nil || out["event_type"] != "FunctionReturn" || out["id"] != float64(7) || out[cdcColOp] != string(opInsert) {
		t.Fatalf("shrunk payload wrong: %v", out)
	}
}

// TestDrainFailsClosedWhenKeyExceedsTheCap: a record that cannot be made to
// fit (its key alone is over the cap) still fails the segment, as before.
func TestDrainFailsClosedWhenKeyExceedsTheCap(t *testing.T) {
	cl, err := newMemStore().changeLogFor("20260101T000000Z")
	if err != nil {
		t.Fatalf("changeLogFor: %v", err)
	}
	txn := decodedTxn{CommitLSN: 100, Changes: []decodedChange{{
		Op: opInsert, Table: "t", CommitLSN: 100,
		New: map[string]any{"k": strings.Repeat("k", 3000), "v": "x"},
	}}}
	data, _ := json.Marshal(txn)
	ctx := context.Background()
	if perr := cl.Put(ctx, txnDataKey(1), data); perr != nil {
		t.Fatalf("stage txn: %v", perr)
	}
	if perr := cl.Put(ctx, txnMarkerKey(1), nil); perr != nil {
		t.Fatalf("stage marker: %v", perr)
	}
	sink := &oversizeSink{}
	a := &applier{
		cl:             cl,
		plans:          map[string]*tablePlan{"t": {srcTable: "t", deltaTable: "t", keyKind: keyPK, keyCols: []string{"k"}}},
		openStream:     func(string) (ingestStream, error) { return sink, nil },
		streams:        map[string]ingestStream{},
		ensured:        map[string]bool{"t": true},
		maxRecordBytes: 2000,
		logger:         slogt.New(t),
	}
	if _, _, _, err := a.drain(ctx, 0); err == nil || !strings.Contains(err.Error(), "limit 2000 B") {
		t.Fatalf("drain must fail closed naming the limit, got %v", err)
	}
	if len(sink.payloads) != 0 {
		t.Fatalf("nothing may reach the stream: %d payloads", len(sink.payloads))
	}
}
