// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"context"
	"log/slog"
	"testing"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// A module function can be called on any of these threads, and calls back on it.
func TestCallFunctionOnEveryThread(t *testing.T) {
	var saved *Callback
	fn := []Param{{Name: "fn", Doc: "Function."}}
	functions := StarDict{
		"save": MakeStarFn("Save.", fn, nil, func(cb *Callback) error { saved = cb; return nil }),
		"apply": MakeStarFn("Apply.", fn, []Return{{Name: "result", Doc: "Result."}}, func(thread *starlark.Thread, fn starlark.Callable) (any, error) {
			return CallFunction(thread, fn, map[string]any{"n": 20}, 1)
		}),
	}
	rt := NewRuntimeWithModules(slogt.New(t), NewModules(WithBuiltin(ModuleFunc("Call functions.", func(*Session, *slog.Logger) StarDict { return functions }))))
	const run = `
def run():
    return apply(lambda d, n: {"sum": d["n"] + n})["sum"]
`
	session, err := rt.LoadScript(&Script{Name: "main.star", Contents: run + "save(run)\nat_load = run()\n"})
	if err != nil {
		t.Fatal(err)
	}
	atLoad, err := session.GetGlobal("at_load")
	if err != nil {
		t.Fatal(err)
	}
	if atLoad.String() != "21" {
		t.Errorf("while loading: got %v, want 21", atLoad)
	}
	repl := NewREPLSession(rt, func(context.Context, string) (*Script, error) { return nil, nil })
	if _, _, err = repl.Execute(run); err != nil {
		t.Fatal(err)
	}
	if got, _, replErr := repl.Execute("run()"); replErr != nil || got.String() != "21" {
		t.Errorf("in the REPL: got %v, %v, want 21", got, replErr)
	}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) (any, error) {
		handle, callErr := saved.Execute(ctx, nil)
		if callErr != nil {
			return nil, callErr
		}
		return handle.Value(), nil
	})
	var got int
	if err = env.GetWorkflowResult(&got); err != nil || got != 21 {
		t.Errorf("in a saved callback: got %v, %v, want 21", got, err)
	}
}

func TestCallsNeedAThreadThatRunsAScript(t *testing.T) {
	thread := &starlark.Thread{}
	if _, err := ToStarValue(thread, 1, ""); err == nil {
		t.Error("ToStarValue accepted a thread without a runtime")
	}
	if _, err := CallFunction(thread, starlark.Universe["len"].(*starlark.Builtin), "a"); err == nil {
		t.Error("CallFunction accepted a thread without a runtime")
	}
	if _, err := ExecuteFnForScript(nil, thread, nil, nil); err == nil {
		t.Error("ExecuteFnForScript accepted a thread without a runtime")
	}
}
