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
	"testing"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

func TestScopedWorkflowID(t *testing.T) {
	t.Parallel()

	const (
		tenantID   = "oci-hsg"
		tenantUUID = "fca2b581-02fc-40e1-b2df-711cd11a3044"
		originalID = "scriptnoderegistrypopulator-populate_noderegistry"
	)

	tests := []struct {
		name             string
		parentWorkflowID string
		setup            func(workflow.Context) workflow.Context
		tenantUUID       string
		want             string
	}{
		{
			name: "workflow context has human ID",
			setup: func(ctx workflow.Context) workflow.Context {
				return WithTenantID(ctx, tenantID)
			},
			tenantUUID: tenantUUID,
			want:       tenant.ScopedID(tenantID, tenantUUID, originalID),
		},
		{
			name: "tenant info has human ID",
			setup: func(ctx workflow.Context) workflow.Context {
				return tenant.WithWorkflowTenantInfo(ctx, tenant.WorkflowTenantInfo{TenantID: tenantID})
			},
			tenantUUID: tenantUUID,
			want:       tenant.ScopedID(tenantID, tenantUUID, originalID),
		},
		{
			name:             "tenant info has UUID and parent workflow ID has human ID",
			parentWorkflowID: tenant.ScopedID(tenantID, tenantUUID, "schedule_populate_node_registry"),
			setup: func(ctx workflow.Context) workflow.Context {
				return tenant.WithWorkflowTenantInfo(ctx, tenant.WorkflowTenantInfo{TenantID: tenantUUID})
			},
			tenantUUID: tenantUUID,
			want:       tenant.ScopedID(tenantID, tenantUUID, originalID),
		},
		{
			name: "tenant info has UUID and parent workflow ID has no human ID",
			setup: func(ctx workflow.Context) workflow.Context {
				return tenant.WithWorkflowTenantInfo(ctx, tenant.WorkflowTenantInfo{TenantID: tenantUUID})
			},
			tenantUUID: tenantUUID,
			want:       tenant.ScopedID("", tenantUUID, originalID),
		},
		{
			name:       "no tenant info",
			tenantUUID: "",
			want:       originalID,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := executeScopedWorkflowID(t, tc.parentWorkflowID, tc.setup, tc.tenantUUID, originalID)
			if got != tc.want {
				t.Fatalf("ScopedWorkflowID() = %q, want %q", got, tc.want)
			}
		})
	}
}

func executeScopedWorkflowID(
	t *testing.T,
	parentWorkflowID string,
	setup func(workflow.Context) workflow.Context,
	tenantUUID string,
	originalID string,
) string {
	t.Helper()

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	if parentWorkflowID != "" {
		env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: parentWorkflowID})
	}
	env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
		if setup != nil {
			ctx = setup(ctx)
		}
		return ScopedWorkflowID(ctx, tenantUUID, originalID), nil
	})
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error = %v", err)
	}

	var got string
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatalf("GetWorkflowResult() error = %v", err)
	}
	return got
}
