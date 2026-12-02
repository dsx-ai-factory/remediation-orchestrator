// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type loadScreenTestRunArgs struct {
	ID         string
	RequestID  string
	WorkflowID string
	RunID      string
	StartedAt  time.Time
}

func (m *Module) loadScreenTestRun(ctx context.Context, args loadScreenTestRunArgs) (*screenTestRequestOptions, error) {
	id, err := uuid.Parse(args.ID)
	if err != nil {
		return nil, invalidRun("invalid screen test run ID", err)
	}
	requestID, err := uuid.Parse(args.RequestID)
	if err != nil {
		return nil, invalidRun("invalid screen test request ID", err)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	request, err := m.loadScreenTestRequest(ctx, tenantUUID, requestID)
	if err != nil {
		return nil, err
	}
	var pinnedID *uuid.UUID
	if err = m.pool.QueryRow(ctx, `SELECT script_id FROM screentestfact_runs
			WHERE tenant_uuid = $1 AND id = $2 AND request_id = $3 AND workflow_id = $4
			AND (run_id IS NULL OR run_id = $5)
			AND completed_at IS NULL`, tenantUUID, id, requestID, args.WorkflowID, args.RunID).Scan(&pinnedID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, invalidRun("screen test run is finished or does not match this workflow", err)
		}
		return nil, err
	}
	if pinnedID == nil {
		pinnedID = request.Options.ScriptID
	}
	if m.store == nil {
		return nil, fmt.Errorf("screen test script store is not configured")
	}
	var script *scriptrt.Script
	if pinnedID == nil {
		script, err = m.store.GetLatestVersionOfScript(ctx, request.Options.ScriptName)
	} else {
		script, err = m.store.GetScript(ctx, *pinnedID)
	}
	if errors.Is(err, store.ErrRowNotFound) {
		return nil, invalidRun("screen test script was not found", err)
	}
	if err != nil {
		return nil, fmt.Errorf("load screen test script: %w", err)
	}
	if script == nil || script.Name != request.Options.ScriptName || script.TenantUUID != tenantUUID {
		return nil, invalidRun("screen test script does not match the request", nil)
	}
	// Keep the first resolved revision across activity retries. The request stays immutable.
	err = m.pool.QueryRow(ctx, `UPDATE screentestfact_runs
		SET script_id = COALESCE(script_id, $5), run_id = COALESCE(run_id, $6),
		    status = 'RUNNING', started_at = COALESCE(started_at, $7)
		WHERE tenant_uuid = $1 AND id = $2 AND request_id = $3 AND workflow_id = $4
		AND (run_id IS NULL OR run_id = $6) AND completed_at IS NULL
		RETURNING script_id`, tenantUUID, id, requestID, args.WorkflowID, script.ID, args.RunID, args.StartedAt).Scan(&pinnedID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, invalidRun("screen test run is finished or does not match this workflow", err)
	}
	if err != nil {
		return nil, fmt.Errorf("record screen test start: %w", err)
	}
	request.Options.ScriptID = pinnedID
	return request, nil
}

func (m *Module) updateScreenTestRun(ctx context.Context, state RunState) (*struct{}, error) {
	id, err := uuid.Parse(state.ID)
	if err != nil {
		return nil, invalidRun("invalid screen test run ID", err)
	}
	requestID, err := uuid.Parse(state.RequestID)
	if err != nil {
		return nil, invalidRun("invalid screen test request ID", err)
	}
	switch state.Status {
	case RunStatusRunning, RunStatusCompleted, RunStatusFailed, RunStatusCanceled:
	default:
		return nil, invalidRun("invalid screen test run status", nil)
	}
	var outcome []byte
	if state.Outcome != nil {
		outcome, err = json.Marshal(state.Outcome)
		if err != nil {
			return nil, fmt.Errorf("encode screen test outcome: %w", err)
		}
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	updated, err := m.pool.Exec(ctx, `UPDATE screentestfact_runs
		SET run_id = COALESCE(run_id, NULLIF($5, '')),
		    test_workflow_id = COALESCE(test_workflow_id, NULLIF($6, '')),
		    test_run_id = COALESCE(test_run_id, NULLIF($7, '')),
		    script_id = COALESCE(script_id, $12),
		    status = CASE WHEN completed_at IS NULL THEN $8 ELSE status END,
		    outcome = CASE WHEN completed_at IS NULL AND $8 <> 'RUNNING' THEN $9 ELSE outcome END,
		    error = CASE WHEN completed_at IS NULL AND $8 <> 'RUNNING' THEN $10 ELSE error END,
		    started_at = COALESCE(started_at, $11),
		    completed_at = CASE WHEN completed_at IS NULL AND $8 <> 'RUNNING' THEN now() ELSE completed_at END
		WHERE tenant_uuid = $1 AND id = $2 AND request_id = $3 AND workflow_id = $4
		AND (run_id IS NULL OR run_id = $5)`,
		tenantUUID, id, requestID, state.WorkflowID, state.RunID, state.TestWorkflowID, state.TestRunID,
		state.Status, outcome, state.Error, state.StartedAt, state.ScriptID)
	if err != nil {
		return nil, fmt.Errorf("save screen test run state: %w", err)
	}
	if updated.RowsAffected() == 0 {
		return nil, invalidRun("screen test run was not found or belongs to another workflow", nil)
	}
	return &struct{}{}, nil
}

func invalidRun(message string, err error) error {
	return temporal.NewNonRetryableApplicationError(message, "InvalidScreenTestRequest", err)
}
