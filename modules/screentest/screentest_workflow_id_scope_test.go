// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"strings"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/tracker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// TestScopeStartedScreenTestWorkflowID covers the mode-dependent workflow-side
// tenant scoping used by the Starlark screentest.start path.
func TestScopeStartedScreenTestWorkflowID(t *testing.T) {
	t.Parallel()

	type result struct {
		ID     string
		Scoped bool
	}
	const (
		base       = "screen-test-myscript-myentrypoint-1700000000"
		tenantID   = "tenant-a"
		tenantUUID = "f9915584-3ed1-4187-a027-0e233613290e"
	)

	tests := []struct {
		name       string
		mode       workflowexec.Mode
		setup      func(workflow.Context) workflow.Context
		want       string
		wantScoped bool
		wantErr    bool
	}{
		{
			name: "non-default tenant prefixes the ID with tenantID:uuid",
			mode: workflowexec.ModeMulti,
			setup: func(ctx workflow.Context) workflow.Context {
				ctx = tenantcontext.WithTenantUUID(ctx, tenantUUID)
				return tenantcontext.WithTenantID(ctx, tenantID)
			},
			want:       tenantID + ":" + tenantUUID + ":" + base,
			wantScoped: true,
		},
		{
			name:    "multitenant requires tenant identity",
			mode:    workflowexec.ModeMulti,
			setup:   func(ctx workflow.Context) workflow.Context { return ctx },
			wantErr: true,
		},
		{
			name: "multitenant scopes the default tenant",
			mode: workflowexec.ModeMulti,
			setup: func(ctx workflow.Context) workflow.Context {
				ctx = tenantcontext.WithTenantUUID(ctx, tenant.DefaultTenantUUID.String())
				return tenantcontext.WithTenantID(ctx, tenant.DefaultTenantID)
			},
			want:       tenant.DefaultTenantID + ":" + tenant.DefaultTenantUUID.String() + ":" + base,
			wantScoped: true,
		},
		{
			name:  "single tenant keeps the default tenant unscoped",
			mode:  workflowexec.ModeSingle,
			setup: func(ctx workflow.Context) workflow.Context { return ctx },
			want:  base,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// A workflow test environment reports the new (non-replay) version, so
			// the version gate resolves to the scoping branch; run the helper inside
			// a workflow so it has a real workflow.Context with tenant metadata.
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.ExecuteWorkflow(func(ctx workflow.Context) (result, error) {
				workflowID, scoped, err := scopeStartedScreenTestWorkflowID(
					tc.setup(ctx),
					workflowexec.NewTenantExecutor(tc.mode),
					base,
				)
				return result{ID: workflowID, Scoped: scoped}, err
			})
			if !env.IsWorkflowCompleted() {
				t.Fatal("workflow did not complete")
			}
			err := env.GetWorkflowError()
			if tc.wantErr {
				if err == nil {
					t.Fatal("workflow error = nil, want tenant resolution error")
				}
				return
			}
			if err != nil {
				t.Fatalf("workflow error = %v", err)
			}
			var got result
			if err := env.GetWorkflowResult(&got); err != nil {
				t.Fatalf("GetWorkflowResult() = %v", err)
			}
			if got.ID != tc.want {
				t.Fatalf("scopeStartedScreenTestWorkflowID() ID = %q, want %q", got.ID, tc.want)
			}
			if got.Scoped != tc.wantScoped {
				t.Fatalf("scopeStartedScreenTestWorkflowID() scoped = %t, want %t", got.Scoped, tc.wantScoped)
			}
		})
	}
}

