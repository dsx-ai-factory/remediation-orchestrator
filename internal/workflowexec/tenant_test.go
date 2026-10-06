// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package workflowexec

import (
	"context"
	"strings"
	"testing"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func TestPrepareStartScopesByTenantMode(t *testing.T) {
	nonDefault := identity.TenantIdentity{
		TenantUUID: "11111111-1111-4111-8111-111111111111",
		TenantID:   "tenant-a",
	}
	defaultIdentity := identity.TenantIdentity{
		TenantUUID: tenant.DefaultTenantUUID.String(),
		TenantID:   tenant.DefaultTenantID,
	}
	tests := []struct {
		name    string
		mode    Mode
		tenant  identity.TenantIdentity
		wantID  string
		wantErr string
	}{
		{name: "single implicit default", mode: ModeSingle, wantID: "repair-node-1"},
		{name: "single explicit default", mode: ModeSingle, tenant: defaultIdentity, wantID: "repair-node-1"},
		{name: "single legacy default UUID", mode: ModeSingle, tenant: identity.TenantIdentity{TenantUUID: defaultIdentity.TenantUUID}, wantID: "repair-node-1"},
		{name: "single legacy UUID as tenant ID", mode: ModeSingle, tenant: identity.TenantIdentity{TenantUUID: defaultIdentity.TenantUUID, TenantID: defaultIdentity.TenantUUID}, wantID: "repair-node-1"},
		{name: "single rejects non-default", mode: ModeSingle, tenant: nonDefault, wantErr: "invalid in single-tenant mode"},
		{name: "multi scopes non-default", mode: ModeMulti, tenant: nonDefault, wantID: "tenant-a:11111111-1111-4111-8111-111111111111:repair-node-1"},
		{name: "multi scopes default", mode: ModeMulti, tenant: defaultIdentity, wantID: "default:" + tenant.DefaultTenantUUID.String() + ":repair-node-1"},
		{name: "multi rejects missing", mode: ModeMulti, wantErr: "required in multitenant mode"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			if test.tenant != (identity.TenantIdentity{}) {
				ctx = identity.WithIdentity(ctx, identity.ForUser("tester@nvidia.com", "").WithTenant(test.tenant))
			}
			executor := NewTenantExecutor(test.mode)
			preparedContext, gotID, options, err := executor.prepareStart(ctx, TenantStartRequest{
				ID: LogicalID("repair-node-1"),
				Options: client.StartWorkflowOptions{
					Memo: map[string]any{"caller": "kept"},
				},
			})
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("prepareStart() error = %v, want substring %q", err, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("prepareStart() error = %v", err)
			}
			if gotID != test.wantID {
				t.Fatalf("workflow ID = %q, want %q", gotID, test.wantID)
			}
			if got := options.Memo["caller"]; got != "kept" {
				t.Fatalf("caller memo = %v, want kept", got)
			}
			wantTenant := test.tenant
			if test.mode == ModeSingle {
				wantTenant = defaultIdentity
			}
			if got := tenantcontext.TenantIdentityFromContext(preparedContext); got != wantTenant {
				t.Fatalf("prepared tenant = %+v, want %+v", got, wantTenant)
			}
			if got := options.Memo[tenantcontext.WorkflowMemoKeyTenantUUID]; got != wantTenant.TenantUUID {
				t.Fatalf("tenant UUID memo = %v, want %q", got, wantTenant.TenantUUID)
			}
			if got := options.Memo[tenantcontext.WorkflowMemoKeyTenantID]; got != wantTenant.TenantID {
				t.Fatalf("tenant ID memo = %v, want %q", got, wantTenant.TenantID)
			}
			gotTenantUUID, ok := options.TypedSearchAttributes.GetKeyword(tenantUUIDSearchAttribute)
			if !ok || gotTenantUUID != wantTenant.TenantUUID {
				t.Fatalf("TenantUUID = %q, %v, want %q", gotTenantUUID, ok, wantTenant.TenantUUID)
			}
		})
	}
}

