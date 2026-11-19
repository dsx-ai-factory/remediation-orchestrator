// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/ratelimiter"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

// TestWithCancelOnRetire cancels a registered context, even one disconnected
// from the workflow's cancellation, when the run retires, and one registered
// afterwards at once. Without WithRunRetirement, nothing retires.
func TestWithCancelOnRetire(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		plain := WithCancelOnRetire(ctx)
		Retire(plain)
		if RunRetired(plain) != nil || plain.Err() != nil {
			return errors.New("a run without retirement state retired")
		}

		ctx = WithRunRetirement(ctx)
		disconnected, _ := workflow.NewDisconnectedContext(ctx)
		before := WithCancelOnRetire(disconnected)
		if RunRetired(before) != nil || before.Err() != nil {
			return errors.New("the run retired before Retire")
		}
		Retire(ctx)
		if !errors.Is(RunRetired(disconnected), ErrRunRetired) {
			return errors.New("a disconnected context does not see the retirement")
		}
		if before.Err() == nil {
			return errors.New("Retire did not cancel a registered context")
		}
		if disconnected.Err() != nil || ctx.Err() != nil {
			return errors.New("Retire cancelled a context it did not register")
		}
		if after := WithCancelOnRetire(disconnected); after.Err() == nil {
			return errors.New("a context registered after Retire is not cancelled")
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
}

// TestExecuteChildWorkflowStopsWhenRunRetires retires a run while a detached
// launch, whose context the retirement does not cancel, waits for its
// validation. The validation completes, but the launch starts no child. A
// launch that begins after the run retired issues no command at all.
func TestExecuteChildWorkflowStopsWhenRunRetires(t *testing.T) {
	m, env, _ := newLaunchTest(t)
	env.OnActivity("core/validate_workflow_execution", mock.Anything, mock.Anything).After(time.Hour).Return(&validateWorkflowResult{}, nil)
	childStarted := false
	env.SetOnChildWorkflowStartedListener(func(*workflow.Info, workflow.Context, converter.EncodedValues) {
		childStarted = true
	})
	activities := 0
	env.SetOnActivityStartedListener(func(*activity.Info, context.Context, converter.EncodedValues) {
		activities++
	})
	var inFlightErr, laterErr error
	var validated bool
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = WithRunRetirement(WithAttachedChildren(ctx))
		detached, _ := workflow.NewDisconnectedContext(ctx)
		done := false
		workflow.Go(detached, func(ctx workflow.Context) {
			_, inFlightErr = m.ExecuteChildWorkflow(ctx, WorkflowExecutionRequest{ScriptName: "child.star", WorkflowName: "child", WorkflowID: "child-id"})
			validated = workflow.Now(ctx).Sub(workflow.GetInfo(ctx).WorkflowStartTime) >= time.Hour
			done = true
		})
		if err := workflow.Sleep(ctx, time.Minute); err != nil {
			return err
		}
		Retire(ctx)
		if err := workflow.Await(ctx, func() bool { return done }); err != nil {
			return err
		}
		before := activities
		_, laterErr = m.ExecuteChildWorkflow(detached, WorkflowExecutionRequest{ScriptName: "child.star", WorkflowName: "child", WorkflowID: "later-id"})
		if activities != before {
			return errors.New("a launch after retirement scheduled an activity")
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if !validated || !errors.Is(inFlightErr, ErrRunRetired) {
		t.Fatalf("in-flight launch returned %v after validation %v, want %v after validation", inFlightErr, validated, ErrRunRetired)
	}
	if !errors.Is(laterErr, ErrRunRetired) {
		t.Fatalf("later launch returned %v, want %v", laterErr, ErrRunRetired)
	}
	if childStarted {
		t.Fatal("a retired run started a child")
	}
}

// TestQueryWorkflowResultStopsWhenRunRetires looks up a child's result, as a
// get() that resumes after its run retired does. It schedules no activity.
func TestQueryWorkflowResultStopsWhenRunRetires(t *testing.T) {
	m, env, _ := newLaunchTest(t)
	activities := 0
	env.SetOnActivityStartedListener(func(*activity.Info, context.Context, converter.EncodedValues) {
		activities++
	})
	var queryErr error
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = WithRunRetirement(ctx)
		Retire(ctx)
		_, queryErr = m.QueryWorkflowResult(ctx, "child-id", "child-run", "child", "query", true)
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(queryErr, ErrRunRetired) || activities != 0 {
		t.Fatalf("query returned %v after %d activities, want %v and none", queryErr, activities, ErrRunRetired)
	}
}

// retireTestWorkflow names the workflows of the tests below, which run on a
// worker that installs the command fence for it, as the script worker does.
const retireTestWorkflow = "retire-test"

// newFencedTestEnv returns a test environment whose worker installs the
// command fence for retireTestWorkflow, last among its interceptors, or, with
// fenced false, has no fence interceptor, like a custom worker.
func newFencedTestEnv(fenced bool) *testsuite.TestWorkflowEnvironment {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	if fenced {
		env.SetWorkerOptions(worker.Options{Interceptors: []interceptor.WorkerInterceptor{temporalutil.CommandFenceInterceptor(retireTestWorkflow)}})
	}
	return env
}

// TestInFlightNativeCallIssuesNothingAfterRetirement retires a run while a
// native call, in a context the retirement does not cancel, waits on a
// feature flag lookup, as bcm.get_server_status does. Once the lookup
// returns, the call asks the rate limiter for no permission and schedules no
// further activity, neither through temporalutil nor through the SDK
// directly, as touchless's printer does. An operation tracked in a handler
// context that the retirement cancels still runs its own cleanup activity,
// which the run waits for.
func TestInFlightNativeCallIssuesNothingAfterRetirement(t *testing.T) {
	env := newFencedTestEnv(true)
	flagFn := temporalutil.NewExecuteActivityFunc[struct{}, struct{}]("retire_test", "flag", nil, temporalutil.DefaultFastTimeout)
	statusFn := temporalutil.NewExecuteActivityFunc[struct{}, struct{}]("retire_test", "status", nil, temporalutil.DefaultFastTimeout)
	cleanupFn := temporalutil.NewExecuteActivityFunc[struct{}, struct{}]("retire_test", "cleanup", nil, temporalutil.DefaultFastTimeout)
	started := map[string]int{}
	for _, name := range []string{"flag", "status", "print", "cleanup"} {
		env.RegisterActivityWithOptions(func(context.Context, struct{}) (*struct{}, error) { return &struct{}{}, nil },
			activity.RegisterOptions{Name: "retire_test/" + name})
	}
	env.OnActivity("retire_test/flag", mock.Anything, mock.Anything).After(time.Hour).Return(&struct{}{}, nil)
	env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
		started[info.ActivityType.Name]++
	})
	signals := 0
	var permissionErr, statusErr, printErr, cleanupErr error
	env.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
		ctx = temporalutil.WithCompensationTracking(WithRunRetirement(ctx))
		detached, _ := workflow.NewDisconnectedContext(ctx)
		inFlight, compensated := false, false
		workflow.Go(detached, func(ctx workflow.Context) {
			if _, err := flagFn(ctx, struct{}{}).Get(ctx); err != nil {
				permissionErr = err
				return
			}
			permissionErr = ratelimiter.RequirePermission(ctx, ratelimiter.WaitForPermissionOptions{Identifier: "bcm", WorkflowID: "limiter"})
			_, statusErr = statusFn(ctx, struct{}{}).Get(ctx)
			printCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
			printErr = workflow.ExecuteActivity(printCtx, "retire_test/print", struct{}{}).Get(printCtx, nil)
			inFlight = true
		})
		handler := WithCancelOnRetire(detached)
		workflow.Go(handler, func(ctx workflow.Context) {
			opCtx, release := temporalutil.TrackCompensation(ctx)
			defer release()
			_ = workflow.Await(opCtx, func() bool { return false })
			cleanupCtx, _ := workflow.NewDisconnectedContext(opCtx)
			cleanupCtx = temporalutil.WithTrustedCleanup(cleanupCtx)
			_, cleanupErr = cleanupFn(cleanupCtx, struct{}{}).Get(cleanupCtx)
			compensated = true
		})
		if err := workflow.Sleep(ctx, time.Minute); err != nil {
			return err
		}
		Retire(ctx)
		if !temporalutil.AwaitCompensations(ctx, time.Hour) {
			return errors.New("the tracked operation did not finish its cleanup")
		}
		if !compensated {
			return errors.New("the run did not wait for the tracked operation's cleanup")
		}
		return workflow.Await(ctx, func() bool { return inFlight })
	}, workflow.RegisterOptions{Name: retireTestWorkflow})
	// Workflow mocks must follow workflow registration.
	env.OnSignalExternalWorkflow(mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Run(func(mock.Arguments) { signals++ }).Return(nil)
	env.ExecuteWorkflow(retireTestWorkflow)
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{"permission": permissionErr, "status": statusErr, "print": printErr} {
		if !errors.Is(err, ErrRunRetired) {
			t.Fatalf("%s error = %v, want %v", name, err, ErrRunRetired)
		}
	}
	if signals != 0 || started["retire_test/status"] != 0 || started["retire_test/print"] != 0 {
		t.Fatalf("retired run sent %d signals and started %d status and %d print activities, want none",
			signals, started["retire_test/status"], started["retire_test/print"])
	}
	if cleanupErr != nil || started["retire_test/cleanup"] != 1 {
		t.Fatalf("cleanup error = %v, cleanup activities = %d; want nil and 1", cleanupErr, started["retire_test/cleanup"])
	}
}

