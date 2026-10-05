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
	"bytes"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestCDCFormatValueNumeric(t *testing.T) {
	cases := []struct {
		n    pgtype.Numeric
		want string
	}{
		{pgtype.Numeric{Int: big.NewInt(12), Exp: 0, Valid: true}, "12"},
		{pgtype.Numeric{Int: big.NewInt(125), Exp: -1, Valid: true}, "12.5"},
		{pgtype.Numeric{Int: big.NewInt(5), Exp: -2, Valid: true}, "0.05"},
		{pgtype.Numeric{Int: big.NewInt(12), Exp: 2, Valid: true}, "1200"},
		{pgtype.Numeric{Int: big.NewInt(-314), Exp: -2, Valid: true}, "-3.14"},
	}
	for _, c := range cases {
		if got := cdcFormatValue(c.n); got != c.want {
			t.Errorf("numeric{%v,exp=%d} -> %#v, want %q", c.n.Int, c.n.Exp, got, c.want)
		}
	}
	if got := cdcFormatValue(pgtype.Numeric{Valid: false}); got != nil {
		t.Errorf("invalid numeric -> %#v, want nil", got)
	}
}

func TestUUIDString(t *testing.T) {
	// Bytes of 00112233-4455-6677-8899-aabbccddeeff.
	b := [16]byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	got := uuidString(b)
	want := "00112233-4455-6677-8899-aabbccddeeff"
	if got != want {
		t.Fatalf("uuidString = %q, want %q", got, want)
	}
}

// The core invariant: the same logical UUID must serialize identically no matter
// which decode path produced the Go value — [16]byte (both pgx binary Values()
// and pgoutput text via pgtype currently yield this), pgtype.UUID, or an
// already-canonical string. If any of these diverged, dedup in v_bg_* would split
// one key into multiple partitions and double-count the row.
func TestCDCFormatValueUUIDParity(t *testing.T) {
	b := [16]byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	canonical := "00112233-4455-6677-8899-aabbccddeeff"

	cases := map[string]any{
		"array":        b,
		"pgtype.Valid": pgtype.UUID{Bytes: b, Valid: true},
		"string":       canonical,
	}
	for name, in := range cases {
		if got := cdcFormatValue(in); got != canonical {
			t.Errorf("%s: cdcFormatValue = %#v, want %q", name, got, canonical)
		}
	}
}

func TestCDCFormatValueNullUUID(t *testing.T) {
	if got := cdcFormatValue(pgtype.UUID{Valid: false}); got != nil {
		t.Errorf("invalid pgtype.UUID: cdcFormatValue = %#v, want nil", got)
	}
}

// Non-UUID values must be untouched — cdcFormatValue delegates to formatValue.
func TestCDCFormatValuePassthrough(t *testing.T) {
	if got := cdcFormatValue(int64(42)); got != int64(42) {
		t.Errorf("int64: got %#v", got)
	}
	if got := cdcFormatValue("hello"); got != "hello" {
		t.Errorf("string: got %#v", got)
	}
	if got := cdcFormatValue(nil); got != nil {
		t.Errorf("nil: got %#v", got)
	}
	// []byte still routes through formatValue's []byte→string case.
	if got := cdcFormatValue([]byte("jsonb")); got != "jsonb" {
		t.Errorf("[]byte: got %#v", got)
	}
}

func TestCDCFormatValueOIDDate(t *testing.T) {
	cases := []struct {
		in   time.Time
		want int64
	}{
		{time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC), 0},
		{time.Date(1970, 1, 2, 0, 0, 0, 0, time.UTC), 1},
		{time.Date(2026, 8, 13, 0, 0, 0, 0, time.UTC), 20678},
		{time.Date(1969, 12, 31, 0, 0, 0, 0, time.UTC), -1}, // pre-epoch: floor, not truncate
		{time.Date(1969, 12, 30, 0, 0, 0, 0, time.UTC), -2},
	}
	for _, c := range cases {
		if got := cdcFormatValueOID(c.in, pgOIDDate); got != c.want {
			t.Errorf("date %v -> %#v, want %d (days since epoch)", c.in, got, c.want)
		}
	}
	// Non-date OIDs keep the TIMESTAMP encoding (epoch µs).
	ts := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	if got := cdcFormatValueOID(ts, 1184 /* timestamptz */); got != ts.UnixMicro() {
		t.Errorf("timestamptz -> %#v, want %d", got, ts.UnixMicro())
	}
	// Non-time values with the date OID fall through unharmed (e.g. NULL).
	if got := cdcFormatValueOID(nil, pgOIDDate); got != nil {
		t.Errorf("nil date -> %#v, want nil", got)
	}
}

