// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// PipelineState is empty for a pipeline nothing schedules
type PipelineState string

const (
	PipelineStateOK     PipelineState = "OK"
	PipelineStateFailed PipelineState = "FAILED"
	PipelineStatePaused PipelineState = "PAUSED"
)

// PipelineStateRecord has no state or times until the check has judged the pipeline
type PipelineStateRecord struct {
	PipelineRegistration
	State     PipelineState
	Reason    string
	Since     *time.Time
	CheckedAt *time.Time
}

func ListPipelineStates(ctx context.Context, db pgConn) ([]PipelineStateRecord, error) {
	tenantUUID, err := resolveTenantFromContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("list pipeline states: %w", err)
	}
	rows, err := db.Query(ctx, `
		SELECT script_name, entrypoint_name, name, COALESCE(state, ''), COALESCE(state_reason, ''),
		       state_since, state_checked_at
		FROM screentest_pipelines
		WHERE tenant_uuid = @tenant_uuid
		ORDER BY name`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		return nil, fmt.Errorf("list pipeline states: %w", err)
	}
	records, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (PipelineStateRecord, error) {
		var r PipelineStateRecord
		return r, row.Scan(&r.Scope.ScriptName, &r.Scope.EntrypointName, &r.Name, &r.State, &r.Reason, &r.Since, &r.CheckedAt)
	})
	if err != nil {
		return nil, fmt.Errorf("list pipeline states: %w", err)
	}
	return records, nil
}

// RecordPipelineState leaves updated_at alone, since that column dates the registration
func RecordPipelineState(ctx context.Context, db pgConn, scope PipelineScope, state PipelineState, reason string) error {
	tenantUUID, err := resolveTenantFromContext(ctx)
	if err != nil {
		return fmt.Errorf("record pipeline %s/%s state: %w", scope.ScriptName, scope.EntrypointName, err)
	}
	if _, err = db.Exec(ctx, `
		UPDATE screentest_pipelines
		SET state = @state,
		    state_reason = @reason,
		    state_since = CASE WHEN state IS DISTINCT FROM @state THEN NOW() ELSE state_since END,
		    state_checked_at = NOW()
		WHERE tenant_uuid = @tenant_uuid AND script_name = @script_name AND entrypoint_name = @entrypoint_name`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID, "script_name": scope.ScriptName, "entrypoint_name": scope.EntrypointName,
			"state": string(state), "reason": reason,
		}); err != nil {
		return fmt.Errorf("record pipeline %s/%s state: %w", scope.ScriptName, scope.EntrypointName, err)
	}
	return nil
}

func ClearPipelineState(ctx context.Context, db pgConn, scope PipelineScope) error {
	tenantUUID, err := resolveTenantFromContext(ctx)
	if err != nil {
		return fmt.Errorf("clear pipeline %s/%s state: %w", scope.ScriptName, scope.EntrypointName, err)
	}
	if _, err = db.Exec(ctx, `
		UPDATE screentest_pipelines
		SET state = NULL, state_reason = NULL, state_since = NULL, state_checked_at = NULL
		WHERE tenant_uuid = @tenant_uuid AND script_name = @script_name AND entrypoint_name = @entrypoint_name
		  AND state IS NOT NULL`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "script_name": scope.ScriptName, "entrypoint_name": scope.EntrypointName}); err != nil {
		return fmt.Errorf("clear pipeline %s/%s state: %w", scope.ScriptName, scope.EntrypointName, err)
	}
	return nil
}
