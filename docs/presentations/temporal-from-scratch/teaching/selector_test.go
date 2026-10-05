// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package teaching

import (
	"testing"
)

func TestSelectorFirstWins(t *testing.T) {
	var winner string

	s := NewScheduler()
	s.Run(func(ctx *Ctx) {
		f1 := NewValueFuture[int]()
		f2 := NewValueFuture[string]()

		// Resolve f2 first
		ctx.Go(func(ctx *Ctx) {
			f2.Resolve("hello")
		})

		selector := NewSelector()
		AddFuture(selector, f1, func(v int, err error) {
			winner = "f1"
		})
		AddFuture(selector, f2, func(v string, err error) {
			winner = "f2"
		})
		selector.Select(ctx)
	})

	if winner != "f2" {
		t.Errorf("expected f2 to win, got %s", winner)
	}
}

func TestSelectorValue(t *testing.T) {
	var result int

	s := NewScheduler()
	s.Run(func(ctx *Ctx) {
		f := NewValueFuture[int]()

		ctx.Go(func(ctx *Ctx) {
			f.Resolve(42)
		})

		selector := NewSelector()
		AddFuture(selector, f, func(v int, err error) {
			result = v
		})
		selector.Select(ctx)
	})

	if result != 42 {
		t.Errorf("expected result=42, got %d", result)
	}
}

func TestSelectorMultipleRounds(t *testing.T) {
	var results []string

	s := NewScheduler()
	s.Run(func(ctx *Ctx) {
		f1 := NewValueFuture[string]()
		f2 := NewValueFuture[string]()

		selector := NewSelector()
		AddFuture(selector, f1, func(v string, err error) {
			results = append(results, v)
		})
		AddFuture(selector, f2, func(v string, err error) {
			results = append(results, v)
		})

		// First round: resolve f1
		ctx.Go(func(ctx *Ctx) {
			f1.Resolve("first")
		})
		selector.Select(ctx)

		// Second round: resolve f2
		ctx.Go(func(ctx *Ctx) {
			f2.Resolve("second")
		})
		selector.Select(ctx)
	})

	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %v", results)
	}
	if results[0] != "first" {
		t.Errorf("expected first result='first', got %s", results[0])
	}
	if results[1] != "second" {
		t.Errorf("expected second result='second', got %s", results[1])
	}
}

func TestSelectorRacingFutures(t *testing.T) {
	var winner int

	s := NewScheduler()
	s.Run(func(ctx *Ctx) {
		futures := make([]*ValueFuture[int], 3)
		for i := range futures {
			futures[i] = NewValueFuture[int]()
		}

		// Resolve the middle one first
		ctx.Go(func(ctx *Ctx) {
			futures[1].Resolve(1)
		})

		selector := NewSelector()
		for i, f := range futures {
			idx := i
			AddFuture(selector, f, func(v int, err error) {
				winner = idx
			})
		}
		selector.Select(ctx)
	})

	if winner != 1 {
		t.Errorf("expected winner=1, got %d", winner)
	}
}

func TestSelectorNoFiredCases(t *testing.T) {
	callCount := 0

	s := NewScheduler()
	s.Run(func(ctx *Ctx) {
		selector := NewSelector()
		// No cases added
		selector.Select(ctx) // Should return immediately
		callCount++
	})

	if callCount != 1 {
		t.Errorf("expected Select to complete with no cases")
	}
}
