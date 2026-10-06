// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptworkflow

import (
	"context"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func TestBuildFeatureFlagBatchVisibilityQueryTenantScoped(t *testing.T) {
	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")

	got := buildFeatureFlagBatchVisibilityQuery(ctx, nil)
	want := "WorkflowType = 'script-workflow' AND ExecutionStatus = 'Running' AND TenantUUID = 'aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa'"

	if got != want {
		t.Fatalf("visibility query = %q, want %q", got, want)
	}
}

func TestFeatureFlagUpdateSignalForContextTenantScoped(t *testing.T) {
	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")

	got := featureFlagUpdateSignalForContext(ctx, "test_flag", true)

	if got.FlagName != "test_flag" {
		t.Fatalf("FlagName = %q, want %q", got.FlagName, "test_flag")
	}
	if !got.Enabled {
		t.Fatal("Enabled = false, want true")
	}
	if got.TenantUUID != "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa" {
		t.Fatalf("TenantUUID = %q, want %q", got.TenantUUID, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	}
}

func TestFeatureFlagUpdateSignalForContextDefaultTenant(t *testing.T) {
	got := featureFlagUpdateSignalForContext(context.Background(), "test_flag", false)

	if got.TenantUUID != tenant.DefaultTenantUUID.String() {
		t.Fatalf("TenantUUID = %q, want %q", got.TenantUUID, tenant.DefaultTenantUUID.String())
	}
}

func TestFeatureFlagUpdateSignalForContextEmptyTenantUsesDefaultTenant(t *testing.T) {
	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), "")

	got := featureFlagUpdateSignalForContext(ctx, "test_flag", false)

	if got.TenantUUID != tenant.DefaultTenantUUID.String() {
		t.Fatalf("TenantUUID = %q, want %q", got.TenantUUID, tenant.DefaultTenantUUID.String())
	}
}

func TestFeatureFlagSignalTenantMatchesWorkflow(t *testing.T) {
	tests := []struct {
		name               string
		workflowTenantUUID string
		signalTenantUUID   string
		want               bool
	}{
		{
			name:               "matching tenant applies",
			workflowTenantUUID: "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
			signalTenantUUID:   "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
			want:               true,
		},
		{
			name:               "mismatched tenant is ignored",
			workflowTenantUUID: "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
			signalTenantUUID:   "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb",
			want:               false,
		},
		{
			name:               "tenantless signal applies for compatibility",
			workflowTenantUUID: "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
			signalTenantUUID:   "",
			want:               true,
		},
		{
			name:               "empty workflow tenant falls back to default tenant",
			workflowTenantUUID: "",
			signalTenantUUID:   tenant.DefaultTenantUUID.String(),
			want:               true,
		},
		{
			name:               "empty workflow tenant rejects non-default tenant",
			workflowTenantUUID: "",
			signalTenantUUID:   "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
			want:               false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := featureFlagSignalTenantMatchesWorkflow(tt.workflowTenantUUID, tt.signalTenantUUID)
			if got != tt.want {
				t.Fatalf("featureFlagSignalTenantMatchesWorkflow(%q, %q) = %v, want %v", tt.workflowTenantUUID, tt.signalTenantUUID, got, tt.want)
			}
		})
	}
}

func TestBuildFeatureFlagBatchVisibilityQueryDefaultTenantIncludesTenantlessWorkflows(t *testing.T) {
	got := buildFeatureFlagBatchVisibilityQuery(context.Background(), nil)
	want := "WorkflowType = 'script-workflow' AND ExecutionStatus = 'Running' AND (TenantUUID = '" + tenant.DefaultTenantUUID.String() + "' OR TenantUUID IS NULL)"

	if got != want {
		t.Fatalf("visibility query = %q, want %q", got, want)
	}
}

func TestBuildFeatureFlagBatchVisibilityQueryExplicitDefaultTenantIncludesTenantlessWorkflows(t *testing.T) {
	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), tenant.DefaultTenantUUID.String())

	got := buildFeatureFlagBatchVisibilityQuery(ctx, nil)
	want := "WorkflowType = 'script-workflow' AND ExecutionStatus = 'Running' AND (TenantUUID = '" + tenant.DefaultTenantUUID.String() + "' OR TenantUUID IS NULL)"

	if got != want {
		t.Fatalf("visibility query = %q, want %q", got, want)
	}
}

func TestBuildFeatureFlagBatchVisibilityQueryEmptyTenantIncludesTenantlessWorkflows(t *testing.T) {
	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), "")

	got := buildFeatureFlagBatchVisibilityQuery(ctx, nil)
	want := "WorkflowType = 'script-workflow' AND ExecutionStatus = 'Running' AND (TenantUUID = '" + tenant.DefaultTenantUUID.String() + "' OR TenantUUID IS NULL)"

	if got != want {
		t.Fatalf("visibility query = %q, want %q", got, want)
	}
}

func TestBuildFeatureFlagBatchVisibilityQueryDefaultTenantWithExcludes(t *testing.T) {
	got := buildFeatureFlagBatchVisibilityQuery(context.Background(), []string{"workflow-a"})
	want := "(WorkflowType = 'script-workflow' AND ExecutionStatus = 'Running' AND (TenantUUID = '" + tenant.DefaultTenantUUID.String() + "' OR TenantUUID IS NULL)) AND (WorkflowId != 'workflow-a')"

	if got != want {
		t.Fatalf("visibility query = %q, want %q", got, want)
	}
}

func TestBuildFeatureFlagBatchVisibilityQueryExcludesWorkflowIDs(t *testing.T) {
	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")

	got := buildFeatureFlagBatchVisibilityQuery(ctx, []string{"workflow-a", "workflow-b"})
	want := "(WorkflowType = 'script-workflow' AND ExecutionStatus = 'Running' AND TenantUUID = 'aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa') AND (WorkflowId != 'workflow-a' AND WorkflowId != 'workflow-b')"

	if got != want {
		t.Fatalf("visibility query = %q, want %q", got, want)
	}
}

func TestBuildFeatureFlagBatchVisibilityQueryEscapesStringLiterals(t *testing.T) {
	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")

	got := buildFeatureFlagBatchVisibilityQuery(ctx, []string{"workflow's-id"})
	want := "(WorkflowType = 'script-workflow' AND ExecutionStatus = 'Running' AND TenantUUID = 'aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa') AND (WorkflowId != 'workflow''s-id')"

	if got != want {
		t.Fatalf("visibility query = %q, want %q", got, want)
	}
}
