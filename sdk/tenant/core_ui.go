// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tenant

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
				Icon:  "wrench",
				Order: NavGroupBreakFixOrder,
				Children: []NavItem{
					{ID: "workflowserver-maintenance", Label: "Maintenance", Icon: "wrench", Path: "/workflows/maintenance", Order: 50},
				},
			},
			{
				ID:    NavGroupAutomation,
				Label: NavGroupAutomationLabel,
				Icon:  "lightning-bolt",
				Order: NavGroupAutomationOrder,
				Children: []NavItem{
					{ID: "automation-scripts", Label: "Scripts", Icon: "code", Path: "/script", Order: 10},
					{ID: "automation-workflows", Label: "Workflow Management", Icon: "list-ordered", Path: "/workflows", Order: 20},
					{ID: "automation-workflow-runs", Label: "Workflow Runs", Icon: "play", Path: "/indexer/workflow_runs", Order: 30},
					{ID: "automation-schedules", Label: "Schedules", Icon: "calendar", Path: "/workflows/schedules", Order: 40},
					{ID: "automation-repl", Label: "REPL Console", Icon: "terminal", Path: "/debug/repl", Order: 50},
				},
			},
			{
				ID:    "docs",
				Label: "Docs",
				Icon:  "book",
				Order: 810,
				Children: []NavItem{
					{ID: "docs-modules", Label: "Module Docs", Icon: "book", Path: "/docs", Order: 10},
					{ID: "docs-api", Label: "API Docs", Icon: "code", Path: "/swagger/index.html", Order: 20},
				},
			},
			{
				ID:    NavGroupSystem,
				Label: NavGroupSystemLabel,
				Icon:  "gear",
				Order: NavGroupSystemOrder,
			},
		},
	}
}
