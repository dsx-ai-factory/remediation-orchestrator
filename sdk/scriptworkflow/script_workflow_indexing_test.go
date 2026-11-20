// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	signalstoremodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// Inputs of core's validation and cancellation activities, which the test
// stubs and which decode by field name.
type (
	coreValidateArgs        struct{ WorkflowID string }
	coreCancelWorkflowsArgs struct {
		Workflows []struct{ WorkflowID, FirstExecutionRunID string }
	}
)

// TestRestartWaitsForCleanupOfCancellationDuringFinalizer restarts a
// skip-indexing script workflow whose script holds a tracked native
// operation, then cancels that operation while the skip-indexing finalizer is
// blocked, either by cancelling the run or, as patterns.wait does, by
// cancelling only the operation's own context. The operation then starts a
// delayed cleanup. The run waits for that cleanup before it continues as new,
// but only within what remains of the budget that started when it retired.
// A run that closed this way before restartCancelCleanupVersion continues as
// new once the finalizer returns. A run cancelled only during that wait still
// requests cancellation of its attached child before it continues as new.
func TestRestartWaitsForCleanupOfCancellationDuringFinalizer(t *testing.T) {
	const (
		restartAt      = time.Minute
		cancelAt       = 2 * time.Minute
		finalizerDelay = 2 * time.Minute
		lateCancelAt   = 4 * time.Minute
	)
	finalizerDone := restartAt + finalizerDelay
	for _, tc := range []struct {
		name    string
		version workflow.Version
		cleanup time.Duration
		// rootCancel cancels the run; otherwise the operation cancels only
		// its own context.
		rootCancel bool
		// lateRootCancel holds an attached child and cancels the run at
		// lateCancelAt, during the wait for the operation's cleanup.
		lateRootCancel bool
		// wantClose is when the run continues as new, and wantCleaned
		// whether the operation finished its cleanup by then.
		wantClose   time.Duration
		wantCleaned bool
		// wantChildCancels lists the children whose cancellation it requested.
		wantChildCancels []string
	}{
		{name: "cleanup within the budget", version: 1, cleanup: 4 * time.Minute, rootCancel: true, wantClose: cancelAt + 4*time.Minute, wantCleaned: true},
		// A budget started anew after the finalizer would end at
		// finalizerDone + restartCompensationTimeout.
		{name: "cleanup past the budget", version: 1, cleanup: 15 * time.Minute, rootCancel: true, wantClose: restartAt + restartCompensationTimeout},
		{name: "closed before waiting for late cleanup", version: workflow.DefaultVersion, cleanup: 4 * time.Minute, rootCancel: true, wantClose: finalizerDone},
		{name: "script cancellation within the budget", version: 1, cleanup: 4 * time.Minute, wantClose: cancelAt + 4*time.Minute, wantCleaned: true},
		{name: "script cancellation past the budget", version: 1, cleanup: 15 * time.Minute, wantClose: restartAt + restartCompensationTimeout},
		{name: "script cancellation closed before waiting", version: workflow.DefaultVersion, cleanup: 4 * time.Minute, wantClose: finalizerDone},
		{name: "run cancelled during the wait", version: 1, cleanup: 4 * time.Minute, lateRootCancel: true, wantClose: cancelAt + 4*time.Minute, wantCleaned: true, wantChildCancels: []string{"child-id"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var started, cleaned bool
			var f *closeFixture
			hold := scriptrt.MakeStarFn("Hold until cancelled, then clean up.", []scriptrt.Param{}, []scriptrt.Return{}, func(ctx workflow.Context) error {
				if tc.lateRootCancel {
					if err := f.launchChild(ctx, "child-id"); err != nil {
						return err
					}
				}
				opCtx, cancelOp := workflow.WithCancel(ctx)
				defer cancelOp()
				if !tc.rootCancel {
					// Like patterns.wait, cancel only this operation.
					workflow.Go(ctx, func(ctx workflow.Context) {
						if workflow.Sleep(ctx, cancelAt) == nil {
							cancelOp()
						}
					})
				}
				release := temporalutil.TrackCompensation(opCtx)
				defer release()
				started = true
				if err := workflow.Await(opCtx, func() bool { return false }); opCtx.Err() == nil {
					return err
				}
				cleanupCtx, _ := workflow.NewDisconnectedContext(opCtx)
				cleanupCtx = temporalutil.WithTrustedCleanup(cleanupCtx)
				if err := workflow.Sleep(cleanupCtx, tc.cleanup); err != nil {
					return err
				}
				cleaned = true
				return opCtx.Err()
			})
			f = newCloseFixture(t, workertest.NewRecordingWorker(), "lifecycle.hold()",
				scriptrt.WithModule("lifecycle", scriptrt.ModuleFunc("lifecycle test operations", func(*scriptrt.Session, *slog.Logger) scriptrt.StarDict {
					return scriptrt.StarDict{"hold": hold}
				})))
			env := f.env
			// The skip-indexing finalizer is blocked while the cancellation
			// arrives.
			finalized := 0
			env.OnActivity("scriptserver/"+selfCompleteSkipIndexingActivityName, mock.Anything, mock.Anything).
				After(finalizerDelay).
				Run(func(mock.Arguments) { finalized++ }).
				Return(&selfCompleteSkipIndexingWorkflowRunResult{Success: true}, nil)
			env.OnGetVersion(restartCancelCleanupVersion, workflow.DefaultVersion, 1).Return(tc.version)
			// The remote child cleanup records each request in childCancels.
			env.OnGetVersion("cancel-attached-children-before-close", workflow.DefaultVersion, 2).Return(workflow.Version(1))

			env.RegisterDelayedCallback(func() {
				if !started {
					t.Error("the script's operation had not started before the restart")
				}
				env.SignalWorkflow(ScriptWorkflowControlSignalName, restartCommand)
			}, restartAt)
			if tc.rootCancel {
				env.RegisterDelayedCallback(env.CancelWorkflow, cancelAt)
			}
			if tc.lateRootCancel {
				env.RegisterDelayedCallback(env.CancelWorkflow, lateCancelAt)
			}
			start := env.Now()
			env.ExecuteWorkflow(core.ScriptWorkflowName, &core.ScriptWorkflowArgs{
				ScriptID:     f.scriptID,
				FunctionName: "main",
				FunctionArgs: &scriptrt.Args{},
				SkipIndexing: true,
			})

			var continued *workflow.ContinueAsNewError
			if err := env.GetWorkflowError(); !errors.As(err, &continued) {
				t.Fatalf("workflow error = %v, want continue-as-new", err)
			}
			if finalized != 1 {
				t.Fatalf("finalizer ran %d times, want 1", finalized)
			}
			if closed := env.Now().Sub(start); closed != tc.wantClose || cleaned != tc.wantCleaned {
				t.Fatalf("run continued as new after %v with cleanup finished %v, want after %v with cleanup finished %v",
					closed, cleaned, tc.wantClose, tc.wantCleaned)
			}
			if !slices.Equal(f.childCancels, tc.wantChildCancels) {
				t.Fatalf("requested cancellation of children %v, want %v", f.childCancels, tc.wantChildCancels)
			}
		})
	}
}

