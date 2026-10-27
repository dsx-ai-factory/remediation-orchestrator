// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package testenv

import (
	"errors"
	"testing"
	"time"

	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

// A real sleep in a cancelled workflow fails at once, which is what ends a
// cancelled script's wait loop.
func TestSkippedSleepFailsOnceCancelled(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetWorkerOptions(worker.Options{Interceptors: []interceptor.WorkerInterceptor{&skipSleep{env: &Environment{}}}})

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		markScriptSleepBranch(ctx)
		if err := workflow.Sleep(ctx, time.Hour); err != nil {
			return err
		}
		ctx, cancel := workflow.WithCancel(ctx)
		cancel()
		return workflow.Sleep(ctx, time.Hour)
	})

	var canceled *temporal.CanceledError
	if err := env.GetWorkflowError(); !errors.As(err, &canceled) {
		t.Fatalf("got %v, want the cancellation error", err)
	}
}

func TestSkippedScriptSleepPreservesBackgroundDeadline(t *testing.T) {
	for _, complete := range []bool{true, false} {
		name := "deadline expires"
		if complete {
			name = "request completes"
		}
		t.Run(name, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			calls := &Environment{}
			env.SetWorkerOptions(worker.Options{Interceptors: []interceptor.WorkerInterceptor{&skipSleep{env: calls}}})
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				markScriptSleepBranch(ctx)
				started := workflow.Now(ctx)
				requestCtx, cancel := workflow.WithCancel(ctx)
				defer cancel()
				workflow.Go(requestCtx, func(ctx workflow.Context) {
					if workflow.Sleep(ctx, 30*time.Minute) == nil {
						cancel()
					}
				})
				// A native timer yields so the deadline branch starts before completion.
				if err := workflow.NewTimer(requestCtx, time.Second).Get(requestCtx, nil); err != nil {
					return err
				}
				if !complete {
					err := workflow.Await(requestCtx, func() bool { return false })
					if elapsed := workflow.Now(ctx).Sub(started); elapsed != 30*time.Minute {
						t.Errorf("deadline duration = %s, want 30m", elapsed)
					}
					return err
				}
				before := workflow.Now(ctx)
				if err := workflow.Sleep(ctx, 5*time.Minute); err != nil {
					return err
				}
				if elapsed := workflow.Now(ctx).Sub(before); elapsed != 5*time.Minute {
					t.Errorf("skipped duration = %s, want 5m", elapsed)
				}
				return requestCtx.Err()
			})
			err := env.GetWorkflowError()
			if complete {
				if err != nil {
					t.Fatal(err)
				}
				if len(calls.calls) != 1 || calls.calls[0].Name != "sleep" || calls.calls[0].Args[0] != "5m0s" {
					t.Fatalf("recorded calls = %+v, want one skipped script sleep", calls.calls)
				}
			} else if !temporal.IsCanceledError(err) {
				t.Fatalf("got %v, want the deadline cancellation", err)
			}
		})
	}
}
