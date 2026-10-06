// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

const (
	testMaestroVPCID = "11111111-1111-4111-8111-111111111111"
	testPeeringID    = "33333333-3333-4333-8333-333333333333"
)

type stubBreakfixNetworkActivities struct {
	ensureVPCResult *EnsureTenantOperationsVPCResult
	getVPCResults   []*GetVPCResult
	resolveResult   *ResolveBreakfixNetworkContextResult
	peeringResult   *EnsureVPCPeeringResult

	ensureVPCCalls int
	getVPCCalls    int
	resolveCalls   int
	peeringCalls   int
	ensureVPCArgs  EnsureTenantOperationsVPCArgs
	getVPCArgs     GetVPCArgs
	resolveArgs    ResolveBreakfixNetworkContextArgs
	peeringArgs    EnsureVPCPeeringArgs
}

func (s *stubBreakfixNetworkActivities) ensureVPC(_ context.Context, args EnsureTenantOperationsVPCArgs) (*EnsureTenantOperationsVPCResult, error) {
	s.ensureVPCCalls++
	s.ensureVPCArgs = args
	return s.ensureVPCResult, nil
}

func (s *stubBreakfixNetworkActivities) getVPC(_ context.Context, args GetVPCArgs) (*GetVPCResult, error) {
	s.getVPCCalls++
	s.getVPCArgs = args
	index := min(s.getVPCCalls-1, len(s.getVPCResults)-1)
	return s.getVPCResults[index], nil
}

func (s *stubBreakfixNetworkActivities) resolve(_ context.Context, args ResolveBreakfixNetworkContextArgs) (*ResolveBreakfixNetworkContextResult, error) {
	s.resolveCalls++
	s.resolveArgs = args
	return s.resolveResult, nil
}

func (s *stubBreakfixNetworkActivities) ensurePeering(_ context.Context, args EnsureVPCPeeringArgs) (*EnsureVPCPeeringResult, error) {
	s.peeringCalls++
	s.peeringArgs = args
	return s.peeringResult, nil
}