// TestRetiredRunKeepsCommandsWithoutFence retires a run that recorded no
// version for the fence, because it retired before the fence existed, and
// one on a worker without the fence interceptor, which records none: a remote
// activity it schedules after retiring, such as a deferred signalstore
// cleanup, is still scheduled, as it was recorded.
func TestRetiredRunKeepsCommandsWithoutFence(t *testing.T) {
	for _, tc := range []struct {
		name      string
		installed bool
	}{
		{"recorded before the fence", true},
		{"worker without the fence", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newFencedTestEnv(tc.installed)
			removeFn := temporalutil.NewExecuteActivityFunc[struct{}, struct{}]("retire_test", "remove", nil, temporalutil.DefaultFastTimeout)
			removals := 0
			env.RegisterActivityWithOptions(func(context.Context, struct{}) (*struct{}, error) {
				removals++
				return &struct{}{}, nil
			}, activity.RegisterOptions{Name: "retire_test/remove"})
			env.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
				if temporalutil.CommandFenceInstalled(ctx) != tc.installed {
					return errors.New("the fence's installation is not as configured")
				}
				ctx = WithRunRetirement(ctx)
				Retire(ctx)
				if !errors.Is(RunRetired(ctx), ErrRunRetired) {
					return errors.New("the run did not retire")
				}
				cleanupCtx, _ := workflow.NewDisconnectedContext(ctx)
				_, err := removeFn(cleanupCtx, struct{}{}).Get(cleanupCtx)
				return err
			}, workflow.RegisterOptions{Name: retireTestWorkflow})
			if tc.installed {
				env.OnGetVersion(retiredRunCommandFenceVersion, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
			}
			env.ExecuteWorkflow(retireTestWorkflow)
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if removals != 1 {
				t.Fatalf("remote cleanup ran %d times, want 1", removals)
			}
		})
	}
}