// closeFixture runs the production script workflow, with the production
// handlers for its script lookups, finalizer and child launches, on a test
// environment.
type closeFixture struct {
	env     *testsuite.TestWorkflowEnvironment
	maestro *core.Maestro
	// scriptID identifies restart.star, whose main runs the fixture's body.
	scriptID uuid.UUID
	// childCancels lists the children whose cancellation the run requested.
	childCancels []string
}

// newCloseFixture adds modules to the runtime, which registers its
// activities on recorded, and serves restart.star, whose main runs mainBody,
// and child.star, whose child workflow ignores cancellation, so it is still
// open when its parent cleans up.
func newCloseFixture(t *testing.T, recorded *workertest.RecordingWorker, mainBody string, modules ...scriptrt.ModuleOptions) *closeFixture {
	t.Helper()
	modules = append(modules, scriptrt.WithBuiltin(scriptrt.ModuleFunc("workflow registration", func(session *scriptrt.Session, _ *slog.Logger) scriptrt.StarDict {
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
	})))
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(modules...))
	scripts := mockstore.NewMockStore(mockstore.MockStoreData{})
	script, err := scripts.AddNewScript(context.Background(), "restart.star", "def main():\n    "+mainBody+"\nregister_workflow(main)\n", "test-user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = scripts.AddNewScript(context.Background(), "child.star", "def child():\n    pass\nregister_workflow(child)\n", "test-user"); err != nil {
		t.Fatal(err)
	}
	f := &closeFixture{
		env:      (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment(),
		maestro:  core.New(scripts, rt, recorded, nil, workflowexec.NewTenantExecutor(workflowexec.ModeSingle)),
		scriptID: script.ID,
	}
	wr, err := NewWorkflowRunner(rt, scripts, "", recorded, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	env := f.env
	for _, name := range []string{
		"scriptserver/" + getScriptName,
		"scriptserver/get_workflow_logs_url",
		"scriptserver/" + selfCompleteSkipIndexingActivityName,
		"core/get_latest_script",
		"core/resolve_dependency_scripts",
	} {
		env.RegisterActivityWithOptions(recorded.Activities[name], activity.RegisterOptions{Name: name})
	}
	definition := wr.GetScriptWorkflowDefinition()
	// The child shares the script workflow's type.
	env.RegisterWorkflowWithOptions(func(ctx workflow.Context, args *core.ScriptWorkflowArgs) error {
		if args.FunctionName != "child" {
			return definition(ctx, args)
		}
		held, _ := workflow.NewDisconnectedContext(ctx)
		return workflow.Await(held, func() bool { return false })
	}, workflow.RegisterOptions{Name: core.ScriptWorkflowName})
	// Core's activities that validate the child and request its
	// cancellation, matched by name and field names.
	env.RegisterActivityWithOptions(func(context.Context, coreValidateArgs) (*struct{}, error) {
		return &struct{}{}, nil
	}, activity.RegisterOptions{Name: "core/validate_workflow_execution"})
	env.RegisterActivityWithOptions(func(_ context.Context, args coreCancelWorkflowsArgs) (*struct{}, error) {
		for _, w := range args.Workflows {
			f.childCancels = append(f.childCancels, w.WorkflowID)
		}
		return &struct{}{}, nil
	}, activity.RegisterOptions{Name: "core/cancel_workflows"})
	// Steps outside the close lifecycle that need further activities.
	for _, changeID := range []string{"self-insert", "script-load-dependency-scripts"} {
		env.OnGetVersion(changeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	}
	env.OnGetVersion("ambient-feature-flags", workflow.DefaultVersion, 3).Return(workflow.DefaultVersion)
	return f
}

// launchChild launches the attached child of child.star with id. It stays
// open until its parent closes, which terminates it, so no child outlives
// the test.
func (f *closeFixture) launchChild(ctx workflow.Context, id string) error {
	_, err := f.maestro.ExecuteChildWorkflow(ctx, core.WorkflowExecutionRequest{
		ScriptName:   "child.star",
		WorkflowName: "child",
		WorkflowID:   id,
		Options:      []core.ExecuteWorkflowOption{core.WithAttached(), core.WithParentClosePolicy(enums.PARENT_CLOSE_POLICY_TERMINATE)},
	})
	return err
}

// restartCommand is the control signal of a plain restart.
var restartCommand = MakeScriptWorkflowControlCommand(ScriptWorkflowControlCommandRestartWithLatest, url.Values{"reason": {"test"}})

// waiterStore is a signalstore client that holds one run's waiters and, like
// the PostgreSQL store, deletes idempotently.
type waiterStore struct {
	signalstore.Client
	mu      sync.Mutex
	waiters []signalstore.Signal
	// created lists every waiter added, requests every removal request and
	// deleted every deletion, by waiter ID.
	created, requests, deleted []string
	// late, when set, is how many waiters the next scan adds right after it
	// reads, as creations that commit during a removal do.
	late int
}

func (s *waiterStore) add(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addLocked(n)
}

func (s *waiterStore) addLocked(n int) {
	for range n {
		id := uuid.New()
		s.waiters = append(s.waiters, signalstore.Signal{ID: id})
		s.created = append(s.created, id.String())
	}
}

func (s *waiterStore) Get(context.Context, ...signalstore.GetOption) ([]signalstore.Signal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	scanned := slices.Clone(s.waiters)
	s.addLocked(s.late)
	s.late = 0
	return scanned, nil
}

func (s *waiterStore) Remove(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, name)
	if i := slices.IndexFunc(s.waiters, func(w signalstore.Signal) bool { return w.ID.String() == name }); i >= 0 {
		s.waiters = slices.Delete(s.waiters, i, i+1)
		s.deleted = append(s.deleted, name)
	}
	return nil
}

// heldActivities is a worker interceptor that holds the activities named in
// hold: each returns a future, scheduling nothing, that fails only when its
// context is cancelled, as a stalled remote activity does. It counts the
// activities it holds and records whether each activity it schedules waits
// for its cancellation to be acknowledged. It delays each local activity
// named in delay with a workflow timer in the activity's own context before
// it schedules it, so a run that closes during the delay leaves no worker
// goroutine behind. It must come before the command fence.
type heldActivities struct {
	interceptor.WorkerInterceptorBase
	hold map[string]bool
	// held counts, per activity type, the activities held.
	held map[string]int
	// delay is, per local activity type, how long each waits to start.
	delay map[string]time.Duration
	// waitForCancellation lists, per activity type, the WaitForCancellation
	// option of each activity scheduled.
	waitForCancellation map[string][]bool
}

func (h *heldActivities) InterceptWorkflow(_ workflow.Context, next interceptor.WorkflowInboundInterceptor) interceptor.WorkflowInboundInterceptor {
	return &heldInbound{WorkflowInboundInterceptorBase: interceptor.WorkflowInboundInterceptorBase{Next: next}, held: h}
}

type heldInbound struct {
	interceptor.WorkflowInboundInterceptorBase
	held *heldActivities
}

func (i *heldInbound) Init(outbound interceptor.WorkflowOutboundInterceptor) error {
	return i.Next.Init(&heldOutbound{WorkflowOutboundInterceptorBase: interceptor.WorkflowOutboundInterceptorBase{Next: outbound}, held: i.held})
}

type heldOutbound struct {
	interceptor.WorkflowOutboundInterceptorBase
	held *heldActivities
}

func (o *heldOutbound) ExecuteActivity(ctx workflow.Context, activityType string, args ...any) workflow.Future {
	if !o.held.hold[activityType] {
		o.held.waitForCancellation[activityType] = append(o.held.waitForCancellation[activityType], workflow.GetActivityOptions(ctx).WaitForCancellation)
		return o.Next.ExecuteActivity(ctx, activityType, args...)
	}
	o.held.held[activityType]++
	future, settable := workflow.NewFuture(ctx)
	workflow.Go(ctx, func(ctx workflow.Context) {
		settable.SetError(workflow.Await(ctx, func() bool { return false }))
	})
	return future
}

func (o *heldOutbound) ExecuteLocalActivity(ctx workflow.Context, activityType string, args ...any) workflow.Future {
	delay := o.held.delay[activityType]
	if delay == 0 {
		return o.Next.ExecuteLocalActivity(ctx, activityType, args...)
	}
	future, settable := workflow.NewFuture(ctx)
	workflow.Go(ctx, func(ctx workflow.Context) {
		// A cancellation of the activity's context ends the delay early,
		// as it would cut a running local activity short.
		if err := workflow.Sleep(ctx, delay); err != nil {
			settable.SetError(err)
			return
		}
		settable.Chain(o.Next.ExecuteLocalActivity(ctx, activityType, args...))
	})
	return future
}

// TestRestartFinishesSessionCleanupInFlight restarts an indexed run while
// signalstore session cleanup waits on its remote query or on a remote
// removal. On a worker with the command fence, the retired run removes its
// remaining waiters with a trusted local activity before it continues as
// new. Its cleanups run that removal one at a time, each scanning anew, so
// a waiter created while another removal runs is removed too, including by
// a cleanup that first starts after retirement while one in progress at
// retirement still runs. It stops waiting for the query or a removal at
// once. Cancelling the retired run does not cut the local removal short. On
// a worker without the fence, the restart does not wait.
func TestRestartFinishesSessionCleanupInFlight(t *testing.T) {
	const (
		restartAt = 10 * time.Second
		cancelAt  = 15 * time.Second
		local     = 20 * time.Second
	)
	query := signalstoremodule.ModuleName + "/" + signalstoremodule.ActivityNameQuerySignals
	remove := signalstoremodule.ModuleName + "/" + signalstoremodule.ActivityNameRemoveSignal
	localRemove := signalstoremodule.ModuleName + "/remove_run_signals_on_close"
	for _, tc := range []struct {
		name string
		// unfenced runs the worker without the command fence.
		unfenced bool
		// hold names the held activities, each of which the run must
		// schedule. Unless twoChildren or overlap is set, the session
		// cleanup after loading the script holds them.
		hold []string
		// twoChildren prepares two children at once, which, as before
		// child-prepare-load-dependency-scripts 2, run session cleanup in
		// the run's context, then holds only their cleanups.
		twoChildren bool
		// overlap runs a session cleanup in the script, then holds its
		// activities, and starts a second cleanup once the run retired,
		// while the first one's local removal runs.
		overlap bool
		// localDelay is how long each local removal waits, in its own
		// context, before it starts and scans; cancelAt, when set, is when
		// the run is cancelled.
		localDelay, cancelAt time.Duration
		// late is how many waiters are created right after the first local
		// removal scans.
		late int
		// wantClose is when the run continues as new, and wantLocalStarts
		// how many removal requests had reached the store as each local
		// removal started: a later one starts only after the earlier one's
		// requests.
		wantClose       time.Duration
		wantLocalStarts []int
		// wantLeft is how many waiters remain.
		wantLeft int
	}{
		{name: "query held", hold: []string{query}, wantClose: restartAt, wantLocalStarts: []int{0}},
		{name: "two cleanups with held queries", hold: []string{query}, twoChildren: true, late: 1, wantClose: restartAt, wantLocalStarts: []int{0, 2}},
		{name: "cleanup started after retirement during an earlier removal", hold: []string{query}, overlap: true, late: 1, localDelay: local, wantClose: restartAt + 2*local, wantLocalStarts: []int{0, 2}},
		{name: "removal held", hold: []string{remove}, wantClose: restartAt, wantLocalStarts: []int{0}},
		{name: "cancelled during local removal", hold: []string{query}, localDelay: local, cancelAt: cancelAt, wantClose: restartAt + local, wantLocalStarts: []int{0}},
		{name: "unfenced worker with query held", unfenced: true, hold: []string{query}, wantClose: restartAt, wantLeft: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			waiters := &waiterStore{}
			held := &heldActivities{hold: map[string]bool{}, held: map[string]int{}, delay: map[string]time.Duration{localRemove: tc.localDelay}, waitForCancellation: map[string][]bool{}}
			// holdActivities holds the cleanups' activities, so the next
			// scan is the first local removal's.
			holdActivities := func() {
				for _, name := range tc.hold {
					held.hold[name] = true
				}
				waiters.mu.Lock()
				defer waiters.mu.Unlock()
				waiters.late = tc.late
			}
			var f *closeFixture
			recorded := workertest.NewRecordingWorker()
			ss := signalstoremodule.New(&signalstoremodule.ModuleConfig{}, recorded, waiters, nil, "")
			// prepareTwo prepares two children at once. The run retires
			// before either starts.
			prepareTwo := scriptrt.MakeStarFn("Prepare two children at once.", []scriptrt.Param{}, []scriptrt.Return{}, func(ctx workflow.Context) error {
				waiters.add(2)
				holdActivities()
				wg := workflow.NewWaitGroup(ctx)
				for i := range 2 {
					wg.Add(1)
					workflow.Go(ctx, func(ctx workflow.Context) {
						defer wg.Done()
						_ = f.launchChild(ctx, fmt.Sprintf("child-%d", i))
					})
				}
				wg.Wait(ctx)
				return nil
			})
			// overlap starts the first cleanup before the second, so the
			// first sweep is queued ahead of the second's.
			overlap := scriptrt.MakeStarFn("Clean up before and after retirement.", []scriptrt.Param{}, []scriptrt.Return{}, func(ctx workflow.Context) error {
				waiters.add(2)
				holdActivities()
				wg := workflow.NewWaitGroup(ctx)
				wg.Add(2)
				workflow.Go(ctx, func(ctx workflow.Context) {
					defer wg.Done()
					_ = ss.CleanupWorkflow(ctx)
				})
				workflow.Go(ctx, func(ctx workflow.Context) {
					defer wg.Done()
					if workflow.Await(ctx, func() bool { return temporalutil.CheckCommand(ctx) != nil }) == nil {
						_ = ss.CleanupWorkflow(ctx)
					}
				})
				wg.Wait(ctx)
				return nil
			})
			body := "pass"
			switch {
			case tc.twoChildren:
				body = "lifecycle.prepare_two()"
			case tc.overlap:
				body = "lifecycle.overlap()"
			default:
				waiters.add(2)
				holdActivities()
			}
			f = newCloseFixture(t, recorded, body,
				scriptrt.WithModule(signalstoremodule.ModuleName, ss),
				scriptrt.WithModule("lifecycle", scriptrt.ModuleFunc("lifecycle test operations", func(*scriptrt.Session, *slog.Logger) scriptrt.StarDict {
					return scriptrt.StarDict{"prepare_two": prepareTwo, "overlap": overlap}
				})))
			env := f.env
			interceptors := []interceptor.WorkerInterceptor{held}
			if !tc.unfenced {
				interceptors = append(interceptors, temporalutil.CommandFenceInterceptor(core.ScriptWorkflowName))
			}
			env.SetWorkerOptions(worker.Options{Interceptors: interceptors})
			env.OnGetVersion("child-prepare-load-dependency-scripts", workflow.Version(1), 2).Return(workflow.Version(1))
			for name, fn := range recorded.Activities {
				if strings.HasPrefix(name, signalstoremodule.ModuleName+"/") {
					env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
				}
			}
			var localStarts []int
			env.SetOnLocalActivityStartedListener(func(info *activity.Info, _ context.Context, _ []any) {
				if info.ActivityType.Name == localRemove {
					waiters.mu.Lock()
					defer waiters.mu.Unlock()
					localStarts = append(localStarts, len(waiters.requests))
				}
			})
			env.RegisterDelayedCallback(func() { env.SignalWorkflow(ScriptWorkflowControlSignalName, restartCommand) }, restartAt)
			if tc.cancelAt > 0 {
				env.RegisterDelayedCallback(env.CancelWorkflow, tc.cancelAt)
			}
			start := env.Now()
			env.ExecuteWorkflow(core.ScriptWorkflowName, &core.ScriptWorkflowArgs{
				ScriptID:     f.scriptID,
				FunctionName: "main",
				FunctionArgs: &scriptrt.Args{},
			})

			var continued *workflow.ContinueAsNewError
			if err := env.GetWorkflowError(); !errors.As(err, &continued) {
				t.Fatalf("workflow error = %v, want continue-as-new", err)
			}
			if closed := env.Now().Sub(start); closed != tc.wantClose {
				t.Errorf("run continued as new after %v, want after %v", closed, tc.wantClose)
			}
			for _, name := range tc.hold {
				if held.held[name] == 0 {
					t.Errorf("the run never scheduled the held %s", name)
				}
			}
			if !slices.Equal(localStarts, tc.wantLocalStarts) {
				t.Errorf("local removals started after %v removal requests, want %v", localStarts, tc.wantLocalStarts)
			}
			waiters.mu.Lock()
			defer waiters.mu.Unlock()
			if len(waiters.waiters) != tc.wantLeft {
				t.Errorf("%d waiters remain after the run continued as new, want %d", len(waiters.waiters), tc.wantLeft)
			}
			if tc.wantLeft > 0 {
				return
			}
			want := slices.Sorted(slices.Values(waiters.created))
			if deleted := slices.Sorted(slices.Values(waiters.deleted)); !slices.Equal(deleted, want) {
				t.Errorf("deleted %v, want each waiter once: %v", deleted, want)
			}
			// In these cases no remote removal reaches the store alongside
			// the local one: a held removal never runs.
			if requests := slices.Sorted(slices.Values(waiters.requests)); !slices.Equal(requests, want) {
				t.Errorf("removal requests %v, want one per waiter: %v", requests, want)
			}
		})
	}
}

