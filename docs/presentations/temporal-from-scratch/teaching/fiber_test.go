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

func TestCooperativeScheduling(t *testing.T) {
	var order []int

	s := NewScheduler()
	s.Run(func(ctx *Ctx) {
		order = append(order, 1)

		ctx.Go(func(ctx *Ctx) {
			order = append(order, 2)
		})

		order = append(order, 3)

		// Yield until child has run
		ctx.Await(func() bool { return len(order) >= 3 })

		order = append(order, 4)
	})

	// Expected execution order:
	// 1. Parent runs: appends 1
	// 2. Parent spawns child fiber
	// 3. Parent continues: appends 3
	// 4. Parent yields on Await (len is 2, needs 3)
	// 5. Child runs: appends 2
	// 6. Child terminates
	// 7. Parent resumes: len is now 3, exits Await
	// 8. Parent continues: appends 4

	expected := []int{1, 3, 2, 4}
	if len(order) != len(expected) {
		t.Fatalf("expected %d items, got %d: %v", len(expected), len(order), order)
	}
	for i, v := range expected {
		if order[i] != v {
			t.Errorf("order[%d] = %d, want %d (full order: %v)", i, order[i], v, order)
		}
	}
}

func TestMultipleFibers(t *testing.T) {
	var order []string

	s := NewScheduler()
	s.Run(func(ctx *Ctx) {
		ctx.Go(func(ctx *Ctx) {
			order = append(order, "A1")
			ctx.Await(func() bool { return len(order) >= 2 })
			order = append(order, "A2")
		})

		ctx.Go(func(ctx *Ctx) {
			order = append(order, "B1")
			ctx.Await(func() bool { return len(order) >= 3 })
			order = append(order, "B2")
		})

		ctx.Await(func() bool { return len(order) >= 4 })
		order = append(order, "main")
	})

	// Round-robin: A runs, B runs, A resumes, B resumes, main resumes
	if len(order) != 5 {
		t.Fatalf("expected 5 items, got %d: %v", len(order), order)
	}
	if order[4] != "main" {
		t.Errorf("expected 'main' last, got %v", order)
	}
}

func TestAwaitCondition(t *testing.T) {
	done := false

	s := NewScheduler()
	s.Run(func(ctx *Ctx) {
		ctx.Go(func(ctx *Ctx) {
			done = true
		})

		ctx.Await(func() bool { return done })

		if !done {
			t.Error("expected done to be true after Await")
		}
	})
}

func TestFiberTermination(t *testing.T) {
	count := 0

	s := NewScheduler()
	s.Run(func(ctx *Ctx) {
		for i := 0; i < 3; i++ {
			ctx.Go(func(ctx *Ctx) {
				count++
			})
		}

		ctx.Await(func() bool { return count == 3 })
	})

	if count != 3 {
		t.Errorf("expected count=3, got %d", count)
	}
}
