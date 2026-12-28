// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package featureflags

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"

func (fm *Module) RegisterUI() *tenant.ModuleUI {
	return &tenant.ModuleUI{
		ModuleName: "featureflags",
		NavItems: []tenant.NavItem{{
			ID:    tenant.NavGroupSystem,
			Label: tenant.NavGroupSystemLabel,
			Icon:  "gear",
			Order: tenant.NavGroupSystemOrder,
			Children: []tenant.NavItem{
				{ID: "system-feature-flags", Label: "Feature Flags", Icon: "flag", Path: "/system/feature-flags", Order: 80},
			},
		}},
	}
}
