// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/orchestration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

type screenTestRequestOptions struct {
	Options                ScreenTestOptions `json:"options"`
	CustomWorkflowIDPrefix string            `json:"custom_workflow_id_prefix"`
}

func (m *Module) recordScreenTestRequest(ctx context.Context, requestID uuid.UUID, options ScreenTestOptions, customWorkflowIDPrefix string) error {
	if m.pool == nil {
		return fmt.Errorf("screen test request database is not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	if _, err := m.pool.Exec(ctx, `
		INSERT INTO screentest_requests (tenant_uuid, request_id, options)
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
			{Type: "entrypoint_name", Value: options.EntrypointName},
		},
	}}); err != nil {
		return fmt.Errorf("publish screen test request fact: %w", err)
	}
	if _, err := m.pool.Exec(ctx, `
		UPDATE screentest_requests SET fact_published_at = now()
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

func (sta *screentestActivities) startScreenTestRequest(ctx context.Context, args startScreenTestRequestArgs) (*executeScreenTestWorkflowResult, error) {
	requestID, err := uuid.Parse(args.RequestID)
	if err != nil {
		return nil, temporal.NewNonRetryableApplicationError("invalid screen test request ID", "InvalidScreenTestRequest", err)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	var request screenTestRequestOptions
	err = sta.module.pool.QueryRow(ctx, `SELECT options FROM screentest_requests
		WHERE tenant_uuid = $1 AND request_id = $2`, tenantUUID, requestID).Scan(&request)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, temporal.NewNonRetryableApplicationError("screen test request was not found", "InvalidScreenTestRequest", err)
	}
	if err != nil {
		return nil, fmt.Errorf("load screen test request %s: %w", requestID, err)
	}
	if err := sta.module.admitScreenTestRequest(ctx, activity.GetInfo(ctx).WorkflowExecution.ID, requestID); err != nil {
		return nil, err
	}

	options := request.Options
	scriptID := "latest"
	if options.ScriptID != nil {
		scriptID = options.ScriptID.String()
	}
	_, workflowOptions := prepareScreenTestStart(request.CustomWorkflowIDPrefix, options, scriptID)
	prefix := request.CustomWorkflowIDPrefix
	if prefix == "" {
		prefix = options.ScriptName
	}
	logicalID := fmt.Sprintf("screen-test-%s-%s-%s", prefix, options.EntrypointName, strings.ReplaceAll(requestID.String(), "-", ""))
	scopedID, scopeErr := sta.module.tenantWorkflowExecutor.ResolveID(ctx, workflowexec.LogicalID(logicalID))
	if scopeErr != nil {
		return nil, scopeErr
	}
	workflowOptions.ID = ClampWorkflowID(scopedID, MaxWorkflowIDLength)
	workflowOptions.WorkflowIDReusePolicy = enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE
	return sta.executeScreenTestWorkflow(ctx, executeScreenTestWorkflowArgs{
		WorkflowOptions: workflowOptions,
		WorkflowName:    ScreenTestOrchestrationWorkflowName,
		Options:         options,
		RunAsync:        true,
	})
}

func (m *Module) admitScreenTestRequest(ctx context.Context, callbackID string, requestID uuid.UUID) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		store := orchestration.NewRunStore(tx)
		run, err := store.GetForUpdate(ctx, ModuleName, callbackID)
		if errors.Is(err, orchestration.ErrRunNotFound) || (err == nil &&
			(run.Source != ModuleName || run.Fact != requestedFactName || run.SystemKey != requestID.String())) {
			return temporal.NewNonRetryableApplicationError("screen test request does not match the callback", "InvalidScreenTestRequest", err)
		}
		if err != nil {
			return err
		}
		if run.IngestionState == orchestration.Accepted {
			return nil
		}
		if run.IngestionState != orchestration.Ingesting || !time.Now().Before(run.IngestionDeadline) {
			return temporal.NewNonRetryableApplicationError("screen test request can no longer be accepted", "InvalidScreenTestRequest", nil)
		}
		_, _, err = store.TransitionIngestion(ctx, ModuleName, callbackID, orchestration.Accepted, "screen test request accepted")
		return err
	})
}
