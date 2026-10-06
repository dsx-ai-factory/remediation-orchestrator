// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tenantcontext

import (
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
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
