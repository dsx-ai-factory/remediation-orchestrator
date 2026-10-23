// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tenantcontext

import (
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// ScopedWorkflowID returns a tenant-scoped workflow ID using tenant metadata
// from the current workflow context.
func ScopedWorkflowID(ctx workflow.Context, tenantUUID, originalID string) string {
	tenantID := TenantIDFromWorkflowContext(ctx)
	if tenantID == "" {
		if info, ok := tenant.WorkflowTenantInfoFromContext(ctx); ok {
			tenantID = info.TenantID
		}
	}
	if tenantUUID != "" && tenantID == tenantUUID {
		tenantID = tenant.IDFromScopedID(workflow.GetInfo(ctx).WorkflowExecution.ID, tenantUUID)
	}
	return tenant.ScopedID(tenantID, tenantUUID, originalID)
}
