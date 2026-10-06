// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package router_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/staticurl"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantmanager"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

func TestWithRequestContext_ResolvesTenantContext(t *testing.T) {
	store := tenantstore.NewMockTenantStore()

	defaultUUID := uuid.New()
	if err := store.UpsertDefaultTenant(t.Context(), defaultUUID, tenant.DefaultTenantID, `
datacenter = "pdx-prod"
[modules.dynamic_default_only]
`); err != nil {
		t.Fatalf("UpsertDefaultTenant(default) error = %v", err)
	}

	historyTenantID := "history-tenant"
	historyTenantUUID := uuid.New()
	store.Tenants[historyTenantUUID] = &tenantstore.Tenant{
		UUID:   historyTenantUUID,
		ID:     &historyTenantID,
		Status: tenantstore.TenantStatusActive,
	}
	store.Configs[historyTenantUUID] = &tenantstore.TenantConfig{
		ID:         2,
		TenantUUID: historyTenantUUID,
		ConfigTOML: `
datacenter = "ord-prod"
[modules.history]
`,
		Version: 1,
	}

	noModulesTenantID := "empty-tenant"
	noModulesTenantUUID := uuid.New()
	store.Tenants[noModulesTenantUUID] = &tenantstore.Tenant{
		UUID:   noModulesTenantUUID,
		ID:     &noModulesTenantID,
		Status: tenantstore.TenantStatusActive,
	}
	store.Configs[noModulesTenantUUID] = &tenantstore.TenantConfig{
		ID:         3,
		TenantUUID: noModulesTenantUUID,
		ConfigTOML: `datacenter = "iad-prod"`,
		Version:    1,
	}

	staticReg := tenant.NewUIRegistry()
	staticReg.Register(&tenant.ModuleUI{ModuleName: "monitor"})
	manager := tenantmanager.NewTenantManager(
		store,
		tenantmanager.WithStaticModules(staticReg),
	)

	tests := []struct {
		name           string
		requestPath    string
		tenantHeader   string
		wantTenantID   string
		wantDatacenter string
	}{
		{
			name:           "default tenant fallback uses static modules",
			requestPath:    "/monitor",
			wantTenantID:   tenant.DefaultTenantID,
			wantDatacenter: "pdx-prod",
		},
		{
			name:           "query tenant selection uses parsed config modules",
			requestPath:    "/history?tenant=" + historyTenantID,
			wantTenantID:   historyTenantID,
			wantDatacenter: "ord-prod",
		},
		{
			name:           "header tenant selection uses parsed config modules",
			requestPath:    "/history",
			tenantHeader:   historyTenantUUID.String(),
			wantTenantID:   historyTenantID,
			wantDatacenter: "ord-prod",
		},
		{
			name:           "tenant without modules does not report any enabled modules",
			requestPath:    "/empty?tenant=" + noModulesTenantID,
			wantTenantID:   noModulesTenantID,
			wantDatacenter: "iad-prod",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := router.WithRequestContext(
				manager,
				nil,
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					tc := tenant.FromContext(r.Context())
					if tc == nil {
						t.Fatal("tenant context was not injected")
					}
					if tc.TenantID != tt.wantTenantID {
						t.Fatalf("TenantID = %q, want %q", tc.TenantID, tt.wantTenantID)
					}
					if tc.Datacenter != tt.wantDatacenter {
						t.Fatalf("Datacenter = %q, want %q", tc.Datacenter, tt.wantDatacenter)
					}
					w.WriteHeader(http.StatusNoContent)
				}),
				"",
				"",
				staticurl.NoopProvider(),
			)

			req := httptest.NewRequest(http.MethodGet, tt.requestPath, nil)
			if tt.tenantHeader != "" {
				req.Header.Set(router.TenantHeader, tt.tenantHeader)
			}
			rr := httptest.NewRecorder()

			handler.ServeHTTP(rr, req)

			if rr.Code != http.StatusNoContent {
				t.Fatalf("status = %d, want %d", rr.Code, http.StatusNoContent)
			}
		})
	}
}

