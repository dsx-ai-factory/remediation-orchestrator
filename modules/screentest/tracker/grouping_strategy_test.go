// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tracker

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

type blockSpec struct {
	hostnames []string
}

func makeTopology(blockSpecs []blockSpec) *topology.Topology {
	blocks := make([]*topology.Block, len(blockSpecs))
	for i, spec := range blockSpecs {
		blocks[i] = topology.NewBlock(i, fmt.Sprintf("block%03d", i+1), "", spec.hostnames)
	}
	return &topology.Topology{
		Blocks: blocks,
	}
}

func TestSlurmTopologyGroupingStrategy(t *testing.T) {
	type testCase struct {
		name                         string
		blocks                       []blockSpec
		nodes                        []string
		minGroupSize                 int
		expectedGroups               []*NodeGroup
		expectedPermanentFailReasons map[string]string
	}

	testCases := []testCase{
		{
			name: "single block",
			blocks: []blockSpec{
				{hostnames: []string{"gpu-node-001", "gpu-node-002", "gpu-node-003", "gpu-node-004", "gpu-node-005", "gpu-node-006", "gpu-node-007", "gpu-node-008", "gpu-node-009", "gpu-node-010", "gpu-node-011", "gpu-node-012", "gpu-node-013", "gpu-node-014", "gpu-node-015", "gpu-node-016"}},
			},
			nodes: []string{"gpu-node-001", "gpu-node-002", "gpu-node-010"},
			expectedGroups: []*NodeGroup{
				{
					Nodes: []string{"gpu-node-001", "gpu-node-002", "gpu-node-010"},
				},
			},
			expectedPermanentFailReasons: map[string]string{},
		},
		{
			name: "multiple blocks with different sizes",
			blocks: []blockSpec{
				{hostnames: []string{"gpu-node-001", "gpu-node-002"}},
				{hostnames: []string{"gpu-node-003", "gpu-node-004", "gpu-node-005"}},
			},
			nodes: []string{"gpu-node-001", "gpu-node-002", "gpu-node-003", "gpu-node-004", "gpu-node-005"},
			expectedGroups: []*NodeGroup{
				{Nodes: []string{"gpu-node-001", "gpu-node-002"}},
				{Nodes: []string{"gpu-node-003", "gpu-node-004", "gpu-node-005"}},
			},
			expectedPermanentFailReasons: map[string]string{},
		},
		{
			name: "minimum group size is respected",
			blocks: []blockSpec{
				{hostnames: []string{"gpu-node-001", "gpu-node-002"}},
				{hostnames: []string{"gpu-node-003", "gpu-node-004", "gpu-node-005"}},
			},
			nodes:        []string{"gpu-node-001", "gpu-node-002", "gpu-node-004"},
			minGroupSize: 2,
			expectedGroups: []*NodeGroup{
				{Nodes: []string{"gpu-node-001", "gpu-node-002"}},
			},
			expectedPermanentFailReasons: map[string]string{"gpu-node-004": "insufficient nodes to form group (have 1, need 2)"},
		},
		{
			name: "nodes that don't match any block are perma-failed",
			blocks: []blockSpec{
				{hostnames: []string{"gpu-node-001", "gpu-node-002"}},
			},
			nodes: []string{"gpu-node-001", "gpu-node-002", "gpu-node-003", "gpu-node-004"},
			expectedGroups: []*NodeGroup{
				{Nodes: []string{"gpu-node-001", "gpu-node-002"}},
			},
			expectedPermanentFailReasons: map[string]string{
				"gpu-node-003": "error finding block for node: hostname did not match any topology block",
				"gpu-node-004": "error finding block for node: hostname did not match any topology block",
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			topology := makeTopology(tc.blocks)
			strategy := &SlurmTopologyGroupingStrategy{Topology: topology}
			groups, permanentFailReasons := strategy.GroupNodes(tc.nodes, tc.minGroupSize)
			assert.Equal(t, len(tc.expectedGroups), len(groups))
			assert.Equal(t, tc.expectedGroups, groups)
			assert.Equal(t, tc.expectedPermanentFailReasons, permanentFailReasons)
		})
	}
}
