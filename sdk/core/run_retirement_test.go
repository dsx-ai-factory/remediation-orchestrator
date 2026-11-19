// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"sync"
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
	finishValidation := blockActivity[validateWorkflowArgs](t, env, "core/validate_workflow_execution", &validateWorkflowResult{})
	childStarted := false
	env.SetOnChildWorkflowStartedListener(func(*workflow.Info, workflow.Context, converter.EncodedValues) {
		childStarted = true
	})
	activities := 0
	env.SetOnActivityStartedListener(func(*activity.Info, context.Context, converter.EncodedValues) {
		activities++
	})
	validationCompleted := false
	env.SetOnActivityCompletedListener(func(info *activity.Info, _ converter.EncodedValue, err error) {
		if info.ActivityType.Name == "core/validate_workflow_execution" && err == nil {
			validationCompleted = true
		}
	})
	var inFlightErr, laterErr error
	var validated bool
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = WithRunRetirement(WithAttachedChildren(ctx))
		detached, _ := workflow.NewDisconnectedContext(ctx)
		done := false
		workflow.Go(detached, func(ctx workflow.Context) {
			_, inFlightErr = m.ExecuteChildWorkflow(ctx, WorkflowExecutionRequest{ScriptName: "child.star", WorkflowName: "child", WorkflowID: "child-id"})
			validated = validationCompleted
			done = true
		})
		if err := awaitActivityStarted(ctx, &done); err != nil {
			return errors.Join(err, inFlightErr)
		}
		Retire(ctx)
		finishValidation()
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

// activityStartedSignal names the signal that blockActivity's activity sends
// to the workflow once it has started.
const activityStartedSignal = "test-activity-started"

// errActivityNotStarted reports that the operation expected to run
// blockActivity's activity returned before the activity started.
var errActivityNotStarted = errors.New("the operation returned before its activity started")

// blockActivity mocks the named activity, which takes an A, to signal the
// workflow once it has started and to return result once the returned
// function is called, or when the test ends.
func blockActivity[A, R any](t *testing.T, env *testsuite.TestWorkflowEnvironment, name string, result *R) func() {
	t.Helper()
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finish)
	env.OnActivity(name, mock.Anything, mock.Anything).Return(func(context.Context, A) (*R, error) {
		env.SignalWorkflow(activityStartedSignal, nil)
		<-release
		return result, nil
	})
	return finish
}

// awaitActivityStarted waits until blockActivity's activity has started. It
// returns errActivityNotStarted if *returned reports first that the operation
// expected to run the activity returned.
func awaitActivityStarted(ctx workflow.Context, returned *bool) error {
	started := false
	workflow.Go(ctx, func(ctx workflow.Context) {
		workflow.GetSignalChannel(ctx, activityStartedSignal).Receive(ctx, nil)
		started = true
	})
	if err := workflow.Await(ctx, func() bool { return started || *returned }); err != nil {
		return err
	}
	if !started {
		return errActivityNotStarted
	}
	return nil
}

// TestQueryWorkflowResultStopsWhenRunRetires looks up a child's result, as a
// get() that resumes after its run retired does. It schedules no activity.
func TestQueryWorkflowResultStopsWhenRunRetires(t *testing.T) {
	m := newTestMaestro(t)
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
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
	finishFlag := blockActivity[struct{}](t, env, "retire_test/flag", &struct{}{})
	env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
		started[info.ActivityType.Name]++
	})
	signals := 0
	var flagErr, permissionErr, statusErr, printErr, cleanupErr error
	env.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
		ctx = temporalutil.WithCompensationTracking(WithRunRetirement(ctx))
		detached, _ := workflow.NewDisconnectedContext(ctx)
		inFlight, tracking, compensated := false, false, false
		workflow.Go(detached, func(ctx workflow.Context) {
			defer func() { inFlight = true }()
			if _, flagErr = flagFn(ctx, struct{}{}).Get(ctx); flagErr != nil {
				return
			}
			permissionErr = ratelimiter.RequirePermission(ctx, ratelimiter.WaitForPermissionOptions{Identifier: "bcm", WorkflowID: "limiter"})
			_, statusErr = statusFn(ctx, struct{}{}).Get(ctx)
			printCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
			printErr = workflow.ExecuteActivity(printCtx, "retire_test/print", struct{}{}).Get(printCtx, nil)
		})
		handler := WithCancelOnRetire(detached)
		workflow.Go(handler, func(ctx workflow.Context) {
			release := temporalutil.TrackCompensation(ctx)
			defer release()
			tracking = true
			_ = workflow.Await(ctx, func() bool { return false })
			cleanupCtx, _ := workflow.NewDisconnectedContext(ctx)
			cleanupCtx = temporalutil.WithTrustedCleanup(cleanupCtx)
			_, cleanupErr = cleanupFn(cleanupCtx, struct{}{}).Get(cleanupCtx)
			compensated = true
		})
		if err := awaitActivityStarted(ctx, &inFlight); err != nil {
			return errors.Join(err, flagErr)
		}
		if err := workflow.Await(ctx, func() bool { return tracking }); err != nil {
			return err
		}
		Retire(ctx)
		finishFlag()
		if !temporalutil.AwaitCompensations(ctx, time.Hour) {
			return errors.New("the tracked operation did not finish its cleanup")
		}
		if !compensated {
			return errors.New("the run did not wait for the tracked operation's cleanup")
		}
		if err := workflow.Await(ctx, func() bool { return inFlight }); err != nil {
			return err
		}
		if flagErr != nil {
			return fmt.Errorf("flag lookup: %w", flagErr)
		}
		return nil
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
