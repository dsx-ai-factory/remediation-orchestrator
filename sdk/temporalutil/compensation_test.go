// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalutil

import (
	"errors"
	"fmt"
	"slices"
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

// TestTrackSessionCleanup waits only while the fence refuses, for session
// cleanups that started before it refused and for those that start while
// one of them is still open, even after that one ends. A cleanup that starts
// once none of them is open is not waited for, even while a cleanup that
// itself started after the fence refused is still open.
func TestTrackSessionCleanup(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		retired := false
		ctx = WithCommandFence(WithCompensationTracking(ctx), func() error {
			if retired {
				return errors.New("retired")
			}
			return nil
		})
		releaseOwned := TrackSessionCleanup(ctx)
		if !AwaitCompensations(ctx, time.Minute) {
			return errors.New("waited for a session cleanup before the fence refused")
		}
		retired = true
		releaseJoined := TrackSessionCleanup(ctx)
		releaseOwned()
		releaseLate := TrackSessionCleanup(ctx)
		defer releaseLate()
		if AwaitCompensations(ctx, time.Minute) {
			return errors.New("did not wait for a cleanup that started while an earlier one was open")
		}
		releaseJoined()
		start := workflow.Now(ctx)
		if !AwaitCompensations(ctx, time.Minute) || workflow.Now(ctx) != start {
			return errors.New("waited for a cleanup that started once no earlier one was open")
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
}

// TestRunSessionSweep runs overlapping sweeps of a run that a restart retired
// one after another, each scanning anew. A waiter whose creation commits
// after the first sweep's scan, before its deletion, is removed by the next
// sweep. A failed sweep fails only its own call.
func TestRunSessionSweep(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = WithCommandFence(WithCompensationTracking(ctx), func() error { return errors.New("retired") })
		waiters := []string{"a", "b"}
		var starts []time.Duration
		active, maxActive := 0, 0
		start := workflow.Now(ctx)
		sweep := func(ctx workflow.Context, fail bool) error {
			active++
			maxActive = max(maxActive, active)
			defer func() { active-- }()
			starts = append(starts, workflow.Now(ctx).Sub(start))
			scanned := slices.Clone(waiters)
			_ = workflow.Sleep(ctx, time.Minute)
			if len(starts) == 1 {
				waiters = append(waiters, "late")
			}
			if fail {
				return errors.New("sweep failed")
			}
			waiters = slices.DeleteFunc(waiters, func(w string) bool { return slices.Contains(scanned, w) })
			return nil
		}
		errs := make([]error, 3)
		wg := workflow.NewWaitGroup(ctx)
		for i, fail := range []bool{false, true, false} {
			wg.Add(1)
			workflow.Go(ctx, func(ctx workflow.Context) {
				defer wg.Done()
				errs[i] = RunSessionSweep(ctx, func() error { return sweep(ctx, fail) })
			})
		}
		wg.Wait(ctx)

		if want := []time.Duration{0, time.Minute, 2 * time.Minute}; !slices.Equal(starts, want) || maxActive != 1 {
			return fmt.Errorf("sweeps started at %v with at most %d at once, want at %v one at a time", starts, maxActive, want)
		}
		if errs[0] != nil || errs[1] == nil || errs[2] != nil {
			return fmt.Errorf("calls returned %v, want only the second to fail", errs)
		}
		if len(waiters) != 0 {
			return fmt.Errorf("waiters %v remain", waiters)
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
}

// TestRunSessionSweepInCallOrder keeps a cleanup open across retirement.
// Its retry must not jump ahead of a second cleanup that queued while the
// first was still open. The run waits for the queued cleanup, not the retry.
func TestRunSessionSweepInCallOrder(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		retired := false
		ctx = WithCommandFence(WithCompensationTracking(ctx), func() error {
			if retired {
				return errors.New("retired")
			}
			return nil
		})
		var order []string
		sweep := func(ctx workflow.Context, name string) func() error {
			return func() error {
				order = append(order, name)
				return workflow.Sleep(ctx, time.Minute)
			}
		}
		releaseFirst := TrackSessionCleanup(ctx)
		retired = true
		wg := workflow.NewWaitGroup(ctx)
		wg.Add(2)
		workflow.Go(ctx, func(ctx workflow.Context) {
			defer wg.Done()
			_ = RunSessionSweep(ctx, sweep(ctx, "first"))
			releaseFirst()
			_ = RunSessionSweep(ctx, sweep(ctx, "again"))
		})
		workflow.Go(ctx, func(ctx workflow.Context) {
			defer wg.Done()
			defer TrackSessionCleanup(ctx)()
			_ = RunSessionSweep(ctx, sweep(ctx, "second"))
		})
		start := workflow.Now(ctx)
		if !AwaitCompensations(ctx, 10*time.Minute) {
			return errors.New("cleanups did not finish")
		}
		if waited := workflow.Now(ctx).Sub(start); waited != 2*time.Minute {
			return fmt.Errorf("waited %v for the cleanups, want 2m, with sweeps started in order %v", waited, order)
		}
		wg.Wait(ctx)
		if want := []string{"first", "second", "again"}; !slices.Equal(order, want) {
			return fmt.Errorf("sweeps started in order %v, want %v", order, want)
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
}
