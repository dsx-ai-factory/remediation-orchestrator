// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// TestStore_GetTestResults_ResolvesNodeIdentity covers what separates this query
// from GetTests: the datacenter node ID is read from the group history recorded
// when the run happened, and both node and orchestration scoping filter on it.
func TestStore_GetTestResults_ResolvesNodeIdentity(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	store := NewStore(pool, nil)

	parentWorkflowID := "parent-workflow-001"
	parentRunID := parentWorkflowID + "-parent-run"
	childRunID := "child-run-001"
	childHostname := "test-node-001"
	datacenterNodeID := "synthetic-node-id-001"
	orchestrationID := time.Now().UnixNano()

	_, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'test_workflow', '{}'::jsonb, 1)`,
		pgx.NamedArgs{
			"tenant_uuid": tenant.DefaultTenantUUID,
			"workflow_id": parentWorkflowID,
			"run_id":      parentRunID,
		})
	if err != nil {
		t.Fatalf("Failed to insert parent run: %v", err)
	}

	_, err = pool.Exec(ctx, `
		INSERT INTO screentest_history (tenant_uuid, orchestration_id, entity_type, test_kind, event_type, workflow_id, run_id)
		VALUES (@tenant_uuid, @orchestration_id, 'orchestration', 'test', 'RUNNING', @workflow_id, @run_id)`,
		pgx.NamedArgs{
			"tenant_uuid":      tenant.DefaultTenantUUID,
			"orchestration_id": orchestrationID,
			"workflow_id":      parentWorkflowID,
			"run_id":           parentRunID,
		})
	if err != nil {
		t.Fatalf("Failed to insert orchestration history: %v", err)
	}

	_, err = pool.Exec(ctx, `
		INSERT INTO screentest_history (tenant_uuid, orchestration_id, entity_type, phase_number, group_id, test_kind, event_type, workflow_id, run_id, hostname, datacenter_node_id)
		VALUES (@tenant_uuid, @orchestration_id, 'group', 1, 'group-1', 'test', 'RUNNING', 'child-workflow-001', @run_id, @hostname, @datacenter_node_id)`,
		pgx.NamedArgs{
			"tenant_uuid":        tenant.DefaultTenantUUID,
			"orchestration_id":   orchestrationID,
			"run_id":             childRunID,
			"hostname":           childHostname,
			"datacenter_node_id": datacenterNodeID,
		})
	if err != nil {
		t.Fatalf("Failed to insert group history: %v", err)
	}

	failedStatus := StatusFailed
	parsedResult := newTestParsedResult(childRunID,
		withOverallPassed(false),
		withTestResults([]*parser.ParsedTest{
			{
				TestName:     "failed_test",
				Status:       StatusFailed,
				ArtifactPath: "s3://bucket/test/results.json",
				Nodes: []parser.ParsedNode{
					{Hostname: childHostname, HostStatus: &failedStatus},
				},
				Failures: []parser.ParsedFailure{
					{
						TestName:     "failed_test",
						ErrorMessage: "Test failed",
					},
				},
			},
		}),
	)
	if _, err = store.StoreResult(ctx, parsedResult); err != nil {
		t.Fatalf("Failed to store child result: %v", err)
	}

	result, err := store.GetTestResults(ctx, GetTestResultsOptions{StatusFilter: "FAILED"})
	if err != nil {
		t.Fatalf("GetTestResults failed: %v", err)
	}
	if len(result.Rows) != 1 {
		t.Fatalf("Expected 1 failed test row, got %d", len(result.Rows))
	}

	row := result.Rows[0]
	if row.DatacenterNodeID == nil {
		t.Error("datacenter_node_id is NULL; the node identity bridge did not resolve")
	} else if *row.DatacenterNodeID != datacenterNodeID {
		t.Errorf("Expected datacenter_node_id=%q, got %q", datacenterNodeID, *row.DatacenterNodeID)
	}
	if row.Hostname != childHostname {
		t.Errorf("Expected hostname=%q, got %q", childHostname, row.Hostname)
	}
	if row.WorkflowID == nil {
		t.Error("workflow_id should not be NULL for child runs")
	} else if *row.WorkflowID != parentWorkflowID {
		t.Errorf("Expected workflow_id=%q, got %q", parentWorkflowID, *row.WorkflowID)
	}
	if row.ChildRunID != childRunID {
		t.Errorf("Expected child_run_id=%q, got %q", childRunID, row.ChildRunID)
	}

	for _, tc := range []struct {
		name string
		opts GetTestResultsOptions
		want int
	}{
		{name: "filter by node identity", opts: GetTestResultsOptions{DatacenterNodeIDFilter: datacenterNodeID}, want: 1},
		{name: "filter by another node", opts: GetTestResultsOptions{DatacenterNodeIDFilter: "S000000X0000000"}, want: 0},
		{name: "scope to the orchestration", opts: GetTestResultsOptions{WorkflowIDFilter: parentWorkflowID}, want: 1},
		{name: "scope to another orchestration", opts: GetTestResultsOptions{WorkflowIDFilter: "parent-workflow-999"}, want: 0},
		{name: "child run matches exactly", opts: GetTestResultsOptions{ChildRunIDFilter: childRunID}, want: 1},
		{name: "child run prefix does not match", opts: GetTestResultsOptions{ChildRunIDFilter: childRunID[:5]}, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := store.GetTestResults(ctx, tc.opts)
			if err != nil {
				t.Fatalf("GetTestResults failed: %v", err)
			}
			if len(got.Rows) != tc.want {
				t.Errorf("len(Rows) = %d, want %d", len(got.Rows), tc.want)
			}
			if tc.want > 0 && got.TotalCount != tc.want {
				t.Errorf("TotalCount = %d, want %d", got.TotalCount, tc.want)
			}
		})
	}
}
