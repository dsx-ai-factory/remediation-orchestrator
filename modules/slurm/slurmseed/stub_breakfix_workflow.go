// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurmseed

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptworkflow"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflowexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

const (
	StubBreakfixWorkflowName  = "stub-breakfix-workflow"
	SeedScriptWorkflowName    = "seeded_slurm_breakfix.star/breakfix"
	SeedCreatedBy             = "slurm.seed"
	visibilityQueryPageSize   = 100
	stubWorkflowTerminateNote = "re-seed"
)

type stubWorkflowClient interface {
	ExecuteWorkflow(ctx context.Context, options client.StartWorkflowOptions, workflow interface{}, args ...interface{}) (client.WorkflowRun, error)
	ListWorkflow(ctx context.Context, request *workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error)
	TerminateWorkflow(ctx context.Context, workflowID string, runID string, reason string, details ...interface{}) error
}

type activeBreakfix struct {
	hostname   string
	clusterID  string
	breakfixID int
	workflowID string
}

// StubBreakfixWorkflow runs until cancelled or restarted via the script-workflow control signal.
func StubBreakfixWorkflow(ctx workflow.Context) error {
	signalCh := workflow.GetSignalChannel(ctx, scriptworkflow.ScriptWorkflowControlSignalName)

	for {
		var rawCommand string
		if err := workflow.Await(ctx, func() bool {
			return signalCh.ReceiveAsync(&rawCommand)
		}); err != nil {
			return err
		}

		command, _ := scriptworkflow.ParseScriptWorkflowControlCommand(rawCommand)
		if command == scriptworkflow.ScriptWorkflowControlCommandRestartWithLatest {
			return workflow.NewContinueAsNewError(ctx, StubBreakfixWorkflowName)
		}
	}
}

func RegisterStubBreakfixWorkflow(w worker.Worker) {
	w.RegisterWorkflow(StubBreakfixWorkflowName, StubBreakfixWorkflow)
}

func SeedStubWorkflowsForActiveHistory(ctx context.Context, pool *pgxpool.Pool, tc stubWorkflowClient, taskQueue string, tenantWorkflowExecutor *workflowexec.TenantExecutor) (int, error) {
	if taskQueue == "" {
		return 0, fmt.Errorf("task queue is required")
	}
	if tenantWorkflowExecutor == nil {
		return 0, fmt.Errorf("tenant workflow executor is required")
	}
	if err := terminateExistingStubs(ctx, tc); err != nil {
		return 0, err
	}

	activeBreakfixes, err := queryActiveBreakfixes(ctx, pool)
	if err != nil {
		return 0, err
	}

	startedWorkflowCount := 0
	for _, breakfix := range activeBreakfixes {
		if err := startStubWorkflow(ctx, pool, tc, taskQueue, tenantWorkflowExecutor, breakfix); err != nil {
			return 0, err
		}
		startedWorkflowCount++
	}

	slog.Default().Info("seeded stub breakfix workflows in Temporal", "count", startedWorkflowCount)
	return startedWorkflowCount, nil
}

// RestartStubWorkflow starts a new stub run for the active seeded breakfix with
// the given workflow ID, so a cancelled breakfix workflow is running again.
func RestartStubWorkflow(ctx context.Context, pool *pgxpool.Pool, tc stubWorkflowClient, taskQueue string, tenantWorkflowExecutor *workflowexec.TenantExecutor, workflowID string) error {
	activeBreakfixes, err := queryActiveBreakfixes(ctx, pool)
	if err != nil {
		return err
	}
	for _, breakfix := range activeBreakfixes {
		if breakfix.workflowID == workflowID {
			return startStubWorkflow(ctx, pool, tc, taskQueue, tenantWorkflowExecutor, breakfix)
		}
	}
	return fmt.Errorf("no active seeded breakfix for workflow %q", workflowID)
}

func startStubWorkflow(ctx context.Context, pool *pgxpool.Pool, tc stubWorkflowClient, taskQueue string, tenantWorkflowExecutor *workflowexec.TenantExecutor, breakfix activeBreakfix) error {
	ctx = identity.WithIdentity(ctx, identity.FromContext(ctx).WithTenant(identity.TenantIdentity{
		TenantUUID: tenant.DefaultTenantUUID.String(),
		TenantID:   tenant.DefaultTenantID,
	}))
	searchAttributes := temporal.NewSearchAttributes(
		temporal.NewSearchAttributeKeyKeyword(core.SearchAttributeHostname).ValueSet(breakfix.hostname),
		temporal.NewSearchAttributeKeyKeyword(core.SearchAttributeClusterID).ValueSet(breakfix.clusterID),
		temporal.NewSearchAttributeKeyKeyword(core.SearchAttributeScriptWorkflowName).ValueSet(SeedScriptWorkflowName),
		temporal.NewSearchAttributeKeyKeyword(core.SearchAttributeCreatedBy).ValueSet(SeedCreatedBy),
	)
	workflowRun, err := tenantWorkflowExecutor.Execute(ctx, tc, workflowexec.TenantStartRequest{
		ID: workflowexec.LogicalID(breakfix.workflowID),
		Options: client.StartWorkflowOptions{
			TaskQueue:                taskQueue,
			TypedSearchAttributes:    searchAttributes,
			WorkflowIDReusePolicy:    enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE,
			WorkflowIDConflictPolicy: enumspb.WORKFLOW_ID_CONFLICT_POLICY_TERMINATE_EXISTING,
		},
	}, StubBreakfixWorkflowName)
	if err != nil {
		return fmt.Errorf("start stub workflow %q: %w", breakfix.workflowID, err)
	}
	return updateHistoryRunID(ctx, pool, breakfix, workflowRun.GetRunID())
}

