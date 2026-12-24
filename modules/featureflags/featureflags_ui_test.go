// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package featureflags

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/api/workflowservice/v1"
	"golang.org/x/net/html"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

func TestFeatureFlagsPageMutationPermissions(t *testing.T) {
	for _, tt := range []struct {
		role      rbac.Role
		canUpdate bool
		canAdmin  bool
	}{
		{role: rbac.RoleViewer},
		{role: rbac.RoleOperator, canUpdate: true},
		{role: rbac.RoleMaintainer, canUpdate: true, canAdmin: true},
		{role: rbac.RoleAdmin, canUpdate: true, canAdmin: true},
	} {
		t.Run(tt.role.Name, func(t *testing.T) {
			ctx := rbac.ContextWithScopeChecker(t.Context(), func(_ context.Context, scope string) bool {
				return tt.role.Scopes[scope]
			})
			rendered, err := htmlutil.RenderTemplateBytes(ctx, templateFS, "templates/feature_flags.html", htmlutil.MapPage{
				"Title":       "Feature Flags",
				"LastUpdated": time.Now(),
			})
			if err != nil {
				t.Fatalf("render feature flags page: %v", err)
			}
			body := string(rendered)
			for _, check := range []struct {
				content string
				want    bool
			}{
				{`async function handleSwitchChange(toggle)`, tt.canUpdate},
				{`document.getElementById('feature-flags-container').addEventListener('change'`, tt.canUpdate},
				{`id="create-flag-button"`, tt.canAdmin},
				{`document.getElementById('create-flag-button').addEventListener('click'`, tt.canAdmin},
				{`async function handleDeleteFlag(event)`, tt.canAdmin},
			} {
				if got := strings.Contains(body, check.content); got != check.want {
					t.Errorf("page contains %q = %t, want %t", check.content, got, check.want)
				}
			}
		})
	}
}

func TestFeatureFlagUpdatePermissions(t *testing.T) {
	for _, tt := range []struct {
		name      string
		role      rbac.Role
		siteAdmin bool
		canUpdate bool
		canSystem bool
	}{
		{name: "viewer", role: rbac.RoleViewer},
		{name: "operator", role: rbac.RoleOperator, canUpdate: true},
		{name: "maintainer", role: rbac.RoleMaintainer, canUpdate: true, canSystem: true},
		{name: "admin", role: rbac.RoleAdmin, canUpdate: true, canSystem: true},
		{name: "site admin", role: rbac.RoleViewer, siteAdmin: true, canUpdate: true, canSystem: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ms := mockstore.NewMockStore(mockstore.MockStoreData{})
			flags := []struct {
				name   string
				system bool
			}{
				{name: "ordinary.flag"},
				{name: MaintenanceModeFlag, system: true},
				{name: "another_system_flag", system: true},
			}
			for _, flag := range flags {
				if err := ms.SetFeatureFlag(t.Context(), flag.name, false); err != nil {
					t.Fatal(err)
				}
				ms.SetIsSystem(t.Context(), flag.name, flag.system)
			}
			module := &Module{store: ms, config: &ModuleConfig{}, logger: slogt.New(t)}
			az := authz.NewRBACAuthorizer("site-admins")
			mux := http.NewServeMux()
			module.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(mux, az))
			handler := authz.WithAuthorizer(az, mux)
			ctx := rbac.ContextWithRole(t.Context(), tt.role)
			claims := &token.Claims{Subject: "test-user"}
			if tt.siteAdmin {
				claims.Groups = []string{"site-admins"}
			}
			ctx = token.ContextWithClaims(ctx, claims)

			page := httptest.NewRecorder()
			handler.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/system/feature-flags", nil).WithContext(ctx))
			if page.Code != http.StatusOK {
				t.Fatalf("page status = %d, body = %s", page.Code, page.Body.String())
			}
			for _, flag := range flags {
				allowed := tt.canUpdate && (!flag.system || tt.canSystem)
				if got := strings.Contains(page.Body.String(), `data-flag-name="`+flag.name+`" data-endpoint=`); got != allowed {
					t.Errorf("toggle for %s = %t, want %t", flag.name, got, allowed)
				}
				for _, enabled := range []bool{true, false} {
					if err := ms.SetFeatureFlag(ctx, flag.name, !enabled); err != nil {
						t.Fatal(err)
					}
					ms.SetIsSystem(ctx, flag.name, flag.system)
					body := `{"enabled":false}`
					if enabled {
						body = `{"enabled":true}`
					}
					response := httptest.NewRecorder()
					request := httptest.NewRequest(http.MethodPut, "/api/v1/feature-flags/"+flag.name, strings.NewReader(body)).WithContext(ctx)
					handler.ServeHTTP(response, request)
					wantStatus := http.StatusForbidden
					if allowed {
						wantStatus = http.StatusOK
					}
					if response.Code != wantStatus {
						t.Errorf("update %s to %t: status = %d, want %d, body = %s", flag.name, enabled, response.Code, wantStatus, response.Body.String())
					}
					value, err := ms.GetFeatureFlag(ctx, flag.name)
					if err != nil {
						t.Fatal(err)
					}
					wantValue := !enabled
					if allowed {
						wantValue = enabled
					}
					if value != wantValue {
						t.Errorf("stored %s = %t after update to %t", flag.name, value, enabled)
					}
				}
			}
			if tt.canUpdate {
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, httptest.NewRequest(http.MethodPut, "/api/v1/feature-flags/missing", strings.NewReader(`{"enabled":true}`)).WithContext(ctx))
				if response.Code != http.StatusNotFound {
					t.Errorf("missing flag status = %d, want 404", response.Code)
				}
				exists, err := ms.FeatureFlagExists(ctx, "missing")
				if err != nil || exists {
					t.Errorf("update created missing flag: exists = %t, err = %v", exists, err)
				}
			}
		})
	}
}

