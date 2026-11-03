// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"html/template"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/version"
)

// navItemIDs returns the IDs of the top-level items (children are not flattened).
func navItemIDs(items []NavItem) []string {
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = item.ID
	}
	return ids
}

// childrenByID returns the children of the NavItem with the given ID, or nil if not found.
func childrenByID(items []NavItem, id string) []NavItem {
	for _, item := range items {
		if item.ID == id {
			return item.Children
		}
	}
	return nil
}

func navItemByID(items []NavItem, id string) *NavItem {
	for i := range items {
		if items[i].ID == id {
			return &items[i]
		}
	}
	return nil
}

func newTenantContextWithUIModules(moduleNames ...string) *TenantContext {
	tenantUUID := uuid.New()
	reg := NewUIRegistry()
	for _, name := range moduleNames {
		reg.Register(&ModuleUI{ModuleName: name})
	}
	return &TenantContext{
		SelectedTenants: []uuid.UUID{tenantUUID},
		TenantInfos: map[uuid.UUID]*TenantInfo{
			tenantUUID: {
				Tenant:     &tenantstore.Tenant{UUID: tenantUUID},
				UIRegistry: reg,
			},
		},
	}
}

func TestSortNavItems(t *testing.T) {
	tests := []struct {
		name         string
		items        []NavItem
		wantTopIDs   []string
		wantChildIDs map[string][]string // parent ID -> sorted child IDs
	}{
		{
			name: "sorts by order ascending",
			items: []NavItem{
				{ID: "c", Order: 30},
				{ID: "a", Order: 10},
				{ID: "b", Order: 20},
			},
			wantTopIDs: []string{"a", "b", "c"},
		},
		{
			name: "sorts by ID when order is equal",
			items: []NavItem{
				{ID: "zebra", Order: 10},
				{ID: "apple", Order: 10},
				{ID: "banana", Order: 10},
			},
			wantTopIDs: []string{"apple", "banana", "zebra"},
		},
		{
			name: "sorts children recursively",
			items: []NavItem{
				{ID: "parent", Order: 1, Children: []NavItem{
					{ID: "child-c", Order: 30},
					{ID: "child-a", Order: 10},
					{ID: "child-b", Order: 20},
				}},
			},
			wantTopIDs: []string{"parent"},
			wantChildIDs: map[string][]string{
				"parent": {"child-a", "child-b", "child-c"},
			},
		},
		{
			name:       "handles empty slice",
			items:      nil,
			wantTopIDs: nil,
		},
		{
			name:       "handles nil children",
			items:      []NavItem{{ID: "a", Order: 1, Children: nil}},
			wantTopIDs: []string{"a"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			SortNavItems(tt.items)

			if got := navItemIDs(tt.items); !slices.Equal(got, tt.wantTopIDs) {
				t.Errorf("top-level order: got %v, want %v", got, tt.wantTopIDs)
			}

			for parentID, want := range tt.wantChildIDs {
				got := navItemIDs(childrenByID(tt.items, parentID))
				if !slices.Equal(got, want) {
					t.Errorf("children of %q: got %v, want %v", parentID, got, want)
				}
			}
		})
	}
}

