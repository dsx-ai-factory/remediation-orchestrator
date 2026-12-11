// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
	"context"
	"encoding/json"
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
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// callbackExecution identifies the workflow that accepted the triggering fact.
type callbackExecution struct {
	WorkflowID string
	RunID      string
}

type startTestArgs struct {
	Context   callbackExecution
	Options   screenTestRequestOptions
	RequestID *uuid.UUID
}

type startTestResult struct{ WorkflowID string }

type screenTestRunLaunch struct {
	ID         uuid.UUID
	WorkflowID string
}

// startTest is the Starlark binding for launching an accepted callback's test.
// It schedules startTestActivity as a Temporal activity and returns the wrapper
// workflow ID.
func (m *Module) startTest(ctx workflow.Context, fact map[string]any, settings map[string]any, requestID starlark.Value) (string, error) {
	if len(fact) == 0 {
		return "", fmt.Errorf("context must contain a provider observation")
	}
	execution := workflow.GetInfo(ctx).WorkflowExecution
	callback := callbackExecution{WorkflowID: execution.ID, RunID: execution.RunID}
	encoded, err := json.Marshal(settings)
	if err != nil {
		return "", fmt.Errorf("encode screen test settings: %w", err)
	}
	var options screenTestLaunchOptions
	if err = json.Unmarshal(encoded, &options); err != nil {
		return "", fmt.Errorf("decode screen test settings: %w", err)
	}
	var prefix string
	if value, exists := settings["custom_workflow_id_prefix"]; exists {
		var ok bool
		prefix, ok = value.(string)
		if !ok {
			return "", fmt.Errorf("custom_workflow_id_prefix must be a string")
		}
	}
	args := startTestArgs{Context: callback, Options: screenTestRequestOptions{Options: options, CustomWorkflowIDPrefix: prefix}}
	if requestID != starlark.None {
		value, ok := starlark.AsString(requestID)
		if !ok {
			return "", fmt.Errorf("request_id must be a UUID string or None")
		}
		id, parseErr := uuid.Parse(value)
		if parseErr != nil {
			return "", fmt.Errorf("invalid screen test request ID: %w", parseErr)
		}
		args.RequestID = &id
	}
	result, err := m.startTestActivityFn(ctx, args).Get(ctx)
	if err != nil {
		return "", err
	}
	return result.WorkflowID, nil
}

// startTestActivity is the activity scheduled by startTest. It creates or reuses
// the test run record and starts the wrapper workflow that tracks the test.
func (m *Module) startTestActivity(ctx context.Context, args startTestArgs) (*startTestResult, error) {
	run, err := m.createScreenTestRun(ctx, args.Context, args.Options, args.RequestID)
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
	return &startTestResult{WorkflowID: run.WorkflowID}, nil
}

// createScreenTestRun snapshots the chosen settings only after explicit acceptance.
// The callback identifies the launch; a provider key is never a request identifier.
func (m *Module) createScreenTestRun(ctx context.Context, callback callbackExecution, options screenTestRequestOptions, requestID *uuid.UUID) (*screenTestRunLaunch, error) {
	if strings.TrimSpace(options.Options.ScriptName) == "" || strings.TrimSpace(options.Options.WorkflowName) == "" {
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
		if requestID != nil {
			var exists bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM screentestfact_requests
				WHERE tenant_uuid = $1 AND request_id = $2)`, observed.TenantUUID, requestID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return invalidRun("screen test request was not found in this tenant", nil)
			}
		}
		prefix := options.CustomWorkflowIDPrefix
		if prefix == "" {
			prefix = options.Options.ScriptName
		}
		suffix := strings.ReplaceAll(observed.ID.String(), "-", "")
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
			(tenant_uuid, id, request_id, callback_workflow_id, workflow_id, options)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (tenant_uuid, callback_workflow_id) DO UPDATE
			SET callback_workflow_id = EXCLUDED.callback_workflow_id
			WHERE screentestfact_runs.options = EXCLUDED.options
			  AND screentestfact_runs.request_id IS NOT DISTINCT FROM EXCLUDED.request_id
			RETURNING id, workflow_id`, observed.TenantUUID, uuid.New(), requestID,
			callback.WorkflowID, workflowID, options).Scan(&launch.ID, &launch.WorkflowID)
		if errors.Is(err, pgx.ErrNoRows) {
			return invalidRun("this callback already started a test with different settings or request", err)
		}
		return err
	})
	return &launch, err
}

func invalidFact(message string, err error) error {
	return temporal.NewNonRetryableApplicationError(message, "InvalidScreenTestFact", err)
}
