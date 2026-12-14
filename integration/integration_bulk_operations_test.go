// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptserver"
)

func TestBulkRestartWorkflow(t *testing.T) {
	t.Parallel()

	// Create a test environment with a simple script that waits
	env := NewTestEnvironment(t,
		WithMockDB(),
		WithScript("simple_workflow.star", `
def simple_workflow():
	"""A simple workflow for testing bulk restart

	Returns:
	    string: workflow result.
	"""
	print("Simple workflow running")
	sleep("1m")
	return "success"

register_workflow(simple_workflow)
		`),
	)

	ctx := context.Background()

	// Start multiple test workflows that we'll restart
	var workflowRuns []client.WorkflowRun
	for i := 0; i < 3; i++ {
		workflowRun := env.RunWorkflow("simple_workflow.star", "simple_workflow", nil)
		if workflowRun == nil {
			t.Fatal("Failed to start test workflow")
		}
		workflowRuns = append(workflowRuns, workflowRun)
	}

	for _, original := range workflowRuns {
		ticker := time.NewTicker(50 * time.Millisecond)
		deadline := time.NewTimer(10 * time.Second)
		waiting := true
		for waiting {
			history := env.TemporalService.GetClient().GetWorkflowHistory(ctx, original.GetID(), original.GetRunID(), false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
			for history.HasNext() {
				event, err := history.Next()
				if err != nil {
					t.Fatal(err)
				}
				if event.GetEventType() == enums.EVENT_TYPE_TIMER_STARTED {
					waiting = false
					break
				}
			}
			if !waiting {
				break
			}
			select {
			case <-ticker.C:
			case <-deadline.C:
				t.Fatal("original version did not reach its sleep")
			case <-t.Context().Done():
				t.Fatal(t.Context().Err())
			}
		}
		ticker.Stop()
		deadline.Stop()
	}

	// A restart must resolve the newly uploaded version, not replay the old body.
	if err := env.AddScript("simple_workflow.star", `
def simple_workflow():
    """Run the replacement version.

    Returns:
        string: replacement marker
    """
    sleep("1s")
    return "replacement-version"
register_workflow(simple_workflow)
`); err != nil {
		t.Fatal(err)
	}

	// Prepare workflow identifiers for bulk restart
	workflowIdentifiers := make([]scriptserver.WorkflowIdentifier, 0, len(workflowRuns))
	for _, run := range workflowRuns {
		workflowIdentifiers = append(workflowIdentifiers, scriptserver.WorkflowIdentifier{
			WorkflowID: run.GetID(),
			RunID:      run.GetRunID(),
		})
	}

	// Execute the bulk restart workflow
	bulkRestartArgs := scriptserver.BulkRestartWorkflowArgs{
		Workflows: workflowIdentifiers,
		Reason:    "Integration test bulk restart",
		UserEmail: "test@example.com",
	}

	execution, err := env.TemporalService.GetClient().ExecuteWorkflow(
		ctx,
		client.StartWorkflowOptions{
			TaskQueue:          env.TemporalWorker.TaskQueue(),
			WorkflowRunTimeout: 30 * time.Second,
		},
		scriptserver.BulkRestartWorkflowName,
		bulkRestartArgs,
	)
	if err != nil {
		t.Fatalf("Failed to start bulk restart workflow: %v", err)
	}

	// Wait for bulk restart workflow to complete
	var result scriptserver.BulkRestartWorkflowResult
	err = execution.Get(ctx, &result)
	if err != nil {
		t.Fatalf("Bulk restart workflow failed: %v", err)
	}

	// Verify results
	if result.TotalCount != len(workflowIdentifiers) {
		t.Errorf("Expected total count %d, got %d", len(workflowIdentifiers), result.TotalCount)
	}

	if result.SuccessCount != len(workflowIdentifiers) {
		t.Errorf("Expected success count %d, got %d", len(workflowIdentifiers), result.SuccessCount)
	}

	if result.FailedCount != 0 {
		t.Errorf("Expected failed count 0, got %d", result.FailedCount)
	}

	if !result.Completed {
		t.Error("Expected workflow to be completed")
	}

	if result.InProgress {
		t.Error("Expected workflow to not be in progress")
	}

	if len(result.Errors) > 0 {
		t.Errorf("Expected no errors, got %d errors: %v", len(result.Errors), result.Errors)
	}

	for _, original := range workflowRuns {
		restarted := env.TemporalService.GetClient().GetWorkflow(ctx, original.GetID(), "")
		if restartErr := restarted.Get(ctx, nil); restartErr != nil {
			t.Fatalf("restarted execution: %v", restartErr)
		}
		if restarted.GetRunID() == original.GetRunID() {
			t.Fatal("restart retained the original run ID")
		}
		var value string
		if queryErr := env.QueryWorkflow(restarted.GetID(), restarted.GetRunID(), "simple_workflow", &value); queryErr != nil || value != "replacement-version" {
			t.Fatalf("restart result=%q, %v", value, queryErr)
		}
	}

	// Query the workflow for progress (even though it's completed)
	queryResult, err := env.TemporalService.GetClient().QueryWorkflow(
		ctx,
		execution.GetID(),
		execution.GetRunID(),
		"get_progress",
	)
	if err != nil {
		t.Fatalf("Failed to query workflow progress: %v", err)
	}

	var queryData scriptserver.BulkRestartWorkflowResult
	err = queryResult.Get(&queryData)
	if err != nil {
		t.Fatalf("Failed to get query result: %v", err)
	}

	// Verify query result matches the workflow result
	if queryData.TotalCount != result.TotalCount {
		t.Errorf("Query total count mismatch: expected %d, got %d", result.TotalCount, queryData.TotalCount)
	}
}

// TestBulkRestartWorkflowMixed tests a mix of valid and invalid workflows
func TestBulkRestartWorkflowMixed(t *testing.T) {
	t.Parallel()

	// Create a test environment with a script that can handle restart signals
	env := NewTestEnvironment(t,
		WithMockDB(),
		WithScript("restartable_workflow.star", `
def restartable_workflow():
	"""A workflow that can be restarted

	Returns:
	    string: workflow result.
	"""
	print("Restartable workflow running")
	sleep("1m")
	return "success"

register_workflow(restartable_workflow)
def completed():
    """Return immediately.

    Returns:
        bool: completion marker
    """
    return True
register_workflow(completed)
		`),
	)

	ctx := context.Background()

	// Start one valid workflow
	validWorkflowRun := env.RunWorkflow("restartable_workflow.star", "restartable_workflow", nil)
	if validWorkflowRun == nil {
		t.Fatal("Failed to start test workflow")
	}

	// Wait for workflow to start and be ready to receive signals
	time.Sleep(1 * time.Second)

	completed := env.RunWorkflow("restartable_workflow.star", "completed", nil)
	if err := completed.Get(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Mix of valid and invalid workflow identifiers
	workflowIdentifiers := []scriptserver.WorkflowIdentifier{
		{WorkflowID: completed.GetID(), RunID: completed.GetRunID()},
		{
			WorkflowID: validWorkflowRun.GetID(),
			RunID:      validWorkflowRun.GetRunID(),
		},
		{
			WorkflowID: "non-existent-workflow",
			RunID:      "fake-run-id",
		},
		{
			WorkflowID: "", // Empty workflow ID
			RunID:      "empty-id-test",
		},
	}

	bulkRestartArgs := scriptserver.BulkRestartWorkflowArgs{
		Workflows: workflowIdentifiers,
		Reason:    "Testing mixed results",
		UserEmail: "test@example.com",
	}

	execution, err := env.TemporalService.GetClient().ExecuteWorkflow(
		ctx,
		client.StartWorkflowOptions{
			TaskQueue:          env.TemporalWorker.TaskQueue(),
			WorkflowRunTimeout: 30 * time.Second,
		},
		scriptserver.BulkRestartWorkflowName,
		bulkRestartArgs,
	)
	if err != nil {
		t.Fatalf("Failed to start bulk restart workflow: %v", err)
	}

	var result scriptserver.BulkRestartWorkflowResult
	err = execution.Get(ctx, &result)
	if err != nil {
		t.Fatalf("Bulk restart workflow failed: %v", err)
	}

	// Verify mixed results
	if result.TotalCount != 4 {
		t.Errorf("Expected total count 4, got %d", result.TotalCount)
	}

	if result.SuccessCount != 1 {
		t.Errorf("Expected 1 success, got %d", result.SuccessCount)
	}

	if result.FailedCount != 3 {
		t.Errorf("Expected 3 failures, got %d", result.FailedCount)
	}

	if len(result.Errors) != 3 {
		t.Errorf("Expected 3 errors, got %d", len(result.Errors))
	}
	foundCompleted := false
	for _, failure := range result.Errors {
		if failure.WorkflowID == completed.GetID() && strings.Contains(failure.Error, "already completed") {
			foundCompleted = true
		}
	}
	if !foundCompleted {
		t.Fatalf("completed restart diagnostic absent: %+v", result.Errors)
	}

	if !result.Completed {
		t.Error("Expected workflow to be completed")
	}
}

func TestBulkCancelWorkflow(t *testing.T) {
	t.Parallel()

	env := NewTestEnvironment(t,
		WithMockDB(),
		WithScript("test_workflow.star", `
def test_workflow():
	"""A workflow for testing

	Returns:
	    string: workflow result.
	"""
	print("Test workflow running")
	sleep("1m")
	return "success"

register_workflow(test_workflow)
		`),
	)

	ctx := context.Background()

	// Start one valid workflow
	validWorkflowRun := env.RunWorkflow("test_workflow.star", "test_workflow", nil)
	if validWorkflowRun == nil {
		t.Fatal("Failed to start test workflow")
	}

	time.Sleep(1 * time.Second)

	// Mix of valid and invalid workflow identifiers
	workflowIdentifiers := []scriptserver.WorkflowIdentifier{
		{
			WorkflowID: validWorkflowRun.GetID(),
			RunID:      validWorkflowRun.GetRunID(),
		},
		{
			WorkflowID: "non-existent-workflow",
			RunID:      "fake-run-id",
		},
	}

	bulkCancelArgs := scriptserver.BulkCancelWorkflowArgs{
		Workflows: workflowIdentifiers,
		Reason:    "Testing mixed cancel results",
		UserEmail: "test@example.com",
	}

	execution, err := env.TemporalService.GetClient().ExecuteWorkflow(
		ctx,
		client.StartWorkflowOptions{
			TaskQueue:          env.TemporalWorker.TaskQueue(),
			WorkflowRunTimeout: 30 * time.Second,
		},
		scriptserver.BulkCancelWorkflowName,
		bulkCancelArgs,
	)
	if err != nil {
		t.Fatalf("Failed to start bulk cancel workflow: %v", err)
	}

	var result scriptserver.BulkCancelWorkflowResult
	err = execution.Get(ctx, &result)
	if err != nil {
		t.Fatalf("Bulk cancel workflow failed: %v", err)
	}

	// Verify mixed results
	if result.TotalCount != 2 {
		t.Errorf("Expected total count 2, got %d", result.TotalCount)
	}

	if result.SuccessCount != 1 {
		t.Errorf("Expected 1 success, got %d", result.SuccessCount)
	}

	if result.FailedCount != 1 {
		t.Errorf("Expected 1 failure, got %d", result.FailedCount)
	}

	if !result.Completed {
		t.Error("Expected workflow to be completed")
	}
}

func TestBulkTerminateWorkflow(t *testing.T) {
	t.Parallel()

	env := NewTestEnvironment(t,
		WithMockDB(),
		WithScript("another_workflow.star", `
def another_workflow():
	"""Another workflow for testing

	Returns:
	    string: workflow result.
	"""
	print("Another workflow running")
	sleep("1m")
	return "success"

register_workflow(another_workflow)
		`),
	)

	ctx := context.Background()

	// Start two valid workflows
	var validWorkflowRuns []client.WorkflowRun
	for i := 0; i < 2; i++ {
		workflowRun := env.RunWorkflow("another_workflow.star", "another_workflow", nil)
		if workflowRun == nil {
			t.Fatal("Failed to start test workflow")
		}
		validWorkflowRuns = append(validWorkflowRuns, workflowRun)
	}

	time.Sleep(1 * time.Second)

	// Mix of valid and invalid workflow identifiers
	workflowIdentifiers := []scriptserver.WorkflowIdentifier{
		{
			WorkflowID: validWorkflowRuns[0].GetID(),
			RunID:      validWorkflowRuns[0].GetRunID(),
		},
		{
			WorkflowID: validWorkflowRuns[1].GetID(),
			RunID:      validWorkflowRuns[1].GetRunID(),
		},
		{
			WorkflowID: "non-existent-workflow",
			RunID:      "fake-run-id",
		},
		{
			WorkflowID: "another-fake-workflow",
			RunID:      "another-fake-run-id",
		},
	}

	bulkTerminateArgs := scriptserver.BulkTerminateWorkflowArgs{
		Workflows: workflowIdentifiers,
		Reason:    "Testing mixed terminate results",
		UserEmail: "test@example.com",
	}

	execution, err := env.TemporalService.GetClient().ExecuteWorkflow(
		ctx,
		client.StartWorkflowOptions{
			TaskQueue:          env.TemporalWorker.TaskQueue(),
			WorkflowRunTimeout: 30 * time.Second,
		},
		scriptserver.BulkTerminateWorkflowName,
		bulkTerminateArgs,
	)
	if err != nil {
		t.Fatalf("Failed to start bulk terminate workflow: %v", err)
	}

	var result scriptserver.BulkTerminateWorkflowResult
	err = execution.Get(ctx, &result)
	if err != nil {
		t.Fatalf("Bulk terminate workflow failed: %v", err)
	}

	// Verify mixed results
	if result.TotalCount != 4 {
		t.Errorf("Expected total count 4, got %d", result.TotalCount)
	}

	if result.SuccessCount != 2 {
		t.Errorf("Expected 2 successes, got %d", result.SuccessCount)
	}

	if result.FailedCount != 2 {
		t.Errorf("Expected 2 failures, got %d", result.FailedCount)
	}

	if !result.Completed {
		t.Error("Expected workflow to be completed")
	}

	if len(result.Errors) != 2 {
		t.Errorf("Expected 2 errors, got %d", len(result.Errors))
	}
}
