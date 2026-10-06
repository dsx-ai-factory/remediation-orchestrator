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
	"testing"

	"github.com/google/uuid"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

func TestTenantIdentityFromContextPrecedence(t *testing.T) {
	ctx := WithTenantUUIDInContext(context.Background(), "propagated-uuid")
	ctx = WithTenantIDInContext(ctx, "propagated-id")
	ctx = tenant.NewContext(ctx, &tenant.TenantContext{
		SelectedTenants: []uuid.UUID{uuid.MustParse("11111111-1111-4111-8111-111111111111")},
		TenantID:        "routed-id",
	})
	ctx = identity.WithIdentity(ctx, identity.ForUser("tester@nvidia.com", "").WithTenant(identity.TenantIdentity{
		TenantUUID: "identity-uuid",
	}))

	got := TenantIdentityFromContext(ctx)
	if got.TenantUUID != "identity-uuid" || got.TenantID != "routed-id" {
		t.Fatalf("TenantIdentityFromContext() = %+v, want identity UUID and routed ID", got)
	}
}

func TestExecutionTenantIdentityFromContext(t *testing.T) {
	routedTenant := identity.TenantIdentity{
		TenantUUID: "11111111-1111-4111-8111-111111111111",
		TenantID:   "routed-tenant",
	}
	baseContext := tenant.NewContext(context.Background(), &tenant.TenantContext{
		SelectedTenants: []uuid.UUID{uuid.MustParse(routedTenant.TenantUUID)},
		TenantID:        routedTenant.TenantID,
	})

	for _, test := range []struct {
		name     string
		identity identity.TenantIdentity
		want     identity.TenantIdentity
	}{
		{
			name:     "partial identity falls back to routing",
			identity: identity.TenantIdentity{TenantUUID: "22222222-2222-4222-8222-222222222222"},
			want:     routedTenant,
		},
		{
			name: "complete identity wins",
			identity: identity.TenantIdentity{
				TenantUUID: "22222222-2222-4222-8222-222222222222",
				TenantID:   "identity-tenant",
			},
			want: identity.TenantIdentity{
				TenantUUID: "22222222-2222-4222-8222-222222222222",
				TenantID:   "identity-tenant",
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := identity.WithIdentity(baseContext, identity.ForUser("tester@nvidia.com", "").WithTenant(test.identity))
			if got := ExecutionTenantIdentityFromContext(ctx); got != test.want {
				t.Fatalf("ExecutionTenantIdentityFromContext() = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestTenantIdentityFromWorkflowContextPrecedence(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	workflowFn := func(ctx workflow.Context) (identity.TenantIdentity, error) {
		ctx = WithTenantUUID(ctx, "propagated-uuid")
		ctx = WithTenantID(ctx, "propagated-id")
		ctx = tenant.WithWorkflowTenantInfo(ctx, tenant.WorkflowTenantInfo{TenantID: "workflow-info-id"})
		ctx = identity.WithIdentityInWorkflow(ctx, identity.ForUser("tester@nvidia.com", "").WithTenant(identity.TenantIdentity{
			TenantUUID: "identity-uuid",
		}))
		return TenantIdentityFromWorkflowContext(ctx), nil
	}

	env.ExecuteWorkflow(workflowFn)
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error = %v", err)
	}
	var got identity.TenantIdentity
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatalf("GetWorkflowResult() error = %v", err)
	}
	if got.TenantUUID != "identity-uuid" || got.TenantID != "propagated-id" {
		t.Fatalf("TenantIdentityFromWorkflowContext() = %+v, want identity UUID and propagated ID", got)
	}
}

func TestExecutionTenantIdentityFromWorkflowContext(t *testing.T) {
	for _, test := range []struct {
		name     string
		identity identity.TenantIdentity
		want     identity.TenantIdentity
	}{
		{
			name:     "partial identity falls back to propagation",
			identity: identity.TenantIdentity{TenantUUID: "identity-uuid"},
			want:     identity.TenantIdentity{TenantUUID: "propagated-uuid", TenantID: "propagated-id"},
		},
		{
			name: "complete identity wins",
			identity: identity.TenantIdentity{
				TenantUUID: "identity-uuid",
				TenantID:   "identity-id",
			},
			want: identity.TenantIdentity{TenantUUID: "identity-uuid", TenantID: "identity-id"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			workflowFn := func(ctx workflow.Context) (identity.TenantIdentity, error) {
				ctx = WithTenantUUID(ctx, "propagated-uuid")
				ctx = WithTenantID(ctx, "propagated-id")
				ctx = identity.WithIdentityInWorkflow(ctx, identity.ForUser("tester@nvidia.com", "").WithTenant(test.identity))
				return ExecutionTenantIdentityFromWorkflowContext(ctx), nil
			}

			env.ExecuteWorkflow(workflowFn)
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow error = %v", err)
			}
			var got identity.TenantIdentity
			if err := env.GetWorkflowResult(&got); err != nil {
				t.Fatalf("GetWorkflowResult() error = %v", err)
			}
			if got != test.want {
				t.Fatalf("ExecutionTenantIdentityFromWorkflowContext() = %+v, want %+v", got, test.want)
			}
		})
	}
}
