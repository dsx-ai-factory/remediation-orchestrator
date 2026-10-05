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
