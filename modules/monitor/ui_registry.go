// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package monitor

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"

func (m *Module) RegisterUI() *tenant.ModuleUI {
	return &tenant.ModuleUI{
		ModuleName: ModuleName,
		NavItems: []tenant.NavItem{{
			ID:    tenant.NavGroupBreakFix,
			Label: tenant.NavGroupBreakFixLabel,
			Icon:  "wrench",
			Order: tenant.NavGroupBreakFixOrder,
			Children: []tenant.NavItem{
				{ID: "monitor-overview", Label: "Nodes in Break/Fix", Icon: "server", Path: "/monitor", Order: 10},
			},
		}},
	}
}
