// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflowexec

import (
	"context"
	"errors"
	"strings"
	"testing"

	enums "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type updateStartOperation struct{}

func (*updateStartOperation) Get(context.Context) (client.WorkflowRun, error) { return nil, nil }

type updateClient struct {
	startOptions  client.StartWorkflowOptions
	updateOptions client.UpdateWorkflowOptions
	outcome       error
	called        bool
}

func (c *updateClient) NewWithStartWorkflowOperation(options client.StartWorkflowOptions, _ any, _ ...any) client.WithStartWorkflowOperation {
	c.startOptions = options
	return &updateStartOperation{}
}

func (c *updateClient) UpdateWithStartWorkflow(_ context.Context, options client.UpdateWithStartWorkflowOptions) (client.WorkflowUpdateHandle, error) {
	c.updateOptions = options.UpdateOptions
	c.called = true
	return &updateHandle{err: c.outcome}, nil
}

type updateHandle struct{ err error }

func (*updateHandle) WorkflowID() string               { return "" }
func (*updateHandle) RunID() string                    { return "" }
func (*updateHandle) UpdateID() string                 { return "" }
func (h *updateHandle) Get(context.Context, any) error { return h.err }

func TestTenantUpdateWithStartScopesAndAwaitsAdmissionOutcome(t *testing.T) {
	tenantIdentity := identity.TenantIdentity{TenantID: "tenant-a", TenantUUID: "11111111-1111-4111-8111-111111111111"}
	ctx := identity.WithIdentity(t.Context(), identity.ForUser("tester@nvidia.com", "").WithTenant(tenantIdentity))
	tc := &updateClient{outcome: errors.New("validator rejected update")}
	request := TenantStartRequest{ID: LogicalID("mqtt-forward"), Options: client.StartWorkflowOptions{TaskQueue: "mqtt"}}
	err := NewTenantExecutor(ModeMulti).UpdateWithStart(ctx, tc, request, "mqtt/message", "opaque", "mqtt/forward", []string(nil))
	if !errors.Is(err, tc.outcome) {
		t.Fatalf("admission error = %v, want validator outcome", err)
	}
	want := "tenant-a:11111111-1111-4111-8111-111111111111:mqtt-forward"
	if tc.startOptions.ID != want || tc.updateOptions.WorkflowID != want {
		t.Fatalf("start ID = %q, update ID = %q, want %q", tc.startOptions.ID, tc.updateOptions.WorkflowID, want)
	}
	if tc.startOptions.WorkflowIDConflictPolicy != enums.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING || tc.updateOptions.WaitForStage != client.WorkflowUpdateStageCompleted {
		t.Fatalf("update start policy = %v, wait stage = %v", tc.startOptions.WorkflowIDConflictPolicy, tc.updateOptions.WaitForStage)
	}
	if tc.startOptions.Memo[tenantcontext.WorkflowMemoKeyTenantUUID] != tenantIdentity.TenantUUID || tc.startOptions.Memo[tenantcontext.WorkflowMemoKeyTenantID] != tenantIdentity.TenantID {
		t.Fatalf("tenant memo = %v", tc.startOptions.Memo)
	}
	gotUUID, ok := tc.startOptions.TypedSearchAttributes.GetKeyword(tenantUUIDSearchAttribute)
	if !ok || gotUUID != tenantIdentity.TenantUUID {
		t.Fatalf("tenant UUID search attribute = %q, %v", gotUUID, ok)
	}
	tc.outcome = nil
	if err := NewTenantExecutor(ModeMulti).UpdateWithStart(ctx, tc, request, "mqtt/message", "opaque", "mqtt/forward", []string(nil)); err != nil {
		t.Fatalf("completed update = %v", err)
	}
}

func TestTenantUpdateWithStartRejectsMissingTenantAndAutoID(t *testing.T) {
	tc := &updateClient{}
	if err := NewTenantExecutor(ModeMulti).UpdateWithStart(t.Context(), tc, TenantStartRequest{ID: LogicalID("mqtt-forward")}, "update", nil, "forward"); err == nil || !strings.Contains(err.Error(), "required in multitenant mode") {
		t.Fatalf("missing tenant error = %v", err)
	}
	if err := NewTenantExecutor(ModeSingle).UpdateWithStart(t.Context(), tc, TenantStartRequest{ID: AutoID()}, "update", nil, "forward"); err == nil || !strings.Contains(err.Error(), "requires LogicalID") {
		t.Fatalf("auto-ID error = %v", err)
	}
	if tc.called {
		t.Fatal("invalid update reached Temporal client")
	}
}