func TestMergeNavItems(t *testing.T) {
	formatter := func(n NavItem) template.HTML {
		return template.HTML("<custom>" + n.ID + "</custom>")
	}
	items := []NavItem{
		{
			ID:    "debug",
			Label: "Debug",
			Icon:  "debug-icon",
			Order: 900,
			Children: []NavItem{
				{ID: "debug-workflows", Label: "Workflow Management", Path: "/workflows", Order: 10},
				{
					ID:    "debug-tools",
					Label: "Tools",
					Order: 200,
					Children: []NavItem{
						{ID: "debug-tool-a", Label: "Tool A", Path: "/debug/a", Order: 10},
					},
				},
				{ID: "debug-feature-flags", Label: "Feature Flags", Order: 200},
			},
		},
		{
			ID:        "debug",
			Path:      "/debug",
			Order:     100,
			Formatter: formatter,
			Children: []NavItem{
				{ID: "debug-feature-flags", Path: "/debug/feature-flags", Order: 100},
				{
					ID:    "debug-tools",
					Order: 100,
					Children: []NavItem{
						{ID: "debug-tool-b", Label: "Tool B", Path: "/debug/b", Order: 20},
					},
				},
			},
		},
		{Label: "Unkeyed A"},
		{Label: "Unkeyed B"},
	}

	got := mergeNavItems(items)
	if len(got) != 3 {
		t.Fatalf("got %d top-level items, want 3", len(got))
	}

	debug := navItemByID(got, "debug")
	if debug == nil {
		t.Fatal("merged debug item not found")
	}
	if debug.Label != "Debug" {
		t.Errorf("debug label: got %q, want %q", debug.Label, "Debug")
	}
	if debug.Icon != "debug-icon" {
		t.Errorf("debug icon: got %q, want %q", debug.Icon, "debug-icon")
	}
	if debug.Path != "/debug" {
		t.Errorf("debug path: got %q, want %q", debug.Path, "/debug")
	}
	if debug.Order != 100 {
		t.Errorf("debug order: got %d, want 100", debug.Order)
	}
	if debug.Formatter != nil {
		t.Fatal("debug formatter should be cleared when merged item has children")
	}

	featureFlags := navItemByID(debug.Children, "debug-feature-flags")
	if featureFlags == nil {
		t.Fatal("merged feature flags child not found")
	}
	if featureFlags.Label != "Feature Flags" {
		t.Errorf("feature flags label: got %q, want %q", featureFlags.Label, "Feature Flags")
	}
	if featureFlags.Path != "/debug/feature-flags" {
		t.Errorf("feature flags path: got %q, want %q", featureFlags.Path, "/debug/feature-flags")
	}
	if featureFlags.Order != 100 {
		t.Errorf("feature flags order: got %d, want 100", featureFlags.Order)
	}

	tools := navItemByID(debug.Children, "debug-tools")
	if tools == nil {
		t.Fatal("merged nested tools child not found")
	}
	if tools.Order != 100 {
		t.Errorf("tools order: got %d, want 100", tools.Order)
	}
	gotToolIDs := navItemIDs(tools.Children)
	wantToolIDs := []string{"debug-tool-a", "debug-tool-b"}
	if !slices.Equal(gotToolIDs, wantToolIDs) {
		t.Errorf("tools children: got %v, want %v", gotToolIDs, wantToolIDs)
	}
}

func TestUIRegistry_GetNavItemsMergesDuplicateIDsDeterministically(t *testing.T) {
	reg := NewUIRegistry()
	reg.Register(&ModuleUI{
		ModuleName: "z-module",
		NavItems: []NavItem{
			{ID: "debug", Label: "Debug Z", Path: "/debug-z", Order: 200},
		},
	})
	reg.Register(&ModuleUI{
		ModuleName: "a-module",
		NavItems: []NavItem{
			{ID: "debug", Label: "Debug A", Path: "/debug-a", Order: 100},
		},
	})

	items := reg.GetNavItems(nil)
	debug := navItemByID(items, "debug")
	if debug == nil {
		t.Fatal("debug nav item not found")
	}
	if debug.Label != "Debug A" {
		t.Errorf("debug label = %q, want deterministic first module label", debug.Label)
	}
	if debug.Path != "/debug-a" {
		t.Errorf("debug path = %q, want deterministic first module path", debug.Path)
	}
	if debug.Order != 100 {
		t.Errorf("debug order = %d, want minimum order", debug.Order)
	}
}

