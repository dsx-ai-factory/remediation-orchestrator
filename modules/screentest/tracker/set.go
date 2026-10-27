// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tracker

import (
	"cmp"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/wfutil"
)

// Set is a generic collection that stores unique values of type T.
// Internally it is represented as a map[T]struct{} for constant-time
// membership checks.
//
// NOTE: Only the operations required by tracker.go are implemented for now.
// Additional helpers can be added as more use-cases emerge.
//
// Usage example:
//   s := NewSet("a", "b")
//   s.Add("c")
//   if s.Contains("a") { … }
//   other := NewSet("c", "d")
//   if s.Intersects(other) { … }
//   slice := s.ToSlice()
//

type Set[T cmp.Ordered] map[T]struct{}

// NewSet returns a Set containing the provided items.
func NewSet[T cmp.Ordered](items ...T) Set[T] {
	s := make(Set[T], len(items))
	s.Add(items...)
	return s
}

// Add inserts one or more items into the set.
func (s Set[T]) Add(items ...T) {
	for _, v := range items {
		s[v] = struct{}{}
	}
}

// Remove deletes one or more items from the set.
func (s Set[T]) Remove(items ...T) {
	for _, v := range items {
		delete(s, v)
	}
}

// Contains reports whether v is in the set.
func (s Set[T]) Contains(v T) bool {
	_, ok := s[v]
	return ok
}

// Len returns the number of elements in the set.
func (s Set[T]) Len() int { return len(s) }

// ToSlice converts the set into a slice. The order of elements in the
// returned slice is guaranteed to be stable.
func (s Set[T]) ToSlice() []T {
	out := make([]T, 0, len(s))
	for v := range wfutil.DeterministicKeys(s) {
		out = append(out, v)
	}

	return out
}

// Intersects reports whether the set shares at least one element with other.
func (s Set[T]) Intersects(other Set[T]) bool {
	// Iterate over smaller set for efficiency.
	if len(s) > len(other) {
		s, other = other, s
	}

	for v := range wfutil.DeterministicKeys(s) {
		if _, ok := other[v]; ok {
			return true
		}
	}

	return false
}

// Node status (failures, permanent failures) is now unified in Tracker.nodeResults using NodeResult.
