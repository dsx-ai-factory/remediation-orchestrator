// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package kubernetes

import "github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"

func (m *Module) RegisterUI() *tenant.ModuleUI {
	return &tenant.ModuleUI{
		ModuleName: ModuleName,
		NavItems: []tenant.NavItem{{
			ID:    "kubernetes",
			Label: "Kubernetes",
			Order: 60,
			Children: []tenant.NavItem{
				{ID: "kubernetes-nodes", Label: "Nodes", Path: "/kubernetes/nodes", Order: 10},
				{ID: "kubernetes-domains", Label: "Domains", Path: "/kubernetes/domains", Order: 20},
			},
		}},
	}
}
