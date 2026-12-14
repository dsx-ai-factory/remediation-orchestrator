// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/orchestration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type createScreenTestRunArgs struct {
	ID         string
	Context    callbackExecution
	WorkflowID string
	RunID      string
	Options    screenTestLaunchOptions
}

// createScreenTestRunActivity saves the run after its tracking child starts.
// It checks the callback's acceptance and records the propagated caller identity.
// Retrying the same child preserves its original settings and execution IDs.
func (m *Module) createScreenTestRunActivity(ctx context.Context, args createScreenTestRunArgs) (*struct{}, error) {
	id, err := uuid.Parse(args.ID)
	if err != nil {
		return nil, invalidRun("invalid screen test run ID", err)
	}
	if strings.TrimSpace(args.Options.ScriptName) == "" || strings.TrimSpace(args.Options.WorkflowName) == "" {
		return nil, invalidRun("script_name and workflow_name are required", nil)
	}
	args.Options.RequestedBy = ""
	if caller := identity.FromContext(ctx); caller.Valid() {
		args.Options.RequestedBy = caller.ActorID
	}
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		observed, lookupErr := orchestration.NewRunStore(tx).GetForUpdate(ctx, ModuleName, args.Context.WorkflowID)
		if errors.Is(lookupErr, orchestration.ErrRunNotFound) {
			return invalidFact("screen test callback was not found", lookupErr)
		}
		if lookupErr != nil {
			return lookupErr
		}
		if observed.IngestionState != orchestration.Accepted || observed.TemporalRunID == nil {
			return invalidFact("accept this fact before starting a screen test", nil)
		}
		if *observed.TemporalRunID != args.Context.RunID {
			return invalidFact("screen test belongs to another callback execution", nil)
		}
		insertErr := tx.QueryRow(ctx, `INSERT INTO screentestfact_runs
			(tenant_uuid, id, callback_workflow_id, workflow_id, run_id, options)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (tenant_uuid, id) DO UPDATE
			SET id = EXCLUDED.id
			WHERE screentestfact_runs.callback_workflow_id = EXCLUDED.callback_workflow_id
			  AND screentestfact_runs.workflow_id = EXCLUDED.workflow_id
			  AND screentestfact_runs.run_id = EXCLUDED.run_id
			  AND screentestfact_runs.options = EXCLUDED.options
			RETURNING id`, observed.TenantUUID, id, args.Context.WorkflowID,
			args.WorkflowID, args.RunID, args.Options).Scan(&id)
		if errors.Is(insertErr, pgx.ErrNoRows) {
			return invalidRun("this run already exists with different launch settings or execution", insertErr)
		}
		return insertErr
	})
	if err != nil {
		return nil, err
	}
	return &struct{}{}, nil
}

type loadScreenTestRunArgs struct {
	ID         string
	WorkflowID string
	RunID      string
	StartedAt  time.Time
}

// loadScreenTestRunActivity is the activity that prepares a saved run for runScreenTest.
// It pins the script revision and records the start time.
// Retries keep the first revision and start time.
func (m *Module) loadScreenTestRunActivity(ctx context.Context, args loadScreenTestRunArgs) (*screenTestLaunchOptions, error) {
	id, err := uuid.Parse(args.ID)
	if err != nil {
		return nil, invalidRun("invalid screen test run ID", err)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	var pinnedID *uuid.UUID
	var options screenTestLaunchOptions
	if err = m.pool.QueryRow(ctx, `SELECT options, script_id FROM screentestfact_runs
			WHERE tenant_uuid = $1 AND id = $2 AND workflow_id = $3
			AND run_id = $4 AND completed_at IS NULL`,
		tenantUUID, id, args.WorkflowID, args.RunID).Scan(&options, &pinnedID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, invalidRun("screen test run is finished or does not match this workflow", err)
		}
		return nil, err
	}
	if m.store == nil {
		return nil, fmt.Errorf("screen test script store is not configured")
	}
	var script *scriptrt.Script
	if pinnedID == nil {
		script, err = m.store.GetLatestVersionOfScript(ctx, options.ScriptName)
	} else {
		script, err = m.store.GetScript(ctx, *pinnedID)
	}
	if errors.Is(err, store.ErrRowNotFound) {
		return nil, invalidRun("screen test script was not found", err)
	}
	if err != nil {
		return nil, fmt.Errorf("load screen test script: %w", err)
	}
	if script == nil || script.Name != options.ScriptName || script.TenantUUID != tenantUUID {
		return nil, invalidRun("screen test script does not match the run settings", nil)
	}
	// Keep the first resolved revision across activity retries.
	err = m.pool.QueryRow(ctx, `UPDATE screentestfact_runs
		SET script_id = COALESCE(script_id, $4),
		    status = 'RUNNING', started_at = COALESCE(started_at, $6)
		WHERE tenant_uuid = $1 AND id = $2 AND workflow_id = $3
		AND run_id = $5 AND completed_at IS NULL
		RETURNING script_id`, tenantUUID, id, args.WorkflowID, script.ID, args.RunID, args.StartedAt).Scan(&pinnedID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, invalidRun("screen test run is finished or does not match this workflow", err)
	}
	if err != nil {
		return nil, fmt.Errorf("record screen test start: %w", err)
	}
	options.ScriptID = pinnedID
	return &options, nil
}

// updateScreenTestRunActivity is the activity runScreenTest uses to save execution IDs,
// status, and the test result. A completed run keeps its original outcome and
// completion time across retries.
func (m *Module) updateScreenTestRunActivity(ctx context.Context, state RunState) (*struct{}, error) {
	id, err := uuid.Parse(state.ID)
	if err != nil {
		return nil, invalidRun("invalid screen test run ID", err)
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
		SET test_workflow_id = COALESCE(test_workflow_id, NULLIF($5, '')),
		    test_run_id = COALESCE(test_run_id, NULLIF($6, '')),
		    script_id = COALESCE(script_id, $11),
		    status = CASE WHEN completed_at IS NULL THEN $7 ELSE status END,
		    outcome = CASE WHEN completed_at IS NULL AND $7 <> 'RUNNING' THEN $8 ELSE outcome END,
		    error = CASE WHEN completed_at IS NULL AND $7 <> 'RUNNING' THEN $9 ELSE error END,
		    started_at = COALESCE(started_at, $10),
		    completed_at = CASE WHEN completed_at IS NULL AND $7 <> 'RUNNING' THEN now() ELSE completed_at END
		WHERE tenant_uuid = $1 AND id = $2 AND workflow_id = $3
		AND run_id = $4`,
		tenantUUID, id, state.WorkflowID, state.RunID, state.TestWorkflowID, state.TestRunID,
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
	return temporal.NewNonRetryableApplicationError(message, "InvalidScreenTestRun", err)
}
