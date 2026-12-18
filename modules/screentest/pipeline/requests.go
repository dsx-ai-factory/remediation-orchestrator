// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var errRequestValidation = errors.New("invalid pipeline request")

// RequestStatus tracks a pipeline request from submission to its terminal outcome.
type RequestStatus string

const (
	RequestStatusPending RequestStatus = "pending"
	RequestStatusApplied RequestStatus = "applied"
	RequestStatusFailed  RequestStatus = "failed"
)

// EnqueueRequestArgs is frozen across retries of the submitting activity.
type EnqueueRequestArgs struct {
	RequestID   uuid.UUID
	Scope       PipelineScope
	Pipeline    string
	Kind        string
	Payload     json.RawMessage
	RequestedBy string
}

// Request retains the original selection alongside the tick's outcome.
type Request struct {
	EnqueueRequestArgs
	Sequence        int64
	RequestedAt     time.Time
	Status          RequestStatus
	ProcessedAt     *time.Time
	ProcessingRunID *int64
	Result          json.RawMessage
	FailureReason   *string
}

const selectRequest = `SELECT request_id, script_name, entrypoint_name, pipeline, kind, payload,
 requested_by, sequence, requested_at, status, processed_at, processing_run_id, result, failure_reason
 FROM screentest_pipeline_requests WHERE tenant_uuid=@tenant_uuid AND request_id=@request_id`

func readRequest(ctx context.Context, db pgConn, query string, params pgx.NamedArgs) (*Request, error) {
	rows, err := db.Query(ctx, query, params)
	if err != nil {
		return nil, fmt.Errorf("query pipeline request: %w", err)
	}
	r, err := pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (*Request, error) {
		var r Request
		scanErr := row.Scan(&r.RequestID, &r.Scope.ScriptName, &r.Scope.EntrypointName, &r.Pipeline, &r.Kind, &r.Payload,
			&r.RequestedBy, &r.Sequence, &r.RequestedAt, &r.Status, &r.ProcessedAt, &r.ProcessingRunID, &r.Result, &r.FailureReason)
		return &r, scanErr
	})
	if err != nil {
		return nil, fmt.Errorf("read pipeline request: %w", err)
	}
	r.RequestedAt = r.RequestedAt.UTC()
	if r.ProcessedAt != nil {
		utc := r.ProcessedAt.UTC()
		r.ProcessedAt = &utc
	}
	return r, nil
}

// GetRequest only exposes IDs belonging to the caller's tenant.
func GetRequest(ctx context.Context, db pgConn, id uuid.UUID) (*Request, error) {
	tenant, err := resolveTenantFromContext(ctx)
	if err != nil {
		return nil, err
	}
	return readRequest(ctx, db, selectRequest, pgx.NamedArgs{"tenant_uuid": tenant, "request_id": id})
}

// EnqueueRequest returns the original snapshot on redelivery, including after a rename.
func EnqueueRequest(ctx context.Context, db txBeginner, args EnqueueRequestArgs) (*Request, error) {
	tenant, err := resolveTenantFromContext(ctx)
	if err != nil {
		return nil, err
	}
	var result *Request
	txErr := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		params := pgx.NamedArgs{"tenant_uuid": tenant, "request_id": args.RequestID, "script_name": args.Scope.ScriptName, "entrypoint_name": args.Scope.EntrypointName}
		// Serialize allocations so a later sequence cannot become visible before an earlier one.
		// Check the name only after looking for an already committed request under the lock.
		rows, err := tx.Query(ctx, `SELECT name FROM screentest_pipelines
			WHERE tenant_uuid=@tenant_uuid AND script_name=@script_name AND entrypoint_name=@entrypoint_name FOR UPDATE`, params)
		if err != nil {
			return fmt.Errorf("query pipeline for enqueue: %w", err)
		}
		name, lockErr := pgx.CollectExactlyOneRow(rows, pgx.RowTo[string])
		if lockErr != nil && !errors.Is(lockErr, pgx.ErrNoRows) {
			return fmt.Errorf("lock pipeline for enqueue: %w", lockErr)
		}
		existing, err := readRequest(ctx, tx, selectRequest, params)
		if err == nil {
			result = existing
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if lockErr != nil || name != args.Pipeline {
			return fmt.Errorf("%w: pipeline %q is no longer registered for this scope", errRequestValidation, args.Pipeline)
		}
		params["pipeline"], params["kind"] = args.Pipeline, args.Kind
		params["payload"], params["requested_by"] = args.Payload, args.RequestedBy
		_, err = tx.Exec(ctx, `INSERT INTO screentest_pipeline_requests
			(tenant_uuid, request_id, script_name, entrypoint_name, pipeline, kind, payload, requested_by)
			VALUES (@tenant_uuid,@request_id,@script_name,@entrypoint_name,@pipeline,@kind,@payload,@requested_by)
			ON CONFLICT (tenant_uuid,request_id) DO NOTHING`, params)
		if err != nil {
			return fmt.Errorf("insert pipeline request: %w", err)
		}
		result, err = readRequest(ctx, tx, selectRequest, params)
		return err
	})
	return result, txErr
}
