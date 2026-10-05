// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package claim

import (
	"context"
	"testing"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

func TestUpToActivity(t *testing.T) {
	t.Parallel()

	pool := dbtest.NewMaestroTestDB(t)
	w := worker.NewMockWorker()

	module, err := New(&ModuleConfig{}, w, pool, slogt.New(t))
	if err != nil {
		t.Fatalf("Failed to create module: %v", err)
	}

	// Create test workflow that calls the activity
	testWorkflow := func(ctx workflow.Context, args upToArgs) (bool, error) {
		result, err := module.upToFn(ctx, args).Get(ctx)
		if err != nil {
			return false, err
		}
		return result.Success, nil
	}

	tests := []struct {
		name         string
		setupClaims  int
		args         upToArgs
		expectResult bool
	}{
		{
			name:        "success when under limit",
			setupClaims: 2,
			args: upToArgs{
				Limit: 5,
				Pool:  "test-pool",
			},
			expectResult: true,
		},
		{
			name:        "fail when at limit",
			setupClaims: 5,
			args: upToArgs{
				Limit: 5,
				Pool:  "test-pool",
			},
			expectResult: false,
		},
		{
			name:        "fail when over limit",
			setupClaims: 6,
			args: upToArgs{
				Limit: 5,
				Pool:  "test-pool",
			},
			expectResult: false,
		},
		{
			name:        "different pools are independent",
			setupClaims: 5,
			args: upToArgs{
				Limit: 3,
				Pool:  "different-pool",
			},
			expectResult: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Use test suite for isolated workflow testing
			testSuite := &testsuite.WorkflowTestSuite{}
			env := testSuite.NewTestWorkflowEnvironment()

			// Register the activity with the same name as temporalutil.RegisterActivity uses
			env.RegisterActivityWithOptions(module.upToActivity, activity.RegisterOptions{
				Name: "claim/up_to",
			})

			// Clean up any existing claims
			if _, err := pool.Exec(context.Background(), "DELETE FROM allocations"); err != nil {
				t.Fatalf("Failed to clean allocations: %v", err)
			}

			// Setup existing claims
			for i := 0; i < tc.setupClaims; i++ {
				if _, err := pool.Exec(context.Background(),
					"INSERT INTO allocations (pool_name, workflow_id, run_id, count) VALUES ($1, $2, $3, 1)",
					"test-pool", "existing-wf", "existing-run"); err != nil {
					t.Fatalf("Failed to insert test claim: %v", err)
				}
			}

			// Execute the test workflow
			env.ExecuteWorkflow(testWorkflow, tc.args)

			if !env.IsWorkflowCompleted() {
				t.Fatal("Workflow did not complete")
			}

			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("Workflow failed: %v", err)
			}

			var result bool
			if err := env.GetWorkflowResult(&result); err != nil {
				t.Fatalf("Failed to get workflow result: %v", err)
			}

			if result != tc.expectResult {
				t.Errorf("Expected success=%v, got %v", tc.expectResult, result)
			}

			// Verify claim was created if successful
			if result {
				var count int
				if err := pool.QueryRow(context.Background(),
					"SELECT COUNT(*) FROM allocations WHERE pool_name = $1",
					tc.args.Pool).Scan(&count); err != nil {
					t.Fatalf("Failed to query allocations: %v", err)
				}
				// We should have previous claims + 1 new one
				expectedCount := tc.setupClaims + 1
				if tc.args.Pool == "different-pool" {
					expectedCount = 1 // Different pool, so only the new claim
				}
				if count != expectedCount {
					t.Errorf("Expected %d allocations, found %d", expectedCount, count)
				}
			}
		})
	}
}

