// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
)

// mockSlurmProvider is a test implementation of SlurmProvider
type mockSlurmProvider struct {
	nodes        []*slurm.Node
	shouldError  bool
	errorMessage string
}

func (m *mockSlurmProvider) GetNodesCtx(ctx context.Context, paginationArgs slurm.PaginationArgs, nodeFilters slurm.NodeFilters) (*slurm.PaginatedNodes, error) {
	if m.shouldError {
		return nil, fmt.Errorf("%s", m.errorMessage)
	}

	filteredNodes := make([]*slurm.Node, 0)

	for _, node := range m.nodes {
		if nodeFilters.ExcludeStaleNodes && node.Stale {
			continue
		}

		if len(nodeFilters.ExactNodeIDsFilter) > 0 {
			hasNode := false
			for _, filterNode := range nodeFilters.ExactNodeIDsFilter {
				if node.NodeID == filterNode {
					hasNode = true
					break
				}
			}
			if !hasNode {
				continue
			}
		}

		if len(nodeFilters.ExactClusterIDsFilter) > 0 {
			hasCluster := false
			for _, filterCluster := range nodeFilters.ExactClusterIDsFilter {
				if node.ClusterID == filterCluster {
					hasCluster = true
					break
				}
			}
			if !hasCluster {
				continue
			}
		}

		if len(nodeFilters.ExactReservationsFilter) > 0 {
			hasReservation := false
			for _, filterRes := range nodeFilters.ExactReservationsFilter {
				for _, nodeRes := range node.ActiveReservations {
					if nodeRes == filterRes {
						hasReservation = true
						break
					}
				}
				if hasReservation {
					break
				}
			}
			if !hasReservation {
				continue
			}
		}

		if len(nodeFilters.ExactStatesFilter) > 0 {
			hasState := false
			for _, filterState := range nodeFilters.ExactStatesFilter {
				for _, nodeState := range node.ScontrolState {
					if nodeState == filterState {
						hasState = true
						break
					}
				}
				if hasState {
					break
				}
			}
			if !hasState {
				continue
			}
		}

		filteredNodes = append(filteredNodes, node)
	}

	start := (paginationArgs.Page - 1) * paginationArgs.PageSize
	end := start + paginationArgs.PageSize

	if start > len(filteredNodes) {
		start = len(filteredNodes)
	}
	if end > len(filteredNodes) {
		end = len(filteredNodes)
	}

	paginatedNodes := filteredNodes[start:end]

	return &slurm.PaginatedNodes{
		Nodes: paginatedNodes,
		Total: len(filteredNodes),
	}, nil
}

func (m *mockSlurmProvider) GetActiveReservationsCtx(ctx context.Context) ([]*slurm.Reservation, error) {
	if m.shouldError {
		return nil, fmt.Errorf("%s", m.errorMessage)
	}
	return []*slurm.Reservation{}, nil
}
