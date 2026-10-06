// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package healthmonitor

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflowexec"
)

func TestRegisterRoutesRegistersHealthMonitorPage(t *testing.T) {
	mux := http.NewServeMux()
	mod := &Module{
		store:  mockstore.NewMockStore(mockstore.MockStoreData{}),
		logger: slogt.New(t),
	}

	mod.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))

	req := httptest.NewRequest(http.MethodGet, "/debug/healthmonitor", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
	}
}

func TestMonitorScheduleUsesConfiguredTenant(t *testing.T) {
	executor := workflowexec.NewTenantExecutor(workflowexec.ModeMulti)
	owner := identity.TenantIdentity{
		TenantUUID: tenant.DefaultTenantUUID.String(),
		TenantID:   tenant.DefaultTenantID,
	}
	mod := &Module{scheduleTenant: owner}

	options, err := executor.PrepareSchedule(contextForTenant(mod.scheduleTenant), monitorScheduleRequest("healthmonitor_compute_probe", time.Minute, "test-queue"))
	if err != nil {
		t.Fatalf("PrepareSchedule() error = %v", err)
	}

	prefix := tenant.DefaultTenantID + ":" + tenant.DefaultTenantUUID.String() + ":"
	if want := prefix + "healthmonitor_compute_probe_schedule"; options.ID != want {
		t.Fatalf("schedule ID = %q, want %q", options.ID, want)
	}
	action, ok := options.Action.(*client.ScheduleWorkflowAction)
	if !ok {
		t.Fatalf("schedule action type = %T, want *client.ScheduleWorkflowAction", options.Action)
	}
	if want := prefix + "healthmonitor_compute_probe"; action.ID != want {
		t.Fatalf("action ID = %q, want %q", action.ID, want)
	}
}

func TestDependencyHealthTableProviderResolvesTenantScheduleID(t *testing.T) {
	owner := identity.TenantIdentity{
		TenantID:   tenant.DefaultTenantID,
		TenantUUID: tenant.DefaultTenantUUID.String(),
	}
	provider := &dependencyHealthTableProvider{
		tenantExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti),
		scheduleTenant: owner,
	}

	got, err := provider.resolveScheduleID("compute", "scheduler")
	if err != nil {
		t.Fatalf("resolveScheduleID() error = %v", err)
	}
	if want := owner.TenantID + ":" + owner.TenantUUID + ":healthmonitor_compute_scheduler_schedule"; got != want {
		t.Fatalf("resolveScheduleID() = %q, want %q", got, want)
	}
}
