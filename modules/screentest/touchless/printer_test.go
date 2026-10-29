// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/builtins"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// testsuiteWorker registers onto a test workflow environment under the names
// a module asks for, so the real builtins module registers exactly as it
// does on a worker
type testsuiteWorker struct {
	worker.Worker
	env *testsuite.TestWorkflowEnvironment
}

func (w testsuiteWorker) RegisterWorkflow(name string, wf any) {
	w.env.RegisterWorkflowWithOptions(wf, workflow.RegisterOptions{Name: name})
}

func (w testsuiteWorker) RegisterActivity(name string, act any) {
	w.env.RegisterActivityWithOptions(act, activity.RegisterOptions{Name: name})
}

// the engine prints by activity name, so nothing but this test would notice
// builtins renaming its print activity or its input field
func TestPrinterRunsTheBuiltinsPrintActivity(t *testing.T) {
	var suiteName testsuite.WorkflowTestSuite
	env := suiteName.NewTestWorkflowEnvironment()
	if _, err := builtins.NewModule(builtins.BuiltinModuleConfig{}, testsuiteWorker{env: env}); err != nil {
		t.Fatalf("builtins.NewModule: %v", err)
	}
	var ran []string
	echoed := ""
	env.SetOnActivityCompletedListener(func(info *activity.Info, result converter.EncodedValue, err error) {
		ran = append(ran, info.ActivityType.Name)
		var out struct{ Message string }
		if err == nil && result != nil && result.Get(&out) == nil {
			echoed = out.Message
		}
	})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return activityPrinter{}.Print(ctx, "SNST: nothing to do: no nodes in role screening")
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("print workflow: %v", err)
	}
	if len(ran) != 1 || ran[0] != builtinsPrintActivity {
		t.Errorf("activities run = %v, want exactly %s", ran, builtinsPrintActivity)
	}
	if echoed != "SNST: nothing to do: no nodes in role screening" {
		t.Errorf("print activity echoed %q, want the message the engine sent", echoed)
	}
}