func TestResolveIDScopesSameLogicalIDByTenant(t *testing.T) {
	executor := NewTenantExecutor(ModeMulti)
	tenants := []identity.TenantIdentity{
		{TenantUUID: "11111111-1111-4111-8111-111111111111", TenantID: "tenant-a"},
		{TenantUUID: "22222222-2222-4222-8222-222222222222", TenantID: "tenant-b"},
	}
	for _, tenantIdentity := range tenants {
		ctx := identity.WithIdentity(context.Background(), identity.ForUser("tester@nvidia.com", "").WithTenant(tenantIdentity))
		got, err := executor.ResolveID(ctx, LogicalID("repair-node-1"))
		if err != nil {
			t.Fatalf("ResolveID(%s) error = %v", tenantIdentity.TenantID, err)
		}
		want := tenantIdentity.TenantID + ":" + tenantIdentity.TenantUUID + ":repair-node-1"
		if got != want {
			t.Fatalf("ResolveID(%s) = %q, want %q", tenantIdentity.TenantID, got, want)
		}
	}
}

func TestPrepareScheduleScopesScheduleAndAction(t *testing.T) {
	tenantIdentity := identity.TenantIdentity{
		TenantUUID: "11111111-1111-4111-8111-111111111111",
		TenantID:   "tenant-a",
	}
	ctx := identity.WithIdentity(context.Background(), identity.ForUser("tester@nvidia.com", "").WithTenant(tenantIdentity))
	executor := NewTenantExecutor(ModeMulti)

	options, err := executor.PrepareSchedule(ctx, TenantScheduleRequest{
		ID:       LogicalID("hourly-repair"),
		ActionID: LogicalID("hourly-repair-run"),
		Options: client.ScheduleOptions{
			Action: &client.ScheduleWorkflowAction{
				Workflow: "repair",
				Memo:     map[string]any{"caller": "kept"},
			},
		},
	})
	if err != nil {
		t.Fatalf("PrepareSchedule() error = %v", err)
	}
	prefix := "tenant-a:11111111-1111-4111-8111-111111111111:"
	if options.ID != prefix+"hourly-repair" {
		t.Fatalf("schedule ID = %q, want %q", options.ID, prefix+"hourly-repair")
	}
	action := options.Action.(*client.ScheduleWorkflowAction)
	if action.ID != prefix+"hourly-repair-run" {
		t.Fatalf("action ID = %q, want %q", action.ID, prefix+"hourly-repair-run")
	}
	if got := action.Memo[tenantcontext.WorkflowMemoKeyTenantUUID]; got != tenantIdentity.TenantUUID {
		t.Fatalf("tenant UUID memo = %v, want %q", got, tenantIdentity.TenantUUID)
	}
	gotTenantUUID, ok := options.TypedSearchAttributes.GetKeyword(temporal.NewSearchAttributeKeyKeyword(SearchAttributeTenantUUID))
	if !ok || gotTenantUUID != tenantIdentity.TenantUUID {
		t.Fatalf("schedule TenantUUID = %q, %v, want %q", gotTenantUUID, ok, tenantIdentity.TenantUUID)
	}
}

