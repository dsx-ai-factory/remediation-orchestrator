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
	"reflect"
	"testing"
)

func TestPriorStateRoundTrip(t *testing.T) {
	ctx := context.Background()
	c := &cdcController{mc: &ModuleConfig{}, st: newMemStore()}

	// Absent artifact reads as nil, nil (fresh environment).
	st, err := c.readPriorState(ctx)
	if err != nil || st != nil {
		t.Fatalf("fresh store: want nil/nil, got %+v err=%v", st, err)
	}

	in := &cdcSourcePriorState{
		SavedAt: "2026-07-07T00:00:00Z",
		Tables: map[string]cdcPriorIdentity{
			"db_version":   {Replident: "d"},
			"odd_table":    {Replident: "n"},
			"indexed_tab":  {Replident: "i", Index: "indexed_tab_key_idx"},
			"already_full": {Replident: "f"},
		},
	}
	if werr := c.writePriorState(ctx, in); werr != nil {
		t.Fatal(werr)
	}
	out, err := c.readPriorState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip mismatch:\nin  %+v\nout %+v", in, out)
	}
	if out.Tables["indexed_tab"].Index != "indexed_tab_key_idx" {
		t.Fatal("USING INDEX name must survive the round trip")
	}
}

func TestToastableStringCols(t *testing.T) {
	colTypes := map[string]string{
		"payload":    "jsonb",                    // toastable, STRING → in
		"note":       "text",                     // toastable, STRING → in
		"names":      "ARRAY",                    // toastable, STRING → in
		"custom":     "USER-DEFINED",             // toastable-ish, STRING → in
		"short_name": "character varying",        // toastable, STRING → in
		"amount":     "numeric",                  // toastable but DECIMAL → OUT (decoder fails closed)
		"blob":       "bytea",                    // toastable but BINARY → OUT
		"n":          "integer",                  // not toastable → out
		"id":         "uuid",                     // STRING but never toasts → out (lean views)
		"when":       "timestamp with time zone", // out
	}
	for k, v := range cdcMetaColTypes() {
		colTypes[k] = v
	}
	got := toastableStringCols(colTypes)
	want := []string{"custom", "names", "note", "payload", "short_name"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("toastableStringCols = %v, want %v", got, want)
	}

	src := sourceColumns(colTypes)
	if len(src) != 10 {
		t.Fatalf("sourceColumns must exclude the %d meta cols: got %d cols %v", len(cdcMetaColTypes()), len(src), src)
	}
	for _, c := range src {
		if _, isMeta := cdcMetaColTypes()[c]; isMeta {
			t.Fatalf("meta column %s leaked into sourceColumns", c)
		}
	}
}
