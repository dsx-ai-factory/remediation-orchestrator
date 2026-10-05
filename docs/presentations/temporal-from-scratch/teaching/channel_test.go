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

func TestChannelRendezvous(t *testing.T) {
	var order []string
	var received int

	s := NewScheduler()
	s.Run(func(ctx *Ctx) {
		ch := NewChannel[int]()

		ctx.Go(func(ctx *Ctx) {
			order = append(order, "send-start")
			ch.Send(ctx, 42)
			order = append(order, "send-done")
		})

		order = append(order, "recv-start")
		received, _ = ch.Receive(ctx)
		order = append(order, "recv-done")
	})

	if received != 42 {
		t.Errorf("expected to receive 42, got %d", received)
	}

	// Verify rendezvous happened:
	// - Main starts, spawns sender, continues
	// - Main blocks on receive (no sender waiting yet)
	// - Sender runs, blocks on send (main is waiting)
	// - Rendezvous occurs, both unblock
	if len(order) != 4 {
		t.Fatalf("expected 4 events, got %v", order)
	}
}

func TestChannelSenderFirst(t *testing.T) {
	var received int

	s := NewScheduler()
	s.Run(func(ctx *Ctx) {
		ch := NewChannel[int]()

		ctx.Go(func(ctx *Ctx) {
			ch.Send(ctx, 99) // Will block waiting for receiver
		})

		// Let sender get into waiting state
		ctx.Await(func() bool { return len(ch.sendWaiters) > 0 })

		received, _ = ch.Receive(ctx) // Should immediately match sender
	})

	if received != 99 {
		t.Errorf("expected to receive 99, got %d", received)
	}
}

func TestChannelReceiverFirst(t *testing.T) {
	var received int
	done := false

	s := NewScheduler()
	s.Run(func(ctx *Ctx) {
		ch := NewChannel[int]()

		ctx.Go(func(ctx *Ctx) {
			// Let receiver get into waiting state first
			ctx.Await(func() bool { return len(ch.recvWaiters) > 0 })
			ch.Send(ctx, 77)
		})

		received, _ = ch.Receive(ctx) // Will block waiting for sender
		done = true
	})

	if received != 77 {
		t.Errorf("expected to receive 77, got %d", received)
	}
	if !done {
		t.Error("main fiber should have completed")
	}
}

func TestChannelClose(t *testing.T) {
	var received int
	var ok bool
	closed := false

	s := NewScheduler()
	s.Run(func(ctx *Ctx) {
		ch := NewChannel[int]()

		ctx.Go(func(ctx *Ctx) {
			// Wait for main to be blocked on receive
			ctx.Await(func() bool { return len(ch.recvWaiters) > 0 })
			ch.Close()
			closed = true
		})

		received, ok = ch.Receive(ctx)
	})

	if ok {
		t.Error("expected ok=false after close")
	}
	if received != 0 {
		t.Errorf("expected zero value, got %d", received)
	}
	if !closed {
		t.Error("expected close to have happened")
	}
}

func TestChannelMultipleValues(t *testing.T) {
	var received []int

	s := NewScheduler()
	s.Run(func(ctx *Ctx) {
		ch := NewChannel[int]()

		ctx.Go(func(ctx *Ctx) {
			for i := 1; i <= 3; i++ {
				ch.Send(ctx, i)
			}
			ch.Close()
		})

		for {
			v, ok := ch.Receive(ctx)
			if !ok {
				break
			}
			received = append(received, v)
		}
	})

	expected := []int{1, 2, 3}
	if len(received) != len(expected) {
		t.Fatalf("expected %d values, got %v", len(expected), received)
	}
	for i, v := range expected {
		if received[i] != v {
			t.Errorf("received[%d] = %d, want %d", i, received[i], v)
		}
	}
}
