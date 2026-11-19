// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// cancelRecorder stands in for the cancelAttachedChildWorkflows local
// activity, and for the cancel_workflows activity of runs that recorded
// version 1.
type cancelRecorder struct {
	mu sync.Mutex
	// calls holds the input of each call, in order.
	calls [][]workflowToCancel
	// remote counts the calls to the remote activity.
	remote int
	// running counts calls in progress, and maxRunning its peak.
	running, maxRunning int
	// timeouts holds how long each call had to finish, in order.
	timeouts []time.Duration
	// delay is how long a call takes on the workflow clock.
	delay time.Duration
}

func (r *cancelRecorder) register(env *testsuite.TestWorkflowEnvironment) {
	record := func(workflows []workflowToCancel, remote bool) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.calls = append(r.calls, workflows)
		if remote {
			r.remote++
		}
	}
	started := func(timeout time.Duration) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.running++
		r.timeouts = append(r.timeouts, timeout)
		r.maxRunning = max(r.maxRunning, r.running)
	}
	completed := func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.running--
	}

	cancelWorkflows := func(_ context.Context, args cancelWorkflowsArgs) (*cancelWorkflowsResult, error) {
		record(args.Workflows, true)
		return &cancelWorkflowsResult{}, nil
	}
	env.RegisterActivityWithOptions(cancelWorkflows, activity.RegisterOptions{Name: "core/cancel_workflows"})
	env.OnActivity(cancelAttachedChildWorkflows, mock.Anything, mock.Anything).After(r.delay).Return(func(_ context.Context, workflows []workflowToCancel) error {
		record(workflows, false)
		return nil
	})
	env.SetOnLocalActivityStartedListener(func(info *activity.Info, _ context.Context, _ []any) {
		started(info.Deadline.Sub(info.ScheduledTime))
	})
	env.SetOnLocalActivityCompletedListener(func(*activity.Info, converter.EncodedValue, error) {
		completed()
	})

	env.OnActivity("core/cancel_workflows", mock.Anything, mock.Anything).After(r.delay).Return(cancelWorkflows)
	env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
		if info.ActivityType.Name == "core/cancel_workflows" {
			started(info.ScheduleToCloseTimeout)
		}
	})
	env.SetOnActivityCompletedListener(func(info *activity.Info, _ converter.EncodedValue, _ error) {
		if info.ActivityType.Name == "core/cancel_workflows" {
			completed()
		}
	})
}

func (r *cancelRecorder) workflowIDs() []string {
	var ids []string
	for _, call := range r.calls {
		for _, w := range call {
			ids = append(ids, w.WorkflowID)
		}
	}
	return ids
}

func newTestMaestro(t *testing.T) *Maestro {
	t.Helper()
	return NewWorkflowMinimal(mockstore.NewMockStore(mockstore.MockStoreData{}), scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules()), worker.NewMockWorker(), workflowexec.NewTenantExecutor(workflowexec.ModeSingle))
}

// fakeChild is a child whose start and close the test controls.
type fakeChild struct {
	workflow.Future
	execution workflow.Future
}

func (f *fakeChild) GetChildWorkflowExecution() workflow.Future { return f.execution }

func (f *fakeChild) SignalChildWorkflow(workflow.Context, string, any) workflow.Future {
	panic("not used")
}

// startFakeChild records a fake attached child. Its start is resolved with
// the workflow ID when id is not empty, and it closes when close is called.
func startFakeChild(ctx workflow.Context, m *Maestro, id string) (closeChild func()) {
	result, resultSettable := workflow.NewFuture(ctx)
	execution, executionSettable := workflow.NewFuture(ctx)
	if id != "" {
		executionSettable.Set(workflow.Execution{ID: id, RunID: id + "-run"}, nil)
	}
	m.trackAttachedChild(ctx, &fakeChild{Future: result, execution: execution})
	return func() { resultSettable.Set(nil, nil) }
}

