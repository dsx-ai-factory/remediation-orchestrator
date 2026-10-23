// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"

	"go.temporal.io/sdk/workflow"
)

// NewEntrypointWorkflowExecutionRequestFromWorkflow builds an entrypoint callback request from workflow context.
func NewEntrypointWorkflowExecutionRequestFromWorkflow(_ workflow.Context, taskQueue string, filtered *FilteredEntrypoint, globalDedupe bool) WorkflowExecutionRequest {
	return newEntrypointWorkflowExecutionRequest(taskQueue, filtered, globalDedupe, filtered.WorkflowID)
}

// NewEntrypointWorkflowExecutionRequestFromActivity builds an entrypoint callback request from activity context.
func NewEntrypointWorkflowExecutionRequestFromActivity(_ context.Context, taskQueue string, filtered *FilteredEntrypoint, globalDedupe bool) WorkflowExecutionRequest {
	return newEntrypointWorkflowExecutionRequest(taskQueue, filtered, globalDedupe, filtered.WorkflowID)
}

func newEntrypointWorkflowExecutionRequest(taskQueue string, filtered *FilteredEntrypoint, globalDedupe bool, workflowID string) WorkflowExecutionRequest {
	entrypoint := filtered.Entrypoint

	opts := []ExecuteWorkflowOption{}
	if filtered.Hostname != "" {
		opts = append(opts, WithHostname(filtered.Hostname))
	}
	if filtered.ClusterID != "" {
		opts = append(opts, WithClusterID(filtered.ClusterID))
	}
	if filtered.DatacenterID != "" {
		opts = append(opts, WithDatacenterID(filtered.DatacenterID))
	}
	if globalDedupe {
		opts = append(opts, WithGlobalDedupe())
	}

	return WorkflowExecutionRequest{
		TaskQueue:    taskQueue,
		ScriptName:   entrypoint.ScriptName(),
		WorkflowName: entrypoint.WorkflowName(),
		WorkflowID:   workflowID,
		Args:         filtered.Args,
		Options:      opts,
	}
}