func TestPrepareScheduleNormalizesConflictingPropagationContext(t *testing.T) {
	selectedTenant := identity.TenantIdentity{
		TenantUUID: "11111111-1111-4111-8111-111111111111",
		TenantID:   "tenant-a",
	}
	propagatedTenant := identity.TenantIdentity{
		TenantUUID: "22222222-2222-4222-8222-222222222222",
		TenantID:   "tenant-b",
	}
	ctx := identity.WithIdentity(context.Background(), identity.ForUser("tester@nvidia.com", "").WithTenant(selectedTenant))
	ctx = tenantcontext.WithTenantUUIDInContext(ctx, propagatedTenant.TenantUUID)
	ctx = tenantcontext.WithTenantIDInContext(ctx, propagatedTenant.TenantID)

	preparedContext, options, err := NewTenantExecutor(ModeMulti).prepareSchedule(ctx, TenantScheduleRequest{
		ID:       LogicalID("hourly-repair"),
		ActionID: LogicalID("hourly-repair-run"),
		Options: client.ScheduleOptions{Action: &client.ScheduleWorkflowAction{
			Workflow: "repair",
		}},
	})
	if err != nil {
		t.Fatalf("prepareSchedule() error = %v", err)
	}
	if got := tenantcontext.FromActivityContext(preparedContext); got != selectedTenant.TenantUUID {
		t.Fatalf("propagated tenant UUID = %q, want %q", got, selectedTenant.TenantUUID)
	}
	if got := tenantcontext.TenantIDFromActivityContext(preparedContext); got != selectedTenant.TenantID {
		t.Fatalf("propagated tenant ID = %q, want %q", got, selectedTenant.TenantID)
	}
	if got := identity.FromContext(preparedContext).TenantIdentity; got != selectedTenant {
		t.Fatalf("actor tenant = %+v, want %+v", got, selectedTenant)
	}
	action := options.Action.(*client.ScheduleWorkflowAction)
	if got := action.Memo[tenantcontext.WorkflowMemoKeyTenantUUID]; got != selectedTenant.TenantUUID {
		t.Fatalf("tenant UUID memo = %v, want %q", got, selectedTenant.TenantUUID)
	}
	if got := action.Memo[tenantcontext.WorkflowMemoKeyTenantID]; got != selectedTenant.TenantID {
		t.Fatalf("tenant ID memo = %v, want %q", got, selectedTenant.TenantID)
	}
}

func TestPrepareScheduleScopesDefaultTenantInMultiTenantMode(t *testing.T) {
	tenantIdentity := identity.TenantIdentity{
		TenantUUID: tenant.DefaultTenantUUID.String(),
		TenantID:   tenant.DefaultTenantID,
	}
	ctx := identity.WithIdentity(context.Background(), identity.ForUser("tester@nvidia.com", "").WithTenant(tenantIdentity))
	executor := NewTenantExecutor(ModeMulti)

	options, err := executor.PrepareSchedule(ctx, TenantScheduleRequest{
		ID:       LogicalID("hourly-repair"),
		ActionID: LogicalID("hourly-repair-run"),
		Options: client.ScheduleOptions{Action: &client.ScheduleWorkflowAction{
			Workflow: "repair",
		}},
	})
	if err != nil {
		t.Fatalf("PrepareSchedule() error = %v", err)
	}
	prefix := tenant.DefaultTenantID + ":" + tenant.DefaultTenantUUID.String() + ":"
	if options.ID != prefix+"hourly-repair" {
		t.Fatalf("schedule ID = %q, want %q", options.ID, prefix+"hourly-repair")
	}
	if got := options.Action.(*client.ScheduleWorkflowAction).ID; got != prefix+"hourly-repair-run" {
		t.Fatalf("action ID = %q, want %q", got, prefix+"hourly-repair-run")
	}
}

func TestPrepareSchedulePreservesSingleTenantIDs(t *testing.T) {
	executor := NewTenantExecutor(ModeSingle)
	options, err := executor.PrepareSchedule(context.Background(), TenantScheduleRequest{
		ID:       LogicalID("hourly-repair"),
		ActionID: LogicalID("hourly-repair-run"),
		Options: client.ScheduleOptions{Action: &client.ScheduleWorkflowAction{
			Workflow: "repair",
		}},
	})
	if err != nil {
		t.Fatalf("PrepareSchedule() error = %v", err)
	}
	if options.ID != "hourly-repair" {
		t.Fatalf("schedule ID = %q, want legacy single-tenant ID", options.ID)
	}
	if got := options.Action.(*client.ScheduleWorkflowAction).ID; got != "hourly-repair-run" {
		t.Fatalf("action ID = %q, want legacy single-tenant ID", got)
	}
}

func TestNewScheduleActionRejectsAutoID(t *testing.T) {
	executor := NewTenantExecutor(ModeSingle)
	_, err := executor.NewScheduleAction(context.Background(), TenantScheduleActionRequest{
		ID: AutoID(),
		Action: client.ScheduleWorkflowAction{
			Workflow: "repair",
		},
	})
	if err == nil || !strings.Contains(err.Error(), "cannot use AutoID") {
		t.Fatalf("NewScheduleAction() error = %v, want AutoID rejection", err)
	}
}

