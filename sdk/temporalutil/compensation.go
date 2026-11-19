// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalutil

import (
	"slices"
	"time"

	"go.temporal.io/sdk/workflow"
)

const compensationsKey = "native-compensations"

// compensations holds a workflow's tracked operations that have not returned.
type compensations struct {
	open []*compensation
}

// compensation is a tracked operation, by the context it runs in.
type compensation struct {
	ctx workflow.Context
}

// compensating reports whether an open operation's context is cancelled, so
// that it may still be cleaning up.
func (c *compensations) compensating() bool {
	return slices.ContainsFunc(c.open, func(op *compensation) bool { return op.ctx.Err() != nil })
}

// WithCompensationTracking returns a context in which TrackCompensation
// records operations, for AwaitCompensations. Contexts derived from it,
// including disconnected ones, share the record.
func WithCompensationTracking(ctx workflow.Context) workflow.Context {
	return workflow.WithValue(ctx, compensationsKey, &compensations{})
}

// TrackCompensation records, until release is called, a native operation
// that, when its context is cancelled, issues its own cleanup for effects it
// has already caused outside the workflow, such as stopping a remote process.
// It returns ctx itself, and adds no cancellation of its own, so cancelling
// ctx issues the same commands, in the same order, as without tracking. The
// operation calls release once it returns, after any such cleanup. Tracking
// grants no passage through the command fence: the operation runs only its
// cleanup, of work it actually started, in a context it marks with
// WithTrustedCleanup. Without WithCompensationTracking, release does nothing.
func TrackCompensation(ctx workflow.Context) (workflow.Context, func()) {
	tracked, ok := ctx.Value(compensationsKey).(*compensations)
	if !ok {
		return ctx, func() {}
	}
	op := &compensation{ctx: ctx}
	tracked.open = append(tracked.open, op)
	return ctx, func() {
		tracked.open = slices.DeleteFunc(tracked.open, func(o *compensation) bool { return o == op })
	}
}

// AwaitCompensations waits, for at most timeout and even if ctx is
// cancelled, until no operation that TrackCompensation recorded in ctx and
// whose own context is cancelled is still open. Operations whose context is
// not cancelled are not waited for. It issues no command when there is
// nothing to wait for, and reports whether nothing is left.
func AwaitCompensations(ctx workflow.Context, timeout time.Duration) bool {
	tracked, ok := ctx.Value(compensationsKey).(*compensations)
	if !ok || !tracked.compensating() {
		return true
	}
	ctx, _ = workflow.NewDisconnectedContext(ctx)
	done, _ := workflow.AwaitWithTimeout(ctx, timeout, func() bool { return !tracked.compensating() })
	return done
}
