// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package signalstore

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"

func (m *Module) RegisterUI() *tenant.ModuleUI {
	return &tenant.ModuleUI{
		ModuleName: ModuleName,
		NavItems: []tenant.NavItem{{
			ID:    tenant.NavGroupSystem,
			Label: tenant.NavGroupSystemLabel,
			Icon:  "gear",
			Order: tenant.NavGroupSystemOrder,
			Children: []tenant.NavItem{
				{ID: "system-signalstore", Label: "Signal Store", Icon: "signal", Path: "/system/signals", Order: 110},
			},
		}},
	}
}
