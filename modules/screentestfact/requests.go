// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/orchestration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

type screenTestRequestOptions struct {
	Options                screenTestLaunchOptions `json:"options"`
	CustomWorkflowIDPrefix string                  `json:"custom_workflow_id_prefix"`
}

// screenTestLaunchOptions identifies the script workflow responsible for running the test.
type screenTestLaunchOptions struct {
	ScriptName   string         `json:"script_name"`
	ScriptID     *uuid.UUID     `json:"script_id,omitempty"`
	WorkflowName string         `json:"workflow_name"`
	Args         map[string]any `json:"args"`
	RequestedBy  string         `json:"requested_by"`
}

type requestScreenTestArgs struct {
	RequestID              string
	Options                map[string]any
	CustomWorkflowIDPrefix string
}

type requestScreenTestResult struct{ RequestID string }

func (m *Module) requestScreenTest(t *starlark.Thread, options map[string]any, prefix string) (string, error) {
	ctx, ok := scriptrt.TemporalWorkflowContextFromThread(t)
	if !ok {
		return "", fmt.Errorf("requesting a screen test requires a workflow context")
	}
	var requestID string
	if err := workflow.SideEffect(ctx, func(workflow.Context) any { return uuid.NewString() }).Get(&requestID); err != nil {
		return "", err
	}
	result, err := m.requestScreenTestFn(ctx, requestScreenTestArgs{RequestID: requestID, Options: options, CustomWorkflowIDPrefix: prefix}).Get(ctx)
	if err != nil {
		return "", err
	}
	return result.RequestID, nil
}

func (m *Module) recordRequestedScreenTest(ctx context.Context, args requestScreenTestArgs) (*requestScreenTestResult, error) {
	requestID, err := uuid.Parse(args.RequestID)
	if err != nil {
		return nil, err
	}
	rawOptions, err := json.Marshal(args.Options)
	if err != nil {
		return nil, err
	}
	var options screenTestLaunchOptions
	if err = json.Unmarshal(rawOptions, &options); err != nil {
		return nil, fmt.Errorf("decode screen test settings: %w", err)
	}
	if strings.TrimSpace(options.ScriptName) == "" || strings.TrimSpace(options.WorkflowName) == "" {
		return nil, fmt.Errorf("script_name and workflow_name are required")
	}
	if actor := identity.FromContext(ctx).ActorID; actor != "" {
		options.RequestedBy = actor
	}
	if err = m.recordScreenTestRequest(ctx, requestID, options, args.CustomWorkflowIDPrefix); err != nil {
		return nil, err
	}
	return &requestScreenTestResult{RequestID: requestID.String()}, nil
}

