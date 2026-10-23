// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package insights

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"

func (mod *Module) RegisterUI() *tenant.ModuleUI {
	return &tenant.ModuleUI{
		ModuleName: "insights",
		NavItems: []tenant.NavItem{
			{
				ID:    tenant.NavGroupBreakFix,
				Label: tenant.NavGroupBreakFixLabel,
				Order: tenant.NavGroupBreakFixOrder,
				Children: []tenant.NavItem{
					{ID: "insights-host-determination", Label: "Host Determination", Path: "/insights/host-determination", Order: 20},
				},
			},
			{
				ID:    tenant.NavGroupDashboard,
				Label: tenant.NavGroupDashboardLabel,
				Order: tenant.NavGroupDashboardOrder,
				Children: []tenant.NavItem{
					{ID: "insights-operator-dashboard", Label: "Operator Dashboard", Path: "/dashboards/operator", Order: 10},
				},
			},
		},
	}
}