func TestPrepareScheduleRejectsAutoActionID(t *testing.T) {
	executor := NewTenantExecutor(ModeSingle)
	_, err := executor.PrepareSchedule(context.Background(), TenantScheduleRequest{
		ID:       LogicalID("hourly-repair"),
		ActionID: AutoID(),
		Options: client.ScheduleOptions{Action: &client.ScheduleWorkflowAction{
			Workflow: "repair",
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "cannot use AutoID") {
		t.Fatalf("PrepareSchedule() error = %v, want action AutoID rejection", err)
	}
}

func TestPrepareStartAutoID(t *testing.T) {
	executor := NewTenantExecutor(ModeSingle)
	_, workflowID, options, err := executor.prepareStart(context.Background(), TenantStartRequest{ID: AutoID()})
	if err != nil {
		t.Fatalf("prepareStart() error = %v", err)
	}
	if workflowID != "" || options.ID != "" {
		t.Fatalf("auto workflow IDs = %q, %q, want empty", workflowID, options.ID)
	}
}

func TestPrepareStartRejectsSDKWorkflowID(t *testing.T) {
	executor := NewTenantExecutor(ModeSingle)
	_, _, _, err := executor.prepareStart(context.Background(), TenantStartRequest{
		ID:      LogicalID("logical"),
		Options: client.StartWorkflowOptions{ID: "physical"},
	})
	if err == nil || !strings.Contains(err.Error(), "StartWorkflowOptions.ID must be empty") {
		t.Fatalf("prepareStart() error = %v, want conflicting ID error", err)
	}
}

func TestModeForDynamicLoading(t *testing.T) {
	if got := ModeForDynamicLoading(false); got != ModeSingle {
		t.Fatalf("ModeForDynamicLoading(false) = %q, want %q", got, ModeSingle)
	}
	if got := ModeForDynamicLoading(true); got != ModeMulti {
		t.Fatalf("ModeForDynamicLoading(true) = %q, want %q", got, ModeMulti)
	}
}

func TestMustTenantExecutorRejectsMissingDependency(t *testing.T) {
	defer func() {
		if recovered := recover(); recovered == nil {
			t.Fatal("MustTenantExecutor(nil) did not panic")
		}
	}()
	MustTenantExecutor(nil)
}

func TestExecutorRejectsUnknownModeWhenUsed(t *testing.T) {
	executor := NewTenantExecutor(Mode("unknown"))
	if _, _, _, err := executor.prepareStart(context.Background(), TenantStartRequest{ID: LogicalID("repair")}); err == nil {
		t.Fatal("prepareStart() error = nil, want unknown mode error")
	}
}

func TestScopeVisibilityQuery(t *testing.T) {
	baseQuery := "ScriptWorkflowName = 'repair/run' AND ExecutionStatus = 'Running'"
	nonDefault := identity.TenantIdentity{
		TenantUUID: "11111111-1111-4111-8111-111111111111",
		TenantID:   "tenant-a",
	}
	defaultIdentity := identity.TenantIdentity{
		TenantUUID: tenant.DefaultTenantUUID.String(),
		TenantID:   tenant.DefaultTenantID,
	}
	tests := []struct {
		name    string
		mode    Mode
		tenant  identity.TenantIdentity
		query   string
		want    string
		wantErr string
	}{
		{
			name:   "multi scopes non-default tenant exactly",
			mode:   ModeMulti,
			tenant: nonDefault,
			query:  baseQuery,
			want:   "(" + baseQuery + ") AND TenantUUID = '" + nonDefault.TenantUUID + "'",
		},
		{
			name:   "multi scopes default tenant exactly",
			mode:   ModeMulti,
			tenant: defaultIdentity,
			query:  baseQuery,
			want:   "(" + baseQuery + ") AND TenantUUID = '" + defaultIdentity.TenantUUID + "'",
		},
		{
			name:   "multi scopes empty query",
			mode:   ModeMulti,
			tenant: nonDefault,
			want:   "TenantUUID = '" + nonDefault.TenantUUID + "'",
		},
		{
			name:   "multi preserves terminal order by",
			mode:   ModeMulti,
			tenant: nonDefault,
			query:  baseQuery + " ORDER BY StartTime DESC",
			want:   "(" + baseQuery + ") AND TenantUUID = '" + nonDefault.TenantUUID + "' ORDER BY StartTime DESC",
		},
		{
			name:   "multi ignores order by inside string literal",
			mode:   ModeMulti,
			tenant: nonDefault,
			query:  "CustomKeywordField = 'ORDER BY value' ORDER BY StartTime DESC",
			want:   "(CustomKeywordField = 'ORDER BY value') AND TenantUUID = '" + nonDefault.TenantUUID + "' ORDER BY StartTime DESC",
		},
		{
			name:  "single preserves legacy query",
			mode:  ModeSingle,
			query: baseQuery,
			want:  baseQuery,
		},
		{
			name:    "multi rejects missing tenant",
			mode:    ModeMulti,
			query:   baseQuery,
			wantErr: "required in multitenant mode",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			if test.tenant != (identity.TenantIdentity{}) {
				ctx = identity.WithIdentity(ctx, identity.ForUser("tester@nvidia.com", "").WithTenant(test.tenant))
			}
			got, err := NewTenantExecutor(test.mode).ScopeVisibilityQuery(ctx, test.query)
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("ScopeVisibilityQuery() error = %v, want substring %q", err, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ScopeVisibilityQuery() error = %v", err)
			}
			if got != test.want {
				t.Fatalf("ScopeVisibilityQuery() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestExecuteChildInheritsTenantFromParent(t *testing.T) {
	env, executor := newChildTestEnvironment(t)
	tenantIdentity := identity.TenantIdentity{
		TenantUUID: "11111111-1111-4111-8111-111111111111",
		TenantID:   "tenant-a",
	}
	parent := func(ctx workflow.Context) (childContextResult, error) {
		ctx = identity.WithIdentityInWorkflow(ctx, identity.ForUser("tester@nvidia.com", "request-1").WithTenant(tenantIdentity))
		future, err := executor.ExecuteChild(ctx, TenantChildRequest{ID: LogicalID("child-id")}, "tenantworkflow-test-child")
		if err != nil {
			return childContextResult{}, err
		}
		var result childContextResult
		if err := future.Get(ctx, &result); err != nil {
			return childContextResult{}, err
		}
		return result, nil
	}

	env.ExecuteWorkflow(parent)
	assertChildContextResult(t, env, tenantIdentity)
}

func TestExecuteChildPreservesSingleTenantCompatibility(t *testing.T) {
	env, _ := newChildTestEnvironment(t)
	executor := NewTenantExecutor(ModeSingle)
	parent := func(ctx workflow.Context) (childContextResult, error) {
		future, err := executor.ExecuteChild(ctx, TenantChildRequest{ID: LogicalID("child-id")}, "tenantworkflow-test-child")
		if err != nil {
			return childContextResult{}, err
		}
		var result childContextResult
		if err := future.Get(ctx, &result); err != nil {
			return childContextResult{}, err
		}
		return result, nil
	}

	env.ExecuteWorkflow(parent)
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("parent workflow failed: %v", err)
	}
	var got childContextResult
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatalf("get parent result: %v", err)
	}
	if got.WorkflowID != "child-id" {
		t.Fatalf("child workflow ID = %q, want unscoped logical ID", got.WorkflowID)
	}
	if got.Tenant != (identity.TenantIdentity{}) {
		t.Fatalf("child tenant = %+v, want no newly propagated tenant", got.Tenant)
	}
}

func TestExecuteTenantChildFromGlobalSelectsTenant(t *testing.T) {
	env, executor := newChildTestEnvironment(t)
	tenantIdentity := identity.TenantIdentity{
		TenantUUID: "11111111-1111-4111-8111-111111111111",
		TenantID:   "tenant-a",
	}
	parent := func(ctx workflow.Context) (childContextResult, error) {
		ctx = identity.WithIdentityInWorkflow(ctx, identity.ForUser("tester@nvidia.com", "request-1"))
		future, err := executor.ExecuteTenantChildFromGlobal(ctx, tenantIdentity, TenantChildRequest{ID: LogicalID("child-id")}, "tenantworkflow-test-child")
		if err != nil {
			return childContextResult{}, err
		}
		var result childContextResult
		if err := future.Get(ctx, &result); err != nil {
			return childContextResult{}, err
		}
		return result, nil
	}

	env.ExecuteWorkflow(parent)
	assertChildContextResult(t, env, tenantIdentity)
}

func TestExecuteTenantChildFromGlobalRejectsTenantParent(t *testing.T) {
	env, executor := newChildTestEnvironment(t)
	parentTenant := identity.TenantIdentity{
		TenantUUID: "11111111-1111-4111-8111-111111111111",
		TenantID:   "tenant-a",
	}
	selectedTenant := identity.TenantIdentity{
		TenantUUID: "22222222-2222-4222-8222-222222222222",
		TenantID:   "tenant-b",
	}
	parent := func(ctx workflow.Context) (string, error) {
		ctx = identity.WithIdentityInWorkflow(ctx, identity.ForUser("tester@nvidia.com", "request-1").WithTenant(parentTenant))
		_, err := executor.ExecuteTenantChildFromGlobal(ctx, selectedTenant, TenantChildRequest{ID: LogicalID("child-id")}, "tenantworkflow-test-child")
		if err == nil {
			return "", nil
		}
		return err.Error(), nil
	}

	env.ExecuteWorkflow(parent)
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("tenant parent workflow failed: %v", err)
	}
	var got string
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatalf("get parent result: %v", err)
	}
	if !strings.Contains(got, "requires a global parent") {
		t.Fatalf("ExecuteTenantChildFromGlobal() error = %q, want global-parent rejection", got)
	}
}

func TestExecuteChildRejectsMissingTenantInMultiTenantMode(t *testing.T) {
	env, executor := newChildTestEnvironment(t)
	parent := func(ctx workflow.Context) (string, error) {
		_, err := executor.ExecuteChild(ctx, TenantChildRequest{ID: LogicalID("child-id")}, "tenantworkflow-test-child")
		if err == nil {
			return "", nil
		}
		return err.Error(), nil
	}

	env.ExecuteWorkflow(parent)
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("global parent workflow failed: %v", err)
	}
	var got string
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatalf("get parent result: %v", err)
	}
	if !strings.Contains(got, "required in multitenant mode") {
		t.Fatalf("ExecuteChild() error = %q, want missing-tenant rejection", got)
	}
}

type childContextResult struct {
	WorkflowID string
	Tenant     identity.TenantIdentity
	Actor      identity.Identity
}

func childWorkflowContext(ctx workflow.Context) (childContextResult, error) {
	return childContextResult{
		WorkflowID: workflow.GetInfo(ctx).WorkflowExecution.ID,
		Tenant:     tenantcontext.TenantIdentityFromWorkflowContext(ctx),
		Actor:      identity.FromWorkflowContext(ctx),
	}, nil
}

func newChildTestEnvironment(t *testing.T) (*testsuite.TestWorkflowEnvironment, *TenantExecutor) {
	t.Helper()
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetContextPropagators([]workflow.ContextPropagator{tenantcontext.NewPropagator(), identity.NewPropagator()})
	env.RegisterWorkflowWithOptions(childWorkflowContext, workflow.RegisterOptions{Name: "tenantworkflow-test-child"})
	return env, NewTenantExecutor(ModeMulti)
}

func assertChildContextResult(t *testing.T, env *testsuite.TestWorkflowEnvironment, tenantIdentity identity.TenantIdentity) {
	t.Helper()
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("parent workflow failed: %v", err)
	}
	var got childContextResult
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatalf("get parent result: %v", err)
	}
	wantID := tenantIdentity.TenantID + ":" + tenantIdentity.TenantUUID + ":child-id"
	if got.WorkflowID != wantID {
		t.Fatalf("child workflow ID = %q, want %q", got.WorkflowID, wantID)
	}
	if got.Tenant != tenantIdentity {
		t.Fatalf("child tenant = %+v, want %+v", got.Tenant, tenantIdentity)
	}
	wantActor := identity.ForUser("tester@nvidia.com", "request-1").WithTenant(tenantIdentity)
	if got.Actor != wantActor {
		t.Fatalf("child actor = %+v, want %+v", got.Actor, wantActor)
	}
}
