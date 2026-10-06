// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cdc

import (
	"context"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflowexec"
)

// Every CDC workflow is dynamically loaded, so one started without tenant
// context fails closed on a multitenant umbrella: its activities cannot resolve
// a tenant (guard 07a6ff476). Every CDC workflow ID must also be tenant-scoped
// there, or two tenants' pipelines would address — and cancel — each other's
// workers. These tests pin that the control surface resolves ALL five workflow
// IDs (manager, stager, applier, prepare-source, clean-source) through the
// tenant workflow executor, so the physical IDs used to start, poll, and tear a
// pipeline down carry the request's tenant in multitenant mode and stay
// unscoped in single-tenant mode.

func tenantContext(tenantID, tenantUUID string) context.Context {
	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantUUID)
	return tenantcontext.WithTenantIDInContext(ctx, tenantID)
}

const (
	testTenantID    = "tenant-alpha"
	testTenantUUID  = "1a2b3c4d-5e6f-4a1b-8c2d-3e4f5a6b7c8d"
	otherTenantID   = "tenant-beta"
	otherTenantUUID = "9f8e7d6c-5b4a-4c3d-8e2f-1a0b9c8d7e6f"
)

// cdcAllLogicalIDs are the logical IDs of every CDC workflow the control
// surface addresses.
var cdcAllLogicalIDs = []string{
	cdcManagerWorkflowID, cdcStagerWorkflowID, cdcApplierWorkflowID,
	cdcPrepareSourceWorkflowID, cdcCleanSourceWorkflowID,
}

// scopedID is the tenant workflow executor's multitenant physical ID shape.
func scopedID(tenantID, tenantUUID, logicalID string) string {
	return tenantID + ":" + tenantUUID + ":" + logicalID
}

func TestCDCWorkflowPhysicalIDMultitenantScopesEveryWorkflow(t *testing.T) {
	mod := &Service{tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti)}

	for _, id := range cdcAllLogicalIDs {
		got, err := mod.cdcWorkflowPhysicalID(tenantContext(testTenantID, testTenantUUID), id)
		if err != nil {
			t.Fatalf("resolve %q with tenant context: %v", id, err)
		}
		if want := scopedID(testTenantID, testTenantUUID, id); got != want {
			t.Errorf("multitenant id for %q = %q, want %q", id, got, want)
		}
	}
}

func TestCDCWorkflowPhysicalIDMultitenantRequiresTenant(t *testing.T) {
	mod := &Service{tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti)}

	// No tenant in context — the exact regression: an unscoped dynamic dispatch
	// is rejected on a multitenant umbrella, for every CDC workflow.
	for _, id := range cdcAllLogicalIDs {
		if _, err := mod.cdcWorkflowPhysicalID(context.Background(), id); err == nil {
			t.Errorf("expected an error resolving %q without tenant context in multitenant mode", id)
		}
	}
}

func TestCDCWorkflowPhysicalIDSingleTenantLeavesIDUnchanged(t *testing.T) {
	mod := &Service{tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeSingle)}

	for _, id := range cdcAllLogicalIDs {
		got, err := mod.cdcWorkflowPhysicalID(context.Background(), id)
		if err != nil {
			t.Fatalf("resolve %q in single-tenant mode: %v", id, err)
		}
		if got != id {
			t.Errorf("single-tenant id for %q = %q, want unchanged", id, got)
		}
	}
}

func TestCDCPipelinePhysicalIDsMultitenantScopesEveryWorkflow(t *testing.T) {
	mod := &Service{tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti)}

	ids, err := mod.cdcPipelinePhysicalIDs(tenantContext(testTenantID, testTenantUUID))
	if err != nil {
		t.Fatalf("pipeline ids: %v", err)
	}
	// Consumers first (the /stop cancel order), then the manager — all three
	// tenant-scoped: the stager and applier are the manager's children and
	// carry its tenant.
	want := []string{
		scopedID(testTenantID, testTenantUUID, cdcStagerWorkflowID),
		scopedID(testTenantID, testTenantUUID, cdcApplierWorkflowID),
		scopedID(testTenantID, testTenantUUID, cdcManagerWorkflowID),
	}
	if len(ids) != len(want) {
		t.Fatalf("pipeline ids = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Errorf("pipeline id[%d] = %q, want %q", i, ids[i], want[i])
		}
	}
}

func TestCDCPipelinePhysicalIDsDistinctPerTenant(t *testing.T) {
	mod := &Service{tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti)}

	alpha, err := mod.cdcPipelinePhysicalIDs(tenantContext(testTenantID, testTenantUUID))
	if err != nil {
		t.Fatalf("pipeline ids (%s): %v", testTenantID, err)
	}
	beta, err := mod.cdcPipelinePhysicalIDs(tenantContext(otherTenantID, otherTenantUUID))
	if err != nil {
		t.Fatalf("pipeline ids (%s): %v", otherTenantID, err)
	}
	// The reviewer's scenario: two tenants' /stop (or manager) must never
	// address the same stager/applier/manager workflow.
	seen := make(map[string]bool, len(alpha))
	for _, id := range alpha {
		seen[id] = true
	}
	for _, id := range beta {
		if seen[id] {
			t.Errorf("pipeline workflow id %q is shared between tenants %s and %s", id, testTenantID, otherTenantID)
		}
	}
}

func TestCDCPipelinePhysicalIDsSingleTenantUnchanged(t *testing.T) {
	mod := &Service{tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeSingle)}

	ids, err := mod.cdcPipelinePhysicalIDs(context.Background())
	if err != nil {
		t.Fatalf("pipeline ids: %v", err)
	}
	want := []string{cdcStagerWorkflowID, cdcApplierWorkflowID, cdcManagerWorkflowID}
	if len(ids) != len(want) {
		t.Fatalf("pipeline ids = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Errorf("single-tenant pipeline id[%d] = %q, want raw %q", i, ids[i], want[i])
		}
	}
}
