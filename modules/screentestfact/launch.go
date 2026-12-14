// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/orchestration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// callbackExecution identifies the workflow that accepted the triggering fact.
type callbackExecution struct {
	WorkflowID string
	RunID      string
}

type startScreenTestArgs struct {
	Context callbackExecution
	Options screenTestLaunchOptions
}

type startScreenTestResult struct{ WorkflowID string }

type screenTestRunLaunch struct {
	ID         uuid.UUID
	WorkflowID string
}

// startScreenTest is the Starlark binding for launching an accepted callback's test.
// It schedules startScreenTestActivity as a Temporal activity and returns the wrapper
// workflow ID.
func (m *Module) startScreenTest(ctx workflow.Context, scriptName, workflowName string, fact map[string]any, launchArgs map[string]any, customWorkflowIDPrefix string) (string, error) {
	if len(fact) == 0 {
		return "", fmt.Errorf("context must contain a provider observation")
	}
	execution := workflow.GetInfo(ctx).WorkflowExecution
	callback := callbackExecution{WorkflowID: execution.ID, RunID: execution.RunID}
	options := screenTestLaunchOptions{
		ScriptName: scriptName, WorkflowName: workflowName, LaunchArgs: launchArgs,
		CustomWorkflowIDPrefix: customWorkflowIDPrefix,
	}
	result, err := m.startScreenTestActivityFn(ctx, startScreenTestArgs{Context: callback, Options: options}).Get(ctx)
	if err != nil {
		return "", err
	}
	return result.WorkflowID, nil
}

// startScreenTestActivity is the activity scheduled by startScreenTest. It creates or reuses
// the test run record and starts the wrapper workflow that tracks the test.
// It derives caller attribution from the propagated identity.
func (m *Module) startScreenTestActivity(ctx context.Context, args startScreenTestArgs) (*startScreenTestResult, error) {
	args.Options.RequestedBy = ""
	if caller := identity.FromContext(ctx); caller.Valid() {
		args.Options.RequestedBy = caller.ActorID
	}
	run, err := m.createScreenTestRun(ctx, args.Context, activity.GetInfo(ctx).ActivityID, args.Options)
	if err != nil {
		return nil, err
	}
	_, err = m.tenantWorkflowExecutor.Execute(ctx, activity.GetClient(ctx), workflowexec.TenantStartRequest{
		ID: workflowexec.LogicalID(run.WorkflowID),
		Options: client.StartWorkflowOptions{
			TaskQueue:                core.ScriptWorkflowName,
			WorkflowIDReusePolicy:    enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
			WorkflowIDConflictPolicy: enums.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING,
		},
	}, RunWorkflowName, runScreenTestArgs{ID: run.ID.String()})
	var alreadyStarted *serviceerror.WorkflowExecutionAlreadyStarted
	if err != nil && !errors.As(err, &alreadyStarted) {
		return nil, fmt.Errorf("start screen test: %w", err)
	}
	return &startScreenTestResult{WorkflowID: run.WorkflowID}, nil
}

// createScreenTestRun snapshots the chosen settings only after explicit acceptance.
// The activity ID distinguishes launches and stays the same across retries.
func (m *Module) createScreenTestRun(ctx context.Context, callback callbackExecution, activityID string, options screenTestLaunchOptions) (*screenTestRunLaunch, error) {
	if strings.TrimSpace(options.ScriptName) == "" || strings.TrimSpace(options.WorkflowName) == "" {
		return nil, invalidRun("script_name and workflow_name are required", nil)
	}
	var launch screenTestRunLaunch
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		observed, err := orchestration.NewRunStore(tx).GetForUpdate(ctx, ModuleName, callback.WorkflowID)
		if errors.Is(err, orchestration.ErrRunNotFound) {
			return invalidFact("screen test callback was not found", err)
		}
		if err != nil {
			return err
		}
		if observed.IngestionState != orchestration.Accepted || observed.TemporalRunID == nil {
			return invalidFact("accept this fact before starting a screen test", nil)
		}
		if *observed.TemporalRunID != callback.RunID {
			return invalidFact("screen test belongs to another callback execution", nil)
		}
		id := uuid.NewSHA1(observed.ID, []byte(callback.RunID+"/"+activityID))
		prefix := options.CustomWorkflowIDPrefix
		if prefix == "" {
			prefix = options.ScriptName
		}
		suffix := strings.ReplaceAll(id.String(), "-", "")
		scoped, err := m.tenantWorkflowExecutor.ResolveID(ctx, workflowexec.LogicalID(suffix))
		if err != nil {
			return err
		}
		namespace := strings.TrimSuffix(scoped, suffix)
		// Preserve the tenant scope and leave room for the child's "-test" suffix.
		budget := MaxWorkflowIDLength - len(namespace) - len("-test")
		if budget < len(suffix) {
			return invalidRun("tenant namespace leaves insufficient room for a screen test workflow ID", nil)
		}
		workflowID := namespace + runeBoundaryPrefix("screentestfact-"+prefix+"-", budget-len(suffix)) + suffix
		err = tx.QueryRow(ctx, `INSERT INTO screentestfact_runs
			(tenant_uuid, id, callback_workflow_id, workflow_id, options)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (tenant_uuid, id) DO UPDATE
			SET id = EXCLUDED.id
			WHERE screentestfact_runs.callback_workflow_id = EXCLUDED.callback_workflow_id
			  AND screentestfact_runs.options = EXCLUDED.options
			RETURNING id, workflow_id`, observed.TenantUUID, id,
			callback.WorkflowID, workflowID, options).Scan(&launch.ID, &launch.WorkflowID)
		if errors.Is(err, pgx.ErrNoRows) {
			return invalidRun("this launch already exists with different settings or callback", err)
		}
		return err
	})
	return &launch, err
}

func invalidFact(message string, err error) error {
	return temporal.NewNonRetryableApplicationError(message, "InvalidScreenTestFact", err)
}
