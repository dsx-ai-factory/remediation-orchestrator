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
// an operation whose context is not cancelled, nor beyond its timeout. The
// tracked context adds no cancellation of its own: it is done exactly when
// the context it was tracked in is, so cancelling that context issues the
// same commands in the same order as without tracking.
func TestAwaitCompensations(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		if opCtx, release := TrackCompensation(ctx); opCtx != ctx {
			release()
			return errors.New("tracked without WithCompensationTracking")
		}
		ctx = WithCompensationTracking(ctx)
		if !AwaitCompensations(ctx, time.Minute) {
			return errors.New("waited with nothing tracked")
		}

		handlerCtx, cancelHandler := workflow.WithCancel(ctx)
		opCtx, release := TrackCompensation(handlerCtx)
		release()
		if opCtx.Done() != handlerCtx.Done() {
			return errors.New("the tracked context has a cancellation of its own")
		}

		cleanedUp := false
		workflow.Go(handlerCtx, func(ctx workflow.Context) {
			ctx, release := TrackCompensation(ctx)
			defer release()
			_ = workflow.Sleep(ctx, time.Hour)
			cleanupCtx, _ := workflow.NewDisconnectedContext(ctx)
			_ = workflow.Sleep(cleanupCtx, 2*time.Minute)
			cleanedUp = true
		})
		_ = workflow.Sleep(ctx, time.Minute)
		if !AwaitCompensations(ctx, time.Minute) {
			return errors.New("waited for an operation whose context is not cancelled")
		}
		cancelHandler()
		if ctx.Err() != nil {
			return errors.New("cancelling the handler cancelled the context it runs in")
		}
		start := workflow.Now(ctx)
		closing, cancelClosing := workflow.WithCancel(ctx)
		cancelClosing()
		if !AwaitCompensations(closing, 10*time.Minute) || !cleanedUp {
			return errors.New("did not wait for the cancelled operation's cleanup")
		}
		if waited := workflow.Now(ctx).Sub(start); waited != 2*time.Minute {
			return errors.New("waited " + waited.String() + ", want the cleanup's 2m")
		}

		stuckCtx, cancelStuck := workflow.WithCancel(ctx)
		_, releaseStuck := TrackCompensation(stuckCtx)
		defer releaseStuck()
		cancelStuck()
		if AwaitCompensations(ctx, time.Minute) {
			return errors.New("reported a stuck cleanup as finished")
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
}
