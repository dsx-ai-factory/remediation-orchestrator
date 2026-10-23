// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package wfutil

import (
	"cmp"
	"iter"

	"go.temporal.io/sdk/workflow"
)

// Iterate returns an iterator that yields key-value pairs from a map in sorted key order.
// This ensures deterministic iteration order for maps.
func Iterate[K cmp.Ordered, V any](m map[K]V) iter.Seq2[K, V] {
	return func(yield func(K, V) bool) {
		for _, k := range workflow.DeterministicKeys(m) {
			if !yield(k, m[k]) {
				return
			}
		}
	}
}

// DeterministicKeys returns just the keys from a map in sorted order as an iterator.
func DeterministicKeys[K cmp.Ordered, V any](m map[K]V) iter.Seq[K] {
	return func(yield func(K) bool) {
		for _, k := range workflow.DeterministicKeys(m) {
			if !yield(k) {
				return
			}
		}
	}
}