// newLaunchTest returns a Maestro and test environment in which
// ExecuteChildWorkflow starts children that run until cancelled.
func newLaunchTest(t *testing.T) (*Maestro, *testsuite.TestWorkflowEnvironment, *cancelRecorder) {
	t.Helper()
	scripts := mockstore.NewMockStore(mockstore.MockStoreData{})
	script, err := scripts.AddNewScript(context.Background(), "child.star", "def child():\n    pass\nregister_workflow(child)\n", "test-user")
	if err != nil {
		t.Fatal(err)
	}
	m := NewWorkflowMinimal(scripts, scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(
		scriptrt.WithBuiltin(scriptrt.ModuleFunc("workflow registration", func(session *scriptrt.Session, _ *slog.Logger) scriptrt.StarDict {
			return scriptrt.StarDict{
				"register_workflow": scriptrt.MakeStarFn(
					"Register a workflow.",
					[]scriptrt.Param{{Name: "workflow_function", Doc: "The workflow function."}},
					[]scriptrt.Return{},
					func(_ *starlark.Thread, fn *starlark.Function) error {
						_, err := session.RegisterWorkflow(fn, nil, nil, nil, nil, 0, nil)
						return err
					},
				),
			}
		})),
	)), worker.NewMockWorker(), workflowexec.NewTenantExecutor(workflowexec.ModeSingle))

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(func(context.Context, getLatestScriptArgs) (*getLatestScriptResult, error) {
		return &getLatestScriptResult{Script: script}, nil
	}, activity.RegisterOptions{Name: "core/get_latest_script"})
	env.RegisterActivityWithOptions((&activities{store: scripts}).resolveDependencyScripts, activity.RegisterOptions{Name: "core/resolve_dependency_scripts"})
	env.RegisterActivityWithOptions(func(context.Context, validateWorkflowArgs) (*validateWorkflowResult, error) {
		return &validateWorkflowResult{}, nil
	}, activity.RegisterOptions{Name: "core/validate_workflow_execution"})
	recorder := &cancelRecorder{}
	recorder.register(env)
	env.RegisterWorkflowWithOptions(func(ctx workflow.Context, _ *ScriptWorkflowArgs) error {
		return workflow.Await(ctx, func() bool { return false })
	}, workflow.RegisterOptions{Name: ScriptWorkflowName})
	return m, env, recorder
}

var attachedChildRequest = WorkflowExecutionRequest{
	ScriptName:   "child.star",
	WorkflowName: "child",
	WorkflowID:   "child-id",
	Options:      []ExecuteWorkflowOption{WithAttached()},
}

// TestExecuteChildWorkflowReturnsWhenCancelledBeforeStart cancels a workflow
// while its main coroutine waits for an attached child that takes an hour to
// start. The launch returns at once, so that the cleanup can run within its
// bound. A run that started before this checked no version and waits.
func TestExecuteChildWorkflowReturnsWhenCancelledBeforeStart(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version workflow.Version
		// wantReturn is when the launch returns, and wantErr whether it fails.
		wantReturn time.Duration
		wantErr    bool
		// wantClose is when the workflow closes.
		wantClose time.Duration
	}{
		{name: "current", version: 1, wantReturn: time.Minute, wantErr: true, wantClose: time.Minute + cancelAttachedChildrenTimeout},
		{name: "before interrupting", version: workflow.DefaultVersion, wantReturn: time.Hour, wantClose: time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, env, _ := newLaunchTest(t)
			env.OnWorkflow(ScriptWorkflowName, mock.Anything, mock.Anything).After(time.Hour).Return(nil)
			env.OnGetVersion(interruptAttachedStartVersion, workflow.DefaultVersion, 1).Return(tc.version)
			env.RegisterDelayedCallback(env.CancelWorkflow, time.Minute)
			var returned, closed time.Duration
			var launchErr error
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				start := workflow.Now(ctx)
				attachedCtx := WithAttachedChildren(ctx)
				_, launchErr = m.ExecuteChildWorkflow(attachedCtx, attachedChildRequest)
				returned = workflow.Now(ctx).Sub(start)
				CancelAttachedChildren(attachedCtx)
				closed = workflow.Now(ctx).Sub(start)
				return nil
			})
			if returned != tc.wantReturn || (launchErr != nil) != tc.wantErr {
				t.Fatalf("launch returned after %v with error %v, want after %v with error %v", returned, launchErr, tc.wantReturn, tc.wantErr)
			}
			if closed != tc.wantClose {
				t.Fatalf("workflow closed after %v, want %v", closed, tc.wantClose)
			}
		})
	}
}

