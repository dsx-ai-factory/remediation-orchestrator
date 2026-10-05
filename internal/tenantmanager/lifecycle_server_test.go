// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tenantmanager

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

func registerLifecycleRoutes(t *testing.T, server *LifecycleServer, authorizer authz.Authorizer) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	server.RegisterRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authorizer))
	return mux
}

func TestLifecycleServerDeactivateTenant(t *testing.T) {
	tenantID := "tenant-a"
	tenantRecord := &tenantstore.Tenant{
		UUID:   uuid.New(),
		ID:     &tenantID,
		Status: tenantstore.TenantStatusActive,
	}
	store := newMockTenantStore()
	store.tenants[tenantRecord.UUID] = tenantRecord
	manager := NewTenantManager(store)
	server := NewLifecycleServer(slogt.New(t), manager)
	mux := registerLifecycleRoutes(t, server, authz.NewAllowAllAuthorizer())

	for attempt := 0; attempt < 2; attempt++ {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/tenant/"+tenantRecord.UUID.String()+"/deactivate", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("attempt %d status = %d, want %d; body=%s", attempt+1, rec.Code, http.StatusOK, rec.Body.String())
		}
		var response deactivateTenantResponse
		if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
			t.Fatalf("attempt %d decode response: %v", attempt+1, err)
		}
		if response.Status != string(tenantstore.TenantStatusSuspended) {
			t.Errorf("attempt %d response = %+v, want suspended", attempt+1, response)
		}
	}
}

func TestLifecycleServerRejectsInvalidTenantStatus(t *testing.T) {
	tenantID := "tenant-a"
	tenantRecord := &tenantstore.Tenant{
		UUID:   uuid.New(),
		ID:     &tenantID,
		Status: tenantstore.TenantStatusConfiguring,
	}
	store := newMockTenantStore()
	store.tenants[tenantRecord.UUID] = tenantRecord
	manager := NewTenantManager(store)
	server := NewLifecycleServer(slogt.New(t), manager)
	mux := registerLifecycleRoutes(t, server, authz.NewAllowAllAuthorizer())

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/tenant/"+tenantRecord.UUID.String()+"/deactivate", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusConflict, rec.Body.String())
	}
}

func TestLifecycleServerRequiresSiteAdmin(t *testing.T) {
	tenantID := "tenant-a"
	tenantRecord := &tenantstore.Tenant{
		UUID:   uuid.New(),
		ID:     &tenantID,
		Status: tenantstore.TenantStatusActive,
	}
	store := newMockTenantStore()
	store.tenants[tenantRecord.UUID] = tenantRecord
	server := NewLifecycleServer(slogt.New(t), NewTenantManager(store))
	mux := registerLifecycleRoutes(t, server, authz.NewRBACAuthorizer("site-admins"))
	url := "/api/v1/tenant/" + tenantRecord.UUID.String() + "/deactivate"

	viewerCtx := token.ContextWithClaims(t.Context(), &token.Claims{
		Email:  "viewer@example.com",
		Groups: []string{"other-group"},
	})
	viewerReq := httptest.NewRequestWithContext(viewerCtx, http.MethodPost, url, nil)
	viewerRec := httptest.NewRecorder()
	mux.ServeHTTP(viewerRec, viewerReq)
	if viewerRec.Code != http.StatusForbidden {
		t.Fatalf("viewer status = %d, want %d; body=%s", viewerRec.Code, http.StatusForbidden, viewerRec.Body.String())
	}
	if tenantRecord.Status != tenantstore.TenantStatusActive {
		t.Fatalf("tenant status = %q after forbidden request, want active", tenantRecord.Status)
	}

	adminCtx := token.ContextWithClaims(t.Context(), &token.Claims{
		Email:  "admin@example.com",
		Groups: []string{"site-admins"},
	})
	adminReq := httptest.NewRequestWithContext(adminCtx, http.MethodPost, url, nil)
	adminRec := httptest.NewRecorder()
	mux.ServeHTTP(adminRec, adminReq)
	if adminRec.Code != http.StatusOK {
		t.Fatalf("admin status = %d, want %d; body=%s", adminRec.Code, http.StatusOK, adminRec.Body.String())
	}
	if tenantRecord.Status != tenantstore.TenantStatusSuspended {
		t.Fatalf("tenant status = %q after admin request, want suspended", tenantRecord.Status)
	}
}
