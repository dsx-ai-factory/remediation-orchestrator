// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package htmlutil

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/staticurl"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

func TestNavigationLinksRetainTenantBeforeClick(t *testing.T) {
	for _, tenantID := range []string{"default&ops", "other", ""} {
		t.Run(tenantID, func(t *testing.T) {
			ctx := tenant.NewContext(context.Background(), &tenant.TenantContext{TenantID: tenantID})
			funcs := Funcs(ctx)
			funcs["staticBundle"] = func(string) string { return "" }
			formatLink := func(item tenant.NavItem) template.HTML {
				return template.HTML(`<a href="` + template.HTMLEscapeString(item.Path) + `">` + template.HTMLEscapeString(item.Label) + `</a>`)
			}
			funcs["navigation"] = func() []tenant.NavItem {
				return []tenant.NavItem{
					{Label: "Scripts", Path: "/script"},
					{Label: "Formatted Top", Path: "/formatted-top", Formatter: formatLink},
					{ID: "debug", Label: "Debug", Children: []tenant.NavItem{
						{Label: "Formatted Child", Path: "/formatted-child", Formatter: formatLink},
						{Label: "Runs", Path: "/runs?state=active#results"},
						{Label: "Explicit", Path: "/runs?tenant=configured"},
						{Label: "External", Path: "https://example.com/docs"},
						{Label: "Protocol Relative", Path: "//example.com/docs"},
						{Label: "Fragment", Path: "#results"},
						{Label: "Swagger", Path: "/swagger/index.html"},
					}},
				}
			}
			tmpl, err := template.New("layout").Funcs(funcs).ParseFS(layoutFS, "layout/layout.html")
			if err != nil {
				t.Fatal(err)
			}
			tmpl, err = tmpl.Parse(`{{define "content"}}Test{{end}}`)
			if err != nil {
				t.Fatal(err)
			}
			var page bytes.Buffer
			if err := tmpl.ExecuteTemplate(&page, "base", MapPage{"Title": "Navigation"}); err != nil {
				t.Fatal(err)
			}
			suffix := ""
			if tenantID != "" {
				suffix = "tenant=" + url.QueryEscape(tenantID)
			}
			scriptURL, runsURL := "/script", "/runs?state=active"
			if suffix != "" {
				scriptURL += "?" + suffix
				runsURL += "&" + suffix
			}
			for _, href := range []string{scriptURL, runsURL + "#results", "/runs?tenant=configured", "https://example.com/docs", "//example.com/docs", "#results", "/swagger/index.html"} {
				if !strings.Contains(page.String(), `href="`+template.HTMLEscapeString(href)+`"`) {
					t.Errorf("rendered navigation missing href %q", href)
				}
			}
			for _, path := range []string{"/formatted-top", "/formatted-child"} {
				if suffix != "" {
					path += "?" + suffix
				}
				if !strings.Contains(page.String(), `href="`+template.HTMLEscapeString(path)+`"`) {
					t.Errorf("formatted navigation missing href %q", path)
				}
			}
		})
	}
}

func TestUserCapabilitiesJSONUsesScopeChecker(t *testing.T) {
	ctx := rbac.ContextWithRole(context.Background(), rbac.RoleViewer)
	checkerCalls := 0
	ctx = rbac.ContextWithScopeChecker(ctx, func(_ context.Context, _ string) bool {
		checkerCalls++
		return true
	})

	userCapabilitiesJSON := Funcs(ctx)["userCapabilitiesJSON"].(func() template.JS)
	var got map[string]bool
	if err := json.Unmarshal([]byte(userCapabilitiesJSON()), &got); err != nil {
		t.Fatalf("unmarshal user capabilities: %v", err)
	}
	for _, scope := range rbac.AllScopes {
		if !got[scope] {
			t.Errorf("capability %q = false, want true", scope)
		}
	}
	if checkerCalls != 1 {
		t.Errorf("scope checker calls = %d, want 1", checkerCalls)
	}
}

func TestUserCapabilitiesJSONUsesCachedRoleForNonSiteAdmin(t *testing.T) {
	ctx := rbac.ContextWithRole(context.Background(), rbac.RoleMaintainer)
	checkerCalls := 0
	ctx = rbac.ContextWithScopeChecker(ctx, func(_ context.Context, scope string) bool {
		checkerCalls++
		return scope != rbac.ScopeSiteAdmin && rbac.RoleMaintainer.Scopes[scope]
	})

	userCapabilitiesJSON := Funcs(ctx)["userCapabilitiesJSON"].(func() template.JS)
	var got map[string]bool
	if err := json.Unmarshal([]byte(userCapabilitiesJSON()), &got); err != nil {
		t.Fatalf("unmarshal user capabilities: %v", err)
	}
	if !got[rbac.ScopeWorkflowAdmin] {
		t.Errorf("capability %q = false, want true", rbac.ScopeWorkflowAdmin)
	}
	if got[rbac.ScopeWorkflowTerminate] {
		t.Errorf("capability %q = true, want false", rbac.ScopeWorkflowTerminate)
	}
	if checkerCalls != 1 {
		t.Errorf("scope checker calls = %d, want 1", checkerCalls)
	}
}