func TestStagedTxnBigintExactThroughUseNumber(t *testing.T) {
	// The stager JSON-marshals staged txns; the applier must decode with
	// UseNumber or int64 values above 2^53 round through float64 and the
	// stream image diverges from the exact seed image of the same row.
	exact := int64(9007199254740993) // 2^53 + 1: rounds to ...992 via float64
	in := decodedTxn{
		CommitLSN: 42,
		Changes: []decodedChange{{
			Op:  opInsert,
			New: map[string]any{"id": exact},
		}},
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out decodedTxn
	if derr := dec.Decode(&out); derr != nil {
		t.Fatal(derr)
	}
	rec := recordFromChange(out.Changes[0])
	payload, perr := json.Marshal(rec)
	if perr != nil {
		t.Fatal(perr)
	}
	if !strings.Contains(string(payload), "9007199254740993") {
		t.Errorf("bigint lost precision through the stage/apply hop: %s", payload)
	}
}

// Review finding C6: bytea must survive round-trip. The generic []byte→string
// branch destroys non-UTF-8 payloads (JSON marshaling substitutes U+FFFD);
// bytea columns are declared Delta BINARY, whose JSON wire form is base64.
func TestCDCFormatValueOIDBytea(t *testing.T) {
	digest := []byte{0xde, 0xad, 0xbe, 0xef, 0xff, 0xfe, 0x00, 0x01} // invalid UTF-8 on purpose
	got := cdcFormatValueOID(digest, pgOIDBytea)
	s, ok := got.(string)
	if !ok {
		t.Fatalf("bytea -> %T, want base64 string", got)
	}
	back, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("output %q is not base64: %v", s, err)
	}
	if !bytes.Equal(back, digest) {
		t.Fatalf("round-trip lost bytes: %x -> %q -> %x", digest, s, back)
	}

	// Defensive string fallback: PostgreSQL hex text form.
	if got := cdcFormatValueOID(`\xdeadbeef`, pgOIDBytea); got != base64.StdEncoding.EncodeToString([]byte{0xde, 0xad, 0xbe, 0xef}) {
		t.Fatalf("hex text form -> %#v", got)
	}

	// Non-bytea []byte (text/jsonb bytes) must keep the string passthrough:
	// they are genuine text and base64-encoding them would corrupt those columns.
	if got := cdcFormatValueOID([]byte(`{"a":1}`), 3802 /* jsonb */); got != `{"a":1}` {
		t.Fatalf("jsonb []byte -> %#v, want string passthrough", got)
	}
}

// Review 2226fbf0: json/jsonb columns map to Delta STRING and must arrive as
// JSON TEXT. A decoded jsonb SCALAR ('true'::jsonb → native bool) fails
// Zerobus's STRING check; a decoded object loses key order / number precision.
func TestCDCFormatValueOIDJSONB(t *testing.T) {
	for _, oid := range []uint32{pgOIDJSON, pgOIDJSONB} {
		// Both paths now deliver text — passthrough, byte-identical.
		if got := cdcFormatValueOID(`{"n": 9007199254740993}`, oid); got != `{"n": 9007199254740993}` {
			t.Errorf("oid %d text -> %#v, want verbatim", oid, got)
		}
		if got := cdcFormatValueOID([]byte(`true`), oid); got != "true" {
			t.Errorf("oid %d []byte -> %#v, want %q", oid, got, "true")
		}
		// SQL NULL stays NULL (a JSON null VALUE is the text "null").
		if got := cdcFormatValueOID(nil, oid); got != nil {
			t.Errorf("oid %d nil -> %#v, want nil", oid, got)
		}
		// Defensive fallback: a value some path already decoded re-marshals
		// instead of leaking a native bool/map into a STRING column.
		if got := cdcFormatValueOID(true, oid); got != "true" {
			t.Errorf("oid %d decoded bool -> %#v, want %q", oid, got, "true")
		}
		if got := cdcFormatValueOID(map[string]any{"a": true}, oid); got != `{"a":true}` {
			t.Errorf("oid %d decoded map -> %#v, want re-marshaled JSON", oid, got)
		}
	}
}

func TestJSONWireText(t *testing.T) {
	// SQL NULL (RawValues yields nil) stays NULL.
	if got := jsonWireText(nil, pgtype.TextFormatCode, pgOIDJSONB); got != nil {
		t.Errorf("nil raw -> %#v, want nil", got)
	}
	// Text format: the wire bytes ARE the JSON text.
	if got := jsonWireText([]byte(`{"n": 9007199254740993}`), pgtype.TextFormatCode, pgOIDJSONB); got != `{"n": 9007199254740993}` {
		t.Errorf("text jsonb -> %#v, want verbatim", got)
	}
	// jsonb binary format prefixes a 1-byte version (currently 1) — strip it.
	if got := jsonWireText(append([]byte{1}, `true`...), pgtype.BinaryFormatCode, pgOIDJSONB); got != "true" {
		t.Errorf("binary jsonb -> %#v, want version byte stripped", got)
	}
	// json (not jsonb) binary format is the plain text — no version byte.
	if got := jsonWireText([]byte(`123`), pgtype.BinaryFormatCode, pgOIDJSON); got != "123" {
		t.Errorf("binary json -> %#v, want verbatim", got)
	}
}
