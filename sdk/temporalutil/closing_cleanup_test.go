// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalutil

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

type closingCleanupArgs struct{ RunID string }

type closingCleanupResult struct{ Removed int }

const closingCleanupName = "closing_test/remove_on_close"

// registerClosingCleanup registers a closing cleanup on a recording worker
// and returns its executor, the function the worker got, and the inputs the
// cleanup received.
func registerClosingCleanup(t *testing.T) (ClosingCleanupActivityFunc[closingCleanupArgs, closingCleanupResult], any, *[]closingCleanupArgs) {
	t.Helper()
	var received []closingCleanupArgs
	w := workertest.NewRecordingWorker()
	execute := RegisterClosingCleanupActivity(w, "closing_test", "remove_on_close", func(_ context.Context, args closingCleanupArgs) (*closingCleanupResult, error) {
		received = append(received, args)
		return &closingCleanupResult{Removed: 2}, nil
	})
	registered, ok := w.Activities[closingCleanupName]
	if !ok {
		t.Fatalf("worker registered %v, want %q", w.Activities, closingCleanupName)
	}
	return execute, registered, &received
}

// runClosingCleanup runs the cleanup in a workflow and checks that it ran as
// a local activity, scheduled no remote activity, and returned its result.
func runClosingCleanup(t *testing.T, env *testsuite.TestWorkflowEnvironment, execute ClosingCleanupActivityFunc[closingCleanupArgs, closingCleanupResult], received *[]closingCleanupArgs) {
	t.Helper()
	locals, remotes := 0, 0
	env.SetOnLocalActivityStartedListener(func(info *activity.Info, _ context.Context, _ []any) {
		if info.ActivityType.Name != closingCleanupName {
			t.Errorf("local activity %q, want %q", info.ActivityType.Name, closingCleanupName)
		}
		locals++
	})
	env.SetOnActivityStartedListener(func(*activity.Info, context.Context, converter.EncodedValues) { remotes++ })
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		result, err := execute(ctx, closingCleanupArgs{RunID: "run"}).Get(ctx)
		if err != nil {
			return err
		}
		if result.Removed != 2 {
			return errors.New("the cleanup's result was lost")
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if locals != 1 || remotes != 0 {
		t.Fatalf("local activities = %d, remote activities = %d; want 1 and 0", locals, remotes)
	}
	if want := []closingCleanupArgs{{RunID: "run"}}; !reflect.DeepEqual(*received, want) {
		t.Fatalf("cleanup received %v, want %v", *received, want)
	}
}

// TestRegisterClosingCleanupActivityRunsWorkerRegistration runs the cleanup through
// the function registered under its name, as a worker that loads the module
// itself does.
func TestRegisterClosingCleanupActivityRunsWorkerRegistration(t *testing.T) {
	execute, registered, received := registerClosingCleanup(t)
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(registered, activity.RegisterOptions{Name: closingCleanupName})
	runClosingCleanup(t, env, execute, received)
}

// TestRegisterClosingCleanupActivityRunsThroughDynamicActivity runs the cleanup
// through a worker's dynamic activity, which, as the per-tenant module
// loader's does, resolves the registered function by the activity's name and
// decodes its input from converter.EncodedValues.
func TestRegisterClosingCleanupActivityRunsThroughDynamicActivity(t *testing.T) {
	execute, registered, received := registerClosingCleanup(t)
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterDynamicActivity(func(ctx context.Context, input converter.EncodedValues) (any, error) {
		if name := activity.GetInfo(ctx).ActivityType.Name; name != closingCleanupName {
			return nil, errors.New("dynamic activity dispatched " + name)
		}
		fn := reflect.ValueOf(registered)
		arg := reflect.New(fn.Type().In(1))
		if err := input.Get(arg.Interface()); err != nil {
			return nil, err
		}
		out := fn.Call([]reflect.Value{reflect.ValueOf(ctx), arg.Elem()})
		if err, _ := out[1].Interface().(error); err != nil {
			return nil, err
		}
		return out[0].Interface(), nil
	}, activity.DynamicRegisterOptions{})
	runClosingCleanup(t, env, execute, received)
}

// TestLocalActivityInputDecodesOnlyIntoItself refuses to decode into anything
// but one pointer to its own type.
func TestLocalActivityInputDecodesOnlyIntoItself(t *testing.T) {
	in := LocalActivityInput[closingCleanupArgs]{Value: closingCleanupArgs{RunID: "run"}}
	var out LocalActivityInput[closingCleanupArgs]
	if err := in.Get(&out); err != nil || out != in {
		t.Fatalf("Get = %v, %v; want %v", err, out, in)
	}
	var wrong closingCleanupArgs
	if in.Get(&wrong) == nil {
		t.Fatal("Get decoded into another type")
	}
	if in.Get(&out, &out) == nil {
		t.Fatal("Get decoded into two values")
	}
}

// TestClosingRunCleanup is false until the run is closing, including in a
// disconnected context.
func TestClosingRunCleanup(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		if ClosingRunCleanup(ctx) {
			return errors.New("a run without WithClosingRun is closing")
		}
		closing := false
		ctx = WithClosingRun(ctx, func() bool { return closing })
		disconnected, _ := workflow.NewDisconnectedContext(ctx)
		if ClosingRunCleanup(disconnected) {
			return errors.New("the run is closing before it closes")
		}
		closing = true
		if !ClosingRunCleanup(disconnected) {
			return errors.New("a disconnected context of a closing run is not closing")
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
}
