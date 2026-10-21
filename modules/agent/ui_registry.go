// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agent

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"

func (mod *Module) RegisterUI() *tenant.ModuleUI {
	return &tenant.ModuleUI{
		ModuleName: ModuleName,
		NavItems: []tenant.NavItem{
			{
				ID:    tenant.NavGroupDashboard,
				Label: tenant.NavGroupDashboardLabel,
				Order: tenant.NavGroupDashboardOrder,
				Children: []tenant.NavItem{
					{ID: "agent-dashboard", Label: "Agent Dashboard", Path: "/dashboards/agents", Order: 20},
				},
			},
			{
				ID:    tenant.NavGroupSystem,
				Label: tenant.NavGroupSystemLabel,
				Order: tenant.NavGroupSystemOrder,
				Children: []tenant.NavItem{
					{ID: "system-agents", Label: "Agents", Path: "/system/agents", Order: 20},
				},
			},
		},
	}
}
