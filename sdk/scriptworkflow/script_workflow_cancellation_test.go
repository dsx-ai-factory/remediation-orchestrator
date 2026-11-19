// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptworkflow

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func TestExecuteOnCancelHandlerRunsActivityOnDisconnectedContext(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	var calls atomic.Int32
	env.RegisterActivityWithOptions(func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("cleanup received canceled context: %w", err)
		}
		calls.Add(1)
		return nil
	}, activity.RegisterOptions{Name: "record_cancellation"})
	runtime := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithBuiltin(scriptrt.ModuleFunc("Cancellation test activity", func(_ *scriptrt.Session, _ *slog.Logger) scriptrt.StarDict {
		return scriptrt.StarDict{"record_cancellation": scriptrt.MakeStarFn("Persist cancellation.", nil, nil, func(ctx workflow.Context) error {
			ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Second})
			return workflow.ExecuteActivity(ctx, "record_cancellation").Get(ctx, nil)
		})}
	}))))
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		session, err := runtime.LoadScript(&scriptrt.Script{Name: "cancellation.star", Contents: "def canceled():\n    record_cancellation()\n"}, scriptrt.WithWorkflowContext(ctx))
		if err != nil {
			return err
		}
		value, err := session.GetGlobal("canceled")
		if err != nil {
			return err
		}
		canceled, cancel := workflow.WithCancel(ctx)
		cancel()
		if canceled.Err() == nil {
			return fmt.Errorf("test context was not canceled")
		}
		return executeOnCancelHandler(canceled, session, &scriptrt.Workflow{OnCancelFn: value.(*starlark.Function)}, &core.ScriptWorkflowArgs{FunctionArgs: &scriptrt.Args{}}, []scriptrt.ThreadModifier{scriptrt.WithTemporalThreadModifier(canceled)})
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("cancellation cleanup calls = %d, want 1", got)
	}
}
