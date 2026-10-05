// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package noderegistry

import (
	"fmt"

	"go.temporal.io/sdk/workflow"
)

// MockNodeRegistry implements NodeRegistry for testing
type MockNodeRegistry struct {
	Nodes                    []*DatacenterNode
	GetNodeErr               error
	ListNodesErr             error
	GetNodeBySystemNodeIDErr error
	GetNodeByHostnameErr     error
	ListNodesWithFiltersErr  error
}

func (m *MockNodeRegistry) GetNode(ctx workflow.Context, datacenterNodeID string) (*DatacenterNode, error) {
	if m.GetNodeErr != nil {
		return nil, m.GetNodeErr
	}
	for _, node := range m.Nodes {
		if node.DatacenterNodeID == datacenterNodeID {
			return node, nil
		}
	}
	return nil, fmt.Errorf("node not found in noderegistry for datacenter node ID %s", datacenterNodeID)
}

func (m *MockNodeRegistry) ListNodes(ctx workflow.Context, page int, pageSize int) ([]*DatacenterNode, error) {
	if m.ListNodesErr != nil {
		return nil, m.ListNodesErr
	}
	return m.Nodes, nil
}

func (m *MockNodeRegistry) GetNodeBySystemNodeID(ctx workflow.Context, clusterID, systemName, systemNodeID string) (*DatacenterNode, error) {
	if m.GetNodeBySystemNodeIDErr != nil {
		return nil, m.GetNodeBySystemNodeIDErr
	}
	for _, node := range m.Nodes {
		if node.ClusterID != clusterID {
			continue
		}

		identifier, ok := node.Identifiers[systemName]
		if ok {
			if identifier.SystemNodeID == systemNodeID {
				return node, nil
			}
		}
	}
	return nil, fmt.Errorf("node not found in noderegistry for system node ID %s in system %s", systemNodeID, systemName)
}

func (m *MockNodeRegistry) GetNodeByHostname(ctx workflow.Context, clusterID string, hostname string) (*DatacenterNode, error) {
	if m.GetNodeByHostnameErr != nil {
		return nil, m.GetNodeByHostnameErr
	}
	for _, node := range m.Nodes {
		if node.ClusterID == clusterID && node.Hostname == hostname {
			return node, nil
		}
	}
	return nil, fmt.Errorf("node not found in noderegistry for hostname %s with cluster ID %s", hostname, clusterID)
}

func (m *MockNodeRegistry) ListNodesWithFilters(ctx workflow.Context, args ListNodesWithFiltersArgs) (*ListNodesWithFiltersResult, error) {
	if m.ListNodesWithFiltersErr != nil {
		return nil, m.ListNodesWithFiltersErr
	}

	var filteredNodes []*DatacenterNode
	for _, node := range m.Nodes {
		// Check tags filter (ALL tags must be present)
		if len(args.Tags) > 0 {
			hasAllTags := true
			for _, requiredTag := range args.Tags {
				found := false
				for _, nodeTag := range node.Tags {
					if nodeTag == requiredTag {
						found = true
						break
					}
				}
				if !found {
					hasAllTags = false
					break
				}
			}
			if !hasAllTags {
				continue
			}
		}

		// Check sync status filter
		if args.SyncStatus != "" && node.Sync.Status != args.SyncStatus {
			continue
		}

		// Check cluster ID filter
		if len(args.ClusterIDs) > 0 {
			found := false
			for _, clusterID := range args.ClusterIDs {
				if node.ClusterID == clusterID {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}

		// Check exact hostnames filter
		if len(args.ExactHostnamesFilter) > 0 {
			found := false
			for _, hostname := range args.ExactHostnamesFilter {
				if node.Hostname == hostname {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}

		filteredNodes = append(filteredNodes, node)
	}

	// Apply pagination
	totalCount := len(filteredNodes)

	// Default to page 1 if not specified
	page := args.Page
	if page <= 0 {
		page = 1
	}

	// Handle pagination (1-based)
	offset := (page - 1) * args.PageSize
	if offset >= len(filteredNodes) {
		// Page beyond available data
		filteredNodes = []*DatacenterNode{}
	} else {
		end := offset + args.PageSize
		if end > len(filteredNodes) {
			end = len(filteredNodes)
		}
		filteredNodes = filteredNodes[offset:end]
	}

	return &ListNodesWithFiltersResult{
		Nodes: filteredNodes,
		Total: totalCount,
	}, nil
}
