// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptrt

import (
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"testing"
)

type genericType[T any] struct {
	Value T
}

func TestTypedValue(t *testing.T) {
	mustMarshal := func(v any) []byte {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	mustUnmarshal := func(data []byte, val any) {
		t.Helper()
		err := json.Unmarshal(data, &val)
		if err != nil {
			t.Fatal(err)
		}
	}

	RegisterDurableValueType[genericType[bool]]()
	RegisterDurableValueType[*genericType[bool]]()
	RegisterDurableValueType[map[string]*DurableValue]()

	for _, testcase := range []any{
		map[string]*DurableValue{
			"a": {Value: 1},
			"b": {Value: 2},
			"c": {Value: 3},
		},
		"a string",
		100,
		3.1415926,
		[]string{"a", "b", "c"},
		genericType[bool]{Value: true},
		&genericType[bool]{Value: true},
		nil,
	} {
		t.Run(fmt.Sprint(testcase), func(t *testing.T) {
			j := mustMarshal(&DurableValue{Value: testcase})
			var got DurableValue
			mustUnmarshal(j, &got)
			if !reflect.DeepEqual(got.Value, testcase) {
				t.Errorf("got(%T) %#v != have(%T) %#v -- %s", got.Value, got.Value, testcase, testcase, string(j))
			}
		})
	}
}

func TestDurableValueBigIntegers(t *testing.T) {
	positive := new(big.Int).Lsh(big.NewInt(1), 80)
	negative := new(big.Int).Neg(positive)
	for _, original := range []any{positive, negative, (*big.Int)(nil), map[string]any{"values": []any{positive, negative}}} {
		data, err := json.Marshal(&DurableValue{Value: original})
		if err != nil {
			t.Fatal(err)
		}
		var decoded DurableValue
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(decoded.Value, original) {
			t.Fatalf("got %#v, want %#v", decoded.Value, original)
		}
	}
}

func TestStringToType(t *testing.T) {
	RegisterDurableValueType[map[genericType[string]]ListIterator[int]]()
	want := reflect.TypeFor[map[*genericType[string]][]*ListIterator[int]]()
	got, err := stringToType(typeToString(want))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("got(%s) != want(%s)", got, want)
	}
}

type movedPackageValue struct {
	N int
}

func TestDurableValueReadsTypesStoredUnderTheInternalPath(t *testing.T) {
	RegisterDurableValueType[movedPackageValue]()
	var decoded DurableValue
	stored := `{"type":"*maestro/internal/scriptrt.movedPackageValue","value":{"N":7}}`
	if err := json.Unmarshal([]byte(stored), &decoded); err != nil {
		t.Fatal(err)
	}
	if want := (&movedPackageValue{N: 7}); !reflect.DeepEqual(decoded.Value, want) {
		t.Fatalf("got %#v, want %#v", decoded.Value, want)
	}
}

func TestDurableValueReadsTypesStoredBeforeThePublicModulePath(t *testing.T) {
	RegisterDurableValueType[movedPackageValue]()
	var decoded DurableValue
	stored := `{"type":"*maestro/sdk/scriptrt.movedPackageValue","value":{"N":7}}`
	if err := json.Unmarshal([]byte(stored), &decoded); err != nil {
		t.Fatal(err)
	}
	if want := (&movedPackageValue{N: 7}); !reflect.DeepEqual(decoded.Value, want) {
		t.Fatalf("got %#v, want %#v", decoded.Value, want)
	}
}

func TestStringToTypeInterface(t *testing.T) {
	got, err := stringToType("interface {}")
	if err != nil {
		t.Fatalf("stringToType(\"interface {}\") returned error: %v", err)
	}
	if got != reflect.TypeFor[any]() {
		t.Errorf("got(%s) != want(interface {})", got)
	}

	mapGot, err := stringToType("map[string]interface {}")
	if err != nil {
		t.Fatalf("stringToType(\"map[string]interface {}\") returned error: %v", err)
	}
	if mapGot != reflect.TypeFor[map[string]any]() {
		t.Errorf("got(%s) != want(map[string]interface {})", mapGot)
	}
}

func TestDurableValueRoundTripMapStringAny(t *testing.T) {
	for _, tc := range []struct {
		name     string
		original any
	}{
		{
			name: "string and nested map",
			original: map[string]any{
				"label": "alpha",
				"nested": map[string]any{
					"url": "https://example.com/comment/9",
				},
			},
		},
		{
			// Guards the type-preservation invariant: without envelopes
			// the int would round-trip as float64.
			name: "mixed scalar types preserve concrete types",
			original: map[string]any{
				"i":   int(42),
				"i64": int64(7),
				"f":   3.5,
				"s":   "hello",
				"b":   true,
			},
		},
		{
			name:     "slice of any",
			original: []any{int(1), "two", 3.5, true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j, err := json.Marshal(&DurableValue{Value: tc.original})
			if err != nil {
				t.Fatal(err)
			}
			var got DurableValue
			if err := json.Unmarshal(j, &got); err != nil {
				t.Fatalf("Unmarshal failed: %v -- payload: %s", err, j)
			}
			if !reflect.DeepEqual(got.Value, tc.original) {
				t.Errorf("round-trip mismatch:\n got(%T) %#v\nwant(%T) %#v\npayload: %s",
					got.Value, got.Value, tc.original, tc.original, j)
			}
		})
	}
}
