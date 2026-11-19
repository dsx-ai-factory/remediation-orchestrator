// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalutil

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

const (
	fenceTestWorkflow = "fence-test"
	fenceTestChild    = "fence-test-child"
	fenceTestActivity = "fence_test/act"
)

var errFenceTestRefused = errors.New("refused by the test fence")

// commandRecorder counts the commands that reach it, as an interceptor that
// records or checks commands, such as a replayer's history check, does.
type commandRecorder struct {
	interceptor.WorkerInterceptorBase
	calls map[string]int
}

func (r *commandRecorder) InterceptWorkflow(_ workflow.Context, next interceptor.WorkflowInboundInterceptor) interceptor.WorkflowInboundInterceptor {
	return &commandRecorderInbound{WorkflowInboundInterceptorBase: interceptor.WorkflowInboundInterceptorBase{Next: next}, calls: r.calls}
}

type commandRecorderInbound struct {
	interceptor.WorkflowInboundInterceptorBase
	calls map[string]int
}

func (i *commandRecorderInbound) Init(outbound interceptor.WorkflowOutboundInterceptor) error {
	return i.Next.Init(&commandRecorderOutbound{WorkflowOutboundInterceptorBase: interceptor.WorkflowOutboundInterceptorBase{Next: outbound}, calls: i.calls})
}

type commandRecorderOutbound struct {
	interceptor.WorkflowOutboundInterceptorBase
	calls map[string]int
}

func (o *commandRecorderOutbound) ExecuteActivity(ctx workflow.Context, activityType string, args ...any) workflow.Future {
	o.calls["activity"]++
	return o.Next.ExecuteActivity(ctx, activityType, args...)
}

func (o *commandRecorderOutbound) ExecuteLocalActivity(ctx workflow.Context, activityType string, args ...any) workflow.Future {
	o.calls["local activity"]++
	return o.Next.ExecuteLocalActivity(ctx, activityType, args...)
}

func (o *commandRecorderOutbound) ExecuteChildWorkflow(ctx workflow.Context, childWorkflowType string, args ...any) workflow.ChildWorkflowFuture {
	o.calls["child"]++
	return o.Next.ExecuteChildWorkflow(ctx, childWorkflowType, args...)
}

func (o *commandRecorderOutbound) SignalExternalWorkflow(ctx workflow.Context, workflowID, runID, signalName string, arg any) workflow.Future {
	o.calls["signal"]++
	return o.Next.SignalExternalWorkflow(ctx, workflowID, runID, signalName, arg)
}

func (o *commandRecorderOutbound) SignalChildWorkflow(ctx workflow.Context, workflowID, signalName string, arg any) workflow.Future {
	o.calls["child signal"]++
	return o.Next.SignalChildWorkflow(ctx, workflowID, signalName, arg)
}

func (o *commandRecorderOutbound) RequestCancelExternalWorkflow(ctx workflow.Context, workflowID, runID string) workflow.Future {
	o.calls["cancel"]++
	return o.Next.RequestCancelExternalWorkflow(ctx, workflowID, runID)
}

// newFenceTestEnv returns a test environment whose worker runs the given
// interceptors, with the test activity, which counts its runs, and child.
func newFenceTestEnv(interceptors []interceptor.WorkerInterceptor, runs *int) *testsuite.TestWorkflowEnvironment {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetWorkerOptions(worker.Options{Interceptors: interceptors})
	env.RegisterActivityWithOptions(func(context.Context) error {
		*runs++
		return nil
	}, activity.RegisterOptions{Name: fenceTestActivity})
	env.RegisterWorkflowWithOptions(func(workflow.Context) error { return nil }, workflow.RegisterOptions{Name: fenceTestChild})
	return env
}

func fenceTestContext(ctx workflow.Context) workflow.Context {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
	ctx = workflow.WithLocalActivityOptions(ctx, workflow.LocalActivityOptions{StartToCloseTimeout: time.Minute})
	return workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{WorkflowID: "fence-test-child-id"})
}

