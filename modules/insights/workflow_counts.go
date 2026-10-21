// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// WorkflowScriptCount is one row of the running-workflow breakdown by script name.
type WorkflowScriptCount struct {
	ScriptName string `db:"script_name" json:"script_name"`
	Count      int    `db:"count"       json:"count"`
}

// WorkflowNameCount is one row of the running-workflow breakdown by
// workflow function name (the name passed to register_workflow).
type WorkflowNameCount struct {
	WorkflowName string `db:"workflow_name" json:"workflow_name"`
	Count        int    `db:"count"         json:"count"`
}

const runningWorkflowCountsByScriptQuery = `
    SELECT script_name, COUNT(*) AS count
    FROM script_workflow_runs
    WHERE status = 'RUNNING'
      AND tenant_uuid = @tenant_uuid
    GROUP BY script_name
    ORDER BY count DESC
`

const runningWorkflowCountsByWorkflowNameQuery = `
    SELECT workflow_name, COUNT(*) AS count
    FROM script_workflow_runs
    WHERE status = 'RUNNING'
      AND workflow_name IS NOT NULL
      AND tenant_uuid = @tenant_uuid
    GROUP BY workflow_name
    ORDER BY count DESC
`

func (mod *Module) runningWorkflowCountsByScript(ctx context.Context) ([]WorkflowScriptCount, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := mod.pool.Query(ctx, runningWorkflowCountsByScriptQuery, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
	})
	if err != nil {
		return nil, fmt.Errorf("query running workflow counts by script: %w", err)
	}
	counts, err := pgx.CollectRows(rows, pgx.RowToStructByName[WorkflowScriptCount])
	if err != nil {
		return nil, fmt.Errorf("collect running workflow counts by script: %w", err)
	}
	return counts, nil
}

func (mod *Module) runningWorkflowCountsByWorkflowName(ctx context.Context) ([]WorkflowNameCount, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := mod.pool.Query(ctx, runningWorkflowCountsByWorkflowNameQuery, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
	})
	if err != nil {
		return nil, fmt.Errorf("query running workflow counts by workflow name: %w", err)
	}
	counts, err := pgx.CollectRows(rows, pgx.RowToStructByName[WorkflowNameCount])
	if err != nil {
		return nil, fmt.Errorf("collect running workflow counts by workflow name: %w", err)
	}
	return counts, nil
}
