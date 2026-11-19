// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalutil

import (
	"errors"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

// TestAwaitCompensations waits, even from a cancelled context, for the
// cleanup of a tracked operation whose own context is cancelled, such as one
// in a cancellation handler that a retirement cancels. It does not wait for
// an operation whose context is not cancelled, nor beyond its timeout.
func TestAwaitCompensations(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		untracked, cancelUntracked := workflow.WithCancel(ctx)
		releaseUntracked := TrackCompensation(untracked)
		cancelUntracked()
		if !AwaitCompensations(untracked, time.Minute) {
			releaseUntracked()
			return errors.New("tracked without WithCompensationTracking")
		}
		releaseUntracked()

		ctx = WithCompensationTracking(ctx)
		if !AwaitCompensations(ctx, time.Minute) {
			return errors.New("waited with nothing tracked")
		}

		handlerCtx, cancelHandler := workflow.WithCancel(ctx)
		tracking, cleanedUp := false, false
		workflow.Go(handlerCtx, func(ctx workflow.Context) {
			release := TrackCompensation(ctx)
			defer release()
			tracking = true
			_ = workflow.Await(ctx, func() bool { return false })
			cleanupCtx, _ := workflow.NewDisconnectedContext(ctx)
			_ = workflow.Sleep(cleanupCtx, 2*time.Minute)
			cleanedUp = true
		})
		if err := workflow.Await(ctx, func() bool { return tracking }); err != nil {
			return err
		}
		start := workflow.Now(ctx)
		if !AwaitCompensations(ctx, time.Minute) {
			return errors.New("waited for an operation whose context is not cancelled")
		}
		if waited := workflow.Now(ctx).Sub(start); waited != 0 {
			return errors.New("waited " + waited.String() + " for an operation whose context is not cancelled")
		}
		cancelHandler()
		if ctx.Err() != nil {
			return errors.New("cancelling the handler cancelled the context it runs in")
		}
		start = workflow.Now(ctx)
		closing, cancelClosing := workflow.WithCancel(ctx)
		cancelClosing()
		if !AwaitCompensations(closing, 10*time.Minute) || !cleanedUp {
			return errors.New("did not wait for the cancelled operation's cleanup")
		}
		if waited := workflow.Now(ctx).Sub(start); waited != 2*time.Minute {
			return errors.New("waited " + waited.String() + ", want the cleanup's 2m")
		}

		stuckCtx, cancelStuck := workflow.WithCancel(ctx)
		releaseStuck := TrackCompensation(stuckCtx)
		defer releaseStuck()
		cancelStuck()
		start = workflow.Now(ctx)
		if AwaitCompensations(ctx, time.Minute) {
			return errors.New("reported a stuck cleanup as finished")
		}
		if waited := workflow.Now(ctx).Sub(start); waited != time.Minute {
			return errors.New("gave up on a stuck cleanup after " + waited.String() + ", want the 1m timeout")
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
}
