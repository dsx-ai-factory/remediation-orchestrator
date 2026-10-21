// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// UI Registry types for dynamic navigation.
// These types allow modules to register their UI components and routes.
// Each tenant gets its own UIRegistry populated from its loaded modules.
package tenant

import (
	"cmp"
	"html/template"
	"slices"
)

// NavItem represents a navigation menu item.
type NavItem struct {
	// ID is a unique identifier for this nav item (e.g., "monitor", "slurm-nodes").
	ID string
	// Label is the display text for this item (e.g., "Monitor", "Node Status").
	Label string
	// Icon is an optional icon name (e.g., "dashboard", "server").
	Icon string
	// Path is the direct link path (if this is a leaf item).
	Path string
	// Order determines the position in the navigation menu.
	// Lower values appear first. Items with the same order are sorted by ID.
	Order int
	// Children are nested nav items for dropdown menus.
	Children []NavItem
	// Formatter is an optional function that formats the nav item's HTML.
	Formatter func(NavItem) template.HTML
}

// ModuleUI contains UI metadata for a module.
type ModuleUI struct {
	// ModuleName is the name of the module (e.g., "monitor", "slurm").
	ModuleName string
	// NavItems are the navigation items this module contributes.
	NavItems []NavItem
	// NavFilter optionally filters or transforms nav items per-tenant at render time.
	// When set, it receives a copy of the module's NavItems and returns the filtered result.
	NavFilter func(tenantCtx *TenantContext, items []NavItem) []NavItem
}

// UIRegistrar is implemented by modules that provide UI routes.
// Modules implement this interface to register their navigation and routes.
type UIRegistrar interface {
	// RegisterUI returns the module's UI metadata.
	RegisterUI() *ModuleUI
}

// SortNavItems sorts navigation items by Order, then by ID.
// Sorting is performed recursively on children.
func SortNavItems(items []NavItem) {
	slices.SortFunc(items, func(a, b NavItem) int {
		if c := cmp.Compare(a.Order, b.Order); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	for i := range items {
		if len(items[i].Children) > 0 {
			SortNavItems(items[i].Children)
		}
	}
}

// UIRegistry holds all registered module UI metadata.
// Built per-tenant from modules loaded for that tenant.
type UIRegistry struct {
	modules map[string]*ModuleUI
}

// NewUIRegistry creates a new empty UI registry.
func NewUIRegistry() *UIRegistry {
	return &UIRegistry{modules: make(map[string]*ModuleUI)}
}

// Register adds a module's UI metadata to the registry.
func (r *UIRegistry) Register(ui *ModuleUI) {
	if r == nil || ui == nil || ui.ModuleName == "" {
		return
	}
	r.modules[ui.ModuleName] = ui
}

// GetNavItems returns navigation items from all registered modules.
// Each module's NavFilter (if set) is applied to a copy of its items.
// When tenantCtx is nil, every registered module's items are returned unfiltered
// and NavFilter callbacks are skipped so they can freely dereference the
// tenantCtx fields they need.
func (r *UIRegistry) GetNavItems(tenantCtx *TenantContext) []NavItem {
	if r == nil {
		return nil
	}
	var items []NavItem
	moduleNames := r.ModuleNames()
	slices.Sort(moduleNames)
	for _, moduleName := range moduleNames {
		ui := r.modules[moduleName]
		moduleItems := cloneNavItems(ui.NavItems)
		if tenantCtx != nil && ui.NavFilter != nil {
			moduleItems = ui.NavFilter(tenantCtx, moduleItems)
		}
		items = append(items, moduleItems...)
	}
	items = mergeNavItems(items)
	SortNavItems(items)
	return items
}

// Merge copies all module registrations from other into r.
func (r *UIRegistry) Merge(other *UIRegistry) {
	if r == nil || other == nil {
		return
	}
	for _, ui := range other.modules {
		r.Register(ui)
	}
}

// ModuleNames returns the names of all registered modules.
func (r *UIRegistry) ModuleNames() []string {
	if r == nil {
		return nil
	}
	names := make([]string, 0, len(r.modules))
	for name := range r.modules {
		names = append(names, name)
	}
	return names
}

// HasModule reports whether the registry contains UI metadata for moduleName.
func (r *UIRegistry) HasModule(moduleName string) bool {
	if r == nil {
		return false
	}
	_, ok := r.modules[moduleName]
	return ok
}

func cloneNavItems(items []NavItem) []NavItem {
	copied := make([]NavItem, len(items))
	for i, item := range items {
		copied[i] = item
		if len(item.Children) > 0 {
			copied[i].Children = cloneNavItems(item.Children)
		}
	}
	return copied
}

func mergeNavItems(items []NavItem) []NavItem {
	merged := make([]NavItem, 0, len(items))
	indexByID := map[string]int{}
	for _, item := range items {
		if item.ID == "" {
			merged = append(merged, item)
			continue
		}
		idx, ok := indexByID[item.ID]
		if !ok {
			indexByID[item.ID] = len(merged)
			merged = append(merged, item)
			continue
		}

		existing := &merged[idx]
		if item.Order < existing.Order {
			existing.Order = item.Order
		}
		if existing.Label == "" {
			existing.Label = item.Label
		}
		if existing.Icon == "" {
			existing.Icon = item.Icon
		}
		if existing.Path == "" {
			existing.Path = item.Path
		}
		if existing.Formatter == nil && len(existing.Children) == 0 {
			existing.Formatter = item.Formatter
		}
		existing.Children = append(existing.Children, item.Children...)
		if len(existing.Children) > 0 {
			existing.Formatter = nil
		}
	}
	for i := range merged {
		if len(merged[i].Children) > 0 {
			merged[i].Children = mergeNavItems(merged[i].Children)
		}
	}
	return merged
}