func TestEnsureDynamicBreakfixPeering(t *testing.T) {
	ensuredVPC := func(status string, created bool) *EnsureTenantOperationsVPCResult {
		return &EnsureTenantOperationsVPCResult{
			Success: true, Cluster: "dh1", Created: created, VPC: testTenantOperationsVPC(status),
		}
	}
	readyVPC := func() *GetVPCResult {
		return &GetVPCResult{Success: true, Cluster: "dh1", VPC: testTenantOperationsVPC("Ready")}
	}
	resolvedContext := func() *ResolveBreakfixNetworkContextResult {
		return &ResolveBreakfixNetworkContextResult{
			Success: true, Cluster: "dh1",
			Context: &BreakfixNetworkContext{
				DataHall: "dh1", SiteID: testTenantOperationsSiteID,
				MaestroVPCID: testMaestroVPCID, BreakfixVPCID: testTenantOperationsVPCID,
			},
		}
	}

	tests := []struct {
		name             string
		siteID           string
		ensureVPCResult  *EnsureTenantOperationsVPCResult
		getVPCResults    []*GetVPCResult
		resolveResult    *ResolveBreakfixNetworkContextResult
		peeringResult    *EnsureVPCPeeringResult
		wantSuccess      bool
		wantError        string
		wantEnsureCalls  int
		wantGetVPCCalls  int
		wantResolveCalls int
		wantPeeringCalls int
		wantVPCWaits     int
		wantPeeringWaits int
		wantVPCCreated   bool
		wantCreated      bool
		wantReused       bool
	}{
		{
			name:            "creates VPC and peering through data hall",
			siteID:          testTenantOperationsSiteID,
			ensureVPCResult: ensuredVPC("Ready", true),
			resolveResult:   resolvedContext(),
			peeringResult: &EnsureVPCPeeringResult{
				Success: true, Cluster: "dh1", PeeringID: testPeeringID,
				Peering: &VPCPeering{ID: testPeeringID, Status: VPCPeeringStatusReady},
				Ready:   true, Created: true, Attempts: 2,
			},
			wantSuccess:      true,
			wantEnsureCalls:  1,
			wantGetVPCCalls:  0,
			wantResolveCalls: 1,
			wantPeeringCalls: 1,
			wantVPCWaits:     1,
			wantPeeringWaits: 2,
			wantVPCCreated:   true,
			wantCreated:      true,
		},
		{
			name:            "waits for created VPC readiness",
			siteID:          testTenantOperationsSiteID,
			ensureVPCResult: ensuredVPC("Pending", true),
			getVPCResults:   []*GetVPCResult{readyVPC()},
			resolveResult:   resolvedContext(),
			peeringResult: &EnsureVPCPeeringResult{
				Success: true, Cluster: "dh1", PeeringID: testPeeringID,
				Peering: &VPCPeering{ID: testPeeringID, Status: VPCPeeringStatusReady},
				Ready:   true, Reused: true, Attempts: 1,
			},
			wantSuccess:      true,
			wantEnsureCalls:  1,
			wantGetVPCCalls:  1,
			wantResolveCalls: 1,
			wantPeeringCalls: 1,
			wantVPCWaits:     2,
			wantPeeringWaits: 1,
			wantVPCCreated:   true,
			wantReused:       true,
		},
		{
			name:   "resets inactivity timeout when VPC progresses",
			siteID: testTenantOperationsSiteID,
			ensureVPCResult: &EnsureTenantOperationsVPCResult{
				Success: true, Cluster: "dh1",
				VPC: &VPC{ID: testTenantOperationsVPCID, SiteID: testTenantOperationsSiteID, Status: "Pending", Updated: "2026-09-16T10:00:00Z"},
			},
			getVPCResults: []*GetVPCResult{
				{Success: true, Cluster: "dh1", VPC: &VPC{ID: testTenantOperationsVPCID, SiteID: testTenantOperationsSiteID, Status: "Pending", Updated: "2026-09-16T10:01:00Z"}},
				{Success: true, Cluster: "dh1", VPC: &VPC{ID: testTenantOperationsVPCID, SiteID: testTenantOperationsSiteID, Status: "Pending", Updated: "2026-09-16T10:01:00Z"}},
				{Success: true, Cluster: "dh1", VPC: &VPC{ID: testTenantOperationsVPCID, SiteID: testTenantOperationsSiteID, Status: "Ready", Updated: "2026-09-16T10:03:00Z"}},
			},
			resolveResult: resolvedContext(),
			peeringResult: &EnsureVPCPeeringResult{
				Success: true, Cluster: "dh1", PeeringID: testPeeringID,
				Peering: &VPCPeering{ID: testPeeringID, Status: VPCPeeringStatusReady},
				Ready:   true, Reused: true, Attempts: 1,
			},
			wantSuccess:      true,
			wantEnsureCalls:  1,
			wantGetVPCCalls:  3,
			wantResolveCalls: 1,
			wantPeeringCalls: 1,
			wantVPCWaits:     4,
			wantPeeringWaits: 1,
			wantReused:       true,
		},
		{
			name:            "stops when VPC is not Ready",
			siteID:          testTenantOperationsSiteID,
			ensureVPCResult: ensuredVPC("Pending", false),
			getVPCResults: []*GetVPCResult{{
				Success: true, Cluster: "dh1", VPC: testTenantOperationsVPC("Pending"),
			}},
			resolveResult:    &ResolveBreakfixNetworkContextResult{},
			peeringResult:    &EnsureVPCPeeringResult{},
			wantError:        "wait for tenant-operations VPC readiness: tenant-operations VPC \"110725e4-687a-5e32-a547-1be03df6b95b\" made no observable progress for 30m0s (last status \"Pending\")",
			wantEnsureCalls:  1,
			wantGetVPCCalls:  60,
			wantResolveCalls: 0,
			wantPeeringCalls: 0,
		},
		{
			name:             "requires site ID",
			wantError:        "site_id is required",
			wantEnsureCalls:  0,
			wantGetVPCCalls:  0,
			wantResolveCalls: 0,
			wantPeeringCalls: 0,
		},
		{
			name:            "stops when VPC cannot be ensured",
			siteID:          testTenantOperationsSiteID,
			ensureVPCResult: &EnsureTenantOperationsVPCResult{Cluster: "dh1", Error: "create failed"},
			wantError:       "ensure tenant-operations VPC: create failed",
			wantEnsureCalls: 1,
		},
		{
			name:             "stops when network context cannot be resolved",
			siteID:           testTenantOperationsSiteID,
			ensureVPCResult:  ensuredVPC("Ready", false),
			resolveResult:    &ResolveBreakfixNetworkContextResult{Cluster: "dh1", Error: "Maestro VPC not found"},
			peeringResult:    &EnsureVPCPeeringResult{},
			wantError:        "resolve break-fix network context: Maestro VPC not found",
			wantEnsureCalls:  1,
			wantGetVPCCalls:  0,
			wantResolveCalls: 1,
			wantPeeringCalls: 0,
		},
		{
			name:             "reports a peering readiness failure",
			siteID:           testTenantOperationsSiteID,
			ensureVPCResult:  ensuredVPC("Ready", false),
			resolveResult:    resolvedContext(),
			peeringResult:    &EnsureVPCPeeringResult{Cluster: "dh1", Error: "still Creating", PeeringID: testPeeringID},
			wantError:        "ensure VPC peering: still Creating",
			wantEnsureCalls:  1,
			wantGetVPCCalls:  0,
			wantResolveCalls: 1,
			wantPeeringCalls: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubs := &stubBreakfixNetworkActivities{
				ensureVPCResult: tt.ensureVPCResult,
				getVPCResults:   tt.getVPCResults,
				resolveResult:   tt.resolveResult,
				peeringResult:   tt.peeringResult,
			}
			result := executeEnsureDynamicBreakfixPeering(t, stubs, EnsureDynamicBreakfixPeeringArgs{
				DataHall: "dh1", SiteID: tt.siteID, MaxWaitAttempts: 7,
			})

			if result.Success != tt.wantSuccess || result.Error != tt.wantError {
				t.Fatalf("result = %#v, want success=%v error=%q", result, tt.wantSuccess, tt.wantError)
			}
			if stubs.ensureVPCCalls != tt.wantEnsureCalls || stubs.getVPCCalls != tt.wantGetVPCCalls || stubs.resolveCalls != tt.wantResolveCalls || stubs.peeringCalls != tt.wantPeeringCalls {
				t.Fatalf("calls = ensure:%d get:%d resolve:%d peering:%d, want %d/%d/%d/%d",
					stubs.ensureVPCCalls, stubs.getVPCCalls, stubs.resolveCalls, stubs.peeringCalls,
					tt.wantEnsureCalls, tt.wantGetVPCCalls, tt.wantResolveCalls, tt.wantPeeringCalls)
			}
			if tt.wantEnsureCalls > 0 && (stubs.ensureVPCArgs.SiteID != testTenantOperationsSiteID || stubs.ensureVPCArgs.DataHall != "dh1") {
				t.Fatalf("ensure VPC args = %#v", stubs.ensureVPCArgs)
			}
			if tt.wantGetVPCCalls > 0 && (stubs.getVPCArgs.VPCID != testTenantOperationsVPCID || stubs.getVPCArgs.DataHall != "dh1") {
				t.Fatalf("get VPC args = %#v", stubs.getVPCArgs)
			}
			if tt.wantSuccess {
				if stubs.resolveArgs.MaestroVPCID != "" || stubs.resolveArgs.MaestroVPCQuery != "" ||
					stubs.resolveArgs.BreakfixVPCID != testTenantOperationsVPCID || stubs.resolveArgs.BreakfixVPCQuery != "" ||
					stubs.resolveArgs.DataHall != "dh1" {
					t.Fatalf("resolve args = %#v", stubs.resolveArgs)
				}
				if stubs.peeringArgs.VPC1ID != testMaestroVPCID || stubs.peeringArgs.VPC2ID != testTenantOperationsVPCID ||
					stubs.peeringArgs.MaxWaitAttempts != 7 || stubs.peeringArgs.DataHall != "dh1" {
					t.Fatalf("peering args = %#v", stubs.peeringArgs)
				}
				if result.Context == nil || result.PeeringID != testPeeringID || result.TenantOperationsVPCCreated != tt.wantVPCCreated ||
					!result.TenantOperationsVPCReady || result.TenantOperationsVPCWaitAttempts != tt.wantVPCWaits ||
					!result.PeeringReady || result.PeeringCreated != tt.wantCreated || result.PeeringReused != tt.wantReused ||
					result.PeeringWaitAttempts != tt.wantPeeringWaits {
					t.Fatalf("result = %#v", result)
				}
			}
		})
	}
}