func TestUIRegistry_Register(t *testing.T) {
	tests := []struct {
		name            string
		registrations   []*ModuleUI
		wantModuleCount int
		wantNavIDs      []string
	}{
		{
			name:            "registers module UI",
			registrations:   []*ModuleUI{{ModuleName: "monitor", NavItems: []NavItem{{ID: "monitor", Label: "Monitor"}}}},
			wantModuleCount: 1,
			wantNavIDs:      []string{"monitor"},
		},
		{
			name:            "ignores nil module UI",
			registrations:   []*ModuleUI{nil},
			wantModuleCount: 0,
		},
		{
			name:            "ignores module UI with empty name",
			registrations:   []*ModuleUI{{ModuleName: ""}},
			wantModuleCount: 0,
		},
		{
			name: "overwrites existing registration",
			registrations: []*ModuleUI{
				{ModuleName: "monitor", NavItems: []NavItem{{ID: "old", Label: "Old"}}},
				{ModuleName: "monitor", NavItems: []NavItem{{ID: "new", Label: "New"}}},
			},
			wantModuleCount: 1,
			wantNavIDs:      []string{"new"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewUIRegistry()
			for _, ui := range tt.registrations {
				r.Register(ui)
			}
			if len(r.modules) != tt.wantModuleCount {
				t.Errorf("module count: got %d, want %d", len(r.modules), tt.wantModuleCount)
			}
			if got := navItemIDs(r.GetNavItems(nil)); !slices.Equal(got, tt.wantNavIDs) {
				t.Errorf("nav IDs: got %v, want %v", got, tt.wantNavIDs)
			}
		})
	}

	t.Run("ignores nil receiver", func(t *testing.T) {
		var r *UIRegistry
		r.Register(&ModuleUI{ModuleName: "test"}) // must not panic
	})
}

func TestUIRegistry_GetNavItems(t *testing.T) {
	tests := []struct {
		name          string
		registry      *UIRegistry // nil means a *UIRegistry(nil) receiver
		registrations []*ModuleUI
		tenantCtx     *TenantContext
		wantIDs       []string
	}{
		{
			name:     "returns nil for nil registry",
			registry: nil,
			wantIDs:  nil,
		},
		{
			name: "returns all items when tenantCtx is nil",
			registrations: []*ModuleUI{
				{ModuleName: "monitor", NavItems: []NavItem{{ID: "monitor", Order: 1}}},
				{ModuleName: "slurm", NavItems: []NavItem{{ID: "slurm", Order: 2}}},
			},
			tenantCtx: nil,
			wantIDs:   []string{"monitor", "slurm"},
		},
		{
			name: "returns all registered items for empty tenantCtx",
			registrations: []*ModuleUI{
				{ModuleName: "monitor", NavItems: []NavItem{{ID: "monitor", Order: 1}}},
			},
			tenantCtx: &TenantContext{},
			wantIDs:   []string{"monitor"},
		},
		{
			name: "returns sorted items by Order then ID",
			registrations: []*ModuleUI{
				{ModuleName: "history", NavItems: []NavItem{{ID: "history", Order: 30}}},
				{ModuleName: "slurm", NavItems: []NavItem{{ID: "slurm", Order: 20}}},
				{ModuleName: "monitor", NavItems: []NavItem{{ID: "monitor", Order: 20}}},
			},
			wantIDs: []string{"monitor", "slurm", "history"},
		},
		{
			name: "modules without NavFilter are always visible",
			registrations: []*ModuleUI{
				{ModuleName: "always-on", NavItems: []NavItem{{ID: "always-on"}}},
			},
			tenantCtx: &TenantContext{},
			wantIDs:   []string{"always-on"},
		},
		{
			name: "combines nav items from multiple modules",
			registrations: []*ModuleUI{
				{ModuleName: "monitor", NavItems: []NavItem{
					{ID: "monitor-overview", Order: 1},
					{ID: "monitor-alerts", Order: 2},
				}},
				{ModuleName: "slurm", NavItems: []NavItem{
					{ID: "slurm-nodes", Order: 3},
				}},
			},
			wantIDs: []string{"monitor-overview", "monitor-alerts", "slurm-nodes"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := tt.registry
			if tt.name != "returns nil for nil registry" {
				r = NewUIRegistry()
			}
			for _, ui := range tt.registrations {
				r.Register(ui)
			}
			got := navItemIDs(r.GetNavItems(tt.tenantCtx))
			if !slices.Equal(got, tt.wantIDs) {
				t.Errorf("got %v, want %v", got, tt.wantIDs)
			}
		})
	}
}

