// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package teaching provides a minimal implementation of cooperative fibers
// for educational purposes. This is a simplified version of the
// workflow engine, stripped of production concerns like replay and persistence.
package teaching

import "runtime"

// fiber is a cooperative coroutine controlled by the scheduler.
// Only one fiber runs at a time - they yield explicitly.
type fiber struct {
	wake         chan chan bool // scheduler sends acker, fiber replies done status
	currentAcker chan bool      // current acknowledgment channel
}

// newFiber creates a new fiber.
func newFiber() *fiber {
	return &fiber{
		wake: make(chan chan bool),
	}
}

// yield suspends this fiber and returns control to the scheduler.
// It sends false on the acker ("I'm yielding, not done") and waits
// for the scheduler to wake it up again.
func (f *fiber) yield() {
	if f.currentAcker != nil {
		f.currentAcker <- false // Tell scheduler: "I'm pausing"
	}
	acker, ok := <-f.wake // Wait for scheduler to wake me
	if !ok {
		runtime.Goexit() // Scheduler closed the channel - exit
	}
	f.currentAcker = acker
}

// wakeup wakes this fiber and waits for it to yield or complete.
// Returns true if the fiber is still alive (yielded), false if done.
func (f *fiber) wakeup() (alive bool) {
	acker := make(chan bool)
	f.wake <- acker // Send wake signal with new acker
	done := <-acker // Wait for fiber to respond
	return !done    // alive = not done
}

// launch starts the fiber's goroutine. The fiber waits for
// its first wake signal before executing fn.
func (f *fiber) launch(fn func()) {
	go func() {
		acker, ok := <-f.wake // Wait for first wake
		if !ok {
			return
		}
		f.currentAcker = acker
		fn()                   // Run the user function
		f.currentAcker <- true // Tell scheduler: "I'm done"
	}()
}
