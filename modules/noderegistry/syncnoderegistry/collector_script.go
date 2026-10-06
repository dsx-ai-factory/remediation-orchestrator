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

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry/scriptnoderegistrypopulator"
)

type scriptCollector struct {
	script *scriptnoderegistrypopulator.Module
}

func newScriptCollector(script *scriptnoderegistrypopulator.Module) (NodeInventoryCollector, error) {
	if script == nil {
		return nil, fmt.Errorf("script noderegistry populator module is not loaded")
	}
	return &scriptCollector{script: script}, nil
}

func (c *scriptCollector) CollectNodes(ctx workflow.Context) ([]*noderegistry.DatacenterNode, error) {
	nodes, err := c.script.GetAllNodes(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to collect nodes from script populator: %w", err)
	}
	return nodes, nil
}
