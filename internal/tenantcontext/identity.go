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
	"context"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

// TenantIdentityFromContext gives authenticated identity metadata precedence
// over routing and Temporal propagation fallbacks.
func TenantIdentityFromContext(ctx context.Context) identity.TenantIdentity {
	resolved := identity.FromContext(ctx).TenantIdentity
	if tenantContext := tenant.FromContext(ctx); tenantContext != nil {
		if resolved.TenantUUID == "" {
			if tenantUUID := tenantContext.PrimaryTenantUUID(); tenantUUID != nil {
				resolved.TenantUUID = tenantUUID.String()
			}
		}
		if resolved.TenantID == "" {
			resolved.TenantID = tenantContext.TenantID
		}
	}
	if resolved.TenantUUID == "" {
		resolved.TenantUUID = FromActivityContext(ctx)
	}
	if resolved.TenantID == "" {
		resolved.TenantID = TenantIDFromActivityContext(ctx)
	}
	return resolved
}

// ExecutionTenantIdentityFromContext resolves one tenant selection for workflow
// execution. A propagated actor identity is authoritative only when it carries
// both tenant fields; otherwise routing and Temporal propagation retain their
// legacy precedence without combining them with a partial identity.
func ExecutionTenantIdentityFromContext(ctx context.Context) identity.TenantIdentity {
	identityTenant := identity.FromContext(ctx).TenantIdentity
	if completeTenantIdentity(identityTenant) {
		return identityTenant
	}

	var resolved identity.TenantIdentity
	if tenantContext := tenant.FromContext(ctx); tenantContext != nil {
		if tenantUUID := tenantContext.PrimaryTenantUUID(); tenantUUID != nil {
			resolved.TenantUUID = tenantUUID.String()
		}
		resolved.TenantID = tenantContext.TenantID
	}
	if resolved.TenantUUID == "" {
		resolved.TenantUUID = FromActivityContext(ctx)
	}
	if resolved.TenantID == "" {
		resolved.TenantID = TenantIDFromActivityContext(ctx)
	}
	return resolved
}

// TenantIdentityFromWorkflowContext gives propagated identity metadata
// precedence over workflow-local fallbacks.
func TenantIdentityFromWorkflowContext(ctx workflow.Context) identity.TenantIdentity {
	resolved := identity.FromWorkflowContext(ctx).TenantIdentity
	if resolved.TenantUUID == "" {
		resolved.TenantUUID = FromWorkflowContext(ctx)
	}
	if resolved.TenantID == "" {
		resolved.TenantID = TenantIDFromWorkflowContext(ctx)
		if resolved.TenantID == "" {
			if info, ok := tenant.WorkflowTenantInfoFromContext(ctx); ok {
				resolved.TenantID = info.TenantID
			}
		}
	}
	return resolved
}

// ExecutionTenantIdentityFromWorkflowContext resolves one tenant selection for
// workflow execution. Incomplete actor identity falls back to the tenant
// values propagated with the workflow rather than replacing one field.
func ExecutionTenantIdentityFromWorkflowContext(ctx workflow.Context) identity.TenantIdentity {
	identityTenant := identity.FromWorkflowContext(ctx).TenantIdentity
	if completeTenantIdentity(identityTenant) {
		return identityTenant
	}

	resolved := identity.TenantIdentity{
		TenantUUID: FromWorkflowContext(ctx),
		TenantID:   TenantIDFromWorkflowContext(ctx),
	}
	if resolved.TenantID == "" {
		if info, ok := tenant.WorkflowTenantInfoFromContext(ctx); ok {
			resolved.TenantID = info.TenantID
		}
	}
	return resolved
}

func completeTenantIdentity(tenantIdentity identity.TenantIdentity) bool {
	return tenantIdentity.TenantUUID != "" && tenantIdentity.TenantID != ""
}
