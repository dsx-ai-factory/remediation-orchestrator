// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflowexec

import (
	"context"
	"fmt"

	enums "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type executeClient interface {
	ExecuteWorkflow(context.Context, client.StartWorkflowOptions, any, ...any) (client.WorkflowRun, error)
}

type signalWithStartClient interface {
	SignalWithStartWorkflow(context.Context, string, string, any, client.StartWorkflowOptions, any, ...any) (client.WorkflowRun, error)
}

type updateWithStartClient interface {
	NewWithStartWorkflowOperation(client.StartWorkflowOptions, any, ...any) client.WithStartWorkflowOperation
	UpdateWithStartWorkflow(context.Context, client.UpdateWithStartWorkflowOptions) (client.WorkflowUpdateHandle, error)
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

// UpdateWithStart targets the tenant's current workflow run, starting one if
// needed. A nil error means the update handler completed successfully.
func (e *TenantExecutor) UpdateWithStart(ctx context.Context, temporalClient updateWithStartClient, request TenantStartRequest, updateName string, updateArg any, workflowType any, args ...any) error {
	preparedContext, workflowID, options, err := e.prepareStart(ctx, request)
	if err != nil {
		return err
	}
	if workflowID == "" {
		return fmt.Errorf("UpdateWithStart requires LogicalID")
	}
	options.WorkflowIDConflictPolicy = enums.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING
	handle, err := temporalClient.UpdateWithStartWorkflow(preparedContext, client.UpdateWithStartWorkflowOptions{
		StartWorkflowOperation: temporalClient.NewWithStartWorkflowOperation(options, workflowType, args...),
		UpdateOptions: client.UpdateWorkflowOptions{
			WorkflowID:   workflowID,
			UpdateName:   updateName,
			Args:         []any{updateArg},
			WaitForStage: client.WorkflowUpdateStageCompleted,
		},
	})
	if err != nil {
		return err
	}
	return handle.Get(preparedContext, nil)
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
