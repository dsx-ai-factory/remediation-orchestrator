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
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/orchestration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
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

// requestScreenTest is the Starlark binding for submitting a test request.
// It creates a request ID stable across workflow replays, schedules
// requestScreenTestActivity as a Temporal activity, and returns the request ID.
func (m *Module) requestScreenTest(t *starlark.Thread, options map[string]any, prefix string) (string, error) {
	ctx, ok := scriptrt.TemporalWorkflowContextFromThread(t)
	if !ok {
		return "", fmt.Errorf("requesting a screen test requires a workflow context")
	}
	var requestID string
	if err := workflow.SideEffect(ctx, func(workflow.Context) any { return uuid.NewString() }).Get(&requestID); err != nil {
		return "", err
	}
	result, err := m.requestScreenTestActivityFn(ctx, requestScreenTestArgs{RequestID: requestID, Options: options, CustomWorkflowIDPrefix: prefix}).Get(ctx)
	if err != nil {
		return "", err
	}
	return result.RequestID, nil
}

// requestScreenTestActivity is the activity scheduled by requestScreenTest.
// It validates the settings, records who requested the test, and calls
// saveRequestAndPublishFact to save the request and publish its fact.
func (m *Module) requestScreenTestActivity(ctx context.Context, args requestScreenTestArgs) (*requestScreenTestResult, error) {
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
	if err = m.saveRequestAndPublishFact(ctx, requestID, options, args.CustomWorkflowIDPrefix); err != nil {
		return nil, err
	}
	return &requestScreenTestResult{RequestID: requestID.String()}, nil
}

// saveRequestAndPublishFact inserts the request in screentestfact_requests, then
// publishes its requested fact in the knowledge graph. A publication failure
// returns an error and leaves the request saved. After publication, it attempts
// to set fact_published_at; failure to save that timestamp is logged.
func (m *Module) saveRequestAndPublishFact(ctx context.Context, requestID uuid.UUID, options screenTestLaunchOptions, customWorkflowIDPrefix string) error {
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

type getRequestArgs struct {
	RequestID string
}

type getRequestResult struct {
	Found           bool
	RequestID       string
	Settings        map[string]any
	CreatedAt       time.Time
	FactPublishedAt *time.Time
}

// getRequest is the Starlark binding for reading a saved request. It schedules
// getRequestActivity as a Temporal activity and returns the request
// dictionary, or None when the current tenant has no matching request.
func (m *Module) getRequest(t *starlark.Thread, requestID string) (any, error) {
	ctx, ok := scriptrt.TemporalWorkflowContextFromThread(t)
	if !ok {
		return nil, fmt.Errorf("looking up a screen test request requires a workflow context")
	}
	result, err := m.getRequestActivityFn(ctx, getRequestArgs{RequestID: requestID}).Get(ctx)
	if err != nil {
		return nil, err
	}
	if !result.Found {
		return nil, nil
	}
	var publishedAt any
	if result.FactPublishedAt != nil {
		publishedAt = result.FactPublishedAt.UTC().Format(time.RFC3339Nano)
	}
	return map[string]any{
		"request_id":        result.RequestID,
		"settings":          result.Settings,
		"created_at":        result.CreatedAt.UTC().Format(time.RFC3339Nano),
		"fact_published_at": publishedAt,
	}, nil
}

// getRequestActivity is the activity scheduled by getRequest. It reads the
// current tenant's request settings and timestamps, reporting Found=false when
// the request does not exist in that tenant.
func (m *Module) getRequestActivity(ctx context.Context, args getRequestArgs) (*getRequestResult, error) {
	requestID, err := uuid.Parse(args.RequestID)
	if err != nil {
		return nil, temporal.NewNonRetryableApplicationError("invalid screen test request ID", "InvalidScreenTestRequest", err)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	var request screenTestRequestOptions
	var result getRequestResult
	err = m.pool.QueryRow(ctx, `SELECT options, created_at, fact_published_at FROM screentestfact_requests
		WHERE tenant_uuid = $1 AND request_id = $2`, tenantUUID, requestID).Scan(&request, &result.CreatedAt, &result.FactPublishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return &result, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load screen test request %s: %w", requestID, err)
	}
	result.Found = true
	result.RequestID = requestID.String()
	result.Settings = map[string]any{
		"script_name":               request.Options.ScriptName,
		"workflow_name":             request.Options.WorkflowName,
		"args":                      request.Options.Args,
		"requested_by":              request.Options.RequestedBy,
		"custom_workflow_id_prefix": request.CustomWorkflowIDPrefix,
	}
	if request.Options.ScriptID != nil {
		result.Settings["script_id"] = request.Options.ScriptID.String()
	}
	return &result, nil
}

// loadScreenTestRequest reads the saved launch settings for a request in the
// specified tenant. A missing request returns a nonretryable error.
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
