// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package syncnoderegistry

import (
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

// NodeInventoryCollector returns the authoritative node list for one sync run.
type NodeInventoryCollector interface {
	CollectNodes(ctx workflow.Context) ([]*noderegistry.DatacenterNode, error)
}