// TestChildTenantIdentityFromContext covers the caller-side decision in
// PhaseRunnerWorkflow_v1: which tenant identity is folded into the child validation
// workflow ID. A non-default tenant yields its full identity (ID and UUID); the default
// tenant resolves to its own identity (tenant.ScopedID no-ops it downstream, exactly as
// the parent path does); an empty context yields the empty identity. Carrying the full
// identity (not the UUID alone) is what keeps two tenants that share a UUID-less
// propagation from colliding again. The version-gated legacy branch, where the helper
// returns empty regardless of the tenant in context, is covered by
// TestPhaseRunnerChildWorkflowID_VersionGated.
func TestChildTenantIdentityFromContext(t *testing.T) {
	t.Parallel()

	const (
		tenantID   = "tenant-a"
		tenantUUID = "f9915584-3ed1-4187-a027-0e233613290e"
	)

	tests := []struct {
		name     string
		setup    func(workflow.Context) workflow.Context
		wantID   string
		wantUUID string
	}{
		{
			name: "non-default tenant yields its full identity",
			setup: func(ctx workflow.Context) workflow.Context {
				ctx = tenantcontext.WithTenantUUID(ctx, tenantUUID)
				return tenantcontext.WithTenantID(ctx, tenantID)
			},
			wantID:   tenantID,
			wantUUID: tenantUUID,
		},
		{
			// The default tenant keeps its identity here; the no-op that leaves the
			// child ID unscoped happens downstream in tenant.ScopedID.
			name: "default tenant resolves to its own identity",
			setup: func(ctx workflow.Context) workflow.Context {
				ctx = tenantcontext.WithTenantUUID(ctx, tenant.DefaultTenantUUID.String())
				return tenantcontext.WithTenantID(ctx, tenant.DefaultTenantID)
			},
			wantID:   tenant.DefaultTenantID,
			wantUUID: tenant.DefaultTenantUUID.String(),
		},
		{
			name:     "no tenant in context resolves to the empty identity",
			setup:    func(ctx workflow.Context) workflow.Context { return ctx },
			wantID:   "",
			wantUUID: "",
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.ExecuteWorkflow(func(ctx workflow.Context) ([]string, error) {
				id, uuid := childTenantIdentityFromContext(tc.setup(ctx))
				return []string{id, uuid}, nil
			})
			if !env.IsWorkflowCompleted() {
				t.Fatal("workflow did not complete")
			}
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow error = %v", err)
			}
			var got []string
			if err := env.GetWorkflowResult(&got); err != nil {
				t.Fatalf("GetWorkflowResult() = %v", err)
			}
			if got[0] != tc.wantID || got[1] != tc.wantUUID {
				t.Fatalf("childTenantIdentityFromContext() = (%q, %q), want (%q, %q)", got[0], got[1], tc.wantID, tc.wantUUID)
			}
		})
	}
}

// TestPhaseRunnerChildWorkflowID_VersionGated exercises the version gate that guards
// child-ID scoping the way PhaseRunnerWorkflow_v1 does: it runs the same two-step the
// workflow runs at its start point (childTenantIdentityFromContext -> computePhaseWorkflowId)
// inside a workflow environment and forces the tenant_scope_screentest_child_workflow_id
// version via env.OnGetVersion. The DefaultVersion case is the one a real workflow only hits
// on replay of a history recorded before this change; forcing it here proves an in-flight
// phase runner keeps producing the byte-identical legacy child ID even with a non-default
// tenant in context, so the deploy is replay-safe. The new-version case proves a fresh run
// scopes the ID. This is the branch the plain helper test cannot reach, since the test
// environment reports the new version for a fresh execution.
func TestPhaseRunnerChildWorkflowID_VersionGated(t *testing.T) {
	t.Parallel()

	const (
		tenantID   = "tenant-a"
		tenantUUID = "f9915584-3ed1-4187-a027-0e233613290e"
		// The unscoped ID the pre-change code produced for this input; an in-flight
		// replay must reproduce it exactly or the child start goes non-deterministic.
		legacyID = "screentest-validation-script-validate-group1-phase-1-initial_check"
	)

	input := PhaseRunInput{
		Options:   ScreenTestOptions{ScriptName: "script", EntrypointName: "validate"},
		PhaseName: "initial_check",
		PhaseNum:  1,
	}
	group := &tracker.NodeGroup{ID: "group1", Nodes: []string{"node1"}}

	tests := []struct {
		name    string
		version workflow.Version
		assert  func(t *testing.T, childID string)
	}{
		{
			name:    "DefaultVersion (in-flight replay) keeps the legacy unscoped child ID",
			version: workflow.DefaultVersion,
			assert: func(t *testing.T, childID string) {
				if childID != legacyID {
					t.Fatalf("legacy replay child ID = %q, want %q", childID, legacyID)
				}
			},
		},
		{
			name:    "new version scopes the child ID for a fresh run",
			version: workflow.Version(1),
			assert: func(t *testing.T, childID string) {
				if want := tenantID + ":" + tenantUUID + ":"; !strings.HasPrefix(childID, want) {
					t.Fatalf("fresh-run child ID = %q, want canonical prefix %q", childID, want)
				}
			},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.OnGetVersion("tenant_scope_screentest_child_workflow_id", workflow.DefaultVersion, 1).Return(tc.version)

			env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
				// A non-default tenant is always in context; the version gate, not the
				// tenant, decides whether it is folded into the child ID.
				ctx = tenantcontext.WithTenantUUID(ctx, tenantUUID)
				ctx = tenantcontext.WithTenantID(ctx, tenantID)
				childTenantID, childTenantUUID := childTenantIdentityFromContext(ctx)
				return computePhaseWorkflowId(&input, group, childTenantID, childTenantUUID), nil
			})
			if !env.IsWorkflowCompleted() {
				t.Fatal("workflow did not complete")
			}
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow error = %v", err)
			}
			var childID string
			if err := env.GetWorkflowResult(&childID); err != nil {
				t.Fatalf("GetWorkflowResult() = %v", err)
			}
			tc.assert(t, childID)
		})
	}
}