// TestCancelDoesNotWaitForRemoteRemoval cancels an indexed run while the
// worker still runs a remote removal of the session cleanup after loading
// its script. That removal is scheduled without WaitForCancellation, so, as
// on a Temporal server, the run stops waiting for it at once rather than for
// the worker to acknowledge the cancellation, and closes after its local
// removal. The remote removal ends after the run closed and deletes nothing
// more.
func TestCancelDoesNotWaitForRemoteRemoval(t *testing.T) {
	remove := signalstoremodule.ModuleName + "/" + signalstoremodule.ActivityNameRemoveSignal
	waiters := &waiterStore{}
	waiters.add(2)
	held := &heldActivities{hold: map[string]bool{}, waitForCancellation: map[string][]bool{}}
	recorded := workertest.NewRecordingWorker()
	f := newCloseFixture(t, recorded, "pass",
		scriptrt.WithModule(signalstoremodule.ModuleName, signalstoremodule.New(&signalstoremodule.ModuleConfig{}, recorded, waiters, nil, "")))
	env := f.env
	env.SetWorkerOptions(worker.Options{Interceptors: []interceptor.WorkerInterceptor{held, temporalutil.CommandFenceInterceptor(core.ScriptWorkflowName)}})
	for name, fn := range recorded.Activities {
		if strings.HasPrefix(name, signalstoremodule.ModuleName+"/") {
			env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
		}
	}
	removeSignal := recorded.Activities[remove].(func(context.Context, signalstoremodule.RemoveSignalArgs) (*signalstoremodule.RemoveSignalResult, error))
	dispatched, release, finished := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var dispatchOnce sync.Once
	releaseRemoval := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseRemoval)
	env.OnActivity(remove, mock.Anything, mock.Anything).Return(func(ctx context.Context, args signalstoremodule.RemoveSignalArgs) (*signalstoremodule.RemoveSignalResult, error) {
		// The worker is running this removal when the run is cancelled.
		dispatchOnce.Do(func() { close(dispatched) })
		env.CancelWorkflow()
		<-release
		result, err := removeSignal(ctx, args)
		finished <- err
		return result, err
	})
	start := env.Now()
	env.ExecuteWorkflow(core.ScriptWorkflowName, &core.ScriptWorkflowArgs{
		ScriptID:     f.scriptID,
		FunctionName: "main",
		FunctionArgs: &scriptrt.Args{},
	})
	closed := env.Now().Sub(start)
	select {
	case <-dispatched:
	default:
		t.Fatal("the worker never ran the remote removal")
	}

	if err := env.GetWorkflowError(); !temporal.IsCanceledError(err) {
		t.Errorf("workflow error = %v, want cancellation", err)
	}
	if closed != 0 {
		t.Errorf("run closed after %v, want at once", closed)
	}
	if waits := held.waitForCancellation[remove]; len(waits) == 0 || slices.Contains(waits, true) {
		t.Errorf("remote removals scheduled with WaitForCancellation %v, want false", waits)
	}
	// The run has closed while the worker still holds the remote removal:
	// its local removal alone deleted every waiter.
	waiters.mu.Lock()
	want := slices.Sorted(slices.Values(waiters.created))
	left := len(waiters.waiters)
	deleted := slices.Sorted(slices.Values(waiters.deleted))
	requests := slices.Sorted(slices.Values(waiters.requests))
	waiters.mu.Unlock()
	if left != 0 || !slices.Equal(deleted, want) || !slices.Equal(requests, want) {
		t.Errorf("at close, %d waiters remain, deleted %v and requested %v, want none left and each of %v deleted and requested once",
			left, deleted, requests, want)
	}

	releaseRemoval()
	if err := <-finished; err != nil {
		t.Fatalf("remote removal after the run closed: %v", err)
	}
	waiters.mu.Lock()
	defer waiters.mu.Unlock()
	if len(waiters.waiters) != 0 || len(waiters.deleted) != len(want) || len(waiters.requests) != len(want)+1 {
		t.Errorf("the late remote removal left %d waiters, %d deletions and %d requests, want 0, %d and %d",
			len(waiters.waiters), len(waiters.deleted), len(waiters.requests), len(want), len(want)+1)
	}
}

