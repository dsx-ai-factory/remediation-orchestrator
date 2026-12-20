// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"

func (m *Module) RegisterUI() *tenant.ModuleUI {
	return &tenant.ModuleUI{
		ModuleName: ModuleName,
		NavItems: []tenant.NavItem{{
			ID:    "kubernetes",
			Label: "Kubernetes",
			Icon:  "connected-blocks",
			Order: 60,
			Children: []tenant.NavItem{
				{ID: "kubernetes-nodes", Label: "Nodes", Icon: "server", Path: "/kubernetes/nodes", Order: 10},
				{ID: "kubernetes-domains", Label: "Domains", Icon: "layers", Path: "/kubernetes/domains", Order: 20},
			},
		}},
	}
}
