// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/staticfiles"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/staticurl"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantmanager"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantstore"
)

func TestWithRequestContext_ResolvesTenantContext(t *testing.T) {
	tenantcontext.ConfigureMetricTenant("metrics-tenant", "", "")
	t.Cleanup(func() { tenantcontext.ConfigureMetricTenant("", "", "") })
	store := tenantstore.NewMockTenantStore()

	defaultUUID := uuid.New()
	if err := store.UpsertDefaultTenant(t.Context(), defaultUUID, tenant.DefaultTenantID, `
datacenter = "pdx-prod"
workflow_logs_base_url = "https://default.example/logs"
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
workflow_logs_base_url = "https://history.example/logs"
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
		wantLogsURL    string
	}{
		{
			name:           "default tenant fallback uses static modules",
			requestPath:    "/monitor",
			wantTenantID:   tenant.DefaultTenantID,
			wantDatacenter: "pdx-prod",
			wantLogsURL:    "https://default.example/logs",
		},
		{
			name:           "metrics tenant alias selects default tenant",
			requestPath:    "/monitor?tenant=metrics-tenant",
			tenantHeader:   historyTenantUUID.String(),
			wantTenantID:   tenant.DefaultTenantID,
			wantDatacenter: "pdx-prod",
			wantLogsURL:    "https://default.example/logs",
		},
		{
			name:           "query tenant selection uses parsed config modules",
			requestPath:    "/history?tenant=" + historyTenantID,
			wantTenantID:   historyTenantID,
			wantDatacenter: "ord-prod",
			wantLogsURL:    "https://history.example/logs",
		},
		{
			name:           "header tenant selection uses parsed config modules",
			requestPath:    "/history",
			tenantHeader:   historyTenantUUID.String(),
			wantTenantID:   historyTenantID,
			wantDatacenter: "ord-prod",
			wantLogsURL:    "https://history.example/logs",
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
					if got := tenant.WorkflowLogsBaseURL(r.Context()); got != tt.wantLogsURL {
						t.Fatalf("WorkflowLogsBaseURL = %q, want %q", got, tt.wantLogsURL)
					}
					if tc.Datacenter != tt.wantDatacenter {
						t.Fatalf("Datacenter = %q, want %q", tc.Datacenter, tt.wantDatacenter)
					}
					w.WriteHeader(http.StatusNoContent)
				}),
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
		staticurl.NoopProvider(),
	)

	tests := []struct {
		name                         string
		path                         string
		useBrokenDefaultTenantConfig bool
		wantTenant                   string
		wantDatacenter               string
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
		},
		{
			name:           "default tenant uses its configured datacenter",
			path:           "/monitor",
			wantTenant:     "configured-default",
			wantDatacenter: "pdx-prod",
		},
		{
			name:                         "default tenant config parse failure omits datacenter",
			path:                         "/monitor",
			useBrokenDefaultTenantConfig: true,
			wantTenant:                   "configured-default",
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

			var gotTenant, gotDatacenter string
			for _, attr := range labeler.Get() {
				switch string(attr.Key) {
				case "tenant":
					gotTenant = attr.Value.AsString()
				case "datacenter_name":
					gotDatacenter = attr.Value.AsString()
				case "csp":
					t.Errorf("unexpected csp label = %q", attr.Value.AsString())
				}
			}
			if gotTenant != tt.wantTenant {
				t.Errorf("tenant label = %q, want %q", gotTenant, tt.wantTenant)
			}
			if gotDatacenter != tt.wantDatacenter {
				t.Errorf("datacenter_name label = %q, want %q", gotDatacenter, tt.wantDatacenter)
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

func TestWithRequestContextReturnsPlainErrorDuringTenantFailures(t *testing.T) {
	for _, test := range []struct {
		name             string
		onboarding       bool
		configParseError string
		wantMessage      string
	}{
		{name: "tenant options unavailable", onboarding: true, wantMessage: "failed to load tenant switcher options"},
		{name: "invalid default tenant configuration", configParseError: "invalid TOML", wantMessage: "tenant config error: invalid TOML"},
	} {
		t.Run(test.name, func(t *testing.T) {
			previous := htmlutil.EnableOnboardingUI
			htmlutil.EnableOnboardingUI = test.onboarding
			t.Cleanup(func() { htmlutil.EnableOnboardingUI = previous })

			tenantID := tenant.DefaultTenantID
			manager := &tenantOptionsFailureManager{
				defaultTenant: &tenant.TenantInfo{
					Tenant:           &tenantstore.Tenant{UUID: uuid.New(), ID: &tenantID},
					ConfigParseError: test.configParseError,
				},
			}
			handler := router.WithRequestContext(manager, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Fatal("handler should not be called")
			}), staticurl.NoopProvider())

			for _, accept := range []string{"text/html", "application/json"} {
				req := httptest.NewRequest(http.MethodGet, "/", nil)
				req.Header.Set("Accept", accept)
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)

				if rec.Code != http.StatusInternalServerError {
					t.Errorf("Accept %s: status = %d, want 500", accept, rec.Code)
				}
				if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
					t.Errorf("Accept %s: Content-Type = %q, want text/plain; charset=utf-8", accept, got)
				}
				if got := rec.Body.String(); got != test.wantMessage+"\n" {
					t.Errorf("Accept %s: body = %q, want %q", accept, got, test.wantMessage+"\n")
				}
			}
			if manager.listTenantOptionsCalled != test.onboarding {
				t.Errorf("ListTenantOptions called = %t, want %t", manager.listTenantOptionsCalled, test.onboarding)
			}
		})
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

func TestRecoveryLayersUseProductionAssetContext(t *testing.T) {
	previousDevURL := htmlutil.FrontendDevServerURL
	htmlutil.FrontendDevServerURL = ""
	t.Cleanup(func() { htmlutil.FrontendDevServerURL = previousDevURL })
	store := tenantstore.NewMockTenantStore()
	if err := store.UpsertDefaultTenant(t.Context(), uuid.New(), tenant.DefaultTenantID, ""); err != nil {
		t.Fatal(err)
	}
	manager := tenantmanager.NewTenantManager(store)
	manifest := staticfiles.NewManifestLookup(staticfiles.ViteManifest{
		"global_web_components.ts": {File: "assets/global-components-abc123.js"},
		"tailwind.css":             {File: "assets/tailwind-def456.css"},
	})
	provider := staticurl.NewManifestProvider(manifest, staticfiles.GetHashLookup())
	for _, beforeContext := range []bool{true, false} {
		name := "after request context"
		if beforeContext {
			name = "before request context"
		}
		t.Run(name, func(t *testing.T) {
			logger := slogt.New(t)
			inner := router.WithPageRecoveryHandler(logger, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("application failure") }))
			withContext := router.WithRequestContext(manager, nil, inner, provider)
			outer := router.WithRecoveryHandler(logger, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if beforeContext {
					panic("initialization failure")
				}
				withContext.ServeHTTP(w, r)
			}))
			req := httptest.NewRequest(http.MethodGet, "/page", nil)
			req.Header.Set("Accept", "text/html")
			rec := httptest.NewRecorder()
			outer.ServeHTTP(rec, req)
			if rec.Code != http.StatusInternalServerError {
				t.Errorf("status = %d, want 500", rec.Code)
			}
			body := rec.Body.String()
			if beforeContext {
				if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
					t.Errorf("Content-Type = %q, want text/plain", got)
				}
				if body != "Internal Server Error\n" {
					t.Errorf("early panic response = %q, want plain error without asset dependencies", body)
				}
			} else {
				if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
					t.Errorf("Content-Type = %q, want text/html", got)
				}
				for _, asset := range []string{"/static/assets/global-components-abc123.js", "/static/assets/tailwind-def456.css"} {
					if !strings.Contains(body, asset) {
						t.Errorf("error page missing production asset %q", asset)
					}
				}
				if strings.Contains(body, "/static/global_web_components.ts") {
					t.Error("error page uses an unbuilt source asset")
				}
			}
		})
	}
}