// TestRestartDoesNotWaitForRemoteRemovalInDisconnectedContext restarts an
// indexed run while the worker runs a remote removal of a session cleanup
// that prepares a detached child, as before
// child-prepare-load-dependency-scripts 2, in a disconnected context, which
// no cancellation reaches. Once the restart retires the run, the cleanup
// stops waiting for that removal and removes every waiter locally, so the
// run continues as new at once. The remote removal ends after the run
// closed and deletes nothing more.
func TestRestartDoesNotWaitForRemoteRemovalInDisconnectedContext(t *testing.T) {
	remove := signalstoremodule.ModuleName + "/" + signalstoremodule.ActivityNameRemoveSignal
	waiters := &waiterStore{}
	recorded := workertest.NewRecordingWorker()
	var f *closeFixture
	prepareDetached := scriptrt.MakeStarFn("Prepare a detached child.", []scriptrt.Param{}, []scriptrt.Return{}, func(ctx workflow.Context) error {
		waiters.add(2)
		detached, _ := workflow.NewDisconnectedContext(ctx)
		// The fence refuses the child's start, so no child outlives the test.
		_, _ = f.maestro.ExecuteChildWorkflow(detached, core.WorkflowExecutionRequest{
			ScriptName:   "child.star",
			WorkflowName: "child",
			WorkflowID:   "detached-child",
		})
		return nil
	})
	f = newCloseFixture(t, recorded, "lifecycle.prepare_detached()",
		scriptrt.WithModule(signalstoremodule.ModuleName, signalstoremodule.New(&signalstoremodule.ModuleConfig{}, recorded, waiters, nil, "")),
		scriptrt.WithModule("lifecycle", scriptrt.ModuleFunc("lifecycle test operations", func(*scriptrt.Session, *slog.Logger) scriptrt.StarDict {
			return scriptrt.StarDict{"prepare_detached": prepareDetached}
		})))
	env := f.env
	env.SetWorkerOptions(worker.Options{Interceptors: []interceptor.WorkerInterceptor{temporalutil.CommandFenceInterceptor(core.ScriptWorkflowName)}})
	// Allow a slow worker to dispatch the restart; this deadline never releases the removal.
	env.SetTestTimeout(time.Minute)
	env.OnGetVersion("child-prepare-load-dependency-scripts", workflow.Version(1), 2).Return(workflow.Version(1))
	for name, fn := range recorded.Activities {
		if strings.HasPrefix(name, signalstoremodule.ModuleName+"/") {
			env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
		}
	}
	removeSignal := recorded.Activities[remove].(func(context.Context, signalstoremodule.RemoveSignalArgs) (*signalstoremodule.RemoveSignalResult, error))
	dispatched, release, finished := make(chan struct{}), make(chan struct{}), make(chan error, 2)
	var dispatchOnce sync.Once
	releaseRemoval := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseRemoval)
	env.OnActivity(remove, mock.Anything, mock.Anything).Return(func(ctx context.Context, args signalstoremodule.RemoveSignalArgs) (*signalstoremodule.RemoveSignalResult, error) {
		// The worker is running this removal when the run retires.
		dispatchOnce.Do(func() {
			close(dispatched)
			env.SignalWorkflow(ScriptWorkflowControlSignalName, restartCommand)
		})
		<-release
		result, err := removeSignal(ctx, args)
		finished <- err
		return result, err
	})
	start := env.Now()
	env.ExecuteWorkflow(core.ScriptWorkflowName, &core.ScriptWorkflowArgs{
		ScriptID:     f.scriptID,
		FunctionName: "main",
		FunctionArgs: &scriptrt.Args{},
	})
	closed := env.Now().Sub(start)
	select {
	case <-dispatched:
	default:
		t.Fatal("the worker never ran the remote removal")
	}

	var continued *workflow.ContinueAsNewError
	if err := env.GetWorkflowError(); !errors.As(err, &continued) {
		t.Errorf("workflow error = %v, want continue-as-new", err)
	}
	if closed != 0 {
		t.Errorf("run continued as new after %v, want at once", closed)
	}
	// The run has closed while the worker still runs the remote removal:
	// its local removal alone deleted every waiter.
	waiters.mu.Lock()
	want := slices.Sorted(slices.Values(waiters.created))
	left := len(waiters.waiters)
	deleted := slices.Sorted(slices.Values(waiters.deleted))
	requests := slices.Sorted(slices.Values(waiters.requests))
	waiters.mu.Unlock()
	if len(want) != 2 || left != 0 || !slices.Equal(deleted, want) || !slices.Equal(requests, want) {
		t.Errorf("at close, %d waiters remain, deleted %v and requested %v, want none left and each of 2 waiters %v deleted and requested once",
			left, deleted, requests, want)
	}

	releaseRemoval()
	if err := <-finished; err != nil {
		t.Fatalf("remote removal after the run closed: %v", err)
	}
	waiters.mu.Lock()
	defer waiters.mu.Unlock()
	if len(waiters.waiters) != 0 || len(waiters.deleted) != len(want) || len(waiters.requests) != len(want)+1 {
		t.Errorf("the late remote removal left %d waiters, %d deletions and %d requests, want 0, %d and %d",
			len(waiters.waiters), len(waiters.deleted), len(waiters.requests), len(want), len(want)+1)
	}
}

