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
	"strings"

	"github.com/google/uuid"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func contextWithResolvedTenant(ctx context.Context, tenantIdentity identity.TenantIdentity) context.Context {
	if actor := identity.FromContext(ctx); actor.Valid() {
		ctx = identity.WithIdentity(ctx, actor.WithTenant(tenantIdentity))
	}
	ctx = tenantcontext.WithTenantUUIDInContext(ctx, tenantIdentity.TenantUUID)
	return tenantcontext.WithTenantIDInContext(ctx, tenantIdentity.TenantID)
}

// ResolveIdentity applies the process tenant mode to identity propagated through
// a standard context. Runtime dispatchers use this before loading tenant-owned
// resources so multitenant execution cannot proceed with partial identity.
func (e *TenantExecutor) ResolveIdentity(ctx context.Context) (identity.TenantIdentity, error) {
	return resolveTenant(e.mode, tenantcontext.ExecutionTenantIdentityFromContext(ctx))
}

// ResolveIdentityInWorkflow applies the process tenant mode to identity
// propagated through a workflow context.
func (e *TenantExecutor) ResolveIdentityInWorkflow(ctx workflow.Context) (identity.TenantIdentity, error) {
	return resolveTenant(e.mode, tenantcontext.ExecutionTenantIdentityFromWorkflowContext(ctx))
}

func resolveTenant(mode Mode, selected identity.TenantIdentity) (identity.TenantIdentity, error) {
	if err := validateMode(mode); err != nil {
		return identity.TenantIdentity{}, err
	}
	defaultTenant := identity.TenantIdentity{
		TenantUUID: tenant.DefaultTenantUUID.String(),
		TenantID:   tenant.DefaultTenantID,
	}
	if mode == ModeSingle {
		defaultUUID := selected.TenantUUID == "" || selected.TenantUUID == defaultTenant.TenantUUID
		defaultID := selected.TenantID == "" || selected.TenantID == defaultTenant.TenantID || selected.TenantID == defaultTenant.TenantUUID
		if defaultUUID && defaultID {
			return defaultTenant, nil
		}
		return identity.TenantIdentity{}, fmt.Errorf("tenant %q is invalid in single-tenant mode", selected.TenantID)
	}
	if strings.TrimSpace(selected.TenantID) == "" || strings.TrimSpace(selected.TenantUUID) == "" {
		return identity.TenantIdentity{}, fmt.Errorf("tenant ID and UUID are required in multitenant mode")
	}
	parsed, err := uuid.Parse(selected.TenantUUID)
	if err != nil || parsed == uuid.Nil {
		return identity.TenantIdentity{}, fmt.Errorf("tenant UUID %q is invalid", selected.TenantUUID)
	}
	return selected, nil
}

func physicalID(mode Mode, tenantIdentity identity.TenantIdentity, policy IDPolicy) (string, error) {
	if err := policy.validate(); err != nil {
		return "", err
	}
	if policy.auto {
		return "", nil
	}
	if mode == ModeSingle {
		return policy.logical, nil
	}
	prefix := fmt.Sprintf("%s:%s:", tenantIdentity.TenantID, tenantIdentity.TenantUUID)
	if strings.HasPrefix(policy.logical, prefix) {
		return policy.logical, nil
	}
	return prefix + policy.logical, nil
}
