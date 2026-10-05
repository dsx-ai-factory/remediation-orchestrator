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
	"errors"
	"fmt"
	"hash/fnv"
	"strings"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

// Activity argument and result types
type (
	upToArgs struct {
		Limit   int
		Pool    string
		Durable *durableClaimArgs `json:",omitempty"`
	}
	upToResult struct {
		Success bool
	}

	releaseArgs struct {
		WorkflowID string
		RunID      string
	}
	releaseResult struct {
		Released int
	}

	listClaimsArgs struct {
		Limit int
	}
	listClaimsResult struct {
		Claims []ClaimInfo
	}

	checkWorkflowIsRunningArgs struct {
		WorkflowID string
		RunID      string
	}
	checkWorkflowIsRunningResult struct {
		IsRunning bool
	}

	releaseClaimArgs struct {
		ClaimID int
	}
	releaseClaimResult struct {
		Released bool
	}
)

// ClaimInfo represents a claim in the database
type ClaimInfo struct {
	ID         int
	WorkflowID string
	RunID      string
	Pool       string
	Count      int
}

// upToActivity attempts to claim 1 resource if doing so would keep total claims under the limit
func (m *Module) upToActivity(ctx context.Context, args upToArgs) (*upToResult, error) {
	if args.Durable != nil && !m.config.EnableDurableClaims {
		return nil, temporal.NewNonRetryableApplicationError("durable claims are disabled", "claim_disabled", nil)
	}
	info := activity.GetInfo(ctx)
	decision, err := (&claimStore{pool: m.pool}).tryAcquire(ctx, args, claimOwner{
		WorkflowID: info.WorkflowExecution.ID, RunID: info.WorkflowExecution.RunID,
	})
	if err != nil {
		if errors.Is(err, errClaimInvalid) || errors.Is(err, errClaimIdentityMismatch) {
			return nil, temporal.NewNonRetryableApplicationError(err.Error(), "claim_invalid", err)
		}
		return nil, err
	}
	if args.Durable != nil && decision != claimAcquired {
		return nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("durable claim denied: %s", decision), "claim_denied", nil)
	}
	return &upToResult{Success: decision == claimAcquired}, nil
}

// hashPoolName generates a consistent int64 hash for use as an advisory lock ID
func hashPoolName(pool string) int64 {
	h := fnv.New64a()
	h.Write([]byte(pool))
	hash := h.Sum64()
	return int64(hash)
}

// releaseActivity releases all allocations for a workflow
func (m *Module) releaseActivity(ctx context.Context, args releaseArgs) (*releaseResult, error) {
	result, err := m.pool.Exec(ctx, `
		DELETE FROM allocations 
		WHERE workflow_id = $1 AND run_id = $2
	`, args.WorkflowID, args.RunID)
	if err != nil {
		return nil, fmt.Errorf("failed to release allocations: %w", err)
	}

	return &releaseResult{Released: int(result.RowsAffected())}, nil
}

// listClaimsActivity lists all active claims
func (m *Module) listClaimsActivity(ctx context.Context, args listClaimsArgs) (*listClaimsResult, error) {
	limit := args.Limit
	if limit <= 0 {
		limit = 1000
	}

	rows, err := m.pool.Query(ctx, `
		SELECT id, workflow_id, run_id, pool_name, count 
		FROM allocations
		ORDER BY created_at
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query allocations: %w", err)
	}
	defer rows.Close()

	var claims []ClaimInfo
	for rows.Next() {
		var claim ClaimInfo
		if err := rows.Scan(&claim.ID, &claim.WorkflowID, &claim.RunID, &claim.Pool, &claim.Count); err != nil {
			m.logger.Warn("Failed to scan claim", "error", err)
			continue
		}
		claims = append(claims, claim)
	}

	return &listClaimsResult{Claims: claims}, nil
}

// checkWorkflowIsRunningActivity checks if a workflow is still running in Temporal
func (m *Module) checkWorkflowIsRunningActivity(ctx context.Context, args checkWorkflowIsRunningArgs) (*checkWorkflowIsRunningResult, error) {
	resp, err := activity.GetClient(ctx).DescribeWorkflowExecution(ctx, args.WorkflowID, args.RunID)
	if err != nil {
		// Check if it's specifically a "not found" error or invalid RunID
		if errors.Is(err, &temporal.UnknownExternalWorkflowExecutionError{}) ||
			strings.Contains(err.Error(), "Invalid RunId") ||
			strings.Contains(err.Error(), "workflow not found") {
			return &checkWorkflowIsRunningResult{IsRunning: false}, nil
		}
		// For other errors, we assume the workflow might be running (fail open)
		m.logger.Warn("Error checking workflow status",
			"workflow_id", args.WorkflowID,
			"run_id", args.RunID,
			"error", err)
		return &checkWorkflowIsRunningResult{IsRunning: true}, nil
	}

	// Check if the workflow is in a running state
	// Only consider the workflow as "running" if it's still executing
	isRunning := resp.WorkflowExecutionInfo.Status == enums.WORKFLOW_EXECUTION_STATUS_RUNNING

	return &checkWorkflowIsRunningResult{IsRunning: isRunning}, nil
}

// releaseClaimActivity releases a specific claim by ID
func (m *Module) releaseClaimActivity(ctx context.Context, args releaseClaimArgs) (*releaseClaimResult, error) {
	result, err := m.pool.Exec(ctx, `
		DELETE FROM allocations 
		WHERE id = $1
	`, args.ClaimID)
	if err != nil {
		return nil, fmt.Errorf("failed to release claim %d: %w", args.ClaimID, err)
	}

	return &releaseClaimResult{Released: result.RowsAffected() > 0}, nil
}