func executeEnsureDynamicBreakfixPeering(
	t *testing.T,
	stubs *stubBreakfixNetworkActivities,
	args EnsureDynamicBreakfixPeeringArgs,
) *EnsureDynamicBreakfixPeeringResult {
	t.Helper()

	mockWorker := worker.NewMockWorker()
	module := &Module{
		ensureTenantOperationsVPCActFn: temporalutil.RegisterActivity(
			mockWorker, "nico", "ensure_tenant_operations_vpc", stubs.ensureVPC, temporalutil.DefaultFastTimeout,
		),
		getVPCActFn: temporalutil.RegisterActivity(
			mockWorker, "nico", "get_vpc", stubs.getVPC, temporalutil.DefaultFastTimeout,
		),
		resolveBreakfixNetworkCtx: temporalutil.RegisterActivity(
			mockWorker, "nico", "resolve_breakfix_network_context", stubs.resolve, temporalutil.DefaultFastTimeout,
		),
		ensureVPCPeeringActFn: temporalutil.RegisterActivity(
			mockWorker, "nico", "ensure_vpc_peering", stubs.ensurePeering, temporalutil.DefaultFastTimeout,
		),
	}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(stubs.ensureVPC, activity.RegisterOptions{Name: "nico/ensure_tenant_operations_vpc"})
	env.RegisterActivityWithOptions(stubs.getVPC, activity.RegisterOptions{Name: "nico/get_vpc"})
	env.RegisterActivityWithOptions(stubs.resolve, activity.RegisterOptions{Name: "nico/resolve_breakfix_network_context"})
	env.RegisterActivityWithOptions(stubs.ensurePeering, activity.RegisterOptions{Name: "nico/ensure_vpc_peering"})
	env.ExecuteWorkflow(func(ctx workflow.Context) (*EnsureDynamicBreakfixPeeringResult, error) {
		return module.ensureDynamicBreakfixPeering(ctx, args)
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}

	var result EnsureDynamicBreakfixPeeringResult
	if err := env.GetWorkflowResult(&result); err != nil {
		t.Fatalf("GetWorkflowResult: %v", err)
	}
	return &result
}
