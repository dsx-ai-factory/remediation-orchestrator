// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurmutil

import (
	"fmt"
	"slices"
	"testing"
)

// TestConvertToNodeListSyntax tests the convertToNodeListSyntax function
// against the SLURM specification from https://slurm.schedmd.com/slurm.conf.html#SECTION_NODE-CONFIGURATION
func TestConvertToNodeListSyntax(t *testing.T) {
	tests := []struct {
		name     string
		nodeIDs  []string
		expected string
	}{
		// Basic cases
		{
			name:     "empty list",
			nodeIDs:  []string{},
			expected: "",
		},
		{
			name:     "single node",
			nodeIDs:  []string{"node001"},
			expected: "node001",
		},

		// Range cases (SLURM spec: "linux[0-64,128]")
		{
			name:     "consecutive nodes with zero padding",
			nodeIDs:  []string{"node001", "node002", "node003"},
			expected: "node[001-003]",
		},
		{
			name:     "consecutive nodes without padding",
			nodeIDs:  []string{"node1", "node2", "node3"},
			expected: "node[1-3]",
		},
		{
			name:     "large consecutive range",
			nodeIDs:  []string{"node001", "node002", "node003", "node004", "node005", "node006", "node007", "node008", "node009", "node010"},
			expected: "node[001-010]",
		},

		// Mixed ranges and singles (SLURM spec: "lx[15,18,32-33]")
		{
			name:     "non-consecutive nodes",
			nodeIDs:  []string{"node001", "node003", "node005"},
			expected: "node[001,003,005]",
		},
		{
			name:     "mixed ranges and singles",
			nodeIDs:  []string{"node001", "node002", "node003", "node005", "node010", "node011"},
			expected: "node[001-003,005,010-011]",
		},
		{
			name:     "gaps in middle of range",
			nodeIDs:  []string{"node001", "node002", "node003", "node005", "node006", "node007", "node009"},
			expected: "node[001-003,005-007,009]",
		},
		{
			name:     "mixed single and range at end",
			nodeIDs:  []string{"node001", "node002", "node003", "node010"},
			expected: "node[001-003,010]",
		},
		{
			name:     "mixed single and range at beginning",
			nodeIDs:  []string{"node001", "node010", "node011", "node012"},
			expected: "node[001,010-012]",
		},
		{
			name:     "alternating pattern",
			nodeIDs:  []string{"node001", "node003", "node005", "node007", "node009"},
			expected: "node[001,003,005,007,009]",
		},

		// Multiple groups (SLURM spec: comma separated groups)
		{
			name:     "different prefixes",
			nodeIDs:  []string{"compute001", "compute002", "gpu001", "gpu002"},
			expected: "compute[001-002],gpu[001-002]",
		},
		{
			name:     "many different prefixes",
			nodeIDs:  []string{"a1", "a2", "b1", "b2", "c1", "c2", "d1", "d2", "e1", "e2"},
			expected: "a[1-2],b[1-2],c[1-2],d[1-2],e[1-2]",
		},

		// Arbitrary names (SLURM spec: "arbitrary names can always be used in a comma-separated list")
		{
			name:     "nodes without numbers",
			nodeIDs:  []string{"master", "worker"},
			expected: "master,worker",
		},
		{
			name:     "mixed numbered and non-numbered",
			nodeIDs:  []string{"master", "node001", "node002", "worker"},
			expected: "master,node[001-002],worker",
		},
		{
			name:     "complex mixed scenario",
			nodeIDs:  []string{"master", "compute001", "compute002", "compute005", "gpu001", "gpu003", "gpu004", "gpu005", "worker", "storage"},
			expected: "compute[001-002,005],gpu[001,003-005],master,storage,worker",
		},
		{
			name:     "nodes ending with non-numeric",
			nodeIDs:  []string{"node001a", "node001b", "node002a", "node002b"},
			expected: "node001a,node001b,node002a,node002b",
		},

		// Numeric expressions at end (SLURM spec: "numeric expressions must be at the end")
		{
			name:     "nodes with hyphens and underscores",
			nodeIDs:  []string{"node-rack-001", "node-rack-002", "node_gpu_001", "node_gpu_002"},
			expected: "node-rack-[001-002],node_gpu_[001-002]",
		},
		{
			name:     "very long node names",
			nodeIDs:  []string{"very-long-hostname-with-many-parts-001", "very-long-hostname-with-many-parts-002"},
			expected: "very-long-hostname-with-many-parts-[001-002]",
		},
		{
			name:     "multiple numeric parts in hostname",
			nodeIDs:  []string{"rack1-node001", "rack1-node002", "rack2-node001", "rack2-node002"},
			expected: "rack1-node[001-002],rack2-node[001-002]",
		},

		// Leading zeros (SLURM spec: "leading zeros to indicate fixed number of digits")
		{
			name:     "zero-padded consistent",
			nodeIDs:  []string{"node001", "node002", "node010", "node011"},
			expected: "node[001-002,010-011]",
		},
		{
			name:     "four-digit zero-padded",
			nodeIDs:  []string{"linux0001", "linux0002", "linux0003"},
			expected: "linux[0001-0003]",
		},

		// Mixed padding (different digit lengths should be listed individually)
		{
			name:     "mixed padding formats",
			nodeIDs:  []string{"node1", "node01", "node001", "node0001"},
			expected: "node[1,01,001,0001]", // Different padding lengths, preserve input order
		},
		{
			name:     "single digit vs multiple digits",
			nodeIDs:  []string{"node1", "node2", "node10", "node11", "node100"},
			expected: "node[1,2,10,11,100]",
		},
		{
			name:     "large numbers with different lengths",
			nodeIDs:  []string{"node999998", "node999999", "node1000000"},
			expected: "node[999998,999999,1000000]",
		},

		// Edge cases and stress tests
		{
			name:     "duplicate node names",
			nodeIDs:  []string{"node001", "node001", "node002"},
			expected: "node[001-002]", // Should deduplicate
		},
		{
			name:     "unsorted input",
			nodeIDs:  []string{"node005", "node001", "node003", "node002", "node004"},
			expected: "node[001-005]",
		},
		{
			name:     "scattered nodes with many gaps",
			nodeIDs:  []string{"node001", "node005", "node010", "node015", "node020", "node025", "node030", "node035", "node040", "node045"},
			expected: "node[001,005,010,015,020,025,030,035,040,045]",
		},
		{
			name:     "extremely scattered large range",
			nodeIDs:  generateScatteredNodes("node", []int{1, 100, 200, 300, 400, 500, 600, 700, 800, 900, 1000}),
			expected: "node[001,100,200,300,400,500,600,700,800,900,1000]",
		},
		{
			name:     "small consecutive range",
			nodeIDs:  generateNodeRange("compute", 1, 10),
			expected: "compute[001-010]",
		},

		// SLURM spec conformance edge cases
		{
			name:     "single node in brackets unnecessary",
			nodeIDs:  []string{"alpha", "beta", "gamma"},
			expected: "alpha,beta,gamma", // SLURM spec example: "alpha,beta,gamma"
		},
		{
			name:     "mixed letters and numbers",
			nodeIDs:  []string{"lx15", "lx18", "lx32", "lx33"},
			expected: "lx[15,18,32-33]", // SLURM spec example: "lx[15,18,32-33]"
		},
		{
			name:     "zero start range",
			nodeIDs:  []string{"linux000", "linux001", "linux002"},
			expected: "linux[000-002]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := ConvertToNodeListSyntax(tt.nodeIDs)
			if result != tt.expected {
				t.Errorf("ConvertToNodeListSyntax(%v) = %v, want %v", tt.nodeIDs, result, tt.expected)
			}
		})
	}
}

