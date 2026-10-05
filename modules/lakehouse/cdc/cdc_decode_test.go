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
	"strings"
	"testing"

	"github.com/jackc/pglogrepl"
)

// Decoder-level tests for the unchanged-TOAST ('u') paths: sentinel emission
// under REPLICA IDENTITY DEFAULT, coalescing under FULL, the key-only-image
// trap, and the non-STRING fail-closed guard.

const (
	testOIDInt8    = 20
	testOIDText    = 25
	testOIDNumeric = 1700
)

func testRelation(id uint32, cols ...*pglogrepl.RelationMessageColumn) *pglogrepl.RelationMessage {
	return &pglogrepl.RelationMessage{
		RelationID:   id,
		Namespace:    "public",
		RelationName: "t1",
		Columns:      cols,
	}
}

func col(name string, oid uint32, key bool) *pglogrepl.RelationMessageColumn {
	var flags uint8
	if key {
		flags = relColumnFlagKey
	}
	return &pglogrepl.RelationMessageColumn{Flags: flags, Name: name, DataType: oid}
}

func textCol(v string) *pglogrepl.TupleDataColumn {
	return &pglogrepl.TupleDataColumn{DataType: pglogrepl.TupleDataTypeText, Data: []byte(v)}
}

func toastCol() *pglogrepl.TupleDataColumn {
	return &pglogrepl.TupleDataColumn{DataType: pglogrepl.TupleDataTypeToast}
}

func nullCol() *pglogrepl.TupleDataColumn {
	return &pglogrepl.TupleDataColumn{DataType: pglogrepl.TupleDataTypeNull}
}

func decodeOneTxn(t *testing.T, d *decoder, msgs ...pglogrepl.Message) *decodedTxn {
	t.Helper()
	var out *decodedTxn
	for _, m := range msgs {
		txn, err := d.process(m)
		if err != nil {
			t.Fatalf("process(%T): %v", m, err)
		}
		if txn != nil {
			out = txn
		}
	}
	if out == nil {
		t.Fatal("no committed txn decoded")
	}
	return out
}

func TestDecodeUnchangedToastSentinel(t *testing.T) {
	d := newDecoder()
	rel := testRelation(1, col("id", testOIDInt8, true), col("payload", testOIDText, false))

	// REPLICA IDENTITY DEFAULT update: no old tuple, payload unchanged-TOAST.
	txn := decodeOneTxn(t, d,
		rel,
		&pglogrepl.BeginMessage{},
		&pglogrepl.UpdateMessage{RelationID: 1, NewTuple: &pglogrepl.TupleData{
			Columns: []*pglogrepl.TupleDataColumn{textCol("7"), toastCol()},
		}},
		&pglogrepl.CommitMessage{CommitLSN: 100, TransactionEndLSN: 101},
	)
	ch := txn.Changes[0]
	if ch.New["payload"] != cdcUnavailableValue {
		t.Fatalf("payload = %v, want sentinel %q", ch.New["payload"], cdcUnavailableValue)
	}
	if ch.Key["id"] == nil {
		t.Fatal("key must come from the new row under REPLICA IDENTITY DEFAULT")
	}
}

func TestDecodeUnchangedToastCoalescedFromFullOldImage(t *testing.T) {
	d := newDecoder()
	rel := testRelation(1, col("id", testOIDInt8, true), col("payload", testOIDText, false))

	txn := decodeOneTxn(t, d,
		rel,
		&pglogrepl.BeginMessage{},
		&pglogrepl.UpdateMessage{
			RelationID:   1,
			OldTupleType: 'O', // FULL old image (REPLICA IDENTITY FULL)
			OldTuple: &pglogrepl.TupleData{
				Columns: []*pglogrepl.TupleDataColumn{textCol("7"), textCol("big-toast-value")},
			},
			NewTuple: &pglogrepl.TupleData{
				Columns: []*pglogrepl.TupleDataColumn{textCol("7"), toastCol()},
			},
		},
		&pglogrepl.CommitMessage{CommitLSN: 100, TransactionEndLSN: 101},
	)
	if got := txn.Changes[0].New["payload"]; got != "big-toast-value" {
		t.Fatalf("payload = %v, want coalesced old value", got)
	}
}

