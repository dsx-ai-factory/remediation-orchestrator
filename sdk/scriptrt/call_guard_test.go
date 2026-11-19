// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"errors"
	"log/slog"
	"testing"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// TestExecuteFnRunsCallGuardAfterWait runs a function, as a child's workflow
// ID function runs, whose guard begins to refuse while the function waits in
// a call. The next call fails, and nothing after it runs.
func TestExecuteFnRunsCallGuardAfterWait(t *testing.T) {
	errRefused := errors.New("refused")
	marked := 0
	var started, release workflow.Channel
	rt := NewRuntimeWithModules(slogt.New(t), NewModules(
		WithModule("example", ModuleFunc("example", func(*Session, *slog.Logger) StarDict {
			return StarDict{
				"pause": MakeStarFn("Wait for release.", []Param{}, []Return{}, func(ctx workflow.Context) error {
					started.Close()
					release.Receive(ctx, nil)
					return nil
				}),
				"mark": MakeStarFn("Count a call.", []Param{}, []Return{}, func(workflow.Context) error {
					marked++
					return nil
				}),
			}
		})),
	))
	session, err := rt.LoadScript(&Script{Name: "test.star", Contents: `
def id_fn():
    example.pause()
    example.mark()
    return "id"
`})
	if err != nil {
		t.Fatal(err)
	}
	fn, ok := session.globals["id_fn"].(*starlark.Function)
	if !ok {
		t.Fatal("id_fn is not a function")
	}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	var callErr error
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		started = workflow.NewChannel(ctx)
		release = workflow.NewChannel(ctx)
		refusing := false
		ctx = WithCallGuard(ctx, func() error {
			if refusing {
				return errRefused
			}
			return nil
		})
		done := false
		workflow.Go(ctx, func(ctx workflow.Context) {
			_, callErr = ExecuteFn(ctx, rt, fn, nil)
			done = true
		})
		started.Receive(ctx, nil)
		refusing = true
		release.Close()
		return workflow.Await(ctx, func() bool { return done })
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(callErr, errRefused) || marked != 0 {
		t.Fatalf("ExecuteFn returned %v after %d calls past the wait, want %v and none", callErr, marked, errRefused)
	}
}
