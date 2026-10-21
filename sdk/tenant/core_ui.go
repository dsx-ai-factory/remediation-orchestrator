// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tenant

import (
	"fmt"
	"html/template"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/version"
)

const coreModuleName = "__core__"

const (
	NavGroupBreakFix      = "history"
	NavGroupBreakFixLabel = "Break/Fix"
	NavGroupBreakFixOrder = 20

	NavGroupDashboard      = "dashboards"
	NavGroupDashboardLabel = "Dashboards"
	NavGroupDashboardOrder = 30

	NavGroupAutomation      = "automation"
	NavGroupAutomationLabel = "Automation"
	NavGroupAutomationOrder = 800

	NavGroupSystem      = "system"
	NavGroupSystemLabel = "System"
	NavGroupSystemOrder = 900
)

func CoreUI() *ModuleUI {
	return &ModuleUI{
		ModuleName: coreModuleName,
		NavItems: []NavItem{
			{
				ID:    NavGroupBreakFix,
				Label: NavGroupBreakFixLabel,
				Order: NavGroupBreakFixOrder,
				Children: []NavItem{
					{ID: "workflowserver-maintenance", Label: "Maintenance", Path: "/workflows/maintenance", Order: 50},
				},
			},
			{
				ID:    NavGroupAutomation,
				Label: NavGroupAutomationLabel,
				Order: NavGroupAutomationOrder,
				Children: []NavItem{
					{ID: "automation-scripts", Label: "Scripts", Path: "/script", Order: 10},
					{ID: "automation-workflows", Label: "Workflow Management", Path: "/workflows", Order: 20},
					{ID: "automation-workflow-runs", Label: "Workflow Runs", Path: "/indexer/workflow_runs", Order: 30},
					{ID: "automation-schedules", Label: "Schedules", Path: "/workflows/schedules", Order: 40},
					{ID: "automation-repl", Label: "REPL Console", Path: "/debug/repl", Order: 50},
				},
			},
			{
				ID:    "docs",
				Label: "Docs",
				Order: 810,
				Children: []NavItem{
					{ID: "docs-modules", Label: "Module Docs", Path: "/docs", Order: 10},
					{ID: "docs-api", Label: "API Docs", Path: "/swagger/index.html", Order: 20},
				},
			},
			{
				ID:    NavGroupSystem,
				Label: NavGroupSystemLabel,
				Order: NavGroupSystemOrder,
				Children: []NavItem{
					{ID: "system-build-info", Order: 1000, Formatter: buildInfoNavItem},
				},
			},
		},
	}
}

func buildInfoNavItem(NavItem) template.HTML {
	committed := renderTimeHTML(parseVersionTimestamp(version.CommitTimestamp))
	built := renderTimeHTML(parseVersionTimestamp(version.Date))
	return template.HTML(fmt.Sprintf(`<nve-divider></nve-divider>
<nve-menu-item readonly>
    <div class="flex flex-col pointer-events-none">
        <div nve-text="muted uppercase bold" class="tracking-wide select-none">Build Info</div>
        <div class="mt-density-sm space-y-density-sm">
            <div nve-text="muted" class="flex items-center justify-between whitespace-nowrap">
                <span class="select-none">Version:</span>
                <a href="https://%s/-/tree/%s" nve-text="link" target="_blank" rel="noopener noreferrer" class="ml-2 pointer-events-auto">%s</a>
            </div>
            <div nve-text="muted" class="flex justify-between select-none whitespace-nowrap">
                <span>Committed:</span>
                <span class="ml-2">%s</span>
            </div>
            <div nve-text="muted" class="flex justify-between select-none whitespace-nowrap">
                <span>Built:</span>
                <span class="ml-2">%s</span>
            </div>
        </div>
    </div>
</nve-menu-item>`,
		template.HTMLEscapeString(version.Module),
		template.HTMLEscapeString(version.Revision),
		template.HTMLEscapeString(version.Version),
		committed,
		built,
	))
}

func renderTimeHTML(t time.Time) template.HTML {
	return template.HTML(fmt.Sprintf(`<time-renderer timestamp="%s"></time-renderer>`, t.Format(time.RFC3339Nano)))
}

func parseVersionTimestamp(timestamp string) time.Time {
	if t, err := time.Parse(time.RFC3339, timestamp); err == nil {
		return t
	}
	return time.Time{}
}
