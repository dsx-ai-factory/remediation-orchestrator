// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalutil

import (
	"context"
	"fmt"

	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// PersistentWorkflowSignal describes the signal to send when a persistent workflow is already running.
type PersistentWorkflowSignal struct {
	Name string
	Arg  any
}

// PersistentWorkflowSpec describes a module-owned workflow and its startup behavior.
type PersistentWorkflowSpec struct {
	// StartOnDynamicLoad also applies this declaration when a live tenant module
	// is loaded dynamically. Its type must be registered globally before worker
	// startup. Metadata and workflow replay builds remain passive.
	StartOnDynamicLoad bool
	// RegisterOnly installs the workflow type without starting an execution.
	RegisterOnly bool
	WorkflowID   string
	WorkflowName string
	// Workflow may be nil when a global declaration already registers its type.
	Workflow             any
	StartArgs            []any
	AlreadyStartedSignal *PersistentWorkflowSignal
}

// StartOrSignalGlobalPersistentWorkflow starts an explicitly global persistent workflow or signals it if it is already running.
func StartOrSignalGlobalPersistentWorkflow(ctx context.Context, tc client.Client, taskQueue string, spec PersistentWorkflowSpec) error {
	if spec.RegisterOnly {
		return nil
	}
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
