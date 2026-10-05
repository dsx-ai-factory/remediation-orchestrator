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
	"context"
	"fmt"
)

// NodeInstance identifies a Kubernetes node object by its stable instance UID.
// Node name is the K8s API handle used for scheduling and mutations.
type NodeInstance struct {
	UID  string `json:"uid"`
	Name string `json:"name"`
}

func truncateNodeUID(uid string) string {
	if len(uid) > 8 {
		return uid[:8]
	}
	return uid
}

func nodeInstancesFromNodes(nodes []*Node) []NodeInstance {
	instances := make([]NodeInstance, 0, len(nodes))
	for _, node := range nodes {
		if node == nil || node.UID == "" {
			continue
		}
		instances = append(instances, NodeInstance{UID: node.UID, Name: node.Name})
	}
	return instances
}

func nodeUIDsFromInstances(instances []NodeInstance) []string {
	uids := make([]string, 0, len(instances))
	for _, instance := range instances {
		uids = append(uids, instance.UID)
	}
	return uids
}

func (a *Activities) nodeInstanceFromName(ctx context.Context, clusterName, nodeName string) (*NodeInstance, error) {
	result, err := a.getNode(ctx, getNodeArgs{
		ClusterName: clusterName,
		NodeName:    nodeName,
	})
	if err != nil {
		return nil, fmt.Errorf("couldn't resolve node %s: %w", nodeName, err)
	}
	if result.Node.UID == "" {
		return nil, fmt.Errorf("node %s has empty UID", nodeName)
	}
	return &NodeInstance{UID: result.Node.UID, Name: result.Node.Name}, nil
}
