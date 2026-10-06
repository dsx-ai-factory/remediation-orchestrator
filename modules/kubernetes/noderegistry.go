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

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

const kubernetesSystemName = "kubernetes"

// CollectNodeInventory lists nodes from configured kubeconfig contexts and maps them to noderegistry nodes.
func (m *Module) CollectNodeInventory(ctx workflow.Context) ([]*noderegistry.DatacenterNode, error) {
	clustersResult, err := m.getClustersFromConfigFn(ctx, getClustersFromConfigArgs{}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("couldn't get clusters from config: %w", err)
	}
	clusters, err := m.filteredClusters(ctx, clustersResult.Clusters)
	if err != nil {
		return nil, err
	}

	nodes := make([]*noderegistry.DatacenterNode, 0)
	for _, cluster := range clusters {
		result, listErr := m.listNodesFn(ctx, listNodesArgs{ClusterName: cluster}).Get(ctx)
		if listErr != nil {
			return nil, fmt.Errorf("couldn't list nodes for cluster %s: %w", cluster, listErr)
		}
		for _, node := range result.Nodes {
			if node.UID == "" {
				workflow.GetLogger(ctx).Warn("skipping kubernetes node with empty UID", "name", node.Name, "cluster", node.Cluster)
				continue
			}
			dcNode := kubernetesNodeToDatacenterNode(node)
			nodes = append(nodes, dcNode)
		}
	}

	return nodes, nil
}

func kubernetesNodeToDatacenterNode(node *Node) *noderegistry.DatacenterNode {
	tags := make([]string, 0, 2)
	if node.Unschedulable {
		tags = append(tags, "cordoned")
	}
	if node.DomainLabel != "" {
		tags = append(tags, node.DomainLabel)
	}

	dcNode := &noderegistry.DatacenterNode{
		DatacenterNodeID: node.UID,
		ClusterID:        node.Cluster,
		Hostname:         node.Name,
		Tags:             tags,
		Identifiers: map[string]*noderegistry.SystemNodeIdentifier{
			kubernetesSystemName: {
				DatacenterNodeID: node.UID,
				SystemName:       kubernetesSystemName,
				SystemNodeID:     node.Name,
			},
		},
	}
	if node.InternalIP.IsValid() {
		dcNode.IP = node.InternalIP
	}
	return dcNode
}