func TestDecodeKeyOnlyOldImageDoesNotCoalesce(t *testing.T) {
	d := newDecoder()
	rel := testRelation(1, col("id", testOIDInt8, true), col("payload", testOIDText, false))

	// Key-changing update under DEFAULT: old image is key-only ('K') — its
	// non-key columns are genuine NULLs and must NOT be coalesced over the
	// unchanged-TOAST marker; the sentinel must win.
	txn := decodeOneTxn(t, d,
		rel,
		&pglogrepl.BeginMessage{},
		&pglogrepl.UpdateMessage{
			RelationID:   1,
			OldTupleType: 'K',
			OldTuple: &pglogrepl.TupleData{
				Columns: []*pglogrepl.TupleDataColumn{textCol("7"), nullCol()},
			},
			NewTuple: &pglogrepl.TupleData{
				Columns: []*pglogrepl.TupleDataColumn{textCol("8"), toastCol()},
			},
		},
		&pglogrepl.CommitMessage{CommitLSN: 100, TransactionEndLSN: 101},
	)
	if got := txn.Changes[0].New["payload"]; got != cdcUnavailableValue {
		t.Fatalf("payload = %v, want sentinel (key-only old image must not coalesce)", got)
	}
}

func TestDecodeUnchangedToastNonStringFailsClosed(t *testing.T) {
	d := newDecoder()
	rel := testRelation(1, col("id", testOIDInt8, true), col("amount", testOIDNumeric, false))

	for _, m := range []pglogrepl.Message{rel, &pglogrepl.BeginMessage{}} {
		if _, err := d.process(m); err != nil {
			t.Fatal(err)
		}
	}
	_, err := d.process(&pglogrepl.UpdateMessage{RelationID: 1, NewTuple: &pglogrepl.TupleData{
		Columns: []*pglogrepl.TupleDataColumn{textCol("7"), toastCol()},
	}})
	if err == nil || !strings.Contains(err.Error(), "cdc_rif_full_tables") {
		t.Fatalf("want fail-closed error pointing at cdc_rif_full_tables, got %v", err)
	}
}

func TestDecodeLegitNullIsNotSentinel(t *testing.T) {
	d := newDecoder()
	rel := testRelation(1, col("id", testOIDInt8, true), col("payload", testOIDText, false))

	txn := decodeOneTxn(t, d,
		rel,
		&pglogrepl.BeginMessage{},
		&pglogrepl.UpdateMessage{RelationID: 1, NewTuple: &pglogrepl.TupleData{
			Columns: []*pglogrepl.TupleDataColumn{textCol("7"), nullCol()},
		}},
		&pglogrepl.CommitMessage{CommitLSN: 100, TransactionEndLSN: 101},
	)
	if got, present := txn.Changes[0].New["payload"]; !present || got != nil {
		t.Fatalf("payload = %v (present=%v), want a present, genuine NULL", got, present)
	}
}

// Review 2226fbf0: the stream decoder must deliver json/jsonb as the exact
// JSON text. Routing through pgtype's JSONCodec decodes to `any`, so a jsonb
// scalar becomes a native bool (fails Zerobus's STRING check) and big integers
// round through float64.
func TestDecodeJSONBTextPassthrough(t *testing.T) {
	d := newDecoder()
	rel := testRelation(1,
		col("id", testOIDInt8, true),
		col("doc", pgOIDJSONB, false),
		col("plain", pgOIDJSON, false),
	)
	txn := decodeOneTxn(t, d,
		rel,
		&pglogrepl.BeginMessage{},
		&pglogrepl.InsertMessage{RelationID: 1, Tuple: &pglogrepl.TupleData{
			Columns: []*pglogrepl.TupleDataColumn{
				textCol("7"),
				textCol("true"), // jsonb SCALAR — must stay the text "true"
				textCol(`{"n": 9007199254740993}`),
			},
		}},
		&pglogrepl.CommitMessage{CommitLSN: 100, TransactionEndLSN: 101},
	)
	ch := txn.Changes[0]
	if got := ch.New["doc"]; got != "true" {
		t.Fatalf("jsonb scalar -> %#v (%T), want the string %q", got, got, "true")
	}
	if got := ch.New["plain"]; got != `{"n": 9007199254740993}` {
		t.Fatalf("json doc -> %#v, want verbatim text", got)
	}
}
