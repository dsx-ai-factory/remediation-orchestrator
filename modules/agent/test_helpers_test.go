// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agent

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func insertAgentRun(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, run AgentRunRow) int64 {
	t.Helper()

	var agentRunID int64
	err := pool.QueryRow(t.Context(), `
INSERT INTO agent_runs (
	tenant_uuid, workflow_id, run_id, agent_label, initial_prompt,
	choices, tools, debug_metadata, status, waiting_for_approval, started_at, completed_at,
	final_choice, indexed_by_version, created_at
) VALUES (
	@tenant_uuid, @workflow_id, @run_id, @agent_label, @initial_prompt,
	@choices, @tools, @debug_metadata, @status, @waiting_for_approval, @started_at, @completed_at,
	@final_choice, @indexed_by_version, @created_at
)
RETURNING id`, pgx.NamedArgs{
		"tenant_uuid":          tenantUUID,
		"workflow_id":          run.WorkflowID,
		"run_id":               run.RunID,
		"agent_label":          run.AgentLabel,
		"initial_prompt":       run.InitialPrompt,
		"choices":              run.Choices,
		"tools":                run.Tools,
		"debug_metadata":       run.DebugMetadata,
		"status":               run.Status,
		"waiting_for_approval": run.WaitingForApproval,
		"started_at":           run.StartedAt,
		"completed_at":         run.CompletedAt,
		"final_choice":         run.FinalChoice,
		"indexed_by_version":   run.IndexedByVersion,
		"created_at":           run.CreatedAt,
	}).Scan(&agentRunID)
	if err != nil {
		t.Fatalf("insert Agent run %q: %v", run.RunID, err)
	}
	return agentRunID
}
