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
	"sync"
	"time"
)

// deadlineTimer reports deadline expiry by closing a channel, so a Read or
// Write parked in a select can be woken. The zero value has no deadline.
//
// set, wait, and exceeded take the mutex themselves; anything suffixed Locked
// assumes the caller already holds it.
type deadlineTimer struct {
	mu      sync.Mutex // guards timer and expired
	timer   *time.Timer
	expired chan struct{}
}

// wait returns a channel that is closed once the deadline is exceeded.
// Reading expired directly is a race: set allocates it lazily and replaces it
// once it has been closed.
func (dt *deadlineTimer) wait() <-chan struct{} {
	dt.mu.Lock()
	defer dt.mu.Unlock()
	return dt.expiredLocked()
}

// exceeded reports whether a deadline is set and has already been reached.
func (dt *deadlineTimer) exceeded() bool {
	return isClosedChan(dt.wait())
}

// set applies a new deadline, replacing any previous one. A zero deadline
// clears it.
func (dt *deadlineTimer) set(deadline time.Time) {
	dt.mu.Lock()
	defer dt.mu.Unlock()

	if dt.timer != nil && !dt.timer.Stop() {
		// The timer already fired. Its callback closes expired without taking
		// dt.mu, so waiting here cannot deadlock and guarantees the channel
		// state below is settled.
		<-dt.expired
	}
	dt.timer = nil

	expired := dt.expiredLocked()
	closed := isClosedChan(expired)

	switch until := time.Until(deadline); {
	case deadline.IsZero():
		if closed {
			dt.expired = make(chan struct{})
		}
	case until > 0:
		if closed {
			expired = make(chan struct{})
			dt.expired = expired
		}
		dt.timer = time.AfterFunc(until, func() { close(expired) })
	default:
		// deadline has elapsed
		if !closed {
			close(expired)
		}
	}
}

// expiredLocked allocates the channel on first use so the zero value needs no
// constructor.
func (dt *deadlineTimer) expiredLocked() chan struct{} {
	if dt.expired == nil {
		dt.expired = make(chan struct{})
	}
	return dt.expired
}

func isClosedChan(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}