// TestCancelledSkipIndexingCloseCancelsChildrenFirst closes a skip-indexing
// run whose script launched an attached child, with the current local child
// cleanup. A run already cancelled when it closes starts the request for the
// child's cancellation once, and the finalizer only after it, and the
// finalizer still records the time the run closed, not the time that request
// ended. A run cancelled while the finalizer is blocked starts the request
// once, afterwards, without changing the script's successful return. A
// normal return or a plain restart starts no child cancellation.
func TestCancelledSkipIndexingCloseCancelsChildrenFirst(t *testing.T) {
	const (
		closeAt        = time.Minute
		childCleanup   = 30 * time.Second
		finalizerDelay = 2 * time.Minute
		// childCleanupActivity is core's local child cleanup.
		childCleanupActivity = "cancelAttachedChildWorkflows"
	)
	finalizer := "scriptserver/" + selfCompleteSkipIndexingActivityName
	for _, tc := range []struct {
		name string
		// hold keeps the script running until it is cancelled.
		hold bool
		// cancelAt and restartAt, when set, are when the run is cancelled
		// or restarted.
		cancelAt, restartAt time.Duration
		// want lists the starts of the close's activities.
		want            []string
		wantCompletedAt time.Duration
		wantOutcome     string
	}{
		{name: "cancelled before close", hold: true, cancelAt: closeAt, want: []string{"cancel [child-id] at 1m0s", "finalize at 1m30s"}, wantCompletedAt: closeAt, wantOutcome: "cancelled"},
		{name: "cancelled during the finalizer", cancelAt: closeAt, want: []string{"finalize at 0s", "cancel [child-id] at 2m0s"}, wantOutcome: "completed"},
		{name: "normal return", want: []string{"finalize at 0s"}, wantOutcome: "completed"},
		{name: "plain restart", hold: true, restartAt: closeAt, want: []string{"finalize at 1m0s"}, wantCompletedAt: closeAt, wantOutcome: "continued as new"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var f *closeFixture
			launch := scriptrt.MakeStarFn("Launch an attached child.", []scriptrt.Param{}, []scriptrt.Return{}, func(ctx workflow.Context) error {
				return f.launchChild(ctx, "child-id")
			})
			hold := scriptrt.MakeStarFn("Hold until cancelled.", []scriptrt.Param{}, []scriptrt.Return{}, func(ctx workflow.Context) error {
				return workflow.Await(ctx, func() bool { return false })
			})
			body := "lifecycle.launch()"
			if tc.hold {
				body += "\n    lifecycle.hold()"
			}
			f = newCloseFixture(t, workertest.NewRecordingWorker(), body,
				scriptrt.WithModule("lifecycle", scriptrt.ModuleFunc("lifecycle test operations", func(*scriptrt.Session, *slog.Logger) scriptrt.StarDict {
					return scriptrt.StarDict{"launch": launch, "hold": hold}
				})))
			env := f.env
			start := env.Now()
			// Each close activity is recorded when it starts, so the order
			// is that of dispatch, not of completion.
			var events []string
			var completedAt time.Time
			env.SetOnLocalActivityStartedListener(func(info *activity.Info, _ context.Context, args []any) {
				at := env.Now().Sub(start)
				switch info.ActivityType.Name {
				case finalizer:
					events = append(events, fmt.Sprintf("finalize at %v", at))
					completedAt = args[0].(selfCompleteSkipIndexingWorkflowRunArgs).CompletedAt
				case childCleanupActivity:
					encoded, err := json.Marshal(args[0])
					if err != nil {
						t.Error(err)
					}
					var children []struct{ WorkflowID string }
					if err := json.Unmarshal(encoded, &children); err != nil {
						t.Error(err)
					}
					var ids []string
					for _, c := range children {
						ids = append(ids, c.WorkflowID)
					}
					events = append(events, fmt.Sprintf("cancel %v at %v", ids, at))
				}
			})
			// The child cleanup takes time, so a timestamp taken after it
			// would differ. The stand-in only names it for the mock.
			env.RegisterActivityWithOptions(func(context.Context, []struct{ WorkflowID, FirstExecutionRunID string }) error { return nil },
				activity.RegisterOptions{Name: childCleanupActivity})
			env.OnActivity(childCleanupActivity, mock.Anything, mock.Anything).After(childCleanup).Return(nil)
			env.OnActivity(finalizer, mock.Anything, mock.Anything).
				After(finalizerDelay).
				Return(&selfCompleteSkipIndexingWorkflowRunResult{Success: true}, nil)
			if tc.cancelAt > 0 {
				env.RegisterDelayedCallback(env.CancelWorkflow, tc.cancelAt)
			}
			if tc.restartAt > 0 {
				env.RegisterDelayedCallback(func() { env.SignalWorkflow(ScriptWorkflowControlSignalName, restartCommand) }, tc.restartAt)
			}
			env.ExecuteWorkflow(core.ScriptWorkflowName, &core.ScriptWorkflowArgs{
				ScriptID:     f.scriptID,
				FunctionName: "main",
				FunctionArgs: &scriptrt.Args{},
				SkipIndexing: true,
			})

			if !env.IsWorkflowCompleted() {
				t.Fatal("workflow did not complete")
			}
			err := env.GetWorkflowError()
			var continued *workflow.ContinueAsNewError
			outcome := "failed"
			switch {
			case err == nil:
				outcome = "completed"
			case temporal.IsCanceledError(err):
				outcome = "cancelled"
			case errors.As(err, &continued):
				outcome = "continued as new"
			}
			if outcome != tc.wantOutcome {
				t.Errorf("run %s with error %v, want it %s", outcome, err, tc.wantOutcome)
			}
			if !slices.Equal(events, tc.want) {
				t.Errorf("close activities started %v, want %v", events, tc.want)
			}
			if got := completedAt.Sub(start); got != tc.wantCompletedAt {
				t.Errorf("finalizer recorded completion after %v, want after %v", got, tc.wantCompletedAt)
			}
		})
	}
}

