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
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func insertScriptWorkflowRun(ctx context.Context, t *testing.T, pool *pgxpool.Pool, workflowID, scriptName, status string, workflowName *string) {
	t.Helper()
	_, err := pool.Exec(ctx, `
		INSERT INTO script_workflow_runs
			(workflow_id, run_id, script_name, script_sha256, started_at, status, indexed_by_version, tenant_uuid, workflow_name)
		VALUES
			($1, $2, $3, '', $4, $5, 1, '00000000-0000-0000-0000-000000000001', $6)
	`, workflowID, workflowID+"-run", scriptName, time.Now(), status, workflowName)
	if err != nil {
		t.Fatalf("insertScriptWorkflowRun: %v", err)
	}
}

func strPtr(s string) *string { return &s }

func TestRunningWorkflowCountsByType(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		setup func(ctx context.Context, t *testing.T, pool *pgxpool.Pool)
		want  []WorkflowScriptCount
	}{
		{
			name:  "empty table returns empty slice",
			setup: func(_ context.Context, _ *testing.T, _ *pgxpool.Pool) {},
			want:  []WorkflowScriptCount{},
		},
		{
			name: "counts running workflows grouped by script name descending",
			setup: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				insertScriptWorkflowRun(ctx, t, pool, "wf-bf-1", "breakfix.star", "RUNNING", nil)
				insertScriptWorkflowRun(ctx, t, pool, "wf-bf-2", "breakfix.star", "RUNNING", nil)
				insertScriptWorkflowRun(ctx, t, pool, "wf-bf-3", "breakfix.star", "RUNNING", nil)
				insertScriptWorkflowRun(ctx, t, pool, "wf-sniff-1", "sniff_nccl.star", "RUNNING", nil)
				insertScriptWorkflowRun(ctx, t, pool, "wf-sniff-2", "sniff_nccl.star", "RUNNING", nil)
			},
			want: []WorkflowScriptCount{
				{ScriptName: "breakfix.star", Count: 3},
				{ScriptName: "sniff_nccl.star", Count: 2},
			},
		},
		{
			name: "excludes non-running statuses",
			setup: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				insertScriptWorkflowRun(ctx, t, pool, "wf-run", "breakfix.star", "RUNNING", nil)
				insertScriptWorkflowRun(ctx, t, pool, "wf-done", "breakfix.star", "COMPLETED", nil)
				insertScriptWorkflowRun(ctx, t, pool, "wf-fail", "breakfix.star", "FAILED", nil)
			},
			want: []WorkflowScriptCount{
				{ScriptName: "breakfix.star", Count: 1},
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			pool := dbtest.NewMaestroTestDB(t)
			tt.setup(ctx, t, pool)

			mod := &Module{pool: pool, logger: slogt.New(t)}
			got, err := mod.runningWorkflowCountsByScript(ctx)
			if err != nil {
				t.Fatalf("runningWorkflowCountsByScript() error = %v", err)
			}

			if len(got) != len(tt.want) {
				t.Fatalf("got %d rows, want %d: %+v", len(got), len(tt.want), got)
			}
			for i, w := range tt.want {
				if got[i] != w {
					t.Errorf("row[%d] = %+v, want %+v", i, got[i], w)
				}
			}
		})
	}
}

func TestRunningWorkflowCountsByFunction(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		setup func(ctx context.Context, t *testing.T, pool *pgxpool.Pool)
		want  []WorkflowNameCount
	}{
		{
			name:  "empty table returns empty slice",
			setup: func(_ context.Context, _ *testing.T, _ *pgxpool.Pool) {},
			want:  []WorkflowNameCount{},
		},
		{
			name: "counts running workflows grouped by function name descending",
			setup: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				insertScriptWorkflowRun(ctx, t, pool, "wf-1", "breakfix.star", "RUNNING", strPtr("break_fix_entry"))
				insertScriptWorkflowRun(ctx, t, pool, "wf-2", "breakfix.star", "RUNNING", strPtr("break_fix_entry"))
				insertScriptWorkflowRun(ctx, t, pool, "wf-3", "breakfix.star", "RUNNING", strPtr("break_fix_entry"))
				insertScriptWorkflowRun(ctx, t, pool, "wf-4", "sniff_nccl.star", "RUNNING", strPtr("sniff_nccl_validator"))
			},
			want: []WorkflowNameCount{
				{WorkflowName: "break_fix_entry", Count: 3},
				{WorkflowName: "sniff_nccl_validator", Count: 1},
			},
		},
		{
			name: "null workflow_name is excluded",
			setup: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				insertScriptWorkflowRun(ctx, t, pool, "wf-no-name", "breakfix.star", "RUNNING", nil)
			},
			want: []WorkflowNameCount{},
		},
		{
			name: "excludes non-running statuses",
			setup: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				insertScriptWorkflowRun(ctx, t, pool, "wf-run", "breakfix.star", "RUNNING", strPtr("break_fix_entry"))
				insertScriptWorkflowRun(ctx, t, pool, "wf-done", "breakfix.star", "COMPLETED", strPtr("break_fix_entry"))
			},
			want: []WorkflowNameCount{
				{WorkflowName: "break_fix_entry", Count: 1},
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			pool := dbtest.NewMaestroTestDB(t)
			tt.setup(ctx, t, pool)

			mod := &Module{pool: pool, logger: slogt.New(t)}
			got, err := mod.runningWorkflowCountsByWorkflowName(ctx)
			if err != nil {
				t.Fatalf("runningWorkflowCountsByWorkflowName() error = %v", err)
			}

			if len(got) != len(tt.want) {
				t.Fatalf("got %d rows, want %d: %+v", len(got), len(tt.want), got)
			}
			for i, w := range tt.want {
				if got[i] != w {
					t.Errorf("row[%d] = %+v, want %+v", i, got[i], w)
				}
			}
		})
	}
}
