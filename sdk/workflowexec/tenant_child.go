// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflowexec

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// TenantChildRequest separates tenant child execution policy from workflow business arguments.
type TenantChildRequest struct {
	ID      IDPolicy
	Options workflow.ChildWorkflowOptions
}

// ExecuteChild takes ownership only from ctx so ordinary child execution cannot
// replace the tenant selected by its parent.
func (e *TenantExecutor) ExecuteChild(ctx workflow.Context, request TenantChildRequest, workflowType any, args ...any) (workflow.ChildWorkflowFuture, error) {
	tenantIdentity := tenantcontext.ExecutionTenantIdentityFromWorkflowContext(ctx)
	return e.executeChild(ctx, tenantIdentity, request, workflowType, args...)
}

// ExecuteTenantChildFromGlobal isolates the cross-scope operation used by
// global workflows that intentionally fan out into tenant-owned children.
func (e *TenantExecutor) ExecuteTenantChildFromGlobal(ctx workflow.Context, tenantIdentity identity.TenantIdentity, request TenantChildRequest, workflowType any, args ...any) (workflow.ChildWorkflowFuture, error) {
	parentTenant := tenantcontext.ExecutionTenantIdentityFromWorkflowContext(ctx)
	if parentTenant != (identity.TenantIdentity{}) {
		return nil, fmt.Errorf("ExecuteTenantChildFromGlobal requires a global parent without tenant identity")
	}
	return e.executeChild(ctx, tenantIdentity, request, workflowType, args...)
}

func (e *TenantExecutor) executeChild(ctx workflow.Context, selectedTenant identity.TenantIdentity, request TenantChildRequest, workflowType any, args ...any) (workflow.ChildWorkflowFuture, error) {
	if guardErr := checkChildStart(ctx); guardErr != nil {
		return nil, guardErr
	}
	tenantIdentity, err := resolveTenant(e.mode, selectedTenant)
	if err != nil {
		return nil, err
	}
	workflowID, err := physicalID(e.mode, tenantIdentity, request.ID)
	if err != nil {
		return nil, err
	}
	options, err := childOptions(e.mode, request.Options, workflowID, tenantIdentity)
	if err != nil {
		return nil, err
	}
	childContext := workflow.WithChildOptions(ctx, options)
	if e.mode == ModeSingle {
		// Preserve the existing default-tenant command exactly. Adding tenant
		// memo, search attributes, or propagated headers here would make
		// in-flight single-tenant parents nondeterministic during replay.
		return workflow.ExecuteChildWorkflow(childContext, workflowType, args...), nil
	}
	if actor := identity.FromWorkflowContext(ctx); actor.Valid() {
		childContext = identity.WithIdentityInWorkflow(childContext, actor.WithTenant(tenantIdentity))
	}
	childContext = tenantcontext.WithTenantUUID(childContext, tenantIdentity.TenantUUID)
	childContext = tenantcontext.WithTenantID(childContext, tenantIdentity.TenantID)
	return workflow.ExecuteChildWorkflow(childContext, workflowType, args...), nil
}
