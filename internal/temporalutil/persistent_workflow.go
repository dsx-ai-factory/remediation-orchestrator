// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalutil

import (
	"context"
	"fmt"

	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflowexec"
)

// PersistentWorkflowSignal describes the signal to send when a persistent workflow is already running.
type PersistentWorkflowSignal struct {
	Name string
	Arg  any
}

// PersistentWorkflowSpec describes one persistent workflow that should exist for a loaded module.
type PersistentWorkflowSpec struct {
	WorkflowID           string
	WorkflowName         string
	Workflow             any
	StartArgs            []any
	AlreadyStartedSignal *PersistentWorkflowSignal
}

// StartOrSignalGlobalPersistentWorkflow starts an explicitly global persistent workflow or signals it if it is already running.
func StartOrSignalGlobalPersistentWorkflow(ctx context.Context, tc client.Client, taskQueue string, spec PersistentWorkflowSpec) error {
	_, err := workflowexec.Global().Execute(ctx, tc, workflowexec.GlobalStartRequest{
		ID: spec.WorkflowID,
		Options: client.StartWorkflowOptions{
			TaskQueue:                                taskQueue,
			WorkflowExecutionErrorWhenAlreadyStarted: true,
		},
	}, spec.WorkflowName, spec.StartArgs...)
	if _, ok := err.(*serviceerror.WorkflowExecutionAlreadyStarted); ok {
		if spec.AlreadyStartedSignal == nil {
			return nil
		}
		if signalErr := tc.SignalWorkflow(
			ctx,
			spec.WorkflowID,
			"",
			spec.AlreadyStartedSignal.Name,
			spec.AlreadyStartedSignal.Arg,
		); signalErr != nil {
			return fmt.Errorf("failed to signal running persistent workflow %s: %w", spec.WorkflowID, signalErr)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to start persistent workflow %s: %w", spec.WorkflowID, err)
	}

	return nil
}