func (m *Module) recordScreenTestRequest(ctx context.Context, requestID uuid.UUID, options screenTestLaunchOptions, customWorkflowIDPrefix string) error {
	if m.pool == nil {
		return fmt.Errorf("screen test request database is not configured")
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	if _, err := m.pool.Exec(ctx, `
		INSERT INTO screentestfact_requests (tenant_uuid, request_id, options)
		VALUES ($1, $2, $3)`, tenantUUID, requestID, screenTestRequestOptions{
		Options:                options,
		CustomWorkflowIDPrefix: customWorkflowIDPrefix,
	}); err != nil {
		return fmt.Errorf("save screen test request: %w", err)
	}

	if m.kg == nil {
		return fmt.Errorf("screen test request fact graph is not configured")
	}
	if _, err := m.kg.Insert(ctx, []*knowledge.Fact{{
		System:    ModuleName,
		SystemKey: requestID.String(),
		Properties: []knowledge.Property{
			{Type: "fact_type", Value: requestedFactName},
			{Type: "request_id", Value: requestID.String()},
			{Type: "script_name", Value: options.ScriptName},
			{Type: "workflow_name", Value: options.WorkflowName},
		},
	}}); err != nil {
		return fmt.Errorf("publish screen test request fact: %w", err)
	}
	if _, err := m.pool.Exec(ctx, `
		UPDATE screentestfact_requests SET fact_published_at = now()
		WHERE tenant_uuid = $1 AND request_id = $2`, tenantUUID, requestID); err != nil {
		m.logger.WarnContext(ctx, "Failed to mark screen test request fact published", "request_id", requestID, "error", err)
	}
	return nil
}

// PrepareFactLaunch passes the matched fact to the registered callback.
func (m *Module) PrepareFactLaunch(_ context.Context, _ *scriptrt.Entrypoint, trigger orchestration.Trigger, fact *knowledge.Fact, _ string) (*orchestration.PreparedLaunch, error) {
	properties := make(map[string][]string)
	for _, property := range fact.Properties {
		properties[property.Type] = append(properties[property.Type], property.Value)
	}
	return &orchestration.PreparedLaunch{Args: map[string]any{
		"fact": map[string]any{
			"source":      fact.System,
			"name":        trigger.FactName,
			"system_key":  fact.SystemKey,
			"observed_at": fact.ValidFrom.UTC().Format(time.RFC3339Nano),
			"properties":  properties,
		},
	}}, nil
}

type startScreenTestRequestArgs struct {
	RequestID string
}

type startScreenTestRequestResult struct {
	WorkflowID string
	RunID      string
}

func (m *Module) startRequestedScreenTest(t *starlark.Thread, requestID string) (string, error) {
	ctx, ok := scriptrt.TemporalWorkflowContextFromThread(t)
	if !ok {
		return "", fmt.Errorf("starting a saved screen test request requires a workflow context")
	}
	result, err := m.startScreenTestRequestFn(ctx, startScreenTestRequestArgs{RequestID: requestID}).Get(ctx)
	if err != nil {
		return "", err
	}
	return result.WorkflowID, nil
}

func (m *Module) startScreenTestRequest(ctx context.Context, args startScreenTestRequestArgs) (*startScreenTestRequestResult, error) {
	requestID, err := uuid.Parse(args.RequestID)
	if err != nil {
		return nil, temporal.NewNonRetryableApplicationError("invalid screen test request ID", "InvalidScreenTestRequest", err)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	request, err := m.loadScreenTestRequest(ctx, tenantUUID, requestID)
	if err != nil {
		return nil, err
	}
	options := request.Options
	prefix := request.CustomWorkflowIDPrefix
	if prefix == "" {
		prefix = options.ScriptName
	}
	logicalID := fmt.Sprintf("screentestfact-%s-%s-%s", prefix, options.WorkflowName, strings.ReplaceAll(requestID.String(), "-", ""))
	scopedID, scopeErr := m.tenantWorkflowExecutor.ResolveID(ctx, workflowexec.LogicalID(logicalID))
	if scopeErr != nil {
		return nil, scopeErr
	}
	workflowID := ClampWorkflowID(scopedID, MaxWorkflowIDLength)
	id, err := m.admitScreenTestRequest(ctx, activity.GetInfo(ctx).WorkflowExecution.ID, requestID, workflowID)
	if err != nil {
		return nil, err
	}
	run, err := m.tenantWorkflowExecutor.Execute(ctx, activity.GetClient(ctx), workflowexec.TenantStartRequest{
		ID: workflowexec.LogicalID(workflowID),
		Options: client.StartWorkflowOptions{
			TaskQueue:                core.ScriptWorkflowName,
			WorkflowIDReusePolicy:    enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
			WorkflowIDConflictPolicy: enums.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING,
		},
	}, RunWorkflowName, runScreenTestArgs{ID: id.String(), RequestID: requestID.String()})
	if err != nil {
		return nil, fmt.Errorf("start requested screen test: %w", err)
	}
	return &startScreenTestRequestResult{WorkflowID: run.GetID(), RunID: run.GetRunID()}, nil
}

func (m *Module) loadScreenTestRequest(ctx context.Context, tenantUUID, requestID uuid.UUID) (*screenTestRequestOptions, error) {
	var request screenTestRequestOptions
	err := m.pool.QueryRow(ctx, `SELECT options FROM screentestfact_requests
		WHERE tenant_uuid = $1 AND request_id = $2`, tenantUUID, requestID).Scan(&request)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, temporal.NewNonRetryableApplicationError("screen test request was not found", "InvalidScreenTestRequest", err)
	}
	if err != nil {
		return nil, fmt.Errorf("load screen test request %s: %w", requestID, err)
	}
	return &request, nil
}

func (m *Module) admitScreenTestRequest(ctx context.Context, callbackID string, requestID uuid.UUID, workflowID string) (uuid.UUID, error) {
	var id uuid.UUID
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		store := orchestration.NewRunStore(tx)
		run, err := store.GetForUpdate(ctx, ModuleName, callbackID)
		if errors.Is(err, orchestration.ErrRunNotFound) || (err == nil &&
			(run.Source != ModuleName || run.Fact != requestedFactName || run.SystemKey != requestID.String())) {
			return temporal.NewNonRetryableApplicationError("screen test request does not match the callback", "InvalidScreenTestRequest", err)
		}
		if err != nil {
			return err
		}
		if run.IngestionState != orchestration.Accepted {
			if run.IngestionState != orchestration.Ingesting || !time.Now().Before(run.IngestionDeadline) {
				return temporal.NewNonRetryableApplicationError("screen test request can no longer be accepted", "InvalidScreenTestRequest", nil)
			}
			if _, _, err = store.TransitionIngestion(ctx, ModuleName, callbackID, orchestration.Accepted, "screen test request accepted"); err != nil {
				return err
			}
		}
		err = tx.QueryRow(ctx, `INSERT INTO screentestfact_runs
			(tenant_uuid, id, request_id, callback_workflow_id, workflow_id)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (tenant_uuid, workflow_id) DO UPDATE
			SET workflow_id = EXCLUDED.workflow_id
			WHERE screentestfact_runs.request_id = EXCLUDED.request_id
			RETURNING id`, run.TenantUUID, uuid.New(), requestID, callbackID, workflowID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return invalidRun("screen test workflow belongs to another request", err)
		}
		return err
	})
	return id, err
}
