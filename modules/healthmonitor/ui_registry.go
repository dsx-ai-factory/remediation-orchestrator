// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package healthmonitor

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"

func (m *Module) RegisterUI() *tenant.ModuleUI {
	return &tenant.ModuleUI{
		ModuleName: "healthmonitor",
		NavItems: []tenant.NavItem{{
			ID:    tenant.NavGroupDashboard,
			Label: tenant.NavGroupDashboardLabel,
			Order: tenant.NavGroupDashboardOrder,
			Children: []tenant.NavItem{
				{ID: "dependency-health", Label: "Dependency Health", Path: "/dashboards/dependency", Order: 30},
			},
		}},
	}
}