// TestCommandFenceInterceptor refuses, once the fence refuses, every command
// the workflow issues through the SDK's own API, not only through this
// package's helpers: activities, local activities, child workflows, signals
// and cancellation requests to other workflows, including from a context
// disconnected from the workflow's. A refused command issues nothing and
// reaches no interceptor before the fence in the worker's list, such as a
// replayer's history check. Only cleanup in a context marked with
// WithTrustedCleanup still runs: a cancelled tracked operation gets no
// passage of its own, neither for its cleanup nor for the command that would
// start its work.
func TestCommandFenceInterceptor(t *testing.T) {
	recorder := &commandRecorder{calls: map[string]int{}}
	runs := 0
	env := newFenceTestEnv([]interceptor.WorkerInterceptor{recorder, CommandFenceInterceptor(fenceTestWorkflow)}, &runs)
	env.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
		if !CommandFenceInstalled(ctx) {
			return errors.New("the fence is not installed for its workflow type")
		}
		refusing := false
		ctx = WithCompensationTracking(WithCommandFence(fenceTestContext(ctx), func() error {
			if refusing {
				return errFenceTestRefused
			}
			return nil
		}))
		if err := workflow.ExecuteActivity(ctx, fenceTestActivity).Get(ctx, nil); err != nil {
			return fmt.Errorf("activity before the fence refused: %w", err)
		}

		opCtx, cancelOp := workflow.WithCancel(ctx)
		var untrustedErr, compensationErr error
		compensated := false
		workflow.Go(opCtx, func(ctx workflow.Context) {
			release := TrackCompensation(ctx)
			defer release()
			_ = workflow.Await(ctx, func() bool { return false })
			cleanupCtx, _ := workflow.NewDisconnectedContext(ctx)
			untrustedErr = workflow.ExecuteActivity(cleanupCtx, fenceTestActivity).Get(cleanupCtx, nil)
			cleanupCtx = WithTrustedCleanup(cleanupCtx)
			compensationErr = workflow.ExecuteActivity(cleanupCtx, fenceTestActivity).Get(cleanupCtx, nil)
			compensated = true
		})

		startedChild := workflow.ExecuteChildWorkflow(ctx, fenceTestChild)
		if err := startedChild.GetChildWorkflowExecution().Get(ctx, nil); err != nil {
			return fmt.Errorf("child start before the fence refused: %w", err)
		}
		refusing = true
		detached, _ := workflow.NewDisconnectedContext(ctx)
		child := workflow.ExecuteChildWorkflow(detached, fenceTestChild)
		if !child.IsReady() || !child.GetChildWorkflowExecution().IsReady() {
			return errors.New("a refused child is not failed at once")
		}
		refused := []struct {
			command string
			err     error
		}{
			{"activity", workflow.ExecuteActivity(detached, fenceTestActivity).Get(detached, nil)},
			{"local activity", workflow.ExecuteLocalActivity(detached, fenceTestActivity).Get(detached, nil)},
			{"child", child.Get(detached, nil)},
			{"child start", child.GetChildWorkflowExecution().Get(detached, nil)},
			{"child signal", child.SignalChildWorkflow(detached, "wake", nil).Get(detached, nil)},
			{"started child signal", startedChild.SignalChildWorkflow(detached, "wake", nil).Get(detached, nil)},
			{"signal", workflow.SignalExternalWorkflow(detached, "other", "", "wake", nil).Get(detached, nil)},
			{"cancel", workflow.RequestCancelExternalWorkflow(detached, "other", "").Get(detached, nil)},
		}
		for _, r := range refused {
			if !errors.Is(r.err, errFenceTestRefused) {
				return fmt.Errorf("%s returned %v, want the refusal", r.command, r.err)
			}
		}
		if err := selectRefusedChild(detached, child); err != nil {
			return err
		}

		trusted := WithTrustedCleanup(detached)
		if err := workflow.ExecuteActivity(trusted, fenceTestActivity).Get(trusted, nil); err != nil {
			return fmt.Errorf("trusted cleanup: %w", err)
		}

		cancelOp()
		if err := workflow.Await(ctx, func() bool { return compensated }); err != nil {
			return err
		}
		if !errors.Is(untrustedErr, errFenceTestRefused) {
			return fmt.Errorf("a cancelled tracked operation's untrusted command returned %v, want the refusal", untrustedErr)
		}
		if compensationErr != nil {
			return fmt.Errorf("cancelled operation's trusted cleanup: %w", compensationErr)
		}

		// An operation that starts, already cancelled, after the fence
		// refuses starts nothing: tracking it lets its first command through
		// neither from its own context nor from one disconnected from it.
		lateCtx, cancelLate := workflow.WithCancel(ctx)
		cancelLate()
		releaseLate := TrackCompensation(lateCtx)
		defer releaseLate()
		if err := workflow.ExecuteActivity(lateCtx, fenceTestActivity).Get(lateCtx, nil); !errors.Is(err, errFenceTestRefused) {
			return fmt.Errorf("a pre-cancelled operation's first command returned %v, want the refusal", err)
		}
		lateDetached, _ := workflow.NewDisconnectedContext(lateCtx)
		if err := workflow.ExecuteActivity(lateDetached, fenceTestActivity).Get(lateDetached, nil); !errors.Is(err, errFenceTestRefused) {
			return fmt.Errorf("a pre-cancelled operation's disconnected command returned %v, want the refusal", err)
		}
		return nil
	}, workflow.RegisterOptions{Name: fenceTestWorkflow})
	env.ExecuteWorkflow(fenceTestWorkflow)
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	// The first activity, the trusted cleanup and the operation's cleanup.
	if runs != 3 {
		t.Fatalf("the activity ran %d times, want 3", runs)
	}
	want := map[string]int{"activity": 3, "child": 1}
	for _, command := range []string{"activity", "local activity", "child", "child signal", "signal", "cancel"} {
		if recorder.calls[command] != want[command] {
			t.Fatalf("%d %s commands reached the interceptor before the fence, want %d", recorder.calls[command], command, want[command])
		}
	}
}

