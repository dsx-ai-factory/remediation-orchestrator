// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package smoketeststore

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const smokeTestColumns = `tenant_uuid, config_id, workflow_id, attempt, module_name, status,
                          message, details_json, evidence_url, run_id,
                          inputs_json, ran_by, ran_at`

// pgxSmokeTestStore implements SmokeTestStore using pgxpool.
type pgxSmokeTestStore struct {
	pool *pgxpool.Pool
}

// NewPGX returns a SmokeTestStore backed by the given pgxpool.
func NewPGX(pool *pgxpool.Pool) SmokeTestStore {
	return &pgxSmokeTestStore{pool: pool}
}

// ranAtArg returns nil if t is zero so that the SQL fallback (now() default on
// insert, prior value on conflict) takes effect; otherwise returns the value.
func ranAtArg(row SmokeTestRow) any {
	if row.RanAt.IsZero() {
		return nil
	}
	return row.RanAt
}

func (s *pgxSmokeTestStore) BeginDispatch(ctx context.Context, row SmokeTestRow) (SmokeTestRow, error) {
	dispatch, err := scanRow(s.pool.QueryRow(ctx, `
		INSERT INTO tenant_module_smoke_tests (
			tenant_uuid, config_id, workflow_id, attempt, module_name, status,
			message, inputs_json, ran_by, ran_at
		) VALUES (
			@tenant_uuid, @config_id, @workflow_id, 1, @module_name, 'pending',
			@message, @inputs_json, @ran_by, now()
		)
		ON CONFLICT (tenant_uuid, config_id, workflow_id) DO UPDATE SET
			attempt = CASE
				WHEN tenant_module_smoke_tests.status = 'pending' THEN tenant_module_smoke_tests.attempt
				ELSE tenant_module_smoke_tests.attempt + 1
			END,
			module_name = CASE
				WHEN tenant_module_smoke_tests.status = 'pending' THEN tenant_module_smoke_tests.module_name
				ELSE EXCLUDED.module_name
			END,
			status = 'pending',
			message = CASE
				WHEN tenant_module_smoke_tests.status = 'pending' THEN tenant_module_smoke_tests.message
				ELSE EXCLUDED.message
			END,
			details_json = CASE
				WHEN tenant_module_smoke_tests.status = 'pending' THEN tenant_module_smoke_tests.details_json
				ELSE NULL
			END,
			evidence_url = CASE
				WHEN tenant_module_smoke_tests.status = 'pending' THEN tenant_module_smoke_tests.evidence_url
				ELSE NULL
			END,
			run_id = CASE
				WHEN tenant_module_smoke_tests.status = 'pending' THEN tenant_module_smoke_tests.run_id
				ELSE NULL
			END,
			inputs_json = CASE
				WHEN tenant_module_smoke_tests.status = 'pending' THEN tenant_module_smoke_tests.inputs_json
				ELSE EXCLUDED.inputs_json
			END,
			ran_by = CASE
				WHEN tenant_module_smoke_tests.status = 'pending' THEN tenant_module_smoke_tests.ran_by
				ELSE EXCLUDED.ran_by
			END,
			ran_at = CASE
				WHEN tenant_module_smoke_tests.status = 'pending' THEN tenant_module_smoke_tests.ran_at
				ELSE now()
			END,
			updated_at = now()
		RETURNING `+smokeTestColumns,
		pgx.NamedArgs{
			"tenant_uuid": row.TenantUUID,
			"config_id":   row.ConfigID,
			"workflow_id": row.WorkflowID,
			"module_name": row.ModuleName,
			"message":     row.Message,
			"inputs_json": row.InputsJSON,
			"ran_by":      row.RanBy,
		},
	))
	if err != nil {
		return SmokeTestRow{}, fmt.Errorf("failed to begin smoke test dispatch: %w", err)
	}
	return dispatch, nil
}

func (s *pgxSmokeTestStore) Upsert(ctx context.Context, row SmokeTestRow) error {
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO tenant_module_smoke_tests (
			tenant_uuid, config_id, workflow_id, attempt, module_name, status,
			message, details_json, evidence_url, run_id,
			inputs_json, ran_by, ran_at
		) VALUES (
			@tenant_uuid, @config_id, @workflow_id, @attempt, @module_name, @status,
			@message, @details_json, @evidence_url, @run_id,
			@inputs_json, @ran_by, COALESCE(@ran_at, now())
		)
		ON CONFLICT (tenant_uuid, config_id, workflow_id) DO UPDATE SET
			attempt = @attempt,
			module_name = EXCLUDED.module_name,
			status = EXCLUDED.status,
			message = EXCLUDED.message,
			details_json = EXCLUDED.details_json,
			evidence_url = EXCLUDED.evidence_url,
			run_id = EXCLUDED.run_id,
			inputs_json = EXCLUDED.inputs_json,
			ran_by = EXCLUDED.ran_by,
			ran_at = COALESCE(@ran_at, tenant_module_smoke_tests.ran_at),
			updated_at = now()
		WHERE tenant_module_smoke_tests.attempt = EXCLUDED.attempt`,
		pgx.NamedArgs{
			"tenant_uuid":  row.TenantUUID,
			"config_id":    row.ConfigID,
			"workflow_id":  row.WorkflowID,
			"attempt":      row.Attempt,
			"module_name":  row.ModuleName,
			"status":       row.Status,
			"message":      row.Message,
			"details_json": row.DetailsJSON,
			"evidence_url": row.EvidenceURL,
			"run_id":       row.RunID,
			"inputs_json":  row.InputsJSON,
			"ran_by":       row.RanBy,
			"ran_at":       ranAtArg(row),
		},
	)
	if err != nil {
		return fmt.Errorf("failed to upsert smoke test row: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrAttemptSuperseded
	}
	return nil
}

func scanRow(r pgx.Row) (SmokeTestRow, error) {
	var row SmokeTestRow
	err := r.Scan(
		&row.TenantUUID, &row.ConfigID, &row.WorkflowID, &row.Attempt, &row.ModuleName, &row.Status,
		&row.Message, &row.DetailsJSON, &row.EvidenceURL, &row.RunID,
		&row.InputsJSON, &row.RanBy, &row.RanAt,
	)
	return row, err
}

func scanCollectable(r pgx.CollectableRow) (SmokeTestRow, error) {
	return scanRow(r)
}

func (s *pgxSmokeTestStore) Get(ctx context.Context, tenantUUID string, configID int64, workflowID string) (SmokeTestRow, error) {
	row, err := scanRow(s.pool.QueryRow(ctx, `
		SELECT `+smokeTestColumns+`
		FROM tenant_module_smoke_tests
		WHERE tenant_uuid = @tenant_uuid AND config_id = @config_id AND workflow_id = @workflow_id`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"config_id":   configID,
			"workflow_id": workflowID,
		},
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return SmokeTestRow{}, ErrNotFound
	}
	if err != nil {
		return SmokeTestRow{}, fmt.Errorf("failed to get smoke test row: %w", err)
	}
	return row, nil
}

func (s *pgxSmokeTestStore) ListForConfig(ctx context.Context, tenantUUID string, configID int64) ([]SmokeTestRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+smokeTestColumns+`
		FROM tenant_module_smoke_tests
		WHERE tenant_uuid = @tenant_uuid AND config_id = @config_id
		ORDER BY workflow_id ASC`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"config_id":   configID,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("failed to list smoke test rows: %w", err)
	}
	return pgx.CollectRows(rows, scanCollectable)
}