func TestMapPageTitle(t *testing.T) {
	tests := []struct {
		name string
		page MapPage
		want string
	}{
		{
			name: "returns title",
			page: MapPage{"Title": "My Page"},
			want: "My Page",
		},
		{
			name: "trims whitespace",
			page: MapPage{"Title": "  My Page  "},
			want: "My Page",
		},
		{
			name: "missing title key",
			page: MapPage{},
			want: "",
		},
		{
			name: "non-string title value",
			page: MapPage{"Title": 42},
			want: "",
		},
		{
			name: "nil map",
			page: MapPage(nil),
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.page.PageTitle()
			if got != tt.want {
				t.Errorf("PageTitle() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTenantOptionsJSONReturnsEscapedOptions(t *testing.T) {
	tenantUUID := uuid.New()
	ctx := tenant.NewContext(context.Background(), &tenant.TenantContext{
		TenantOptions: []tenant.TenantOption{
			{
				UUID:        tenantUUID.String(),
				ID:          `pdx-"prod"`,
				DisplayName: `NVIDIA "DGX" Cloud`,
				Label:       `pdx-"prod" - NVIDIA "DGX" Cloud`,
				QueryValue:  `pdx-"prod"`,
				Status:      string(tenantstore.TenantStatusActive),
			},
		},
	})

	funcs := Funcs(ctx)
	tenantOptionsJSON := funcs["tenantOptionsJSON"].(func() (template.JS, error))
	got, err := tenantOptionsJSON()
	if err != nil {
		t.Fatalf("tenantOptionsJSON() error = %v", err)
	}
	if !strings.Contains(string(got), `pdx-\"prod\"`) {
		t.Fatalf("tenantOptionsJSON() = %q, want quoted tenant ID in JSON", got)
	}
}

func TestContentLayoutType(t *testing.T) {
	funcs := Funcs(context.Background())
	contentLayoutType := funcs["contentLayoutType"].(func(any) string)

	tests := []struct {
		name string
		data any
		want string
	}{
		{
			name: "MapPage with ContentLayoutType set",
			data: MapPage{"ContentLayoutType": "None"},
			want: "None",
		},
		{
			name: "MapPage without ContentLayoutType defaults to Default",
			data: MapPage{"Title": "My Page"},
			want: "Default",
		},
		{
			name: "MapPage with non-string ContentLayoutType defaults to Default",
			data: MapPage{"ContentLayoutType": 42},
			want: "Default",
		},
		{
			name: "non-MapPage type defaults to Default",
			data: "not a map",
			want: "Default",
		},
		{
			name: "nil defaults to Default",
			data: nil,
			want: "Default",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := contentLayoutType(tt.data)
			if got != tt.want {
				t.Errorf("contentLayoutType() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTenantDisplayNameIncludesIDAndDisplayName(t *testing.T) {
	tenantUUID := uuid.New()
	tenantID := "pdx-prod"
	displayName := "NVIDIA DGX Cloud"
	ctx := tenant.NewContext(context.Background(), &tenant.TenantContext{
		SelectedTenants: []uuid.UUID{tenantUUID},
		TenantID:        tenantID,
		TenantInfos: map[uuid.UUID]*tenant.TenantInfo{
			tenantUUID: {
				Tenant: &tenantstore.Tenant{
					UUID:        tenantUUID,
					ID:          &tenantID,
					DisplayName: &displayName,
				},
			},
		},
	})

	funcs := Funcs(ctx)
	tenantDisplayName := funcs["tenantDisplayName"].(func() string)
	if got := tenantDisplayName(); got != "pdx-prod - NVIDIA DGX Cloud" {
		t.Errorf("tenantDisplayName() = %q", got)
	}
}

// fakeManifest is a staticurl.ManifestLookup with a fixed set of outputs.
type fakeManifest struct {
	styleFiles []string
	gotEntry   string
}

func (f *fakeManifest) GetOutputFile(filename string) string {
	return "assets/" + filename
}

func (f *fakeManifest) GetStyleFiles(entry string) []string {
	f.gotEntry = entry
	return f.styleFiles
}

// fakeHashLookup stands in for the non-Vite fallback, which these tests never
// reach.
type fakeHashLookup struct{}

func (f *fakeHashLookup) GetFileHash(filename string) string {
	return ""
}

func styleProviderContext(styleFiles []string) context.Context {
	manifest := &fakeManifest{styleFiles: styleFiles}
	return staticurl.NewContext(
		context.Background(),
		staticurl.NewManifestProvider(manifest, &fakeHashLookup{}),
	)
}

func TestStaticEntryLinksChunkStylesheetsWithItsScript(t *testing.T) {
	manifest := &fakeManifest{styleFiles: []string{
		"assets/crosshair-plugin-abc123.css",
		"assets/chart-legend-def456.css",
	}}
	ctx := staticurl.NewContext(
		context.Background(),
		staticurl.NewManifestProvider(manifest, &fakeHashLookup{}),
	)

	staticEntry := Funcs(ctx)["staticEntry"].(func(string) template.HTML)

	const entry = "operator_dashboard_charts.tsx"
	got := string(staticEntry(entry))
	want := `<link href="/static/assets/crosshair-plugin-abc123.css" rel="stylesheet" />` +
		`<link href="/static/assets/chart-legend-def456.css" rel="stylesheet" />` +
		`<script type="module" src="/static/assets/operator_dashboard_charts.tsx"></script>`
	if got != want {
		t.Errorf("staticEntry() = %q, want %q", got, want)
	}
	if manifest.gotEntry != entry {
		t.Errorf("GetStyleFiles entry = %q, want %q", manifest.gotEntry, entry)
	}
}

func TestStaticEntryEmitsModuleScript(t *testing.T) {
	ctx := styleProviderContext(nil)

	staticEntry, ok := Funcs(ctx)["staticEntry"].(func(string) template.HTML)
	if !ok {
		t.Fatal("staticEntry is not a func(string) template.HTML")
	}

	got := string(staticEntry("operator_dashboard_charts.tsx"))
	want := `<script type="module" src="/static/assets/operator_dashboard_charts.tsx"></script>`
	if got != want {
		t.Errorf("staticEntry() = %q, want %q", got, want)
	}
}

func TestStaticEntryDevModePointsAtVite(t *testing.T) {
	// The dev server injects component CSS through the module graph, so the
	// entry emits the script alone.
	previous := FrontendDevServerURL
	FrontendDevServerURL = "http://localhost:5173"
	t.Cleanup(func() { FrontendDevServerURL = previous })

	ctx := styleProviderContext([]string{"assets/crosshair-plugin-abc123.css"})

	staticEntry := Funcs(ctx)["staticEntry"].(func(string) template.HTML)
	got := string(staticEntry("operator_dashboard_charts.tsx"))
	want := `<script type="module" src="http://localhost:5173/operator_dashboard_charts.tsx"></script>`
	if got != want {
		t.Errorf("staticEntry() = %q, want %q", got, want)
	}
}

func TestStaticEntryDevModeEscapesSrcAttribute(t *testing.T) {
	previous := FrontendDevServerURL
	FrontendDevServerURL = `http://localhost:5173?token="x"`
	t.Cleanup(func() { FrontendDevServerURL = previous })

	staticEntry := Funcs(context.Background())["staticEntry"].(func(string) template.HTML)
	got := string(staticEntry("operator_dashboard_charts.tsx"))
	want := `<script type="module" src="http://localhost:5173?token=&#34;x&#34;/operator_dashboard_charts.tsx"></script>`
	if got != want {
		t.Errorf("staticEntry() = %q, want %q", got, want)
	}
}

func TestFaviconUsesOfficialArtworkForEveryTenant(t *testing.T) {
	contexts := map[string]context.Context{
		"without tenant": context.Background(),
		"default":        tenant.NewContext(context.Background(), &tenant.TenantContext{}),
		"orange":         tenant.NewContext(context.Background(), &tenant.TenantContext{EnvColor: "#ff9900"}),
		"blue":           tenant.NewContext(context.Background(), &tenant.TenantContext{EnvColor: "#0099ff"}),
	}
	for name, ctx := range contexts {
		t.Run(name, func(t *testing.T) {
			icon := Funcs(ctx)["logoDataURL"].(func() template.URL)()
			const prefix = "data:image/vnd.microsoft.icon;base64,"
			if !strings.HasPrefix(string(icon), prefix) {
				t.Fatal("favicon must use the official ICO directly")
			}
			content, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(string(icon), prefix))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(content, faviconICO) {
				t.Fatal("favicon artwork changed")
			}
		})
	}
}
