// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

func TestRegenerateThresholdsWorkflow(t *testing.T) {
	ft := temporalutil.DefaultFastTimeout

	t.Run("ReturnsActivityCount", func(t *testing.T) {
		ts := &testsuite.WorkflowTestSuite{}
		env := ts.NewTestWorkflowEnvironment()
		env.RegisterActivityWithOptions(
			func(_ context.Context, _ struct{}) (*RegenerateThresholdsResult, error) {
				return &RegenerateThresholdsResult{Generated: 42}, nil
			},
			activity.RegisterOptions{Name: "screentest/regenerate_thresholds"},
		)

		m := &Module{
			regenerateThresholdsFn: temporalutil.NewExecuteActivityFunc[struct{}, RegenerateThresholdsResult](
				"screentest", "regenerate_thresholds", nil, ft,
			),
		}

		env.ExecuteWorkflow(m.RegenerateThresholdsWorkflow)
		if !env.IsWorkflowCompleted() {
			t.Fatalf("workflow not completed: %v", env.GetWorkflowError())
		}
		if err := env.GetWorkflowError(); err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		var got RegenerateThresholdsResult
		if err := env.GetWorkflowResult(&got); err != nil {
			t.Fatalf("get workflow result: %v", err)
		}
		if got.Generated != 42 {
			t.Errorf("Generated count: got %d, want 42", got.Generated)
		}
	})

	t.Run("ActivityErrorPropagates", func(t *testing.T) {
		ts := &testsuite.WorkflowTestSuite{}
		env := ts.NewTestWorkflowEnvironment()
		wantErr := errors.New("simulated activity failure")
		env.RegisterActivityWithOptions(
			func(_ context.Context, _ struct{}) (*RegenerateThresholdsResult, error) {
				return nil, wantErr
			},
			activity.RegisterOptions{Name: "screentest/regenerate_thresholds"},
		)

		m := &Module{
			regenerateThresholdsFn: temporalutil.NewExecuteActivityFunc[struct{}, RegenerateThresholdsResult](
				"screentest", "regenerate_thresholds", nil, ft,
			),
		}

		env.ExecuteWorkflow(m.RegenerateThresholdsWorkflow)
		if !env.IsWorkflowCompleted() {
			t.Fatalf("workflow not completed")
		}
		if env.GetWorkflowError() == nil {
			t.Fatalf("expected workflow error, got nil")
		}
	})
}
