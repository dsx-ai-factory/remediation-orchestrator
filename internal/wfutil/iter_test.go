// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package wfutil

import (
	"slices"
	"testing"
)

func TestIterate(t *testing.T) {
	tests := []struct {
		name     string
		input    map[string]int
		wantKeys []string
		wantVals []int
	}{
		{
			name:     "empty map",
			input:    map[string]int{},
			wantKeys: []string{},
			wantVals: []int{},
		},
		{
			name: "single element",
			input: map[string]int{
				"alpha": 1,
			},
			wantKeys: []string{"alpha"},
			wantVals: []int{1},
		},
		{
			name: "multiple elements",
			input: map[string]int{
				"charlie": 3,
				"alpha":   1,
				"bravo":   2,
			},
			wantKeys: []string{"alpha", "bravo", "charlie"},
			wantVals: []int{1, 2, 3},
		},
		{
			name: "numeric string keys",
			input: map[string]int{
				"10": 10,
				"2":  2,
				"1":  1,
				"20": 20,
			},
			wantKeys: []string{"1", "10", "2", "20"}, // lexicographic order
			wantVals: []int{1, 10, 2, 20},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotKeys []string
			var gotVals []int

			for k, v := range Iterate(tt.input) {
				gotKeys = append(gotKeys, k)
				gotVals = append(gotVals, v)
			}

			if !slices.Equal(gotKeys, tt.wantKeys) {
				t.Errorf("keys = %v, want %v", gotKeys, tt.wantKeys)
			}
			if !slices.Equal(gotVals, tt.wantVals) {
				t.Errorf("vals = %v, want %v", gotVals, tt.wantVals)
			}
		})
	}
}

func TestDeterministicKeys(t *testing.T) {
	input := map[int]string{
		30: "thirty",
		10: "ten",
		20: "twenty",
		5:  "five",
	}

	var got []int
	for k := range DeterministicKeys(input) {
		got = append(got, k)
	}

	want := []int{5, 10, 20, 30}
	if !slices.Equal(got, want) {
		t.Errorf("DeterministicKeys() = %v, want %v", got, want)
	}
}

func TestIterateEarlyBreak(t *testing.T) {
	input := map[string]int{
		"a": 1,
		"b": 2,
		"c": 3,
		"d": 4,
		"e": 5,
	}

	var collected []string
	for k := range Iterate(input) {
		collected = append(collected, k)
		if k == "c" {
			break // Early termination
		}
	}

	want := []string{"a", "b", "c"}
	if !slices.Equal(collected, want) {
		t.Errorf("early break: got %v, want %v", collected, want)
	}
}

// TestDeterminism verifies that iteration order is consistent across multiple calls
func TestDeterminism(t *testing.T) {
	input := map[string]int{
		"zebra":    26,
		"alpha":    1,
		"monkey":   13,
		"elephant": 5,
		"tiger":    20,
	}

	// Run multiple times to ensure consistent ordering
	var firstRun []string
	for i := 0; i < 10; i++ {
		var keys []string
		for k := range Iterate(input) {
			keys = append(keys, k)
		}

		if i == 0 {
			firstRun = keys
		} else {
			if !slices.Equal(keys, firstRun) {
				t.Errorf("iteration %d produced different order: %v vs %v", i, keys, firstRun)
			}
		}
	}
}