func TestFeatureFlagUpdateUsesServerNamespace(t *testing.T) {
	const namespace = "runtime-namespace"
	for _, tt := range []struct{ name, body string }{
		{"ordinary", `{"enabled":true}`},
		{"legacy namespace", `{"enabled":true,"temporal_namespace":"client-namespace"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ms := mockstore.NewMockStore(mockstore.MockStoreData{})
			if err := ms.SetFeatureFlag(t.Context(), "test.flag", false); err != nil {
				t.Fatal(err)
			}
			module := newTestModule(t, ms)
			module.config.UseAmbientFeatureFlags = true
			var batch *workflowservice.StartBatchOperationRequest
			tc := &mockTemporalClient{
				StartBatchOperationFunc: func(_ context.Context, req *workflowservice.StartBatchOperationRequest) (*workflowservice.StartBatchOperationResponse, error) {
					batch = req
					return &workflowservice.StartBatchOperationResponse{}, nil
				},
			}
			mux := http.NewServeMux()
			module.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(mux, authz.NewAllowAllAuthorizer()))
			handler := temporalutil.WithTemporalRuntimeMiddleware(tc, "test-queue", namespace, mux)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodPut, "/api/v1/feature-flags/test.flag", strings.NewReader(tt.body)))
			if response.Code != http.StatusOK {
				t.Fatalf("PUT status = %d, body = %s", response.Code, response.Body.String())
			}
			if got := batch.GetNamespace(); got != namespace {
				t.Errorf("batch namespace = %q, want %q", got, namespace)
			}
		})
	}
}

type recordingMux struct {
	patterns []string
}

func (m *recordingMux) Handle(pattern string, _ http.Handler) {
	m.patterns = append(m.patterns, pattern)
}

func (m *recordingMux) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pattern)
}

func TestModule_RegisterAuthorizedRoutes(t *testing.T) {
	module := &Module{}
	rec := &recordingMux{}
	authMux := authz.NewAuthorizedMux(rec, authz.NewAllowAllAuthorizer())
	module.RegisterAuthorizedRoutes(authMux)

	want := []string{
		"GET /system/feature-flags",
		"POST /api/v1/feature-flags",
		"PUT /api/v1/feature-flags/{flag_name}",
		"DELETE /api/v1/feature-flags/{flag_name}",
		"GET /api/v1/feature-flags/ambient-state/{workflow_id}",
	}
	if len(rec.patterns) != len(want) {
		t.Fatalf("registered %d routes, want %d: %v", len(rec.patterns), len(want), rec.patterns)
	}
	for i := range want {
		if rec.patterns[i] != want[i] {
			t.Errorf("route %d = %q, want %q", i, rec.patterns[i], want[i])
		}
	}
}

func TestFeatureFlagToggleTreatsNamesAsData(t *testing.T) {
	name := `"><img src=x onerror=alert(1)>/?&'`
	markup := formatFeatureFlagToggle(toggleData{FlagName: name, Enabled: true}, true)
	doc, err := html.Parse(strings.NewReader(string(markup)))
	if err != nil {
		t.Fatal(err)
	}
	var switches, inputs int
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "html", "head", "body":
			case "nve-switch":
				switches++
				attrs := make(map[string]string)
				for _, attr := range n.Attr {
					attrs[attr.Key] = attr.Val
				}
				if attrs["data-flag-name"] != name {
					t.Errorf("name did not round trip: %q", attrs["data-flag-name"])
				}
				endpoint, err := url.Parse(attrs["data-endpoint"])
				if err != nil {
					t.Fatal(err)
				}
				if endpoint.RawQuery != "" || endpoint.Fragment != "" || endpoint.Path != "/api/v1/feature-flags/"+name {
					t.Errorf("name changed endpoint semantics: %q", endpoint)
				}
			case "input":
				inputs++
				if len(n.Attr) != 2 || n.Attr[0].Key != "type" || n.Attr[0].Val != "checkbox" || n.Attr[1].Key != "checked" {
					t.Errorf("unexpected checkbox attributes: %v", n.Attr)
				}
			default:
				t.Errorf("flag name injected element %q", n.Data)
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(doc)
	if switches != 1 || inputs != 1 {
		t.Errorf("got %d switches and %d inputs", switches, inputs)
	}
}
