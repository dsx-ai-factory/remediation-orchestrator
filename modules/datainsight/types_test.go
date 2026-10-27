// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package datainsight

import (
	"testing"
	"time"
)

func TestPGTypeToDeltaType(t *testing.T) {
	tests := []struct {
		pgType string
		want   string
	}{
		// Numeric
		{"boolean", "BOOLEAN"},
		{"smallint", "INT"},
		{"integer", "INT"},
		{"bigint", "BIGINT"},
		{"real", "FLOAT"},
		{"double precision", "DOUBLE"},
		{"numeric", "DECIMAL(38,10)"},
		{"decimal", "DECIMAL(38,10)"},
		// Temporal
		{"date", "DATE"},
		{"timestamp without time zone", "TIMESTAMP"},
		{"timestamp with time zone", "TIMESTAMP"},
		// Binary
		{"bytea", "BINARY"},
		// STRING fallbacks (expected)
		{"text", "STRING"},
		{"character varying", "STRING"},
		{"uuid", "STRING"},
		{"jsonb", "STRING"},
		{"json", "STRING"},
		{"inet", "STRING"},
		{"time without time zone", "STRING"},
		{"tstzrange", "STRING"},
		{"ARRAY", "STRING"},
		// Case insensitivity (PG stores lower-case but guard against variants)
		{"BOOLEAN", "BOOLEAN"},
		{"Integer", "INT"},
		{"TIMESTAMP WITH TIME ZONE", "TIMESTAMP"},
		// Unknown → STRING
		{"nonexistent_type", "STRING"},
		{"", "STRING"},
	}
	for _, tt := range tests {
		t.Run(tt.pgType, func(t *testing.T) {
			got := pgTypeToDeltaType(tt.pgType)
			if got != tt.want {
				t.Errorf("pgTypeToDeltaType(%q) = %q, want %q", tt.pgType, got, tt.want)
			}
		})
	}
}

func TestFormatValue_Nil(t *testing.T) {
	if got := formatValue(nil); got != nil {
		t.Errorf("formatValue(nil) = %v, want nil", got)
	}
}

func TestFormatValue_Primitives(t *testing.T) {
	// Primitives pass through unchanged so Zerobus serialises them to native
	// JSON bool/number/string rather than quoted strings (which Delta rejects
	// for INT/BOOL columns).
	tests := []struct {
		name string
		in   interface{}
		want interface{}
	}{
		{"bool true", true, true},
		{"bool false", false, false},
		{"int", int(42), int(42)},
		{"int8", int8(127), int8(127)},
		{"int16", int16(-1), int16(-1)},
		{"int32", int32(1 << 30), int32(1 << 30)},
		{"int64", int64(1 << 60), int64(1 << 60)},
		{"uint", uint(42), uint(42)},
		{"uint64", uint64(1 << 60), uint64(1 << 60)},
		{"float32", float32(3.14), float32(3.14)},
		{"float64", float64(2.718), float64(2.718)},
		{"string", "hello", "hello"},
		{"empty string", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := formatValue(tt.in)
			if got != tt.want {
				t.Errorf("formatValue(%T(%v)) = %T(%v), want %T(%v)", tt.in, tt.in, got, got, tt.want, tt.want)
			}
		})
	}
}

func TestFormatValue_Time(t *testing.T) {
	// Delta TIMESTAMP expects epoch microseconds over Zerobus; ISO 8601
	// strings are rejected with "invalid digit found in string".
	// Parse a known instant and check the µs value.
	ts, err := time.Parse(time.RFC3339Nano, "2026-04-22T12:34:56.789123Z")
	if err != nil {
		t.Fatalf("parse ts: %v", err)
	}
	got := formatValue(ts)
	want := ts.UnixMicro()
	if got != want {
		t.Errorf("formatValue(time.Time) = %v, want %v (epoch-µs)", got, want)
	}
	// Sanity check the unit: a 2026-04-22 instant should be > 1.7e15 µs
	// (roughly Apr 2024 in epoch-µs) and < 1.9e15 µs (roughly late 2030).
	// This catches unit mix-ups like milliseconds-instead-of-microseconds.
	us := got.(int64)
	if us < 1_700_000_000_000_000 || us > 1_900_000_000_000_000 {
		t.Errorf("formatValue(time.Time) = %d, not plausibly epoch-microseconds for 2026", us)
	}
}

func TestFormatValue_Bytes(t *testing.T) {
	// pgx v5 returns JSONB (and bytea in text mode) as []byte. %v would print
	// the raw byte slice as "[123 34 ...]"; we want the string form.
	got := formatValue([]byte(`{"k":"v"}`))
	if got != `{"k":"v"}` {
		t.Errorf("formatValue([]byte JSON) = %q, want the JSON string", got)
	}
	// Empty byte slice → empty string, not "[]" or nil.
	if got := formatValue([]byte{}); got != "" {
		t.Errorf("formatValue([]byte{}) = %q, want empty string", got)
	}
}

func TestFormatValue_SlicesAndMaps(t *testing.T) {
	// Arrays and objects get JSON-encoded so Delta STRING columns receive
	// parseable JSON (usable downstream via from_json).
	t.Run("slice of interface", func(t *testing.T) {
		got := formatValue([]interface{}{"a", "b", 3})
		want := `["a","b",3]`
		if got != want {
			t.Errorf("formatValue([]interface{}) = %q, want %q", got, want)
		}
	})
	t.Run("map", func(t *testing.T) {
		got := formatValue(map[string]interface{}{"foo": "bar"})
		want := `{"foo":"bar"}`
		if got != want {
			t.Errorf("formatValue(map) = %q, want %q", got, want)
		}
	})
	t.Run("empty slice", func(t *testing.T) {
		got := formatValue([]interface{}{})
		want := `[]`
		if got != want {
			t.Errorf("formatValue([]interface{}{}) = %q, want %q", got, want)
		}
	})
	t.Run("empty map", func(t *testing.T) {
		got := formatValue(map[string]interface{}{})
		want := `{}`
		if got != want {
			t.Errorf("formatValue(empty map) = %q, want %q", got, want)
		}
	})
}

func TestFormatValue_UnknownTypeFallsBackToSprintf(t *testing.T) {
	// Types we don't explicitly handle (e.g. a custom struct) fall through
	// to %v. This is a "best effort" — might be wrong, but won't panic.
	type custom struct {
		A int
		B string
	}
	got := formatValue(custom{A: 7, B: "x"})
	if got != "{7 x}" {
		t.Errorf("formatValue(custom struct) = %q, want Go default %%v format", got)
	}
}
