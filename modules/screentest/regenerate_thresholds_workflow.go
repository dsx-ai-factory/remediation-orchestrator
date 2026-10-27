// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"fmt"

	"go.temporal.io/sdk/workflow"
)

const (
	RegenerateThresholdsScheduleID   = "schedule_screentest_regenerate_thresholds"
	RegenerateThresholdsWorkflowName = "screentest_regenerate_thresholds"
)

// RegenerateThresholdsResult carries the count of thresholds written
// in the most recent generation pass.
type RegenerateThresholdsResult struct {
	Generated int
}

// regenerateThresholds is the activity body for the scheduled workflow.
func (m *Module) regenerateThresholds(ctx context.Context, _ struct{}) (*RegenerateThresholdsResult, error) {
	n, err := m.thresholdGenerator.Generate(ctx, "system:scheduled", nil)
	if err != nil {
		return nil, fmt.Errorf("regenerate thresholds: %w", err)
	}
	return &RegenerateThresholdsResult{Generated: n}, nil
}

// RegenerateThresholdsWorkflow wraps the regenerate_thresholds activity
// because Temporal schedules can only invoke workflows. Returns the activity
// result directly so the workflow shape matches the dynamic loader's contract
// (see moduleloader/capturing_worker.go).
func (m *Module) RegenerateThresholdsWorkflow(ctx workflow.Context) (*RegenerateThresholdsResult, error) {
	return m.regenerateThresholdsFn(ctx, struct{}{}).Get(ctx)
}
