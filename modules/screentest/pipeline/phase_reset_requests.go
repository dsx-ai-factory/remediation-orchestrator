// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// PhaseResetTarget pins the hardware and its domain even if the hostname moves.
type PhaseResetTarget struct {
	Hostname         string `json:"hostname"`
	DatacenterNodeID string `json:"datacenter_node_id"`
	Domain           string `json:"domain"`
}

// PhaseResetDomain reports coverage against live membership at submission.
type PhaseResetDomain struct {
	Name     string `json:"name"`
	Selected int    `json:"selected"`
	Total    int    `json:"total"`
}

// EnqueuePhaseResetArgs is frozen across retries of the submitting activity.
type EnqueuePhaseResetArgs struct {
	RequestID   uuid.UUID
	Scope       PipelineScope
	Pipeline    string
	Phase       PhaseType
	Targets     []PhaseResetTarget
	Domains     []PhaseResetDomain
	RequestedBy string
}

// PhaseResetRequest retains the original selection alongside the tick's outcome.
type PhaseResetRequest struct {
	EnqueuePhaseResetArgs
	Sequence        int64
	RequestedAt     time.Time
	Status          string
	ProcessedAt     *time.Time
	ProcessingRunID *int64
	Phases          []string
	RejectionReason *string
}

const selectPhaseReset = `SELECT request_id, script_name, entrypoint_name, pipeline, phase, targets, domains,
 requested_by, sequence, requested_at, status, processed_at, processing_run_id, phases, rejection_reason
 FROM screentest_pipeline_phase_reset_requests WHERE tenant_uuid=@tenant_uuid AND request_id=@request_id`

func readPhaseReset(ctx context.Context, db pgConn, query string, params pgx.NamedArgs) (*PhaseResetRequest, error) {
	rows, err := db.Query(ctx, query, params)
	if err != nil {
		return nil, fmt.Errorf("query phase reset request: %w", err)
	}
	r, err := pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (*PhaseResetRequest, error) {
		var r PhaseResetRequest
		scanErr := row.Scan(&r.RequestID, &r.Scope.ScriptName, &r.Scope.EntrypointName, &r.Pipeline, &r.Phase, &r.Targets, &r.Domains,
			&r.RequestedBy, &r.Sequence, &r.RequestedAt, &r.Status, &r.ProcessedAt, &r.ProcessingRunID, &r.Phases, &r.RejectionReason)
		return &r, scanErr
	})
	if err != nil {
		return nil, fmt.Errorf("read phase reset request: %w", err)
	}
	r.RequestedAt = r.RequestedAt.UTC()
	if r.ProcessedAt != nil {
		utc := r.ProcessedAt.UTC()
		r.ProcessedAt = &utc
	}
	return r, nil
}

// GetPhaseResetRequest only exposes IDs belonging to the caller's tenant.
func GetPhaseResetRequest(ctx context.Context, db pgConn, id uuid.UUID) (*PhaseResetRequest, error) {
	tenant, err := resolveTenantFromContext(ctx)
	if err != nil {
		return nil, err
	}
	return readPhaseReset(ctx, db, selectPhaseReset, pgx.NamedArgs{"tenant_uuid": tenant, "request_id": id})
}

// EnqueuePhaseReset returns the original snapshot on redelivery, including after a rename.
func EnqueuePhaseReset(ctx context.Context, db txBeginner, args EnqueuePhaseResetArgs) (*PhaseResetRequest, error) {
	tenant, err := resolveTenantFromContext(ctx)
	if err != nil {
		return nil, err
	}
	var result *PhaseResetRequest
	txErr := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		params := pgx.NamedArgs{"tenant_uuid": tenant, "request_id": args.RequestID, "script_name": args.Scope.ScriptName, "entrypoint_name": args.Scope.EntrypointName}
		// Serialize allocations so a later sequence cannot become visible before an earlier one.
		// Check the name only after looking for an already committed request under the lock.
		var name string
		lockErr := tx.QueryRow(ctx, `SELECT name FROM screentest_pipelines
			WHERE tenant_uuid=@tenant_uuid AND script_name=@script_name AND entrypoint_name=@entrypoint_name FOR UPDATE`, params).Scan(&name)
		if lockErr != nil && !errors.Is(lockErr, pgx.ErrNoRows) {
			return fmt.Errorf("lock pipeline for phase reset: %w", lockErr)
		}
		existing, err := readPhaseReset(ctx, tx, selectPhaseReset, params)
		if err == nil {
			result = existing
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if lockErr != nil || name != args.Pipeline {
			return fmt.Errorf("%w: pipeline %q is no longer registered for this scope", ErrResetValidation, args.Pipeline)
		}
		params["pipeline"], params["phase"] = args.Pipeline, args.Phase
		params["targets"], params["domains"], params["requested_by"] = args.Targets, args.Domains, args.RequestedBy
		_, err = tx.Exec(ctx, `INSERT INTO screentest_pipeline_phase_reset_requests
			(tenant_uuid, request_id, script_name, entrypoint_name, pipeline, phase, targets, domains, requested_by)
			VALUES (@tenant_uuid,@request_id,@script_name,@entrypoint_name,@pipeline,@phase,@targets,@domains,@requested_by)
			ON CONFLICT (tenant_uuid,request_id) DO NOTHING`, params)
		if err != nil {
			return fmt.Errorf("insert phase reset request: %w", err)
		}
		result, err = readPhaseReset(ctx, tx, selectPhaseReset, params)
		return err
	})
	return result, txErr
}
