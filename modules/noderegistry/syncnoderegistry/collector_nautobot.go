// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package syncnoderegistry

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nautobot"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

type nautobotCollector struct {
	nautobot *nautobot.Module
}

func newNautobotCollector(nautobotModule *nautobot.Module) (NodeInventoryCollector, error) {
	if nautobotModule == nil {
		return nil, fmt.Errorf("nautobot module is not loaded")
	}
	if !nautobotModule.HasRegistry() {
		return nil, fmt.Errorf("nautobot module has no registry configuration; set [modules.nautobot.registry]")
	}
	return &nautobotCollector{nautobot: nautobotModule}, nil
}

func (c *nautobotCollector) CollectNodes(ctx workflow.Context) ([]*noderegistry.DatacenterNode, error) {
	nodes, err := c.nautobot.CollectNodeInventory(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to collect nodes from nautobot: %w", err)
	}
	return nodes, nil
}