// selectRefusedChild selects directly on a refused child's future, which is
// the SDK's own, as workflow.Selector requires: it is ready at once and
// fails with the refusal.
func selectRefusedChild(ctx workflow.Context, child workflow.ChildWorkflowFuture) error {
	var selectedErr error
	selected := false
	workflow.NewSelector(ctx).AddFuture(child, func(f workflow.Future) {
		selected = true
		selectedErr = f.Get(ctx, nil)
	}).Select(ctx)
	if !selected || !errors.Is(selectedErr, errFenceTestRefused) {
		return fmt.Errorf("selecting the refused child returned %v (selected %t), want the refusal", selectedErr, selected)
	}
	return nil
}

// TestCommandFenceWithoutInterceptor runs a workflow on a worker whose fence
// interceptor covers other workflow types only, as a custom worker without
// it does: the fence is not installed, and nothing is refused.
func TestCommandFenceWithoutInterceptor(t *testing.T) {
	runs := 0
	env := newFenceTestEnv([]interceptor.WorkerInterceptor{CommandFenceInterceptor("other-workflow")}, &runs)
	env.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
		if CommandFenceInstalled(ctx) {
			return errors.New("the fence is installed for a workflow type it does not cover")
		}
		ctx = WithCommandFence(fenceTestContext(ctx), func() error { return errFenceTestRefused })
		return workflow.ExecuteActivity(ctx, fenceTestActivity).Get(ctx, nil)
	}, workflow.RegisterOptions{Name: fenceTestWorkflow})
	env.ExecuteWorkflow(fenceTestWorkflow)
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if runs != 1 {
		t.Fatalf("the activity ran %d times, want 1", runs)
	}
}

// TestClosingRunCleanupOnceFenced runs a closing run that decided
// closingCleanupVersion as DefaultVersion, as one cancelled before this
// release did: its cleanup is remote until its fence refuses, as after a
// fenced retirement, and then local, as trusted cleanup, so that the fence
// does not refuse it.
func TestClosingRunCleanupOnceFenced(t *testing.T) {
	runs, localRuns := 0, 0
	env := newFenceTestEnv([]interceptor.WorkerInterceptor{CommandFenceInterceptor(fenceTestWorkflow)}, &runs)
	env.RegisterActivityWithOptions(func(context.Context, LocalActivityInput[struct{}]) (*struct{}, error) {
		localRuns++
		return &struct{}{}, nil
	}, activity.RegisterOptions{Name: "fence_test/local"})
	local := NewClosingCleanupActivity[struct{}, struct{}]("fence_test", "local")
	env.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
		refusing := false
		ctx = WithCommandFence(fenceTestContext(ctx), func() error {
			if refusing {
				return errFenceTestRefused
			}
			return nil
		})
		ctx = WithClosingRun(ctx, func() bool { return true })
		cleanup := func() error {
			if ClosingRunCleanup(ctx) {
				_, err := local(ctx, struct{}{}).Get(ctx)
				return err
			}
			return workflow.ExecuteActivity(ctx, fenceTestActivity).Get(ctx, nil)
		}
		if err := cleanup(); err != nil {
			return fmt.Errorf("cleanup before the fence refused: %w", err)
		}
		refusing = true
		if err := cleanup(); err != nil {
			return fmt.Errorf("cleanup once the fence refused: %w", err)
		}
		return nil
	}, workflow.RegisterOptions{Name: fenceTestWorkflow})
	env.OnGetVersion(closingCleanupVersion, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	env.ExecuteWorkflow(fenceTestWorkflow)
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if runs != 1 || localRuns != 1 {
		t.Fatalf("cleanup ran %d remote and %d local activities, want 1 of each", runs, localRuns)
	}
}
