// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tunnelconn

import (
	"testing"
	"time"
)

// TestDeadlineTimerZeroValueAcceptsPastDeadline covers the zero value, which is
// how Conn embeds it: the first call can be a past deadline, so the timer must
// not close a channel it never created.
func TestDeadlineTimerZeroValueAcceptsPastDeadline(t *testing.T) {
	var dt deadlineTimer
	dt.set(time.Now().Add(-time.Second))

	if !dt.exceeded() {
		t.Fatal("exceeded() = false immediately after a past deadline, want true")
	}
	if !isClosedChan(dt.wait()) {
		t.Fatal("wait() channel is open after a past deadline, want closed")
	}
}

// TestDeadlineTimerRepeatedPastDeadlines covers back-to-back expired
// deadlines, which x/crypto/ssh produces on teardown; the channel is already
// closed and must not be closed twice.
func TestDeadlineTimerRepeatedPastDeadlines(t *testing.T) {
	var dt deadlineTimer
	past := time.Now().Add(-time.Second)
	dt.set(past)
	dt.set(past)
	dt.set(time.Now().Add(-time.Hour))

	if !dt.exceeded() {
		t.Fatal("exceeded() = false after repeated past deadlines, want true")
	}
}

// TestDeadlineTimerClearingRearmsAfterExpiry proves a fired deadline is fully
// reset by a zero time, so a connection stays usable after a timeout.
func TestDeadlineTimerClearingRearmsAfterExpiry(t *testing.T) {
	var dt deadlineTimer
	dt.set(time.Now().Add(-time.Second))
	dt.set(time.Time{})

	if dt.exceeded() {
		t.Fatal("exceeded() = true after clearing the deadline, want false")
	}
	if isClosedChan(dt.wait()) {
		t.Fatal("wait() channel is closed after clearing the deadline, want open")
	}
}

// TestDeadlineTimerWakesWaiterSetAfterBlocking covers the net.Conn requirement
// that a deadline set after a caller is already blocked still interrupts it.
// The waiter holds the channel it saw when it blocked, so extending or setting
// a deadline must not strand it on a replaced channel.
func TestDeadlineTimerWakesWaiterSetAfterBlocking(t *testing.T) {
	var dt deadlineTimer
	waiting := dt.wait()

	woken := make(chan struct{})
	go func() {
		<-waiting
		close(woken)
	}()

	dt.set(time.Now().Add(10 * time.Millisecond))
	select {
	case <-woken:
	case <-time.After(testWait):
		t.Fatal("waiter blocked before the deadline was set was never woken")
	}
}

// TestDeadlineTimerWakesWaiterAcrossExtension covers extending a live deadline
// while a caller is parked: the waiter must fire at the new deadline rather
// than be abandoned on a stale channel.
func TestDeadlineTimerWakesWaiterAcrossExtension(t *testing.T) {
	var dt deadlineTimer
	dt.set(time.Now().Add(time.Hour))
	waiting := dt.wait()

	woken := make(chan struct{})
	go func() {
		<-waiting
		close(woken)
	}()

	dt.set(time.Now().Add(10 * time.Millisecond))
	select {
	case <-woken:
	case <-time.After(testWait):
		t.Fatal("waiter blocked across a deadline change was never woken")
	}
}

// TestDeadlineTimerConcurrentSetAndWait is a race-detector target for the
// mutex covering the timer, the channel, and the fired-timer handoff.
func TestDeadlineTimerConcurrentSetAndWait(t *testing.T) {
	var dt deadlineTimer
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 2000; i++ {
			dt.set(time.Now().Add(time.Duration(i%3) * time.Microsecond))
		}
	}()
	for i := 0; i < 2000; i++ {
		_ = dt.exceeded()
		_ = dt.wait()
	}
	<-done
	dt.set(time.Time{})
}

// TestDeadlineTimerRearmsAfterTimerFired covers the branch in set where
// timer.Stop() reports the timer already fired, so set must drain the closed
// channel and install a fresh one instead of reusing it.
func TestDeadlineTimerRearmsAfterTimerFired(t *testing.T) {
	var dt deadlineTimer
	dt.set(time.Now().Add(time.Millisecond))
	// Waiting for the close is what makes the Stop()==false branch
	// deterministic; a sleep would only make it likely.
	<-dt.wait()

	dt.set(time.Now().Add(time.Hour))
	if dt.exceeded() {
		t.Fatal("exceeded() = true after re-arming a fired timer, want false")
	}

	woken := make(chan struct{})
	waiting := dt.wait()
	go func() {
		<-waiting
		close(woken)
	}()
	dt.set(time.Now().Add(10 * time.Millisecond))
	select {
	case <-woken:
	case <-time.After(testWait):
		t.Fatal("re-armed timer never fired")
	}
}

// TestDeadlineTimerClearBeforeExpiryCancelsTimer proves a pending timer is
// stopped rather than left to close the channel behind a caller's back, which
// would make a later Read fail with a deadline that no longer exists.
func TestDeadlineTimerClearBeforeExpiryCancelsTimer(t *testing.T) {
	var dt deadlineTimer
	dt.set(time.Now().Add(20 * time.Millisecond))
	waiting := dt.wait()
	dt.set(time.Time{})

	select {
	case <-waiting:
		t.Fatal("cleared deadline still closed the channel it was waiting on")
	case <-time.After(100 * time.Millisecond):
	}
	if dt.exceeded() {
		t.Fatal("exceeded() = true after clearing a pending deadline, want false")
	}
}

// TestDeadlineTimerNoDeadlineNeverExpires covers the zero value and an
// explicitly cleared timer, which must both report an open channel forever.
func TestDeadlineTimerNoDeadlineNeverExpires(t *testing.T) {
	var dt deadlineTimer
	if dt.exceeded() {
		t.Fatal("zero value exceeded() = true, want false")
	}
	dt.set(time.Time{})
	if dt.exceeded() {
		t.Fatal("exceeded() = true after an explicit zero deadline, want false")
	}
	select {
	case <-dt.wait():
		t.Fatal("wait() channel closed with no deadline set")
	case <-time.After(50 * time.Millisecond):
	}
}
