// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
