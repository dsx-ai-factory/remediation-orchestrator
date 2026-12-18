// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package noderegistry

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"

func (n *Module) RegisterUI() *tenant.ModuleUI {
	return &tenant.ModuleUI{
		ModuleName: "noderegistry",
		NavItems: []tenant.NavItem{{
			ID:    tenant.NavGroupSystem,
			Label: tenant.NavGroupSystemLabel,
			Icon:  "gear",
			Order: tenant.NavGroupSystemOrder,
			Children: []tenant.NavItem{
				{ID: "system-noderegistry", Label: "Node Registry", Icon: "data-management", Path: "/system/noderegistry", Order: 30},
			},
		}},
	}
}
