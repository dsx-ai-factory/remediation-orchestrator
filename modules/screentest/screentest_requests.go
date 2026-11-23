// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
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
		return fmt.Errorf("mark screen test request fact published: %w", err)
	}
	return nil
}
