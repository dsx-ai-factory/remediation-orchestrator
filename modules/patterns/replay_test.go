// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package patterns

import (
	"bytes"
	_ "embed"
	"log/slog"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	temporalclient "go.temporal.io/sdk/client"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

const replayScript = `
def main():
    """Use every pattern that calls a function of the script."""
    spawned = patterns.spawn(lambda p: step("spawned"))
    return patterns.sequence("replay", {
        "first": lambda p: patterns.switch("", lambda p: p.scenario, {"replay": lambda p: step("second")}),
        "second": lambda p: patterns.select("", {
            spawned: lambda p: step("got " + p.value),
            patterns.timeout("1h"): "late",
        }),
        "got spawned": lambda p: patterns.wait("", patterns.spawn(lambda p: step("third"))),
        "third": lambda p: ",".join(sorted(patterns.pool("pool", ["a", "b", "c"], lambda item: patterns.spawn(lambda p: step(item)), concurrency = 2))),
    }, start = "first")
`

// replayWorkflow runs replayScript. Each step is an activity that returns its name.
func replayWorkflow(t *testing.T) func(workflow.Context) (any, error) {
	t.Helper()
	step := scriptrt.MakeStarFn("Run a step.",
		[]scriptrt.Param{{Name: "name", Doc: "The step."}}, []scriptrt.Return{{Name: "name", Doc: "The step."}},
		func(ctx workflow.Context, name string) (got string, err error) {
			ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
			err = workflow.ExecuteActivity(ctx, "step", name).Get(ctx, &got)
			return got, err
		})
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(
		scriptrt.WithModule("patterns", New()),
		scriptrt.WithBuiltin(scriptrt.ModuleFunc("Steps.", func(*scriptrt.Session, *slog.Logger) scriptrt.StarDict { return scriptrt.StarDict{"step": step} })),
	))
	session, err := rt.LoadScript(&scriptrt.Script{Name: "replay.star", Contents: replayScript})
	if err != nil {
		t.Fatal(err)
	}
	main, err := session.GetGlobal("main")
	if err != nil {
		t.Fatal(err)
	}
	return func(ctx workflow.Context) (any, error) {
		ctx = scriptrt.WithThreadLocalStorageInContext(ctx, scriptrt.NewThreadLocalStorage("", ""))
		handle, err := session.Execute(main, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(ctx))
		if err != nil {
			return nil, err
		}
		return handle.Value(), nil
	}
}

// scriptCallsHistory is a run of replayScript, recorded on a Temporal server while
// this module still held the runtime to call the script's functions itself.
//
//go:embed testdata/script_calls_history.json
var scriptCallsHistory []byte

func TestScriptCallsReplay(t *testing.T) {
	history, err := temporalclient.HistoryFromJSON(bytes.NewReader(scriptCallsHistory), temporalclient.HistoryJSONOptions{})
	if err != nil {
		t.Fatal(err)
	}
	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(replayWorkflow(t), workflow.RegisterOptions{Name: "replay"})
	if err := replayer.ReplayWorkflowHistory(temporallog.NewStructuredLogger(slogt.New(t)), history); err != nil {
		t.Fatal(err)
	}
}