// TestWithSkipIndexing verifies the WithSkipIndexing option function.
func TestWithSkipIndexing(t *testing.T) {
	tests := []struct {
		name     string
		skip     bool
		expected bool
	}{
		{
			name:     "WithSkipIndexing(true) sets SkipIndexing to true",
			skip:     true,
			expected: true,
		},
		{
			name:     "WithSkipIndexing(false) sets SkipIndexing to false",
			skip:     false,
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var opts core.ExecuteWorkflowOptions
			core.WithSkipIndexing(tt.skip)(&opts)

			if opts.SkipIndexing != tt.expected {
				t.Errorf("expected SkipIndexing=%v, got %v", tt.expected, opts.SkipIndexing)
			}
		})
	}
}

// TestScriptWorkflowArgsSkipIndexing verifies that SkipIndexing can be set on ScriptWorkflowArgs.
func TestScriptWorkflowArgsSkipIndexing(t *testing.T) {
	t.Run("SkipIndexing false by default", func(t *testing.T) {
		args := &core.ScriptWorkflowArgs{}
		if args.SkipIndexing != false {
			t.Errorf("expected SkipIndexing to be false by default, got %v", args.SkipIndexing)
		}
	})

	t.Run("SkipIndexing can be set to true", func(t *testing.T) {
		args := &core.ScriptWorkflowArgs{
			SkipIndexing: true,
		}
		if !args.SkipIndexing {
			t.Error("expected SkipIndexing to be true")
		}
	})

	t.Run("SkipIndexing can be set to false", func(t *testing.T) {
		args := &core.ScriptWorkflowArgs{
			SkipIndexing: false,
		}
		if args.SkipIndexing {
			t.Error("expected SkipIndexing to be false")
		}
	})
}

// TestExecuteWorkflowOptionsSkipIndexing verifies that SkipIndexing propagates through ExecuteWorkflowOptions.
func TestExecuteWorkflowOptionsSkipIndexing(t *testing.T) {
	t.Run("SkipIndexing false by default", func(t *testing.T) {
		opts := core.ExecuteWorkflowOptions{}
		if opts.SkipIndexing != false {
			t.Errorf("expected SkipIndexing to be false by default, got %v", opts.SkipIndexing)
		}
	})

	t.Run("WithSkipIndexing sets the value", func(t *testing.T) {
		opts := core.ExecuteWorkflowOptions{}
		core.WithSkipIndexing(true)(&opts)

		if opts.SkipIndexing != true {
			t.Errorf("expected SkipIndexing=true, got %v", opts.SkipIndexing)
		}
	})

	t.Run("Multiple options - last wins", func(t *testing.T) {
		opts := core.ExecuteWorkflowOptions{}
		core.WithSkipIndexing(false)(&opts)
		core.WithSkipIndexing(true)(&opts)

		if opts.SkipIndexing != true {
			t.Errorf("expected SkipIndexing=true (last applied), got %v", opts.SkipIndexing)
		}
	})
}