// The otelhttp Labeler is read after the handler chain returns, so tenant
// attributes added by WithRequestContext still reach the recorded server metrics.
func TestWithRequestContextLabelsServerMetricsWithTenant(t *testing.T) {
	store := tenantstore.NewMockTenantStore()
	defaultUUID := tenant.DefaultTenantUUID
	if err := store.UpsertDefaultTenant(t.Context(), defaultUUID, tenant.DefaultTenantID, `datacenter = "pdx-prod"
csp = "on-prem"`); err != nil {
		t.Fatalf("UpsertDefaultTenant(default) error = %v", err)
	}

	selectedTenantID := "labelled-tenant"
	selectedTenantUUID := uuid.New()
	store.Tenants[selectedTenantUUID] = &tenantstore.Tenant{
		UUID:   selectedTenantUUID,
		ID:     &selectedTenantID,
		Status: tenantstore.TenantStatusActive,
	}
	store.Configs[selectedTenantUUID] = &tenantstore.TenantConfig{
		ID:         2,
		TenantUUID: selectedTenantUUID,
		ConfigTOML: `datacenter = "ord-prod"
csp = "aws"`,
		Version: 1,
	}

	// A tenant whose config does not parse is served a 500 by the middleware
	// itself, before the downstream handler runs. Those failures are still
	// that tenant's, so they have to stay in its error rate.
	brokenTenantID := "broken-config-tenant"
	brokenTenantUUID := uuid.New()
	store.Tenants[brokenTenantUUID] = &tenantstore.Tenant{
		UUID:   brokenTenantUUID,
		ID:     &brokenTenantID,
		Status: tenantstore.TenantStatusActive,
	}
	store.Configs[brokenTenantUUID] = &tenantstore.TenantConfig{
		ID:         3,
		TenantUUID: brokenTenantUUID,
		ConfigTOML: `datacenter = "unterminated`,
		Version:    1,
	}

	tenantcontext.ConfigureMetricTenant("configured-default", "", "")
	t.Cleanup(func() { tenantcontext.ConfigureMetricTenant("", "", "") })
	manager := tenantmanager.NewTenantManager(store)
	handler := router.WithRequestContext(
		manager,
		nil,
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}),
		"process-wide-datacenter",
		"process-wide-csp",
		staticurl.NoopProvider(),
	)

	tests := []struct {
		name                         string
		path                         string
		useBrokenDefaultTenantConfig bool
		wantTenant                   string
		wantDatacenter               string
		wantCSP                      string
		wantStatus                   int
	}{
		{
			name:       "tenant config parse failure is still attributed",
			path:       "/history?tenant=" + brokenTenantID,
			wantTenant: brokenTenantID,
			wantStatus: http.StatusInternalServerError,
		},
		{
			name:       "readyz probe is not attributed",
			path:       "/readyz",
			wantTenant: "",
		},
		{
			name:           "explicitly selected tenant is attributed",
			path:           "/history?tenant=" + selectedTenantID,
			wantTenant:     selectedTenantID,
			wantDatacenter: "ord-prod",
			wantCSP:        "aws",
		},
		{
			name:           "default tenant fallback uses process-wide datacenter",
			path:           "/monitor",
			wantTenant:     "configured-default",
			wantDatacenter: "process-wide-datacenter",
			wantCSP:        "process-wide-csp",
		},
		{
			name:                         "default tenant config parse failure uses process-wide datacenter",
			path:                         "/monitor",
			useBrokenDefaultTenantConfig: true,
			wantTenant:                   "configured-default",
			wantDatacenter:               "process-wide-datacenter",
			wantCSP:                      "process-wide-csp",
			wantStatus:                   http.StatusInternalServerError,
		},
		{
			name:       "tenant-exempt path is not attributed",
			path:       "/static/app.css",
			wantTenant: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.useBrokenDefaultTenantConfig {
				defaultConfigTOML := store.Configs[defaultUUID].ConfigTOML
				store.Configs[defaultUUID].ConfigTOML = `datacenter = "unterminated`
				t.Cleanup(func() {
					store.Configs[defaultUUID].ConfigTOML = defaultConfigTOML
				})
			}

			labeler := &otelhttp.Labeler{}
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			req = req.WithContext(otelhttp.ContextWithLabeler(req.Context(), labeler))

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			wantStatus := tt.wantStatus
			if wantStatus == 0 {
				wantStatus = http.StatusNoContent
			}
			if rec.Code != wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, wantStatus)
			}

			var gotTenant, gotDatacenter, gotCSP string
			for _, attr := range labeler.Get() {
				switch string(attr.Key) {
				case "tenant":
					gotTenant = attr.Value.AsString()
				case "datacenter_name":
					gotDatacenter = attr.Value.AsString()
				case "csp":
					gotCSP = attr.Value.AsString()
				}
			}
			if gotTenant != tt.wantTenant {
				t.Errorf("tenant label = %q, want %q", gotTenant, tt.wantTenant)
			}
			if gotDatacenter != tt.wantDatacenter {
				t.Errorf("datacenter_name label = %q, want %q", gotDatacenter, tt.wantDatacenter)
			}
			if gotCSP != tt.wantCSP {
				t.Errorf("csp label = %q, want %q", gotCSP, tt.wantCSP)
			}
		})
	}
}

