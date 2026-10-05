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

import "testing"

func TestSeedQuoteIdent(t *testing.T) {
	cases := map[string]string{
		"id":     `"id"`,
		"weird":  `"weird"`,
		`we"ird`: `"we""ird"`, // embedded double-quote is doubled
		"a.b":    `"a.b"`,     // dots are not special once quoted
		"UPPER":  `"UPPER"`,
	}
	for in, want := range cases {
		if got := seedQuoteIdent(in); got != want {
			t.Errorf("seedQuoteIdent(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSeedJoinIdents(t *testing.T) {
	cases := []struct {
		cols []string
		want string
	}{
		{[]string{"id"}, `"id"`},
		{[]string{"a", "b"}, `"a", "b"`},
		{[]string{"a", "b", "c"}, `"a", "b", "c"`},
	}
	for _, c := range cases {
		if got := seedJoinIdents(c.cols); got != c.want {
			t.Errorf("seedJoinIdents(%v) = %q, want %q", c.cols, got, c.want)
		}
	}
}

func TestSeedKeysetPredicate(t *testing.T) {
	// Single-column keys use a scalar comparison; composite keys use a row-value
	// comparison so the ORDER BY tuple resumes at the exact last key.
	cases := []struct {
		cols []string
		want string
	}{
		{[]string{"id"}, `"id" > $1`},
		{[]string{"a", "b"}, `("a", "b") > ($1, $2)`},
		{[]string{"a", "b", "c"}, `("a", "b", "c") > ($1, $2, $3)`},
	}
	for _, c := range cases {
		if got := seedKeysetPredicate(c.cols); got != c.want {
			t.Errorf("seedKeysetPredicate(%v) = %q, want %q", c.cols, got, c.want)
		}
	}
}

// Unified keyset seeding (review threads 2668385e / bfc59797): every keyed
// table paginates — PK and unique-index alike — with deterministic NULL-key
// exclusion. Only singletons take the single-snapshot path.
func TestSeedIsChunkedAllKeyedTables(t *testing.T) {
	pk := &tablePlan{keyKind: keyPK, keyCols: []string{"id"}}
	pkNoCols := &tablePlan{keyKind: keyPK} // defensive: PK kind but no columns resolved
	uq := &tablePlan{keyKind: keyUnique, keyCols: []string{"a", "b"}}
	single := &tablePlan{keyKind: keySingleton}
	if !seedIsChunked(pk) || !seedIsChunked(uq) {
		t.Fatalf("keyed tables must chunk: pk=%v unique=%v", seedIsChunked(pk), seedIsChunked(uq))
	}
	if seedIsChunked(single) || seedIsChunked(pkNoCols) {
		t.Fatalf("keyless plans must not chunk: singleton=%v pkNoCols=%v", seedIsChunked(single), seedIsChunked(pkNoCols))
	}
}

func TestSeedChunkWhere(t *testing.T) {
	pk := &tablePlan{keyKind: keyPK, keyCols: []string{"id"}}
	if got := seedChunkWhere(pk, false); got != "" {
		t.Fatalf("pk first chunk: %q, want empty", got)
	}
	if got := seedChunkWhere(pk, true); got != `WHERE "id" > $1` {
		t.Fatalf("pk cursor chunk: %q", got)
	}
	uq := &tablePlan{
		keyKind:         keyUnique,
		keyCols:         []string{"tenant_uuid", "node_id", "partition_name"},
		nullableKeyCols: []string{"node_id", "partition_name"},
	}
	// First chunk: NULL guards only — without them, NULL-keyed rows would be
	// included in chunk one but excluded by every cursor predicate after it
	// (row-value comparison with NULL is UNKNOWN): nondeterministic partial data.
	if got := seedChunkWhere(uq, false); got != `WHERE "node_id" IS NOT NULL AND "partition_name" IS NOT NULL` {
		t.Fatalf("unique first chunk: %q", got)
	}
	// Cursor chunks: guards AND keyset predicate. The guards also make it
	// impossible for the cursor itself to carry a NULL, which would poison
	// the predicate and end the loop early, silently dropping rows.
	want := `WHERE "node_id" IS NOT NULL AND "partition_name" IS NOT NULL AND ("tenant_uuid", "node_id", "partition_name") > ($1, $2, $3)`
	if got := seedChunkWhere(uq, true); got != want {
		t.Fatalf("unique cursor chunk:\n got %q\nwant %q", got, want)
	}
}
