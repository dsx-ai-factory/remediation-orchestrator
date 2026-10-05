// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