// TestCancelAttachedChildrenFindsChildStillWaitingToStart cancels a parent
// whose coroutine is still in ExecuteChildWorkflow, waiting for its child to
// start, when the cleanup runs.
func TestCancelAttachedChildrenFindsChildStillWaitingToStart(t *testing.T) {
	m, env, recorder := newLaunchTest(t)
	childStarted := false
	env.SetOnChildWorkflowStartedListener(func(*workflow.Info, workflow.Context, converter.EncodedValues) {
		childStarted = true
	})

	var launched *ChildWorkflowResult
	var launchErr error
	launchReturnedFirst := false
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx, cancel := workflow.WithCancel(WithAttachedChildren(ctx))
		workflow.Go(ctx, func(ctx workflow.Context) {
			launched, launchErr = m.ExecuteChildWorkflow(ctx, WorkflowExecutionRequest{
				ScriptName:   "child.star",
				WorkflowName: "child",
				WorkflowID:   "child-id",
				Options:      []ExecuteWorkflowOption{WithAttached()},
			})
		})
		// This coroutine resumes before the launching one, so it sees the
		// child start while ExecuteChildWorkflow still waits for it.
		if err := workflow.Await(ctx, func() bool { return childStarted }); err != nil {
			return err
		}
		launchReturnedFirst = launched != nil || launchErr != nil
		cancel()
		CancelAttachedChildren(ctx)
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if launchReturnedFirst {
		t.Fatal("ExecuteChildWorkflow returned before the parent was cancelled")
	}
	if launchErr != nil {
		t.Fatal(launchErr)
	}
	want := [][]workflowToCancel{{{WorkflowID: launched.WorkflowID, FirstExecutionRunID: launched.RunID}}}
	if !slices.EqualFunc(recorder.calls, want, slices.Equal) {
		t.Fatalf("cancel_workflows calls = %v, want %v", recorder.calls, want)
	}
}

// TestCancelAttachedChildrenCancelsStartedBeforeWaiting cancels a started
// child although another child never starts within the cleanup's bound.
func TestCancelAttachedChildrenCancelsStartedBeforeWaiting(t *testing.T) {
	m := newTestMaestro(t)
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	var recorder cancelRecorder
	recorder.register(env)
	var took time.Duration
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx, cancel := workflow.WithCancel(WithAttachedChildren(ctx))
		startFakeChild(ctx, m, "")
		startFakeChild(ctx, m, "started")
		cancel()
		start := workflow.Now(ctx)
		CancelAttachedChildren(ctx)
		took = workflow.Now(ctx).Sub(start)
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if got, want := recorder.workflowIDs(), []string{"started"}; !slices.Equal(got, want) {
		t.Fatalf("cancelled %v, want %v", got, want)
	}
	if took != cancelAttachedChildrenTimeout {
		t.Fatalf("cleanup took %v, want %v waiting for the unstarted child", took, cancelAttachedChildrenTimeout)
	}
}

// TestCancelAttachedChildrenBatches sends batches one at a time, within one
// overall bound, with the local activity, or with the remote one in a run that
// recorded version 1.
func TestCancelAttachedChildrenBatches(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version workflow.Version
		// delay is how long each call takes.
		delay     time.Duration
		wantCalls int
		// wantTimeouts is how long each call had to finish: what is left of
		// the cleanup's bound.
		wantTimeouts []time.Duration
	}{
		{name: "all", version: cancelAttachedChildrenLocalVersion, wantCalls: 3, wantTimeouts: []time.Duration{time.Minute, time.Minute, time.Minute}},
		{name: "out of time", version: cancelAttachedChildrenLocalVersion, delay: 40 * time.Second, wantCalls: 2, wantTimeouts: []time.Duration{time.Minute, 20 * time.Second}},
		{name: "remote all", version: cancelAttachedChildrenRemoteVersion, wantCalls: 3, wantTimeouts: []time.Duration{time.Minute, time.Minute, time.Minute}},
		{name: "remote out of time", version: cancelAttachedChildrenRemoteVersion, delay: 40 * time.Second, wantCalls: 2, wantTimeouts: []time.Duration{time.Minute, 20 * time.Second}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMaestro(t)
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			recorder := cancelRecorder{delay: tc.delay}
			recorder.register(env)
			env.OnGetVersion(cancelAttachedChildrenVersion, workflow.DefaultVersion, cancelAttachedChildrenLocalVersion).Return(tc.version)
			const children = 2*cancelWorkflowsBatchSize + 1
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				ctx, cancel := workflow.WithCancel(WithAttachedChildren(ctx))
				for i := range children {
					startFakeChild(ctx, m, fmt.Sprintf("child-%d", i))
				}
				cancel()
				CancelAttachedChildren(ctx)
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if len(recorder.calls) != tc.wantCalls {
				t.Fatalf("calls = %d, want %d", len(recorder.calls), tc.wantCalls)
			}
			wantRemote := 0
			if tc.version == cancelAttachedChildrenRemoteVersion {
				wantRemote = tc.wantCalls
			}
			if recorder.remote != wantRemote {
				t.Fatalf("%d of %d calls used the remote activity, want %d", recorder.remote, len(recorder.calls), wantRemote)
			}
			for i, call := range recorder.calls {
				if len(call) > cancelWorkflowsBatchSize {
					t.Fatalf("call %d cancels %d workflows, want at most %d", i, len(call), cancelWorkflowsBatchSize)
				}
			}
			if recorder.maxRunning != 1 {
				t.Fatalf("%d calls ran at once, want 1", recorder.maxRunning)
			}
			if !slices.Equal(recorder.timeouts, tc.wantTimeouts) {
				t.Fatalf("call timeouts = %v, want %v", recorder.timeouts, tc.wantTimeouts)
			}
		})
	}
}