func TestUIRegistry_GetNavItems_NavFilter(t *testing.T) {
	t.Run("removes children based on TenantContext", func(t *testing.T) {
		r := NewUIRegistry()
		r.Register(&ModuleUI{
			ModuleName: "slurm",
			NavItems: []NavItem{
				{ID: "slurm", Order: 1, Children: []NavItem{
					{ID: "slurm-nodes", Order: 10},
					{ID: "slurm-racks", Order: 20},
				}},
			},
			NavFilter: func(tenantCtx *TenantContext, items []NavItem) []NavItem {
				if tenantCtx.SlurmRacksConfigured {
					return items
				}
				for i := range items {
					items[i].Children = slices.DeleteFunc(items[i].Children, func(n NavItem) bool {
						return n.ID == "slurm-racks"
					})
				}
				return items
			},
		})

		tests := []struct {
			name            string
			racksConfigured bool
			wantChildrenIDs []string
		}{
			{"racks configured keeps all children", true, []string{"slurm-nodes", "slurm-racks"}},
			{"racks not configured filters out slurm-racks", false, []string{"slurm-nodes"}},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				tenantCtx := &TenantContext{SlurmRacksConfigured: tt.racksConfigured}
				items := r.GetNavItems(tenantCtx)
				if len(items) != 1 {
					t.Fatalf("got %d top-level items, want 1", len(items))
				}
				got := navItemIDs(items[0].Children)
				if !slices.Equal(got, tt.wantChildrenIDs) {
					t.Errorf("got %v, want %v", got, tt.wantChildrenIDs)
				}
			})
		}
	})

	t.Run("does not mutate registry data", func(t *testing.T) {
		r := NewUIRegistry()
		r.Register(&ModuleUI{
			ModuleName: "slurm",
			NavItems: []NavItem{
				{ID: "slurm", Order: 1, Children: []NavItem{
					{ID: "child-a", Order: 10},
					{ID: "child-b", Order: 20},
				}},
			},
			NavFilter: func(tenantCtx *TenantContext, items []NavItem) []NavItem {
				for i := range items {
					items[i].Children = items[i].Children[:1]
				}
				return items
			},
		})

		tenantCtx := &TenantContext{}
		for i := 0; i < 2; i++ {
			items := r.GetNavItems(tenantCtx)
			if len(items[0].Children) != 1 {
				t.Fatalf("call %d: got %d children, want 1", i+1, len(items[0].Children))
			}
		}

		if len(r.modules["slurm"].NavItems[0].Children) != 2 {
			t.Errorf("registry mutated: got %d children, want 2",
				len(r.modules["slurm"].NavItems[0].Children))
		}
	})
}