func TestReleaseActivity(t *testing.T) {
	t.Parallel()

	pool := dbtest.NewMaestroTestDB(t)
	w := worker.NewMockWorker()

	module, err := New(&ModuleConfig{}, w, pool, slogt.New(t))
	if err != nil {
		t.Fatalf("Failed to create module: %v", err)
	}

	// Create test workflow
	testWorkflow := func(ctx workflow.Context, args releaseArgs) (int, error) {
		result, err := module.releaseFn(ctx, args).Get(ctx)
		if err != nil {
			return 0, err
		}
		return result.Released, nil
	}

	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()

	// Register the activity with the same name as temporalutil.RegisterActivity uses
	env.RegisterActivityWithOptions(module.releaseActivity, activity.RegisterOptions{
		Name: "claim/release",
	})

	ctx := context.Background()

	// Create test allocations
	workflowID := "test-workflow"
	runID := "test-run"

	// Insert multiple allocations for the same workflow
	for i := 0; i < 3; i++ {
		if _, err := pool.Exec(ctx,
			"INSERT INTO allocations (pool_name, workflow_id, run_id, count) VALUES ($1, $2, $3, 1)",
			"pool"+string(rune('A'+i)), workflowID, runID); err != nil {
			t.Fatalf("Failed to insert test allocation: %v", err)
		}
	}

	// Insert allocations for a different workflow
	if _, err := pool.Exec(ctx,
		"INSERT INTO allocations (pool_name, workflow_id, run_id, count) VALUES ($1, $2, $3, 1)",
		"poolA", "other-workflow", "other-run"); err != nil {
		t.Fatalf("Failed to insert other allocation: %v", err)
	}

	// Test releasing allocations
	env.ExecuteWorkflow(testWorkflow, releaseArgs{
		WorkflowID: workflowID,
		RunID:      runID,
	})

	if !env.IsWorkflowCompleted() {
		t.Fatal("Workflow did not complete")
	}

	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("Workflow failed: %v", err)
	}

	var released int
	if err := env.GetWorkflowResult(&released); err != nil {
		t.Fatalf("Failed to get workflow result: %v", err)
	}

	if released != 3 {
		t.Errorf("Expected to release 3 allocations, released %d", released)
	}

	// Verify allocations were deleted
	var count int
	if err := pool.QueryRow(ctx,
		"SELECT COUNT(*) FROM allocations WHERE workflow_id = $1 AND run_id = $2",
		workflowID, runID).Scan(&count); err != nil {
		t.Fatalf("Failed to query allocations: %v", err)
	}
	if count != 0 {
		t.Errorf("Expected 0 allocations for released workflow, found %d", count)
	}

	// Verify other workflow's allocation still exists
	if err := pool.QueryRow(ctx,
		"SELECT COUNT(*) FROM allocations WHERE workflow_id = 'other-workflow'").Scan(&count); err != nil {
		t.Fatalf("Failed to query other allocations: %v", err)
	}
	if count != 1 {
		t.Errorf("Expected 1 allocation for other workflow, found %d", count)
	}
}

func TestListClaimsActivity(t *testing.T) {
	t.Parallel()

	pool := dbtest.NewMaestroTestDB(t)
	w := worker.NewMockWorker()

	module, err := New(&ModuleConfig{}, w, pool, slogt.New(t))
	if err != nil {
		t.Fatalf("Failed to create module: %v", err)
	}

	// Create test workflow
	testWorkflow := func(ctx workflow.Context, args listClaimsArgs) ([]ClaimInfo, error) {
		result, err := module.listClaimsFn(ctx, args).Get(ctx)
		if err != nil {
			return nil, err
		}
		return result.Claims, nil
	}

	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()

	// Register the activity with the same name as temporalutil.RegisterActivity uses
	env.RegisterActivityWithOptions(module.listClaimsActivity, activity.RegisterOptions{
		Name: "claim/list_claims",
	})

	ctx := context.Background()

	// Create test allocations
	testData := []struct {
		workflowID string
		runID      string
		pool       string
	}{
		{"wf1", "run1", "poolA"},
		{"wf2", "run2", "poolB"},
		{"wf3", "run3", "poolA"},
	}

	for _, td := range testData {
		if _, err := pool.Exec(ctx,
			"INSERT INTO allocations (pool_name, workflow_id, run_id, count) VALUES ($1, $2, $3, 1)",
			td.pool, td.workflowID, td.runID); err != nil {
			t.Fatalf("Failed to insert test allocation: %v", err)
		}
	}

	// Test listing claims
	env.ExecuteWorkflow(testWorkflow, listClaimsArgs{Limit: 10})

	if !env.IsWorkflowCompleted() {
		t.Fatal("Workflow did not complete")
	}

	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("Workflow failed: %v", err)
	}

	var claims []ClaimInfo
	if err := env.GetWorkflowResult(&claims); err != nil {
		t.Fatalf("Failed to get workflow result: %v", err)
	}

	if len(claims) != 3 {
		t.Errorf("Expected 3 claims, got %d", len(claims))
	}

	// Verify claim data
	for i, claim := range claims {
		if claim.WorkflowID != testData[i].workflowID {
			t.Errorf("Claim %d: expected workflow_id %s, got %s", i, testData[i].workflowID, claim.WorkflowID)
		}
		if claim.RunID != testData[i].runID {
			t.Errorf("Claim %d: expected run_id %s, got %s", i, testData[i].runID, claim.RunID)
		}
		if claim.Pool != testData[i].pool {
			t.Errorf("Claim %d: expected pool %s, got %s", i, testData[i].pool, claim.Pool)
		}
		if claim.Count != 1 {
			t.Errorf("Claim %d: expected count 1, got %d", i, claim.Count)
		}
	}
}