func TestNodeListElements(t *testing.T) {
	for _, tc := range []struct {
		name      string
		hostnames []string
		want      []string
	}{
		{name: "empty list", hostnames: nil, want: nil},
		{name: "single node", hostnames: []string{"node001"}, want: []string{"node001"}},
		{name: "range keeps its inner commas", hostnames: []string{"node003", "login1", "node001"}, want: []string{"login1", "node[001,003]"}},
		{name: "one element per prefix", hostnames: []string{"rack2-n01", "rack1-n02", "rack1-n01"}, want: []string{"rack1-n[01-02]", "rack2-n01"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := NodeListElements(tc.hostnames); !slices.Equal(got, tc.want) {
				t.Errorf("NodeListElements(%q) = %q, want %q", tc.hostnames, got, tc.want)
			}
		})
	}
}

// BenchmarkConvertToNodeListSyntax benchmarks the function with various input sizes
func BenchmarkConvertToNodeListSyntax(b *testing.B) {
	testCases := []struct {
		name  string
		nodes []string
	}{
		{
			name:  "small_10_nodes",
			nodes: generateNodeRange("node", 1, 10),
		},
		{
			name:  "medium_100_nodes",
			nodes: generateNodeRange("node", 1, 100),
		},
		{
			name:  "large_1000_nodes",
			nodes: generateNodeRange("node", 1, 1000),
		},
		{
			name:  "scattered_100_nodes",
			nodes: generateScatteredNodes("node", generateRange(1, 1000, 10)), // every 10th node
		},
	}

	for _, tc := range testCases {
		b.Run(tc.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				ConvertToNodeListSyntax(tc.nodes)
			}
		})
	}
}

// Helper function to generate a range of nodes for testing
func generateNodeRange(prefix string, start, end int) []string {
	var nodes []string
	for i := start; i <= end; i++ {
		nodes = append(nodes, fmt.Sprintf("%s%03d", prefix, i))
	}
	return nodes
}

// Helper function to generate scattered nodes for testing
func generateScatteredNodes(prefix string, numbers []int) []string {
	var nodes []string
	for _, num := range numbers {
		nodes = append(nodes, fmt.Sprintf("%s%03d", prefix, num))
	}
	return nodes
}

// Helper function to generate a range of integers with step
func generateRange(start, end, step int) []int {
	var result []int
	for i := start; i <= end; i += step {
		result = append(result, i)
	}
	return result
}
