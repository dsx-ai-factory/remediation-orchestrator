// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"fmt"
	"html/template"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

const clusterTopologyNavID string = "cluster-topology"

const domainsSummaryNavID string = "domains-summary"

const domainsBurnupNavID string = "domains-burnup"

const prismRunsNavID string = "prism-runs"

const sniffCoverageNavID string = "sniff-coverage"

// filterNavItems removes nav items that should not be shown based on tenant configuration
func filterNavItems(tenantCtx *tenant.TenantContext, items []tenant.NavItem) []tenant.NavItem {
	if tenantCtx == nil {
		return items
	}

	shouldRender := func(item tenant.NavItem) bool {
		// These pages depend on the topology/rack-naming configuration.
		if !tenantCtx.TopologyAvailable &&
			(item.ID == clusterTopologyNavID || item.ID == domainsSummaryNavID || item.ID == domainsBurnupNavID) {
			return false
		}
		// future item suppression conditions could go here.
		return true
	}

	result := make([]tenant.NavItem, 0, len(items))
	for _, ni := range items {
		if !shouldRender(ni) {
			continue
		}
		if len(ni.Children) > 0 {
			ni.Children = filterNavItems(tenantCtx, ni.Children)
		}
		result = append(result, ni)
	}
	return result
}

func (m *Module) RegisterUI() *tenant.ModuleUI {
	return &tenant.ModuleUI{
		ModuleName: "screentest",
		NavItems: []tenant.NavItem{
			{
				Order: 850,
				ID:    "screentest",
				Label: "Screen Tests",
				Icon:  "checklist",
				Children: []tenant.NavItem{
					{Order: 0, ID: "cluster-status", Label: "Cluster Status", Icon: "pulse", Path: "/screen-test/cluster-status"},
					{Order: 1, ID: clusterTopologyNavID, Label: "Status By Topology", Icon: "connected-blocks", Path: "/screen-test/cluster-topology"},
					{Order: 2, ID: domainsSummaryNavID, Label: "Domains Summary", Icon: "layers", Path: "/screen-test/domains-summary?filter_in_cluster=yes"},
					{Order: 3, ID: domainsBurnupNavID, Label: "Domains Burnup", Icon: "trend-up", Path: "/screen-test/domains-burnup"},
					{Order: 4, ID: "search-runs", Label: "Search Runs", Icon: "search", Path: "/screen-test"},
					{Order: 5, ID: "test-results", Label: "Test Results", Icon: "checkmark-circle", Path: "/screen-test/test-results"},
					{Order: 6, ID: "metric-explorer", Label: "Metric Explorer", Icon: "chart-bar", Path: "/screen-test/metrics/explore"},
					{Order: 7, ID: "config-compare", Label: "Config Comparison", Icon: "compare", Path: "/screen-test/metrics/compare"},
					{Order: 8, ID: "touchless-pipeline", Label: "Touchless Pipeline", Icon: "branch", Path: "/screen-test/pipeline/touchless"},
					{Order: 9, ID: "touchless-log", Label: "Touchless Log", Icon: "list-unordered", Path: touchlessLogBasePath},
					{Order: 10, ID: prismRunsNavID, Label: "PRISM Run Analysis", Icon: "inspect", Path: prismRunsBasePath},
					{Order: 11, ID: sniffCoverageNavID, Label: "Sniff Coverage", Icon: "cross-hairs", Path: sniffCoverageBasePath},
					{Order: 12, ID: "launch-new", Label: "Launch New", Icon: "add", Path: "/screen-test/new", Formatter: func(ni tenant.NavItem) template.HTML {
						return template.HTML(fmt.Sprintf(`<nve-button interaction="emphasis" size="sm"><a href="%s"><nve-icon name="%s" size="sm"></nve-icon>%s</a></nve-button>`, template.HTMLEscapeString(ni.Path), template.HTMLEscapeString(ni.Icon), template.HTMLEscapeString(ni.Label)))
					}},
				},
			},
		},
		NavFilter: filterNavItems,
	}
}
