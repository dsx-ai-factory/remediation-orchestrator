// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalutil

import (
	"slices"
	"time"

	"go.temporal.io/sdk/workflow"
)

const compensationsKey = "native-compensations"

// compensations holds a workflow's tracked operations that have not returned,
// and the completion of its last session sweep, which the next sweep waits
// for. owned counts the open session cleanups that started before the
// command fence refused.
type compensations struct {
	open      []*compensation
	lastSweep workflow.Future
	owned     int
}

// compensation is a tracked operation. pending reports whether a closing
// run waits for it; it must not yield.
type compensation struct {
	pending func() bool
}

// compensating reports whether an open operation is pending.
func (c *compensations) compensating() bool {
	return slices.ContainsFunc(c.open, func(op *compensation) bool { return op.pending() })
}

// WithCompensationTracking returns a context in which TrackCompensation and
// TrackSessionCleanup record operations, for AwaitCompensations, and
// RunSessionSweep runs one sweep at a time. Contexts derived from it,
// including disconnected ones, share both.
func WithCompensationTracking(ctx workflow.Context) workflow.Context {
	return workflow.WithValue(ctx, compensationsKey, &compensations{})
}

// TrackCompensation records ctx, until the returned release is called, as
// the context of a native operation that, when ctx is cancelled, issues its
// own cleanup for effects it has already caused outside the workflow, such as
// stopping a remote process. It adds no cancellation of its own, so
// cancelling ctx issues the same commands, in the same order, as without
// tracking. The operation calls release once it returns, after any such
// cleanup. Tracking grants no passage through the command fence: the
// operation runs only its cleanup, of work it actually started, in a context
// it marks with WithTrustedCleanup. Without WithCompensationTracking, release
// does nothing.
func TrackCompensation(ctx workflow.Context) func() {
	return track(ctx, func() bool { return ctx.Err() != nil })
}

// TrackSessionCleanup records, until the returned release is called, a
// session cleanup in progress in ctx, such as one removing the run's durable
// waiters, which AwaitCompensations waits for while the command fence of ctx
// refuses, as it does once a restart retires the run on a worker that
// installed CommandFenceInterceptor. The cleanup checks the fence to switch
// to trusted cleanup. A cleanup that starts once the fence refuses, such as
// one of script work that continues after retirement, is recorded only while
// a cleanup that started before the fence refused is still open, so that a
// rescan it requests is not abandoned when that cleanup ends; it does not
// keep later cleanups recorded. The run thus waits only for cleanups in
// progress when it retired and those that overlap them. On a worker without
// the fence, the run does not wait for any. Like TrackCompensation, it adds
// no command and grants no passage through the fence. Without
// WithCompensationTracking, release does nothing.
func TrackSessionCleanup(ctx workflow.Context) func() {
	tracked, ok := ctx.Value(compensationsKey).(*compensations)
	if !ok {
		return func() {}
	}
	fenced := CheckCommand(ctx) != nil
	if fenced && tracked.owned == 0 {
		return func() {}
	}
	release := track(ctx, func() bool { return CheckCommand(ctx) != nil })
	if fenced {
		return release
	}
	tracked.owned++
	return func() {
		tracked.owned--
		release()
	}
}

func track(ctx workflow.Context, pending func() bool) func() {
	tracked, ok := ctx.Value(compensationsKey).(*compensations)
	if !ok {
		return func() {}
	}
	op := &compensation{pending: pending}
	tracked.open = append(tracked.open, op)
	return func() {
		tracked.open = slices.DeleteFunc(tracked.open, func(o *compensation) bool { return o == op })
	}
}

// AwaitCompensations waits, for at most timeout and even if ctx is
// cancelled, until no pending operation is still open: none that
// TrackCompensation recorded in ctx and whose own context is cancelled, and
// none that TrackSessionCleanup recorded while the command fence refuses. It
// issues no command when there is nothing to wait for, and reports whether
// nothing is left.
func AwaitCompensations(ctx workflow.Context, timeout time.Duration) bool {
	tracked, ok := ctx.Value(compensationsKey).(*compensations)
	if !ok || !tracked.compensating() {
		return true
	}
	ctx, _ = workflow.NewDisconnectedContext(ctx)
	done, _ := workflow.AwaitWithTimeout(ctx, timeout, func() bool { return !tracked.compensating() })
	return done
}

// RunSessionSweep runs sweep, which scans and removes all the run holds of
// one kind of state, such as signalstore's removal of the run's waiters,
// once every sweep of ctx's run called before it has ended, even if ctx is
// cancelled. Sweeps run one at a time in the order of their calls, so a
// call cannot run ahead of one already waiting, even when it follows an
// ended sweep without yielding. Each call runs its own sweep and returns
// its result, so a call made while another sweep runs scans afresh once
// that sweep ends, and removes what exists at its own scan, including state
// created during the earlier sweep. State created after the last scan is
// not covered. It records nothing of its own. Without
// WithCompensationTracking, it just runs sweep.
func RunSessionSweep(ctx workflow.Context, sweep func() error) error {
	tracked, ok := ctx.Value(compensationsKey).(*compensations)
	if !ok {
		return sweep()
	}
	ctx, _ = workflow.NewDisconnectedContext(ctx)
	// Take the place after the last caller before yielding.
	previous := tracked.lastSweep
	done, ended := workflow.NewFuture(ctx)
	tracked.lastSweep = done
	defer func() {
		ended.Set(nil, nil)
		if tracked.lastSweep == done {
			tracked.lastSweep = nil
		}
	}()
	if previous != nil {
		// A disconnected context is never cancelled, and previous never
		// fails, so this waits until the previous sweep ended.
		_ = previous.Get(ctx, nil)
	}
	return sweep()
}
