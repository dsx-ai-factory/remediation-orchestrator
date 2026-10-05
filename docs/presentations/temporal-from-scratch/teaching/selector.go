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

// Selector waits for the first of N futures to complete.
// Each future races in its own fiber.
type Selector struct {
	cases  []*selectorCase
	winner *selectorCase
}

// selectorCase represents one branch of the select.
type selectorCase struct {
	run    func(ctx *Ctx) // blocks on the future
	invoke func()         // callback when this case wins
	fired  bool           // has this case already fired?
}

// NewSelector creates a new selector.
func NewSelector() *Selector {
	return &Selector{}
}

// AddFuture adds a case that waits on a future.
// When this future completes first, callback is invoked.
func AddFuture[T any](s *Selector, f Future[T], callback func(T, error)) {
	var result T
	var err error

	cas := &selectorCase{}
	cas.run = func(ctx *Ctx) {
		result, err = f.Get(ctx) // Block on the future
		if s.winner == nil {
			s.winner = cas // First to complete wins
			ctx.SignalProgress()
		}
	}
	cas.invoke = func() {
		callback(result, err)
	}
	s.cases = append(s.cases, cas)
}

// Select blocks until one future completes, then invokes its callback.
func (s *Selector) Select(ctx *Ctx) {
	// Count pending cases
	pending := 0
	for _, c := range s.cases {
		if !c.fired {
			pending++
		}
	}
	if pending == 0 {
		return
	}

	s.winner = nil

	// Spawn a fiber for each pending case
	for _, c := range s.cases {
		if c.fired {
			continue
		}
		cas := c
		ctx.Go(func(ctx *Ctx) {
			cas.run(ctx)
		})
	}

	// Wait for any future to complete
	ctx.Await(func() bool { return s.winner != nil })

	s.winner.fired = true
	s.winner.invoke()
}
