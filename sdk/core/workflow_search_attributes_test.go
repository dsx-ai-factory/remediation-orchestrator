// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"go.temporal.io/api/common/v1"
	"go.temporal.io/api/serviceerror"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestBuildScriptWorkflowSearchAttributes(t *testing.T) {
	attrs := buildScriptWorkflowSearchAttributes(
		"break_fix.star/break_fix_entry",
		"node01",
		"cluster-a",
		"user@example.com",
	)

	requireSearchAttribute(t, attrs, SearchAttributeScriptWorkflowName, "break_fix.star/break_fix_entry")
	requireSearchAttribute(t, attrs, SearchAttributeHostname, "node01")
	requireSearchAttribute(t, attrs, SearchAttributeClusterID, "cluster-a")
	requireSearchAttribute(t, attrs, SearchAttributeCreatedBy, "user@example.com")
}

func TestWorkflowExecutionMatchesTenant(t *testing.T) {
	tenantA := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	tenantB := uuid.MustParse("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")

	testCases := []struct {
		name       string
		execution  *workflowpb.WorkflowExecutionInfo
		tenantUUID uuid.UUID
		want       bool
	}{
		{
			name:       "exact tenant match",
			execution:  workflowExecutionWithTenant(tenantA.String()),
			tenantUUID: tenantA,
			want:       true,
		},
		{
			name:       "different tenant does not match",
			execution:  workflowExecutionWithTenant(tenantB.String()),
			tenantUUID: tenantA,
			want:       false,
		},
		{
			name:       "default tenant accepts legacy missing attribute",
			execution:  &workflowpb.WorkflowExecutionInfo{},
			tenantUUID: tenant.DefaultTenantUUID,
			want:       true,
		},
		{
			name:       "non-default tenant rejects legacy missing attribute",
			execution:  &workflowpb.WorkflowExecutionInfo{},
			tenantUUID: tenantA,
			want:       false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := WorkflowExecutionMatchesTenant(tc.execution, tc.tenantUUID); got != tc.want {
				t.Fatalf("WorkflowExecutionMatchesTenant() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIsUnresolvedWorkflowTarget(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"not found", serviceerror.NewNotFound("missing"), true},
		{"wrapped not found", fmt.Errorf("describe: %w", serviceerror.NewNotFound("missing")), true},
		{"invalid run ID", serviceerror.NewInvalidArgument("Invalid RunId."), true},
		{"other invalid argument", serviceerror.NewInvalidArgument("Namespace name too long."), false},
		{"other tenant", ErrWorkflowNotInTenant, false},
		{"unavailable", serviceerror.NewUnavailable("frontend unavailable"), false},
		{"deadline", context.DeadlineExceeded, false},
		{"nil", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsUnresolvedWorkflowTarget(tc.err); got != tc.want {
				t.Fatalf("IsUnresolvedWorkflowTarget(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func requireSearchAttribute(t *testing.T, attrs temporal.SearchAttributes, name string, want string) {
	t.Helper()
	got, ok := attrs.GetKeyword(temporal.NewSearchAttributeKeyKeyword(name))
	if !ok {
		t.Fatalf("missing search attribute %s", name)
	}
	if got != want {
		t.Fatalf("search attribute %s = %q, want %q", name, got, want)
	}
}

func workflowExecutionWithTenant(tenantUUID string) *workflowpb.WorkflowExecutionInfo {
	return &workflowpb.WorkflowExecutionInfo{
		SearchAttributes: &common.SearchAttributes{
			IndexedFields: map[string]*common.Payload{
				SearchAttributeTenantUUID: {Data: []byte(`"` + tenantUUID + `"`)},
			},
		},
	}
}
