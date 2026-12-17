// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func pendingPhaseResetIDs(ctx context.Context, db pgConn, scope PipelineScope) ([]uuid.UUID, error) {
	tenant, err := resolveTenantFromContext(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, `
		SELECT request_id FROM screentest_pipeline_requests
		WHERE tenant_uuid=@tenant AND script_name=@script AND entrypoint_name=@entrypoint AND status='pending'
		ORDER BY sequence`, pgx.NamedArgs{"tenant": tenant, "script": scope.ScriptName, "entrypoint": scope.EntrypointName})
	if err != nil {
		return nil, fmt.Errorf("query pending phase resets: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

func processPhaseReset(ctx context.Context, db txBeginner, args ProcessPendingPhaseResetsArgs, spec []SpecPhase, id uuid.UUID) error {
	tenant, err := resolveTenantFromContext(ctx)
	if err != nil {
		return err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin phase reset: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	params := pgx.NamedArgs{"tenant_uuid": tenant, "script_name": args.Scope.ScriptName, "entrypoint_name": args.Scope.EntrypointName, "request_id": id, "run_id": args.RunID}
	// Never skip a locked predecessor. Overlapping retries must observe the
	// outcome committed by the attempt that acquired this row first.
	r, err := phaseResetRequest(readRequest(ctx, tx, selectRequest+`
		AND script_name=@script_name AND entrypoint_name=@entrypoint_name FOR UPDATE`, params))
	if err != nil {
		return err
	}
	if r.Status != "pending" {
		return nil
	}

	phases, err := resetNodesFromPhase(ctx, tx, r.resetArgs(), args.Scope, spec)
	status := "applied"
	var reason *string
	if errors.Is(err, ErrResetValidation) {
		// All operator validation, including outstanding handoffs, precedes reset writes.
		status = "failed"
		message := err.Error()
		reason = &message

	} else if err != nil {
		return err
	}
	params["status"], params["reason"], params["result"] = status, reason, nil
	if reason == nil {
		params["result"] = PhaseResetResult{Phases: phases}
	}
	_, err = tx.Exec(ctx, `
		UPDATE screentest_pipeline_requests
		SET status=@status, processed_at=clock_timestamp(), processing_run_id=@run_id,
			result=@result, failure_reason=@reason
		WHERE tenant_uuid=@tenant_uuid AND script_name=@script_name AND entrypoint_name=@entrypoint_name
			AND request_id=@request_id`, params)
	if err != nil {
		return fmt.Errorf("record phase reset outcome: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *PhaseResetRequest) resetArgs() ResetNodesFromPhaseArgs {
	args := ResetNodesFromPhaseArgs{
		Phase: r.Phase, ResetAt: r.RequestedAt, CreatedBy: r.RequestedBy,
		DatacenterNodeHostnames: make(map[string]string), DomainByHostname: make(map[string]string),
	}
	for _, domain := range r.Domains {
		for _, target := range domain.Targets {
			args.DatacenterNodeIDs = append(args.DatacenterNodeIDs, target.DatacenterNodeID)
			args.DatacenterNodeHostnames[target.DatacenterNodeID] = target.Hostname
			args.DomainByHostname[target.Hostname] = domain.Name
		}
	}
	return args
}
