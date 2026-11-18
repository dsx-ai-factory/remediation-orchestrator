// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

const (
	nexusTestSignal = "nexus-test-continue"
	nexusTestPhase  = "nexus-test-phase"
)

// newNexusTestSynchronization uses recorded workflow signals and memo updates
// to coordinate the cancellation test without external blocking activities.
func newNexusTestSynchronization() scriptrt.Module {
	return scriptrt.ModuleFunc("testsync", func(*scriptrt.Session, *slog.Logger) scriptrt.StarDict {
		return scriptrt.StarDict{
			"wait": scriptrt.MakeStarFn(
				"Wait for the test driver to continue.",
				[]scriptrt.Param{},
				[]scriptrt.Return{{Name: "message", Doc: "The test driver's signal."}},
				func(ctx workflow.Context) (string, error) {
					var message string
					workflow.GetSignalChannel(ctx, nexusTestSignal).Receive(ctx, &message)
					return message, nil
				},
			),
			"phase": scriptrt.MakeStarFn(
				"Record the current test phase.",
				[]scriptrt.Param{{Name: "phase", Doc: "The phase reached by the workflow."}},
				[]scriptrt.Return{},
				func(ctx workflow.Context, phase string) error {
					return workflow.UpsertMemo(ctx, map[string]any{nexusTestPhase: phase})
				},
			),
		}
	})
}

func waitNexusTestPhase(t *testing.T, ctx context.Context, env *TestEnvironment, run client.WorkflowRun, phase string) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		description, err := env.TemporalService.GetClient().DescribeWorkflowExecution(ctx, run.GetID(), run.GetRunID())
		if err != nil {
			t.Fatal(err)
		}
		payload := description.GetWorkflowExecutionInfo().GetMemo().GetFields()[nexusTestPhase]
		if payload != nil {
			var current string
			if err := converter.GetDefaultDataConverter().FromPayload(payload, &current); err != nil {
				t.Fatal(err)
			}
			if current == phase {
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("workflow did not reach phase %q: %v", phase, ctx.Err())
		case <-ticker.C:
		}
	}
}
