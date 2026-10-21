// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package freeport

import (
	"fmt"
	"testing"
)

func TestFind(t *testing.T) {
	var got int
	err := Find(func(port int) error {
		got = port
		return nil
	})
	if err != nil {
		t.Fatalf("Find returned error: %v", err)
	}
	if got <= 0 {
		t.Fatalf("expected positive port, got %d", got)
	}
}

func TestFindN(t *testing.T) {
	const n = 4
	var got []int
	err := FindN(n, func(ports []int) error {
		got = ports
		return nil
	})
	if err != nil {
		t.Fatalf("FindN returned error: %v", err)
	}
	if len(got) != n {
		t.Fatalf("expected %d ports, got %d", n, len(got))
	}
	seen := map[int]bool{}
	for _, p := range got {
		if p <= 0 {
			t.Fatalf("expected positive port, got %d", p)
		}
		if seen[p] {
			t.Fatalf("duplicate port %d", p)
		}
		seen[p] = true
	}
}

func TestFind_RetriesOnError(t *testing.T) {
	calls := 0
	err := Find(func(port int) error {
		calls++
		if calls < 3 {
			return fmt.Errorf("address already in use")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("expected success after retries, got: %v", err)
	}
	if calls != 3 {
		t.Fatalf("expected 3 calls, got %d", calls)
	}
}

func TestFind_RetriesExhausted(t *testing.T) {
	err := Find(func(port int) error {
		return fmt.Errorf("always fails")
	})
	if err == nil {
		t.Fatal("expected error after exhausting retries")
	}
}

func TestFind_RetryIfRestricts(t *testing.T) {
	calls := 0
	err := Find(func(port int) error {
		calls++
		return fmt.Errorf("not retryable")
	}, RetryIf(func(err error) bool {
		return false
	}))
	if err == nil {
		t.Fatal("expected error")
	}
	if calls != 1 {
		t.Fatalf("expected 1 call (no retry), got %d", calls)
	}
}
