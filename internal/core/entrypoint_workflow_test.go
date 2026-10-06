// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package core

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func TestNewEntrypointWorkflowExecutionRequestFromWorkflowKeepsLogicalID(t *testing.T) {
	t.Parallel()

	got := executeEntrypointRequestWorkflow(t, func(ctx workflow.Context) workflow.Context {
		ctx = tenantcontext.WithTenantUUID(ctx, "22222222-2222-2222-2222-222222222222")
		return tenantcontext.WithTenantID(ctx, "pdx-prod")
	}, testFilteredEntrypoint(), true)

	want := entrypointRequestSnapshot{
		TaskQueue:    "callbacks",
		ScriptName:   "repair.star",
		WorkflowName: "repair_node",
		WorkflowID:   "on_drain_node_repair-node-001",
		NodeArg:      "node-001",
		Hostname:     "node-001",
		ClusterID:    "cluster-a",
		DatacenterID: "dc-a",
		GlobalDedupe: true,
	}
	assertEntrypointRequestSnapshot(t, got, want)
}

func TestNewEntrypointWorkflowExecutionRequestFromActivityKeepsLogicalID(t *testing.T) {
	t.Parallel()

	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), "22222222-2222-2222-2222-222222222222")
	ctx = tenantcontext.WithTenantIDInContext(ctx, "pdx-prod")

	got := snapshotEntrypointRequest(NewEntrypointWorkflowExecutionRequestFromActivity(ctx, "callbacks", testFilteredEntrypoint(), true))
	want := entrypointRequestSnapshot{
		TaskQueue:    "callbacks",
		ScriptName:   "repair.star",
		WorkflowName: "repair_node",
		WorkflowID:   "on_drain_node_repair-node-001",
		NodeArg:      "node-001",
		Hostname:     "node-001",
		ClusterID:    "cluster-a",
		DatacenterID: "dc-a",
		GlobalDedupe: true,
	}
	assertEntrypointRequestSnapshot(t, got, want)
}

func TestNewEntrypointWorkflowExecutionRequestFromWorkflowKeepsUnscopedID(t *testing.T) {
	t.Parallel()

	got := executeEntrypointRequestWorkflow(t, nil, testMaintenanceFilteredEntrypoint(), false)
	if got.WorkflowID != "on_oci_maintenance_event_maintenance-maintenance-event-0" {
		t.Fatalf("WorkflowID = %q, want unscoped base ID", got.WorkflowID)
	}
}

func testFilteredEntrypoint() *FilteredEntrypoint {
	entrypoint := scriptrt.NewTestEntrypoint(
		"repair_node",
		scriptrt.EntrypointTypeOnDrainNode,
		uuid.MustParse("11111111-1111-1111-1111-111111111111"),
		"repair.star",
	)
	return &FilteredEntrypoint{
		Entrypoint:   entrypoint,
		WorkflowID:   "on_drain_node_repair-node-001",
		Hostname:     "node-001",
		ClusterID:    "cluster-a",
		DatacenterID: "dc-a",
		Args: map[string]any{
			"node": "node-001",
		},
	}
}

func testMaintenanceFilteredEntrypoint() *FilteredEntrypoint {
	entrypoint := scriptrt.NewTestEntrypoint(
		"maintenance",
		scriptrt.EntrypointTypeOnOCIMaintenance,
		uuid.MustParse("11111111-1111-1111-1111-111111111111"),
		"maintenance.star",
	)
	return &FilteredEntrypoint{
		Entrypoint: entrypoint,
		WorkflowID: "on_oci_maintenance_event_maintenance-maintenance-event-0",
	}
}

type entrypointRequestSnapshot struct {
	TaskQueue    string
	ScriptName   string
	WorkflowName string
	WorkflowID   string
	NodeArg      string
	Hostname     string
	ClusterID    string
	DatacenterID string
	GlobalDedupe bool
}

func executeEntrypointRequestWorkflow(
	t *testing.T,
	setup func(workflow.Context) workflow.Context,
	filtered *FilteredEntrypoint,
	globalDedupe bool,
) entrypointRequestSnapshot {
	t.Helper()

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) (entrypointRequestSnapshot, error) {
		if setup != nil {
			ctx = setup(ctx)
		}
		req := NewEntrypointWorkflowExecutionRequestFromWorkflow(ctx, "callbacks", filtered, globalDedupe)
		return snapshotEntrypointRequest(req), nil
	})
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error = %v", err)
	}

	var got entrypointRequestSnapshot
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatalf("GetWorkflowResult() error = %v", err)
	}
	return got
}

func snapshotEntrypointRequest(req WorkflowExecutionRequest) entrypointRequestSnapshot {
	var opts ExecuteWorkflowOptions
	for _, opt := range req.Options {
		opt(&opts)
	}
	nodeArg, _ := req.Args["node"].(string)
	return entrypointRequestSnapshot{
		TaskQueue:    req.TaskQueue,
		ScriptName:   req.ScriptName,
		WorkflowName: req.WorkflowName,
		WorkflowID:   req.WorkflowID,
		NodeArg:      nodeArg,
		Hostname:     opts.Hostname,
		ClusterID:    opts.ClusterID,
		DatacenterID: opts.DatacenterID,
		GlobalDedupe: opts.GlobalDedupe,
	}
}

func assertEntrypointRequestSnapshot(t *testing.T, got, want entrypointRequestSnapshot) {
	t.Helper()
	if got != want {
		t.Fatalf("entrypoint request = %+v, want %+v", got, want)
	}
}
