// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

const reconcileWorkflowName = "history_reconcile_stopped_breakfix"

// ScheduleSpecs reconciles episodes even when termination prevents workflow cleanup.
func (mod *Module) ScheduleSpecs(taskQueue string) []client.ScheduleOptions {
	return []client.ScheduleOptions{{
		ID:   "schedule_" + reconcileWorkflowName,
		Spec: client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{{Every: time.Minute}}},
		Action: &client.ScheduleWorkflowAction{
			ID: reconcileWorkflowName, Workflow: reconcileWorkflowName,
			TaskQueue: taskQueue, Args: []any{struct{}{}},
		},
	}}
}

func (mod *Module) registerReconciler(w worker.Worker) {
	reconcile := temporalutil.RegisterActivity(w, "history", "reconcile_stopped_breakfix", mod.reconcileStoppedBreakfix, temporalutil.DefaultSlowTimeout)
	w.RegisterWorkflow(reconcileWorkflowName, func(ctx workflow.Context, args struct{}) (*struct{}, error) {
		return reconcile(ctx, args).Get(ctx)
	})
}

func (mod *Module) reconcileStoppedBreakfix(ctx context.Context, _ struct{}) (*struct{}, error) {
	tc := temporalutil.ClientFromContext(ctx)
	if tc == nil {
		return nil, errors.New("history reconciliation requires a Temporal client")
	}
	episodes, err := mod.BrokenNodes(ctx)
	if err != nil {
		return nil, err
	}
	var result error
	for _, events := range episodes {
		// Only the run that opened the episode owns its lifecycle. A later run
		// with the same workflow ID must not hide a terminated execution.
		for _, event := range events {
			if event.EventType != ENTERED_BREAKFIX || event.WorkflowID == "" || event.RunID == "" {
				continue
			}
			description, err := tc.DescribeWorkflowExecution(ctx, event.WorkflowID, event.RunID)
			if err != nil {
				var missing *serviceerror.NotFound
				if errors.As(err, &missing) {
					// Retention expiry does not establish how an execution ended.
					mod.logger.WarnContext(ctx, "breakfix workflow no longer available", "breakfix_id", event.BreakfixID, "error", err)
					continue
				}
				result = errors.Join(result, fmt.Errorf("describe breakfix %d: %w", event.BreakfixID, err))
				continue
			}
			status := description.GetWorkflowExecutionInfo().GetStatus()
			if status != enumspb.WORKFLOW_EXECUTION_STATUS_CANCELED && status != enumspb.WORKFLOW_EXECUTION_STATUS_TERMINATED {
				continue
			}
			if err := mod.closeStoppedBreakfix(ctx, event, status.String()); err != nil {
				result = errors.Join(result, fmt.Errorf("close stopped breakfix %d: %w", event.BreakfixID, err))
			}
		}
	}
	return &struct{}{}, result
}

func (mod *Module) closeStoppedBreakfix(ctx context.Context, entered *NodeHistory, reason string) error {
	tx, err := mod.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Lock the entry so overlapping reconciliation attempts cannot append two exits.
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	var id int
	err = tx.QueryRow(ctx, `SELECT id FROM node_history WHERE id = @id AND tenant_uuid = @tenant_uuid FOR UPDATE`, pgx.NamedArgs{"id": entered.ID, "tenant_uuid": tenantUUID}).Scan(&id)
	if err != nil {
		return err
	}
	var closed bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_history WHERE breakfix_id = @breakfix_id AND tenant_uuid = @tenant_uuid AND event_type = 'EXITED_BREAKFIX')`, pgx.NamedArgs{"breakfix_id": entered.BreakfixID, "tenant_uuid": tenantUUID}).Scan(&closed)
	if err != nil {
		return err
	}
	if !closed {
		// Copy the opening record so a concurrently opened episode cannot receive
		// this exit through the normal latest-episode lookup used by Insert.
		_, err = tx.Exec(ctx, `INSERT INTO node_history
   (hostname, workflow_id, run_id, event_type, tags, breakfix_id, cluster_id, tenant_uuid)
   SELECT hostname, workflow_id, run_id, 'EXITED_BREAKFIX', @tags, breakfix_id, cluster_id, tenant_uuid
   FROM node_history WHERE id = @id AND tenant_uuid = @tenant_uuid`,
			pgx.NamedArgs{"id": entered.ID, "tenant_uuid": tenantUUID, "tags": map[string]string{"reason": "Workflow " + reason}})
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
