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

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

type executeClient interface {
	ExecuteWorkflow(context.Context, client.StartWorkflowOptions, any, ...any) (client.WorkflowRun, error)
}

type signalWithStartClient interface {
	SignalWithStartWorkflow(context.Context, string, string, any, client.StartWorkflowOptions, any, ...any) (client.WorkflowRun, error)
}

// TenantStartRequest separates tenant execution policy from workflow business arguments.
type TenantStartRequest struct {
	ID      IDPolicy
	Options client.StartWorkflowOptions
}

// Execute starts a tenant-owned workflow with canonical tenant metadata.
func (e *TenantExecutor) Execute(ctx context.Context, temporalClient executeClient, request TenantStartRequest, workflowType any, args ...any) (client.WorkflowRun, error) {
	preparedContext, _, options, err := e.prepareStart(ctx, request)
	if err != nil {
		return nil, err
	}
	return temporalClient.ExecuteWorkflow(preparedContext, options, workflowType, args...)
}

// SignalWithStart signals or starts a tenant-owned workflow with a logical ID.
func (e *TenantExecutor) SignalWithStart(ctx context.Context, temporalClient signalWithStartClient, request TenantStartRequest, signalName string, signalArg any, workflowType any, args ...any) (client.WorkflowRun, error) {
	preparedContext, workflowID, options, err := e.prepareStart(ctx, request)
	if err != nil {
		return nil, err
	}
	if workflowID == "" {
		return nil, fmt.Errorf("SignalWithStart requires LogicalID")
	}
	return temporalClient.SignalWithStartWorkflow(preparedContext, workflowID, signalName, signalArg, options, workflowType, args...)
}

func (e *TenantExecutor) prepareStart(ctx context.Context, request TenantStartRequest) (context.Context, string, client.StartWorkflowOptions, error) {
	tenantIdentity, err := resolveTenant(e.mode, tenantcontext.ExecutionTenantIdentityFromContext(ctx))
	if err != nil {
		return nil, "", client.StartWorkflowOptions{}, err
	}
	workflowID, err := physicalID(e.mode, tenantIdentity, request.ID)
	if err != nil {
		return nil, "", client.StartWorkflowOptions{}, err
	}
	options, err := startOptions(request.Options, workflowID, tenantIdentity)
	if err != nil {
		return nil, "", client.StartWorkflowOptions{}, err
	}
	return contextWithResolvedTenant(ctx, tenantIdentity), workflowID, options, nil
}
