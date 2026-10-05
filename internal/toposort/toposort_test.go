// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package toposort

import (
	"reflect"
	"testing"
)

func TestSort_DeterministicOrder(t *testing.T) {
	deps := map[string][]string{
		"a.star": {"c.star"},
		"b.star": {"c.star"},
		"c.star": {},
		"d.star": {},
	}

	got, err := Sort(deps)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"c.star", "a.star", "b.star", "d.star"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	// Run again to confirm determinism.
	for i := 0; i < 20; i++ {
		again, err := Sort(deps)
		if err != nil {
			t.Fatalf("unexpected error on iteration %d: %v", i, err)
		}
		if !reflect.DeepEqual(again, want) {
			t.Fatalf("iteration %d: got %v, want %v", i, again, want)
		}
	}
}

func TestSort_CycleDetected(t *testing.T) {
	deps := map[string][]string{
		"a.star": {"b.star"},
		"b.star": {"a.star"},
	}

	_, err := Sort(deps)
	if err == nil {
		t.Fatal("expected cycle error, got nil")
	}
}

func TestSort_ExternalDepsIgnored(t *testing.T) {
	deps := map[string][]string{
		"a.star": {"external.star"},
		"b.star": {},
	}

	got, err := Sort(deps)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"a.star", "b.star"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestSort_SingleNode(t *testing.T) {
	deps := map[string][]string{
		"a.star": {},
	}

	got, err := Sort(deps)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"a.star"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestSort_EmptyGraph(t *testing.T) {
	got, err := Sort(map[string][]string{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected empty result, got %v", got)
	}
}

func TestSort_Diamond(t *testing.T) {
	// d depends on b and c; b and c depend on a.
	deps := map[string][]string{
		"a.star": {},
		"b.star": {"a.star"},
		"c.star": {"a.star"},
		"d.star": {"b.star", "c.star"},
	}

	got, err := Sort(deps)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"a.star", "b.star", "c.star", "d.star"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
