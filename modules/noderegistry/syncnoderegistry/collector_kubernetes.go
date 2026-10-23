// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package syncnoderegistry

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kubernetes"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

type kubernetesCollector struct {
	kubernetes *kubernetes.Module
}

func newKubernetesCollector(kubernetesModule *kubernetes.Module) (NodeInventoryCollector, error) {
	if kubernetesModule == nil {
		return nil, fmt.Errorf("kubernetes module is not loaded")
	}
	return &kubernetesCollector{kubernetes: kubernetesModule}, nil
}

func (c *kubernetesCollector) CollectNodes(ctx workflow.Context) ([]*noderegistry.DatacenterNode, error) {
	nodes, err := c.kubernetes.CollectNodeInventory(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to collect nodes from kubernetes: %w", err)
	}
	return nodes, nil
}
