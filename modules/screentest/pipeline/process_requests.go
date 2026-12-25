// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type requestOutcome struct {
	result        json.RawMessage
	failureReason *string
}

func failedRequest(reason string) requestOutcome {
	return requestOutcome{failureReason: &reason}
}

type requestHandler func(context.Context, pgx.Tx, *Request, []SpecPhase) (requestOutcome, error)

func dispatchRequest(ctx context.Context, tx pgx.Tx, r *Request, spec []SpecPhase) (requestOutcome, error) {
	switch r.Kind {
	case RequestResetFromPhase:
		return applyPhaseReset(ctx, tx, r, spec)
	default:
		return failedRequest(fmt.Sprintf("unsupported pipeline request kind %q", r.Kind)), nil
	}
}

func processPendingRequests(ctx context.Context, db txBeginner, args ProcessPendingPipelineRequestsArgs, dispatch requestHandler) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ids, err := pendingRequestIDs(ctx, db, args.Scope)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	spec, err := DecodeSpecPhases(args.Spec)
	if err != nil {
		return fmt.Errorf("decode running pipeline spec: %w", err)
	}
	for _, id := range ids {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = processRequest(ctx, db, args, spec, id, dispatch); err != nil {
			return fmt.Errorf("process pipeline request %s: %w", id, err)
		}
	}
	return nil
}

func pendingRequestIDs(ctx context.Context, db pgConn, scope PipelineScope) ([]uuid.UUID, error) {
	tenant, err := resolveTenantFromContext(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, `
		SELECT request_id FROM screentest_pipeline_requests
		WHERE tenant_uuid=@tenant AND script_name=@script AND entrypoint_name=@entrypoint AND status='pending'
		ORDER BY sequence`, pgx.NamedArgs{"tenant": tenant, "script": scope.ScriptName, "entrypoint": scope.EntrypointName})
	if err != nil {
		return nil, fmt.Errorf("query pending pipeline requests: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

func processRequest(ctx context.Context, db txBeginner, args ProcessPendingPipelineRequestsArgs, spec []SpecPhase, id uuid.UUID, dispatch requestHandler) error {
	tenant, err := resolveTenantFromContext(ctx)
	if err != nil {
		return err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin pipeline request: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	params := pgx.NamedArgs{"tenant_uuid": tenant, "script_name": args.Scope.ScriptName, "entrypoint_name": args.Scope.EntrypointName, "request_id": id, "run_id": args.RunID}
	// Never skip a locked predecessor. Overlapping retries must observe the
	// outcome committed by the attempt that acquired this row first.
	r, err := readRequest(ctx, tx, selectRequest+`
		AND script_name=@script_name AND entrypoint_name=@entrypoint_name FOR UPDATE`, params)
	if err != nil {
		return err
	}
	if r.Status != RequestStatusPending {
		return nil
	}

	outcome, err := dispatch(ctx, tx, r, spec)
	if err != nil {
		return err
	}
	status := RequestStatusApplied
	if outcome.failureReason != nil {
		status = RequestStatusFailed
	}
	params["status"], params["reason"], params["result"] = status, outcome.failureReason, outcome.result
	_, err = tx.Exec(ctx, `
		UPDATE screentest_pipeline_requests
		SET status=@status, processed_at=clock_timestamp(), processing_run_id=@run_id,
			result=@result, failure_reason=@reason
		WHERE tenant_uuid=@tenant_uuid AND script_name=@script_name AND entrypoint_name=@entrypoint_name
			AND request_id=@request_id`, params)
	if err != nil {
		return fmt.Errorf("record pipeline request outcome: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
