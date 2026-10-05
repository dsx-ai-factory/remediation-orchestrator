// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package analysis

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

func (mod *Module) workflowRunIDByWorkflow(ctx context.Context, workflowID, runID string) (int64, error) {
	if mod.dbPool == nil {
		return 0, fmt.Errorf("database pool is not configured")
	}
	workflowID = strings.TrimSpace(workflowID)
	runID = strings.TrimSpace(runID)
	if workflowID == "" || runID == "" {
		return 0, fmt.Errorf("workflow_id and run_id are required")
	}

	var workflowRunID int64
	err := mod.dbPool.QueryRow(ctx, `
		SELECT id
		FROM script_workflow_runs
		WHERE tenant_uuid = @tenant_uuid
		  AND workflow_id = @workflow_id
		  AND run_id = @run_id
	`, tenantWorkflowArgs(ctx, pgx.NamedArgs{
		"workflow_id": workflowID,
		"run_id":      runID,
	})).Scan(&workflowRunID)
	if err != nil {
		return 0, fmt.Errorf("resolve workflow run: %w", err)
	}
	return workflowRunID, nil
}

func (mod *Module) workflowSignalFrameFacts(ctx context.Context, workflow CausalWorkflowRef) (workflowSignalFrameFacts, error) {
	returnedToService, err := mod.workflowExitedBreakfix(ctx, workflow.WorkflowID, workflow.RunID)
	if err != nil {
		return workflowSignalFrameFacts{}, err
	}
	return workflowSignalFrameFacts{ReturnedToService: returnedToService}, nil
}

func (mod *Module) workflowExitedBreakfix(ctx context.Context, workflowID, runID string) (bool, error) {
	if mod.dbPool == nil {
		return false, nil
	}
	workflowID = strings.TrimSpace(workflowID)
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return false, nil
	}
	var exists bool
	err := mod.dbPool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM node_history
			WHERE tenant_uuid = @tenant_uuid
			  AND run_id = @run_id
			  AND (@workflow_id = '' OR workflow_id = @workflow_id)
			  AND event_type = @exited_breakfix
		)
	`, tenantWorkflowArgs(ctx, pgx.NamedArgs{
		"workflow_id":     workflowID,
		"run_id":          runID,
		"exited_breakfix": history.EXITED_BREAKFIX,
	})).Scan(&exists)
	return exists, err
}

func tenantWorkflowArgs(ctx context.Context, args pgx.NamedArgs) pgx.NamedArgs {
	out := pgx.NamedArgs{}
	for k, v := range args {
		out[k] = v
	}
	out["tenant_uuid"] = tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	return out
}
