// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptworkflow

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// Inputs and results of core's child launch and cleanup activities, which
// decode by field name.
type (
	coreLatestScriptArgs struct{ ScriptName string }
	coreScriptResult     struct{ Script *scriptrt.Script }
	coreRootScriptArgs   struct{ RootScriptID string }
	// coreDependencyScriptsResult resolves no load() dependencies.
	coreDependencyScriptsResult struct {
		DependencyScripts map[string]*scriptrt.Script
	}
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
			var m *core.Maestro
			hold := scriptrt.MakeStarFn("Hold until cancelled, then clean up.", []scriptrt.Param{}, []scriptrt.Return{}, func(thread *starlark.Thread) error {
				ctx, ok := scriptrt.TemporalWorkflowContextFromThread(thread)
				if !ok {
					return errors.New("no workflow context")
				}
				if tc.lateRootCancel {
					if _, err := m.ExecuteChildWorkflow(ctx, core.WorkflowExecutionRequest{
						ScriptName:   "child.star",
						WorkflowName: "child",
						WorkflowID:   "child-id",
						Options:      []core.ExecuteWorkflowOption{core.WithAttached()},
					}); err != nil {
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
			rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(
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
				scriptrt.WithModule("lifecycle", scriptrt.ModuleFunc("lifecycle test operations", func(*scriptrt.Session, *slog.Logger) scriptrt.StarDict {
					return scriptrt.StarDict{"hold": hold}
				})),
			))
			scripts := mockstore.NewMockStore(mockstore.MockStoreData{})
			script, err := scripts.AddNewScript(context.Background(), "restart.star", "def main():\n    lifecycle.hold()\nregister_workflow(main)\n", "test-user")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := scripts.AddNewScript(context.Background(), "child.star", "def child():\n    pass\nregister_workflow(child)\n", "test-user"); err != nil {
				t.Fatal(err)
			}
			m = core.NewWorkflowMinimal(scripts, rt, worker.NewMockWorker(), workflowexec.NewTenantExecutor(workflowexec.ModeSingle))
			swa := &scriptWorkflowActivities{store: scripts}
			wr := &WorkflowRunner{
				Runtime:                    rt,
				getScriptFromIDFn:          temporalutil.NewExecuteActivityFunc("scriptserver", getScriptName, swa.getScriptFromID, temporalutil.DefaultFastTimeout),
				printWorkflowLogsUrlFn:     temporalutil.NewExecuteActivityFunc("scriptserver", "get_workflow_logs_url", swa.printWorkflowLogsUrl, temporalutil.DefaultFastTimeout),
				selfCompleteSkipIndexingFn: temporalutil.NewExecuteActivityFunc("scriptserver", selfCompleteSkipIndexingActivityName, swa.selfCompleteSkipIndexingWorkflowRun, temporalutil.DefaultFastTimeout),
			}

			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			// The ABANDON child deliberately outlives its parent.
			env.SetDetachedChildWait(false)
			env.RegisterActivityWithOptions(swa.getScriptFromID, activity.RegisterOptions{Name: "scriptserver/" + getScriptName})
			env.RegisterActivityWithOptions(swa.printWorkflowLogsUrl, activity.RegisterOptions{Name: "scriptserver/get_workflow_logs_url"})
			env.RegisterActivityWithOptions(swa.selfCompleteSkipIndexingWorkflowRun, activity.RegisterOptions{Name: "scriptserver/" + selfCompleteSkipIndexingActivityName})
			definition := wr.GetScriptWorkflowDefinition()
			// The child shares the script workflow's type. It ignores
			// cancellation, so it is still open when the parent cleans up.
			env.RegisterWorkflowWithOptions(func(ctx workflow.Context, args *core.ScriptWorkflowArgs) error {
				if args.FunctionName != "child" {
					return definition(ctx, args)
				}
				held, _ := workflow.NewDisconnectedContext(ctx)
				return workflow.Await(held, func() bool { return false })
			}, workflow.RegisterOptions{Name: core.ScriptWorkflowName})
			// Core's activities that launch the child and request its
			// cancellation, matched by name and field names.
			env.RegisterActivityWithOptions(func(ctx context.Context, args coreLatestScriptArgs) (*coreScriptResult, error) {
				latest, lookupErr := scripts.GetLatestVersionOfScript(ctx, args.ScriptName)
				return &coreScriptResult{Script: latest}, lookupErr
			}, activity.RegisterOptions{Name: "core/get_latest_script"})
			env.RegisterActivityWithOptions(func(context.Context, coreRootScriptArgs) (*coreDependencyScriptsResult, error) {
				return &coreDependencyScriptsResult{}, nil
			}, activity.RegisterOptions{Name: "core/resolve_dependency_scripts"})
			env.RegisterActivityWithOptions(func(context.Context, coreValidateArgs) (*struct{}, error) {
				return &struct{}{}, nil
			}, activity.RegisterOptions{Name: "core/validate_workflow_execution"})
			var childCancels []string
			env.RegisterActivityWithOptions(func(_ context.Context, args coreCancelWorkflowsArgs) (*struct{}, error) {
				for _, w := range args.Workflows {
					childCancels = append(childCancels, w.WorkflowID)
				}
				return &struct{}{}, nil
			}, activity.RegisterOptions{Name: "core/cancel_workflows"})
			// The remote cleanup activity records each request.
			env.OnGetVersion("cancel-attached-children-before-close", workflow.DefaultVersion, 2).Return(workflow.Version(1))
			// The skip-indexing finalizer is blocked while the cancellation
			// arrives.
			finalized := 0
			env.OnActivity("scriptserver/"+selfCompleteSkipIndexingActivityName, mock.Anything, mock.Anything).
				After(finalizerDelay).
				Run(func(mock.Arguments) { finalized++ }).
				Return(&selfCompleteSkipIndexingWorkflowRunResult{Success: true}, nil)
			// Steps outside the close lifecycle that need further activities.
			for _, changeID := range []string{"self-insert", "script-load-dependency-scripts"} {
				env.OnGetVersion(changeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
			}
			env.OnGetVersion("ambient-feature-flags", workflow.DefaultVersion, 3).Return(workflow.DefaultVersion)
			env.OnGetVersion(restartCancelCleanupVersion, workflow.DefaultVersion, 1).Return(tc.version)

			restart := MakeScriptWorkflowControlCommand(ScriptWorkflowControlCommandRestartWithLatest, url.Values{"reason": {"test"}})
			env.RegisterDelayedCallback(func() {
				if !started {
					t.Error("the script's operation had not started before the restart")
				}
				env.SignalWorkflow(ScriptWorkflowControlSignalName, restart)
			}, restartAt)
			if tc.rootCancel {
				env.RegisterDelayedCallback(env.CancelWorkflow, cancelAt)
			}
			if tc.lateRootCancel {
				env.RegisterDelayedCallback(env.CancelWorkflow, lateCancelAt)
			}
			start := env.Now()
			env.ExecuteWorkflow(core.ScriptWorkflowName, &core.ScriptWorkflowArgs{
				ScriptID:     script.ID,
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
			if !slices.Equal(childCancels, tc.wantChildCancels) {
				t.Fatalf("requested cancellation of children %v, want %v", childCancels, tc.wantChildCancels)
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
