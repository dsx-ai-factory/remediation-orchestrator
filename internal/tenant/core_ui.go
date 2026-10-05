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

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/version"
)

const coreModuleName = "__core__"

func CoreUI() *ModuleUI {
	return &ModuleUI{
		ModuleName: coreModuleName,
		NavItems: []NavItem{
			{ID: "scripts", Label: "Scripts", Path: "/script", Order: 800},
			{ID: "module-docs", Label: "Module Docs", Path: "/docs", Order: 810},
			{
				ID:    "debug",
				Label: "Debug",
				Order: 900,
				Children: []NavItem{
					{ID: "debug-repl", Label: "REPL Console", Path: "/debug/repl", Order: 10},
					{ID: "debug-workflow-runs", Label: "Workflow Runs", Path: "/indexer/workflow_runs", Order: 20},
					{ID: "debug-workflows", Label: "Workflow Management", Path: "/workflows", Order: 30},
					{ID: "debug-schedules", Label: "Schedules", Path: "/debug/schedules", Order: 60},
					{ID: "debug-api-docs", Label: "API Docs", Path: "/swagger/index.html", Order: 100},
					{ID: "debug-artifacts", Label: "Artifacts", Path: "/artifacts/", Order: 120},
					{ID: "debug-build-info", Order: 1000, Formatter: buildInfoNavItem},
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
