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

// Channel provides fiber-safe communication between fibers.
// This is an unbuffered channel - Send blocks until Receive.
type Channel[T any] struct {
	sendWaiters []*waiter[T]
	recvWaiters []*waiter[T]
	closed      bool
}

// waiter represents a fiber waiting to send or receive.
type waiter[T any] struct {
	value T
	ready bool
	ok    bool // for receivers: false if channel was closed
}

// NewChannel creates a new unbuffered channel.
func NewChannel[T any]() *Channel[T] {
	return &Channel[T]{}
}

// Send sends a value on the channel. Blocks until a receiver is ready.
func (ch *Channel[T]) Send(ctx *Ctx, value T) {
	if ch.closed {
		panic("send on closed channel")
	}

	// Fast path: receiver already waiting
	if len(ch.recvWaiters) > 0 {
		recv := ch.recvWaiters[0]
		ch.recvWaiters = ch.recvWaiters[1:]
		recv.value = value
		recv.ok = true
		recv.ready = true
		ctx.SignalProgress()
		return
	}

	// Slow path: wait for a receiver
	w := &waiter[T]{value: value}
	ch.sendWaiters = append(ch.sendWaiters, w)
	ctx.Await(func() bool { return w.ready })
}

// Receive receives a value from the channel. Blocks until a sender is ready.
// Returns (value, true) on success, (zero, false) if channel is closed.
func (ch *Channel[T]) Receive(ctx *Ctx) (T, bool) {
	// Fast path: sender already waiting
	if len(ch.sendWaiters) > 0 {
		sender := ch.sendWaiters[0]
		ch.sendWaiters = ch.sendWaiters[1:]
		value := sender.value
		sender.ready = true
		ctx.SignalProgress()
		return value, true
	}

	// Check if closed
	if ch.closed {
		var zero T
		return zero, false
	}

	// Slow path: wait for a sender
	w := &waiter[T]{}
	ch.recvWaiters = append(ch.recvWaiters, w)
	ctx.Await(func() bool { return w.ready })
	return w.value, w.ok
}

// Close closes the channel. All waiting receivers are unblocked.
func (ch *Channel[T]) Close() {
	ch.closed = true
	for _, w := range ch.recvWaiters {
		w.ready = true
		w.ok = false
	}
	ch.recvWaiters = nil
}