func TestUIRegistry_GetNavItems_ReturnsRegisteredNavigation(t *testing.T) {
	r := NewUIRegistry()
	r.Register(&ModuleUI{ModuleName: "history", NavItems: []NavItem{{ID: "history", Order: 20}}})
	r.Register(&ModuleUI{ModuleName: "slurm", NavItems: []NavItem{{ID: "slurm", Order: 10}}})
	r.Register(&ModuleUI{ModuleName: "monitor", NavItems: []NavItem{{ID: "monitor", Order: 5}}})
	r.Register(CoreUI())

	got := navItemIDs(r.GetNavItems(&TenantContext{}))
	want := []string{"monitor", "slurm", "history", "automation", "docs", "system"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	got = navItemIDs(r.GetNavItems(nil))
	if !slices.Equal(got, want) {
		t.Errorf("nil tenant context got %v, want %v", got, want)
	}
}

func TestCoreUIBuildInfoSeparatesVersionAndCommit(t *testing.T) {
	originalVersion, originalRevision := version.Version, version.Revision
	t.Cleanup(func() { version.Version, version.Revision = originalVersion, originalRevision })
	version.Version, version.Revision = "0.11.0-rc.1", "1234567890abcdef1234567890abcdef12345678"
	markup := string(buildInfoNavItem(NavItem{}))
	if !strings.Contains(markup, `<span class="select-none">Version:</span>
                <span class="ml-2 select-none">0.11.0-rc.1</span>`) ||
		!strings.Contains(markup, `<span class="select-none">Commit:</span>
                <a href="https://`+version.Module+`/-/tree/`+version.Revision+`"`) ||
		!strings.Contains(markup, `>1234567890ab</a>`) ||
		strings.Contains(markup, `>`+version.Revision+`</a>`) {
		t.Fatalf("build info does not show the release version and abbreviated commit with a full-SHA link: %s", markup)
	}

	version.Revision = "abc1234"
	markup = string(buildInfoNavItem(NavItem{}))
	if !strings.Contains(markup, `/tree/abc1234"`) || !strings.Contains(markup, `>abc1234</a>`) {
		t.Fatalf("build info changed a revision shorter than 12 characters: %s", markup)
	}
}

func TestCoreUI_SystemNavigationWithoutModules(t *testing.T) {
	r := NewUIRegistry()
	r.Register(CoreUI())

	got := navItemIDs(childrenByID(r.GetNavItems(nil), NavGroupSystem))
	want := []string{"system-build-info"}
	if !slices.Equal(got, want) {
		t.Fatalf("system children = %v, want %v", got, want)
	}
}

func TestCoreUI_AutomationNavigationWithoutModules(t *testing.T) {
	r := NewUIRegistry()
	r.Register(CoreUI())

	got := navItemIDs(childrenByID(r.GetNavItems(nil), NavGroupAutomation))
	want := []string{"automation-scripts", "automation-workflows", "automation-workflow-runs", "automation-schedules", "automation-repl"}
	if !slices.Equal(got, want) {
		t.Fatalf("automation children = %v, want %v", got, want)
	}
}

func TestCoreUI_MaintenanceUnderBreakFixWithoutModules(t *testing.T) {
	r := NewUIRegistry()
	r.Register(CoreUI())

	got := navItemIDs(childrenByID(r.GetNavItems(nil), NavGroupBreakFix))
	want := []string{"workflowserver-maintenance"}
	if !slices.Equal(got, want) {
		t.Fatalf("history children = %v, want %v", got, want)
	}
}

func TestUIRegistry_Merge(t *testing.T) {
	t.Run("nil receiver is safe", func(t *testing.T) {
		var r *UIRegistry
		other := NewUIRegistry()
		other.Register(&ModuleUI{ModuleName: "test"})
		r.Merge(other) // must not panic
	})

	t.Run("nil other is safe", func(t *testing.T) {
		r := NewUIRegistry()
		r.Merge(nil) // must not panic
	})

	tests := []struct {
		name    string
		initial []*ModuleUI
		other   []*ModuleUI
		wantIDs []string
	}{
		{
			name:    "copies modules from other",
			initial: []*ModuleUI{{ModuleName: "static", NavItems: []NavItem{{ID: "static", Order: 1}}}},
			other:   []*ModuleUI{{ModuleName: "dynamic", NavItems: []NavItem{{ID: "dynamic", Order: 2}}}},
			wantIDs: []string{"static", "dynamic"},
		},
		{
			name:    "later merge overwrites same module",
			initial: []*ModuleUI{{ModuleName: "m", NavItems: []NavItem{{ID: "old"}}}},
			other:   []*ModuleUI{{ModuleName: "m", NavItems: []NavItem{{ID: "new"}}}},
			wantIDs: []string{"new"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := NewUIRegistry()
			for _, ui := range tt.initial {
				r.Register(ui)
			}
			other := NewUIRegistry()
			for _, ui := range tt.other {
				other.Register(ui)
			}
			r.Merge(other)

			got := navItemIDs(r.GetNavItems(nil))
			if !slices.Equal(got, tt.wantIDs) {
				t.Errorf("got %v, want %v", got, tt.wantIDs)
			}
		})
	}
}

func TestUIRegistry_ModuleNames(t *testing.T) {
	tests := []struct {
		name          string
		registry      *UIRegistry
		registrations []*ModuleUI
		want          []string
	}{
		{
			name:     "returns nil for nil registry",
			registry: nil,
			want:     nil,
		},
		{
			name:          "returns empty for empty registry",
			registrations: nil,
			want:          []string{},
		},
		{
			name: "returns all registered module names",
			registrations: []*ModuleUI{
				{ModuleName: "monitor"},
				{ModuleName: "slurm"},
				{ModuleName: "history"},
			},
			want: []string{"history", "monitor", "slurm"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := tt.registry
			if tt.name != "returns nil for nil registry" {
				r = NewUIRegistry()
			}
			for _, ui := range tt.registrations {
				r.Register(ui)
			}

			got := r.ModuleNames()
			slices.Sort(got) // map iteration is unordered; sort for deterministic compare
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestUIRegistry_HasModule(t *testing.T) {
	r := NewUIRegistry()
	r.Register(&ModuleUI{ModuleName: "monitor"})

	if !r.HasModule("monitor") {
		t.Error("expected monitor to be present")
	}
	if r.HasModule("insights") {
		t.Error("expected insights to be absent")
	}
	var nilRegistry *UIRegistry
	if nilRegistry.HasModule("monitor") {
		t.Error("nil registry should not report modules")
	}
}

func TestNewUIRegistry(t *testing.T) {
	r := NewUIRegistry()
	if r == nil {
		t.Fatal("expected non-nil registry")
	}
	if r.modules == nil {
		t.Error("expected modules map to be initialized")
	}
}

func TestCloneNavItems_PreservesFormatter(t *testing.T) {
	formatter := func(n NavItem) template.HTML {
		return template.HTML("<custom>" + n.Label + "</custom>")
	}
	items := []NavItem{
		{ID: "top", Label: "Top", Formatter: formatter},
		{ID: "parent", Children: []NavItem{
			{ID: "child", Label: "Child", Formatter: formatter},
		}},
	}

	cloned := cloneNavItems(items)

	if cloned[0].Formatter == nil {
		t.Fatal("top-level Formatter lost during clone")
	}
	if got := cloned[0].Formatter(cloned[0]); got != "<custom>Top</custom>" {
		t.Errorf("top-level Formatter: got %q, want %q", got, "<custom>Top</custom>")
	}
	if cloned[1].Children[0].Formatter == nil {
		t.Fatal("child Formatter lost during clone")
	}
	if got := cloned[1].Children[0].Formatter(cloned[1].Children[0]); got != "<custom>Child</custom>" {
		t.Errorf("child Formatter: got %q, want %q", got, "<custom>Child</custom>")
	}
}

func TestUIRegistry_GetNavItems_PreservesFormatter(t *testing.T) {
	formatter := func(n NavItem) template.HTML {
		return template.HTML("<em>" + n.Label + "</em>")
	}
	r := NewUIRegistry()
	r.Register(&ModuleUI{
		ModuleName: "test",
		NavItems: []NavItem{
			{ID: "plain", Label: "Plain", Order: 1},
			{ID: "custom", Label: "Custom", Order: 2, Formatter: formatter},
		},
	})

	items := r.GetNavItems(nil)
	var customItem *NavItem
	for i := range items {
		if items[i].ID == "custom" {
			customItem = &items[i]
			break
		}
	}
	if customItem == nil {
		t.Fatal("custom item not found in GetNavItems result")
	}
	if customItem.Formatter == nil {
		t.Fatal("Formatter lost through GetNavItems pipeline")
	}
	if got := customItem.Formatter(*customItem); got != "<em>Custom</em>" {
		t.Errorf("Formatter output: got %q, want %q", got, "<em>Custom</em>")
	}
}
