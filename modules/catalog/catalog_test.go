// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"encoding/json"
	"testing"
)

func TestLookup(t *testing.T) {
	for _, tc := range []struct{ name, kind, key string }{
		{"llm", "module", "llm"},
		{"llm_local", "family", "llm"},
		{"bcm_primary", "family", "bcm_"},
		{"objectstore_reports", "family", "objectstore_"},
		{"screentest_results", "module", "screentest_results"},
	} {
		got, ok := Lookup(tc.name)
		if !ok || got.Kind != tc.kind || got.Name != tc.key {
			t.Errorf("Lookup(%q) = %+v, %v", tc.name, got, ok)
		}
	}
	if _, ok := Lookup("unknown_extension"); ok {
		t.Fatal("unknown extension received a default classification")
	}
}

func TestRejectIncompleteOrInvalidMetadata(t *testing.T) {
	for _, mutate := range []func(*Entry){
		func(e *Entry) { e.Name = "" },
		func(e *Entry) { e.Kind = "directory" },
		func(e *Entry) { e.ExternalSetup = "ready" },
		func(e *Entry) { e.Prerequisites = "" },
	} {
		t.Run("invalid", func(t *testing.T) {
			e := Entries()[0]
			mutate(&e)
			raw, err := json.Marshal([]Entry{e})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if recover() == nil {
					t.Error("invalid metadata accepted")
				}
			}()
			mustDecode(raw)
		})
	}
}