func queryActiveBreakfixes(ctx context.Context, pool *pgxpool.Pool) ([]activeBreakfix, error) {
	query := `
		WITH entered_breakfix AS (
			SELECT DISTINCT hostname, cluster_id, breakfix_id
			FROM node_history
			WHERE tenant_uuid = @tenant_uuid AND breakfix_id != 0 AND event_type = @entered_breakfix
		),
		latest_breakfix AS (
			SELECT hostname, cluster_id, MAX(breakfix_id) AS breakfix_id
			FROM entered_breakfix
			GROUP BY hostname, cluster_id
		),
		active_breakfix AS (
			SELECT lb.hostname, lb.cluster_id, lb.breakfix_id
			FROM latest_breakfix lb
			WHERE NOT EXISTS (
				SELECT 1 FROM node_history nh
				WHERE nh.hostname = lb.hostname
					AND nh.cluster_id = lb.cluster_id
					AND nh.breakfix_id = lb.breakfix_id
					AND nh.tenant_uuid = @tenant_uuid
					AND nh.event_type = @exited_breakfix
			)
		)
		SELECT DISTINCT ON (ab.hostname, ab.cluster_id)
			ab.hostname, ab.cluster_id, ab.breakfix_id, nh.workflow_id
		FROM active_breakfix ab
		JOIN node_history nh ON nh.hostname = ab.hostname AND nh.cluster_id = ab.cluster_id AND nh.breakfix_id = ab.breakfix_id
		WHERE nh.tenant_uuid = @tenant_uuid
		ORDER BY ab.hostname, ab.cluster_id, nh.occurred_at DESC, nh.id DESC`

	rows, err := pool.Query(ctx, query, pgx.NamedArgs{
		"tenant_uuid":      tenant.DefaultTenantUUID,
		"entered_breakfix": history.ENTERED_BREAKFIX,
		"exited_breakfix":  history.EXITED_BREAKFIX,
	})
	if err != nil {
		return nil, fmt.Errorf("query active seeded breakfixes: %w", err)
	}
	defer rows.Close()

	breakfixes := []activeBreakfix{}
	for rows.Next() {
		var breakfix activeBreakfix
		if err := rows.Scan(&breakfix.hostname, &breakfix.clusterID, &breakfix.breakfixID, &breakfix.workflowID); err != nil {
			return nil, fmt.Errorf("scan active seeded breakfix: %w", err)
		}
		if breakfix.workflowID == "" {
			continue
		}
		breakfixes = append(breakfixes, breakfix)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active seeded breakfixes: %w", err)
	}
	return breakfixes, nil
}

func updateHistoryRunID(ctx context.Context, pool *pgxpool.Pool, breakfix activeBreakfix, runID string) error {
	_, err := pool.Exec(ctx, `
		UPDATE node_history
		SET run_id = @run_id
		WHERE tenant_uuid = @tenant_uuid
			AND hostname = @hostname
			AND cluster_id = @cluster_id
			AND breakfix_id = @breakfix_id`, pgx.NamedArgs{
		"run_id":      runID,
		"tenant_uuid": tenant.DefaultTenantUUID,
		"hostname":    breakfix.hostname,
		"cluster_id":  breakfix.clusterID,
		"breakfix_id": breakfix.breakfixID,
	})
	if err != nil {
		return fmt.Errorf("update seeded history run id for %s/%s: %w", breakfix.clusterID, breakfix.hostname, err)
	}
	return nil
}

func terminateExistingStubs(ctx context.Context, tc stubWorkflowClient) error {
	query := fmt.Sprintf(
		"WorkflowType = %s AND %s = %s AND %s = %s AND ExecutionStatus = %s",
		strconv.Quote(StubBreakfixWorkflowName),
		core.SearchAttributeScriptWorkflowName,
		strconv.Quote(SeedScriptWorkflowName),
		core.SearchAttributeCreatedBy,
		strconv.Quote(SeedCreatedBy),
		strconv.Quote("Running"),
	)
	var nextPageToken []byte
	terminatedWorkflowCount := 0
	for {
		response, err := tc.ListWorkflow(ctx, &workflowservice.ListWorkflowExecutionsRequest{
			Query:         query,
			PageSize:      visibilityQueryPageSize,
			NextPageToken: nextPageToken,
		})
		if err != nil {
			return fmt.Errorf("list stub workflows: %w", err)
		}
		for _, workflowExecution := range response.GetExecutions() {
			if !core.WorkflowExecutionMatchesTenant(workflowExecution, tenant.DefaultTenantUUID) {
				continue
			}
			executionInfo := workflowExecution.GetExecution()
			if err := tc.TerminateWorkflow(ctx, executionInfo.GetWorkflowId(), executionInfo.GetRunId(), stubWorkflowTerminateNote); err != nil {
				return fmt.Errorf("terminate stub workflow %s/%s: %w", executionInfo.GetWorkflowId(), executionInfo.GetRunId(), err)
			}
			terminatedWorkflowCount++
		}
		if len(response.NextPageToken) == 0 {
			break
		}
		nextPageToken = response.NextPageToken
	}
	if terminatedWorkflowCount > 0 {
		slog.Default().Info("terminated prior stub breakfix workflows", "count", terminatedWorkflowCount)
	}
	return nil
}
