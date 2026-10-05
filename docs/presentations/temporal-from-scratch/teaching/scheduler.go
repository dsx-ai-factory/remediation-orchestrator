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

// Scheduler manages cooperative execution of fibers.
//
// Each Advance() call processes a workflow task: we run fibers on the
// existing state until quiescence, then commit the new events we generated
// (ScheduleActivity, StartTimer, etc.). External systems then execute those
// events, and the next Advance() is called with the updated state.
//
// Quiescence means: "we've done all the work we can with the current
// state and generated all the new events we're going to generate."
type Scheduler struct {
	fibers          []*fiber
	fiberSpawned    bool // a fiber was spawned this round
	fiberTerminated bool // a fiber terminated this round
	progress        bool // a waiter was unblocked this round
}

// Ctx is the context passed to fiber functions.
// It provides access to concurrency primitives.
type Ctx struct {
	s *Scheduler
	f *fiber
}

// NewScheduler creates a new scheduler.
func NewScheduler() *Scheduler {
	return &Scheduler{}
}

// Run executes the main workflow function to completion.
func (s *Scheduler) Run(fn func(*Ctx)) {
	// Create the root fiber
	f := newFiber()
	ctx := &Ctx{s: s, f: f}
	f.launch(func() { fn(ctx) })
	s.fibers = append(s.fibers, f)

	// Run until all fibers complete
	s.advance()
}

// advance runs fibers round-robin until quiescence or completion.
//
// Each round, we wake every fiber once. A fiber runs until it yields
// (blocked on Await) or terminates. We continue looping until either:
//   - All fibers have completed (workflow done), or
//   - Quiescence: no fiber made progress - all are blocked on futures
//     that aren't ready yet given the current state
func (s *Scheduler) advance() {
	for {
		// Reset round flags
		s.fiberSpawned = false
		s.fiberTerminated = false
		s.progress = false

		// Wake each fiber once (round-robin)
		for i := 0; i < len(s.fibers); i++ {
			alive := s.fibers[i].wakeup()
			if !alive {
				s.fibers[i] = nil
				s.fiberTerminated = true
			}
		}

		// Remove dead fibers
		s.fibers = removeNils(s.fibers)

		// Check termination conditions
		allDone := len(s.fibers) == 0

		// Quiescent = nothing happened this round. All fibers yielded
		// without any state changes, meaning they're all blocked waiting
		// for external events (activity results, timers, signals).
		quiescent := !s.fiberSpawned && !s.fiberTerminated && !s.progress

		if allDone || quiescent {
			break
		}
	}
}

// Go spawns a new fiber to run fn concurrently.
func (c *Ctx) Go(fn func(*Ctx)) {
	f := newFiber()
	ctx := &Ctx{s: c.s, f: f}
	f.launch(func() { fn(ctx) })
	c.s.fibers = append(c.s.fibers, f)
	c.s.fiberSpawned = true
}

// Await blocks until checkFn returns true.
// Each call to checkFn is a yield point.
func (c *Ctx) Await(checkFn func() bool) {
	for !checkFn() {
		c.f.yield()
	}
}

// SignalProgress tells the scheduler that internal progress was made.
//
// This is critical for channels: when fiber A receives and unblocks
// fiber B (who was waiting to send), fiber B now has work to do.
// Without SignalProgress, the scheduler would see "nothing happened
// this round" and stop - but fiber B is ready to continue!
//
// This is why channels are modeled within the system rather than
// using Go channels directly - we need to track this internal
// fiber-to-fiber communication to know when we're truly quiescent.
func (c *Ctx) SignalProgress() {
	c.s.progress = true
}

// removeNils filters out nil entries from the fiber slice.
func removeNils(fibers []*fiber) []*fiber {
	result := fibers[:0]
	for _, f := range fibers {
		if f != nil {
			result = append(result, f)
		}
	}
	return result
}
