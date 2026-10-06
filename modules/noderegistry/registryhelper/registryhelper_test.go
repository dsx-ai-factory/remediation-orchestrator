// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package registryhelper

import (
	"context"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

func TestNodeBuilder(t *testing.T) {
	node := NewNodeBuilder("test-node-1").
		WithClusterID("test-cluster").
		WithHostname("test-host-1").
		WithSystemIdentifier("slurm", "slurm-node-1").
		Build()

	if node.DatacenterNodeID != "test-node-1" {
		t.Errorf("expected DatacenterNodeID test-node-1, got %s", node.DatacenterNodeID)
	}
	if node.ClusterID != "test-cluster" {
		t.Errorf("expected ClusterID test-cluster, got %s", node.ClusterID)
	}
	if node.Hostname != "test-host-1" {
		t.Errorf("expected Hostname test-host-1, got %s", node.Hostname)
	}
	if len(node.Identifiers) != 1 {
		t.Errorf("expected 1 identifier, got %d", len(node.Identifiers))
	}
	if node.Identifiers["slurm"].SystemNodeID != "slurm-node-1" {
		t.Errorf("expected slurm SystemNodeID slurm-node-1, got %s", node.Identifiers["slurm"].SystemNodeID)
	}
}

func TestPopulator(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)

	populator := NewPopulator(noderegistry.NewNodeRegistryStore(pool, nil))

	nodes := []*noderegistry.DatacenterNode{
		NewNodeBuilder("test-node-1").
			WithClusterID("test-cluster").
			WithHostname("test-host-1").
			Build(),
		NewNodeBuilder("test-node-2").
			WithClusterID("test-cluster").
			WithHostname("test-host-2").
			WithSystemIdentifier("slurm", "slurm-node-2").
			Build(),
	}

	err := populator.PopulateNodes(ctx, nodes)
	if err != nil {
		t.Fatalf("PopulateNodes failed: %v", err)
	}
}
