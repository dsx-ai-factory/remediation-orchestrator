// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package sliceutil

import (
	"reflect"
	"testing"
)

func TestMap(t *testing.T) {
	slice := []int{1, 2, 3}
	result := Map(slice, func(i int) int {
		return i * 2
	})
	expected := []int{2, 4, 6}
	if !reflect.DeepEqual(result, expected) {
		t.Errorf("Map() = %v, want %v", result, expected)
	}
}

func TestFilter(t *testing.T) {
	slice := []int{1, 2, 3, 4, 5}
	result := Filter(slice, func(i int) bool {
		return i%2 == 0
	})
	expected := []int{2, 4}
	if !reflect.DeepEqual(result, expected) {
		t.Errorf("Filter() = %v, want %v", result, expected)
	}
}

func TestSplitAndTrim(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected []string
	}{
		{
			name:     "empty string returns nil",
			input:    "",
			expected: nil,
		},
		{
			name:     "single value",
			input:    "foo",
			expected: []string{"foo"},
		},
		{
			name:     "multiple values",
			input:    "foo,bar,baz",
			expected: []string{"foo", "bar", "baz"},
		},
		{
			name:     "trims whitespace",
			input:    "  foo  ,  bar  ,  baz  ",
			expected: []string{"foo", "bar", "baz"},
		},
		{
			name:     "skips empty parts",
			input:    "foo,,bar,  ,baz",
			expected: []string{"foo", "bar", "baz"},
		},
		{
			name:     "handles newlines and tabs",
			input:    "foo\t,\nbar  ,  baz\n",
			expected: []string{"foo", "bar", "baz"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := SplitAndTrim(tt.input)
			if !reflect.DeepEqual(result, tt.expected) {
				t.Errorf("SplitAndTrim(%q) = %v, want %v", tt.input, result, tt.expected)
			}
		})
	}
}

func TestNilIfEmpty(t *testing.T) {
	tests := []struct {
		name     string
		input    []string
		expected []string
	}{
		{
			name:     "nil input returns nil",
			input:    nil,
			expected: nil,
		},
		{
			name:     "empty slice returns nil",
			input:    []string{},
			expected: nil,
		},
		{
			name:     "non-empty slice returns same slice",
			input:    []string{"foo", "bar"},
			expected: []string{"foo", "bar"},
		},
		{
			name:     "single element returns same slice",
			input:    []string{"foo"},
			expected: []string{"foo"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := NilIfEmpty(tt.input)
			if !reflect.DeepEqual(result, tt.expected) {
				t.Errorf("NilIfEmpty(%v) = %v, want %v", tt.input, result, tt.expected)
			}
		})
	}
}

func TestNilIfEmptyGeneric(t *testing.T) {
	// Test with int slice - empty returns nil
	intResult := NilIfEmpty([]int{})
	if intResult != nil {
		t.Errorf("NilIfEmpty([]int{}) = %v, want nil", intResult)
	}

	// Test with int slice - non-empty returns same slice
	intWithValues := NilIfEmpty([]int{1, 2, 3})
	expected := []int{1, 2, 3}
	if !reflect.DeepEqual(intWithValues, expected) {
		t.Errorf("NilIfEmpty([]int{1, 2, 3}) = %v, want %v", intWithValues, expected)
	}
}