func TestWithRequestContextTenantRoutingComposition(t *testing.T) {
	store := tenantstore.NewMockTenantStore()
	if err := store.UpsertDefaultTenant(t.Context(), uuid.New(), tenant.DefaultTenantID, ""); err != nil {
		t.Fatalf("UpsertDefaultTenant(default) error = %v", err)
	}
	manager := tenantmanager.NewTenantManager(store)

	staticMux := http.NewServeMux()
	tenantMux := http.NewServeMux()
	tenantMux.HandleFunc("GET /tenant", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})

	var resolverSawTenant bool
	var resolverTenantID string
	handler := router.WithRequestContext(
		manager,
		nil,
		router.WithTenantRouting(staticMux, func(r *http.Request) (*http.ServeMux, error) {
			if tc := tenant.FromContext(r.Context()); tc != nil {
				resolverSawTenant = true
				resolverTenantID = tc.TenantID
			}
			return tenantMux, nil
		}),
		"",
		"",
		staticurl.NoopProvider(),
	)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tenant", nil))

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusAccepted)
	}
	if !resolverSawTenant {
		t.Fatal("tenant mux resolver did not see tenant context")
	}
	if resolverTenantID != tenant.DefaultTenantID {
		t.Fatalf("resolver TenantID = %q, want %q", resolverTenantID, tenant.DefaultTenantID)
	}
}

func TestWithRequestContextRejectsSuspendedDefaultBeforeStaticTenantRoute(t *testing.T) {
	store := tenantstore.NewMockTenantStore()
	defaultUUID := uuid.New()
	if err := store.UpsertDefaultTenant(t.Context(), defaultUUID, tenant.DefaultTenantID, ""); err != nil {
		t.Fatalf("UpsertDefaultTenant(default) error = %v", err)
	}
	if err := store.UpdateStatus(t.Context(), defaultUUID, tenantstore.TenantStatusSuspended); err != nil {
		t.Fatalf("UpdateStatus(default) error = %v", err)
	}

	staticMux := http.NewServeMux()
	var routeCalled bool
	staticMux.HandleFunc("GET /api/v1/scripts", func(w http.ResponseWriter, r *http.Request) {
		routeCalled = true
		w.WriteHeader(http.StatusNoContent)
	})
	handler := router.WithRequestContext(
		tenantmanager.NewTenantManager(store),
		nil,
		router.WithTenantRouting(staticMux, nil),
		"",
		"",
		staticurl.NoopProvider(),
	)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/scripts", nil))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if routeCalled {
		t.Fatal("tenant-scoped static route was called without an active default tenant")
	}
}

func TestWithRequestContextReturnsErrorWhenTenantOptionsFail(t *testing.T) {
	previousEnableOnboardingUI := htmlutil.EnableOnboardingUI
	htmlutil.EnableOnboardingUI = true
	t.Cleanup(func() {
		htmlutil.EnableOnboardingUI = previousEnableOnboardingUI
	})

	tenantID := tenant.DefaultTenantID
	tenantUUID := uuid.New()
	manager := &tenantOptionsFailureManager{
		defaultTenant: &tenant.TenantInfo{
			Tenant: &tenantstore.Tenant{
				UUID: tenantUUID,
				ID:   &tenantID,
			},
		},
	}
	handler := router.WithRequestContext(
		manager,
		nil,
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Fatal("handler should not be called")
		}),
		"",
		"",
		staticurl.NoopProvider(),
	)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	if !manager.listTenantOptionsCalled {
		t.Fatal("ListTenantOptions was not called")
	}
}

func TestWithRequestContextSkipsTenantOptionsWhenOnboardingDisabled(t *testing.T) {
	previousEnableOnboardingUI := htmlutil.EnableOnboardingUI
	htmlutil.EnableOnboardingUI = false
	t.Cleanup(func() {
		htmlutil.EnableOnboardingUI = previousEnableOnboardingUI
	})

	tenantID := tenant.DefaultTenantID
	tenantUUID := uuid.New()
	manager := &tenantOptionsFailureManager{
		defaultTenant: &tenant.TenantInfo{
			Tenant: &tenantstore.Tenant{
				UUID: tenantUUID,
				ID:   &tenantID,
			},
		},
	}
	handler := router.WithRequestContext(
		manager,
		nil,
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}),
		"",
		"",
		staticurl.NoopProvider(),
	)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNoContent)
	}
	if manager.listTenantOptionsCalled {
		t.Fatal("ListTenantOptions was called")
	}
}

type tenantOptionsFailureManager struct {
	defaultTenant           *tenant.TenantInfo
	listTenantOptionsCalled bool
}

func (m *tenantOptionsFailureManager) GetDefaultTenant(ctx context.Context) (*tenant.TenantInfo, error) {
	return m.defaultTenant, nil
}

func (m *tenantOptionsFailureManager) GetTenants(ctx context.Context, tenantUUIDs []uuid.UUID) (map[uuid.UUID]*tenant.TenantInfo, error) {
	return map[uuid.UUID]*tenant.TenantInfo{
		m.defaultTenant.Tenant.UUID: m.defaultTenant,
	}, nil
}

func (m *tenantOptionsFailureManager) ResolveTenant(ctx context.Context, identifier string) (*tenant.TenantInfo, error) {
	return m.defaultTenant, nil
}

func (m *tenantOptionsFailureManager) Environments() []tenant.Environment {
	return nil
}

func (m *tenantOptionsFailureManager) ListTenantOptions(ctx context.Context) ([]tenant.TenantOption, error) {
	m.listTenantOptionsCalled = true
	return nil, errors.New("tenant options unavailable")
}