func TestReleaseClaimActivity(t *testing.T) {
	t.Parallel()

	pool := dbtest.NewMaestroTestDB(t)
	w := worker.NewMockWorker()

	module, err := New(&ModuleConfig{}, w, pool, slogt.New(t))
	if err != nil {
		t.Fatalf("Failed to create module: %v", err)
	}

	// Create test workflow
	testWorkflow := func(ctx workflow.Context, args releaseClaimArgs) (bool, error) {
		result, err := module.releaseClaimFn(ctx, args).Get(ctx)
		if err != nil {
			return false, err
		}
		return result.Released, nil
	}

	// Test with non-existent claim directly using the activity
	ctx := context.Background()
	result, activityErr := module.releaseClaimActivity(ctx, releaseClaimArgs{ClaimID: 99999})
	if activityErr != nil {
		t.Fatalf("releaseClaimActivity failed for non-existent claim: %v", activityErr)
	}
	if result.Released {
		t.Error("Expected non-existent claim to not be released")
	}

	// Now test with workflow
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()

	// Register the activity with the same name as temporalutil.RegisterActivity uses
	env.RegisterActivityWithOptions(module.releaseClaimActivity, activity.RegisterOptions{
		Name: "claim/release_claim",
	})

	// Create test allocations
	var claimID1, claimID2 int
	if err := pool.QueryRow(ctx,
		"INSERT INTO allocations (pool_name, workflow_id, run_id, count) VALUES ($1, $2, $3, 1) RETURNING id",
		"poolA", "wf1", "run1").Scan(&claimID1); err != nil {
		t.Fatalf("Failed to insert allocation 1: %v", err)
	}

	if err := pool.QueryRow(ctx,
		"INSERT INTO allocations (pool_name, workflow_id, run_id, count) VALUES ($1, $2, $3, 1) RETURNING id",
		"poolB", "wf2", "run2").Scan(&claimID2); err != nil {
		t.Fatalf("Failed to insert allocation 2: %v", err)
	}

	// Test releasing a specific claim
	env.ExecuteWorkflow(testWorkflow, releaseClaimArgs{ClaimID: claimID1})

	if !env.IsWorkflowCompleted() {
		t.Fatal("Workflow did not complete")
	}

	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("Workflow failed: %v", err)
	}

	var released bool
	if err := env.GetWorkflowResult(&released); err != nil {
		t.Fatalf("Failed to get workflow result: %v", err)
	}

	if !released {
		t.Error("Expected claim to be released")
	}

	// Verify only the specific claim was deleted
	var count int
	if err := pool.QueryRow(ctx, "SELECT COUNT(*) FROM allocations WHERE id = $1", claimID1).Scan(&count); err != nil {
		t.Fatalf("Failed to query allocations: %v", err)
	}
	if count != 0 {
		t.Error("Expected claim 1 to be deleted")
	}

	// Verify other claim still exists
	if err := pool.QueryRow(ctx, "SELECT COUNT(*) FROM allocations WHERE id = $1", claimID2).Scan(&count); err != nil {
		t.Fatalf("Failed to query allocations: %v", err)
	}
	if count != 1 {
		t.Error("Expected claim 2 to still exist")
	}
}
