// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

const domainsSummaryPath = "/screen-test/domains-summary?filter_in_cluster=yes"

const screenTestResultsPageID = "screen-test-results-page"

type topologyDetailBreadcrumb struct {
	Label string
	// Path is empty on the trailing crumb, which names the current page.
	Path string
}

// topologyDetailPageView is the shared shell for Domain and Rack detail pages.
// Optional panels are nil when a scope does not provide their data, keeping
// page composition independent of the topology scope type.
type topologyDetailPageView struct {
	Title              string
	ScopeLabel         string
	Breadcrumbs        []topologyDetailBreadcrumb
	Description        string
	ResultsView        screenTestResultsViewSelector
	Infrastructure     *domainInfrastructureSummary
	ThresholdOverrides *domainThresholdOverridesPanelView
	Notifications      *topologyNotificationsPanelView
	Table              template.HTML
	HistoryTableID     string
	ShowPreResetRuns   bool
}

func (p topologyDetailPageView) PageTitle() string {
	return p.Title
}

func renderTopologyDetailPage(ctx context.Context, page topologyDetailPageView) ([]byte, error) {
	return htmlutil.RenderTemplateBytes(ctx, templateFS, "templates/screen_test_topology_detail*.html", page)
}

func (m *Module) serveScreenTestResultsPage(
	w http.ResponseWriter,
	r *http.Request,
	table *htmlutil.Table,
	pageRenderer func(template.HTML, *http.Request) ([]byte, error),
) {
	if r.Header.Get("HX-Request") != "true" || r.Header.Get("HX-Target") != screenTestResultsPageID {
		table.CreateHandler(pageRenderer)(w, r)
		return
	}

	tableHTML, err := table.RenderWithRequest(r)
	if err != nil {
		m.logger.ErrorContext(r.Context(), "failed to render topology detail table", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to render topology table")
		return
	}
	page, err := pageRenderer(tableHTML, r)
	if err != nil {
		m.logger.ErrorContext(r.Context(), "failed to render topology detail page", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to render topology page")
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if _, err := w.Write(page); err != nil {
		m.logger.Error("failed to write ScreenTest results page", "error", err)
	}
}

func (m *Module) resolveTopologyScope(ctx context.Context, options history.HistoryQueryOptions, scopes ...topologyScopeRef) (*topology.Scope, error) {
	hierarchy, err := m.topologyProvider.GetTopologyHierarchyCtx(ctx)
	if err != nil {
		return nil, fmt.Errorf("get topology hierarchy: %w", err)
	}
	if hierarchy == nil || hierarchy.Root() == nil {
		return nil, fmt.Errorf("no topology hierarchy available")
	}

	current := hierarchy.Root()
	for i, scope := range scopes {
		next := current.Child(scope.Type, scope.Name)
		if next == nil && i == 0 && scope.Type == topology.ScopeTypeDomain {
			next, err = m.departedDomainScope(ctx, options, hierarchy, scope.Name)
			if err != nil {
				return nil, err
			}
		}
		if next == nil {
			return nil, nil
		}
		current = next
	}
	return current, nil
}

// departedDomainScope rebuilds a domain that has left the topology from the
// hosts with screen test history that the provider still places in it, racks
// included. Hosts in the current topology are skipped: the hierarchy already
// places them, so resolving them again would only cost a lookup per live
// host. Returns nil when no tested host resolves to the domain, or when the
// provider cannot place hosts at all.
//
// Every request for a domain the hierarchy lacks pays for this, mistyped
// URLs and table refreshes included. That is accepted because it is the same
// work the Domains Summary does per load.
//
// This only helps providers whose placement is independent of the current
// topology, such as slurm's rack naming pattern. Nautobot places hosts from
// the same snapshot the hierarchy comes from, so every lookup here misses by
// construction. That is expected, and the Domains Summary lists no departed
// domains there either.
func (m *Module) departedDomainScope(ctx context.Context, options history.HistoryQueryOptions, hierarchy *topology.Hierarchy, domain string) (*topology.Scope, error) {
	hostnameActivities, err := history.GetHostnameLastActivities(ctx, m.pool, options)
	if err != nil {
		return nil, fmt.Errorf("get screen test hostname activity: %w", err)
	}
	inTopology := make(map[string]bool)
	for _, hostname := range hierarchy.Root().DescendantNodeNames() {
		inTopology[hostname] = true
	}
	locations := make([]topology.NodeLocation, 0)
	for _, activity := range hostnameActivities {
		hostname := activity.Hostname
		if inTopology[hostname] {
			continue
		}
		location, locationErr := m.topologyProvider.GetNodeLocation(ctx, hostname)
		if locationErr != nil {
			if errors.Is(locationErr, topology.ErrRackNamingNotConfigured) {
				return nil, nil
			}
			// Expected for hosts outside the provider's scheme (mgmt, login).
			if errors.Is(locationErr, topology.ErrNoDomainForHostname) {
				continue
			}
			return nil, fmt.Errorf("resolve location for %s: %w", hostname, locationErr)
		}
		if location.DomainName != domain {
			continue
		}
		locations = append(locations, location)
	}
	if len(locations) == 0 {
		return nil, nil
	}
	departed, err := topology.NewHierarchy(locations)
	if err != nil {
		return nil, fmt.Errorf("build hierarchy for departed domain %q: %w", domain, err)
	}
	return departed.Root().Child(topology.ScopeTypeDomain, domain), nil
}

type topologyScopeRef struct {
	Type topology.ScopeType
	Name string
}

func topologyScopeHostnames(scope *topology.Scope) []string {
	hostnames := scope.DescendantNodeNames()
	return slices.DeleteFunc(hostnames, isSlurmTopologyPlaceholder)
}

func rackDetailPath(domain, rack string) string {
	return "/screen-test/domain/" + url.PathEscape(domain) + "/rack/" + url.PathEscape(rack)
}
