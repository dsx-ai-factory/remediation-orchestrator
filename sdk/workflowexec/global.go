// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package workflowexec

import (
	"context"
	"fmt"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"
)

// GlobalExecutor starts workflows that are intentionally shared across tenants.
type GlobalExecutor struct{}

// Global returns the explicitly global workflow execution capability.
func Global() GlobalExecutor {
	return GlobalExecutor{}
}

// GlobalStartRequest describes an explicitly global root workflow start.
type GlobalStartRequest struct {
	ID      string
	Options client.StartWorkflowOptions
}

// GlobalChildRequest describes an explicitly global child workflow start.
type GlobalChildRequest struct {
	ID      string
	Options workflow.ChildWorkflowOptions
}

// GlobalScheduleActionRequest describes an explicitly global scheduled workflow action.
type GlobalScheduleActionRequest struct {
	ID     string
	Action client.ScheduleWorkflowAction
}

// Execute starts an explicitly global workflow.
func (GlobalExecutor) Execute(ctx context.Context, temporalClient executeClient, request GlobalStartRequest, workflowType any, args ...any) (client.WorkflowRun, error) {
	options, err := globalStartOptions(request)
	if err != nil {
		return nil, err
	}
	return temporalClient.ExecuteWorkflow(ctx, options, workflowType, args...)
}

// SignalWithStart signals or starts an explicitly global workflow.
func (GlobalExecutor) SignalWithStart(ctx context.Context, temporalClient signalWithStartClient, request GlobalStartRequest, signalName string, signalArg any, workflowType any, args ...any) (client.WorkflowRun, error) {
	options, err := globalStartOptions(request)
	if err != nil {
		return nil, err
	}
	if request.ID == "" {
		return nil, fmt.Errorf("global SignalWithStart requires a workflow ID")
	}
	return temporalClient.SignalWithStartWorkflow(ctx, request.ID, signalName, signalArg, options, workflowType, args...)
}

// ExecuteChild starts an explicitly global child workflow.
func (GlobalExecutor) ExecuteChild(ctx workflow.Context, request GlobalChildRequest, workflowType any, args ...any) (workflow.ChildWorkflowFuture, error) {
	if request.Options.WorkflowID != "" {
		return nil, fmt.Errorf("ChildWorkflowOptions.WorkflowID must be empty; use GlobalChildRequest.ID")
	}
	request.Options.WorkflowID = request.ID
	return workflow.ExecuteChildWorkflow(workflow.WithChildOptions(ctx, request.Options), workflowType, args...), nil
}

// NewScheduleAction constructs an explicitly global scheduled workflow action.
func (GlobalExecutor) NewScheduleAction(request GlobalScheduleActionRequest) (*client.ScheduleWorkflowAction, error) {
	if request.Action.ID != "" {
		return nil, fmt.Errorf("ScheduleWorkflowAction.ID must be empty; use GlobalScheduleActionRequest.ID")
	}
	request.Action.ID = request.ID
	return &request.Action, nil
}

func globalStartOptions(request GlobalStartRequest) (client.StartWorkflowOptions, error) {
	if request.Options.ID != "" {
		return client.StartWorkflowOptions{}, fmt.Errorf("StartWorkflowOptions.ID must be empty; use GlobalStartRequest.ID")
	}
	request.Options.ID = request.ID
	return request.Options, nil
}