// TestCancelAttachedChildrenOnlyAfterCancel leaves the history unchanged when
// the children's context is not cancelled.
func TestCancelAttachedChildrenOnlyAfterCancel(t *testing.T) {
	m := newTestMaestro(t)
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	var recorder cancelRecorder
	recorder.register(env)
	versionChecked := false
	env.OnGetVersion(cancelAttachedChildrenVersion, workflow.DefaultVersion, cancelAttachedChildrenLocalVersion).Run(func(mock.Arguments) {
		versionChecked = true
	}).Return(cancelAttachedChildrenLocalVersion)
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = WithAttachedChildren(ctx)
		startFakeChild(ctx, m, "child")
		CancelAttachedChildren(ctx)
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if versionChecked || len(recorder.calls) != 0 {
		t.Fatalf("cleanup checked version %v and made %d calls, want neither", versionChecked, len(recorder.calls))
	}
}

// TestAttachedChildrenDropsClosedChildren keeps no closed child.
func TestAttachedChildrenDropsClosedChildren(t *testing.T) {
	m := newTestMaestro(t)
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = WithAttachedChildren(ctx)
		list := ctx.Value(attachedChildrenKey).(*attachedChildren)
		closeFirst := startFakeChild(ctx, m, "first")
		closeSecond := startFakeChild(ctx, m, "second")
		closeFirst()
		if err := workflow.Await(ctx, func() bool { return len(list.open) == 1 }); err != nil {
			return err
		}
		if got := list.open[0].future.GetChildWorkflowExecution(); !got.IsReady() {
			return fmt.Errorf("open child has not started")
		}
		closeSecond()
		if err := workflow.Await(ctx, func() bool { return len(list.open) == 0 && !list.pruning }); err != nil {
			return err
		}
		// A later child starts the pruning again.
		closeThird := startFakeChild(ctx, m, "third")
		closeThird()
		return workflow.Await(ctx, func() bool { return len(list.open) == 0 && !list.pruning })
	})
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
}

// cancelClient fails or reports not found for some cancellation requests.
type cancelClient struct {
	client.Client
	requests []client.CancelWorkflowOptions
	// notFound and failed name the workflows the server reports not found,
	// and those whose request fails.
	notFound, failed map[string]bool
}

func (c *cancelClient) CancelWorkflowWithOptions(_ context.Context, options client.CancelWorkflowOptions) error {
	c.requests = append(c.requests, options)
	switch {
	case c.notFound[options.WorkflowID]:
		return serviceerror.NewNotFound("workflow not found: " + options.WorkflowID)
	case c.failed[options.WorkflowID]:
		return errors.New("unavailable: " + options.WorkflowID)
	}
	return nil
}

// TestRequestWorkflowCancellationsBoundsError names each workflow's first run
// in its request, ignores a chain with no current execution, and returns an
// error that counts the failures but names none of the workflows, however
// long their IDs, so that the failure a local activity marker records stays
// small.
func TestRequestWorkflowCancellationsBoundsError(t *testing.T) {
	var workflows []workflowToCancel
	fake := &cancelClient{notFound: map[string]bool{}, failed: map[string]bool{}}
	for i := range 3 * cancelWorkflowsBatchSize {
		w := workflowToCancel{WorkflowID: fmt.Sprintf("%04d-%s", i, strings.Repeat("x", 995)), FirstExecutionRunID: fmt.Sprintf("run-%d", i)}
		workflows = append(workflows, w)
		switch i % 3 {
		case 0:
			fake.failed[w.WorkflowID] = true
		case 1:
			fake.notFound[w.WorkflowID] = true
		}
	}
	err := requestWorkflowCancellations(context.Background(), fake, log.NewStructuredLogger(slogt.New(t)), workflows)
	want := fmt.Sprintf("failed to request cancellation of %d of %d workflows; the worker log names them", cancelWorkflowsBatchSize, len(workflows))
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
	wantRequests := make([]client.CancelWorkflowOptions, len(workflows))
	for i, w := range workflows {
		wantRequests[i] = client.CancelWorkflowOptions{WorkflowID: w.WorkflowID, FirstExecutionRunID: w.FirstExecutionRunID}
	}
	if !slices.Equal(fake.requests, wantRequests) {
		t.Fatalf("requests = %d, want one naming each workflow's first run, in order", len(fake.requests))
	}
	if err := requestWorkflowCancellations(context.Background(), &cancelClient{}, log.NewStructuredLogger(slogt.New(t)), workflows[1:2]); err != nil {
		t.Fatalf("all requests succeeded or found nothing, but error = %v", err)
	}
}
