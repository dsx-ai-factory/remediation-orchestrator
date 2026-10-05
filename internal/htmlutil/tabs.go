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
	"context"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	_ "embed"
)

//go:embed templates/tabs.html
var tabsTemplateContent string

// GetTabsTemplate returns the content of the tabs template
func GetTabsTemplate() string {
	return tabsTemplateContent
}

// TabContentProvider interface supplies content for a specific tab
type TabContentProvider interface {
	GetContent(ctx context.Context, tabID string) (template.HTML, error)
}

// FuncTabContentProvider wraps a function as a TabContentProvider
type FuncTabContentProvider func(ctx context.Context, tabID string) (template.HTML, error)

func (f FuncTabContentProvider) GetContent(ctx context.Context, tabID string) (template.HTML, error) {
	return f(ctx, tabID)
}

// Tab defines a single tab's properties
type Tab struct {
	ID    string // Unique identifier for the tab
	Label string // Display text for the tab
}

// TabsOptions contains settings for creating a new tabs component
type TabsOptions struct {
	ID             string             // Unique ID for the tabs component (used for htmx targeting)
	BasePath       string             // The base URL path for all HTMX operations
	Tabs           []Tab              // Tab definitions
	TabButtonAttrs template.HTMLAttr  // HTMX attributes for the tab buttons
	DefaultTab     string             // ID of the default active tab
	Templates      *template.Template // Optional custom templates
}

// TabsState holds the current tabs state
type TabsState struct {
	ID             string
	BasePath       string
	Tabs           []Tab
	TabButtonAttrs template.HTMLAttr
	ActiveTab      string
	Content        template.HTML
}

// Tabs represents a tabs component
type Tabs struct {
	options   TabsOptions
	provider  TabContentProvider
	templates *template.Template
}

// NewTabs creates a new tabs component
func NewTabs(opts TabsOptions, provider TabContentProvider) (*Tabs, error) {
	// Initialize templates
	tmpl := opts.Templates
	if tmpl == nil {
		var err error
		tmpl, err = template.New("tabs").Parse(tabsTemplateContent)
		if err != nil {
			return nil, fmt.Errorf("failed to parse tabs template: %w", err)
		}
	}

	return &Tabs{
		options:   opts,
		provider:  provider,
		templates: tmpl,
	}, nil
}

// CreateHandler returns an http.HandlerFunc that renders the tabs component
func (t *Tabs) CreateHandler(fullPageRenderer func(tabsHTML template.HTML, r *http.Request) ([]byte, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Check if this is an HTMX request
		if r.Header.Get("HX-Request") == "true" {
			t.ServeHTTP(w, r)
			return
		}

		// Render the full page
		tabsHTML, err := t.Render(r.Context(), t.options.DefaultTab)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		if fullPageRenderer != nil {
			fullPage, err := fullPageRenderer(tabsHTML, r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Write(fullPage)
			return
		}

		// If no full page renderer provided, just write the tabs HTML
		w.Write([]byte(tabsHTML))
	}
}

// ServeHTTP handles HTMX requests for tab content
func (t *Tabs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	tabID := r.URL.Query().Get("tab")
	if tabID == "" {
		tabID = t.options.DefaultTab
	}

	content, err := t.provider.GetContent(r.Context(), tabID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	state := &TabsState{
		ID:             t.options.ID,
		BasePath:       t.options.BasePath,
		Tabs:           t.options.Tabs,
		TabButtonAttrs: t.options.TabButtonAttrs,
		ActiveTab:      tabID,
		Content:        content,
	}

	err = t.templates.ExecuteTemplate(w, "tabs", state)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
}

// Render returns the HTML for the tabs component
func (t *Tabs) Render(ctx context.Context, activeTab string) (template.HTML, error) {
	if activeTab == "" {
		activeTab = t.options.DefaultTab
	}

	content, err := t.provider.GetContent(ctx, activeTab)
	if err != nil {
		return "", fmt.Errorf("failed to get tab content: %w", err)
	}

	state := &TabsState{
		ID:             t.options.ID,
		BasePath:       t.options.BasePath,
		Tabs:           t.options.Tabs,
		TabButtonAttrs: t.options.TabButtonAttrs,
		ActiveTab:      activeTab,
		Content:        content,
	}

	var buf strings.Builder
	err = t.templates.ExecuteTemplate(&buf, "tabs", state)
	if err != nil {
		return "", fmt.Errorf("failed to render tabs: %w", err)
	}

	return template.HTML(buf.String()), nil
}

// RenderNav returns the HTML for just the tab navigation (tab buttons)
func (t *Tabs) RenderNav(ctx context.Context) (template.HTML, error) {
	activeTab := t.options.DefaultTab
	state := &TabsState{
		ID:             t.options.ID,
		BasePath:       t.options.BasePath,
		Tabs:           t.options.Tabs,
		TabButtonAttrs: t.options.TabButtonAttrs,
		ActiveTab:      activeTab,
	}

	var buf strings.Builder
	err := t.templates.ExecuteTemplate(&buf, "tabs_nav", state)
	if err != nil {
		return "", fmt.Errorf("failed to render tabs navigation: %w", err)
	}

	return template.HTML(buf.String()), nil
}
