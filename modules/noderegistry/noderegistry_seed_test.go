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
	"context"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
)

func TestSeedDB(t *testing.T) {
	ctx := context.Background()

	// Setup test database
	pool := dbtest.NewMaestroTestDB(t)

	t.Run("successful seed with default count", func(t *testing.T) {
		nodeCount, err := SeedDB(ctx, pool, 0, false) // 0 should use default of 10
		if err != nil {
			t.Fatalf("failed to seed test noderegistry data: %v", err)
		}

		if nodeCount != 10 {
			t.Errorf("Expected nodeCount = 10, got %d", nodeCount)
		}

		// Verify nodes were actually created in the database
		store := NewNodeRegistryStore(pool, nil)

		// Test that we can retrieve nodes by different methods
		nodes, err := store.listNodesWithPagination(ctx, listNodesWithPaginationArgs{
			Page:     1,
			PageSize: 20,
		})
		if err != nil {
			t.Fatalf("failed to list nodes after seed: %v", err)
		}

		if len(nodes.Nodes) != 10 {
			t.Errorf("Expected 10 nodes in database, got %d", len(nodes.Nodes))
		}

		// Verify nodes have expected properties
		for _, node := range nodes.Nodes {
			if node.DatacenterNodeID == "" {
				t.Error("Node missing DatacenterNodeID")
			}
			if node.ClusterID == "" {
				t.Error("Node missing ClusterID")
			}
			if node.Hostname == "" {
				t.Error("Node missing Hostname")
			}
			if node.IP.String() == "" {
				t.Error("Node missing IP")
			}
			syncStatus := SyncStatus(node.Sync.Status)
			if !syncStatus.IsValid() {
				t.Errorf("Invalid sync status: %s", syncStatus)
			}
		}
	})

	t.Run("successful seed with custom count", func(t *testing.T) {
		nodeCount, err := SeedDB(ctx, pool, 5, true) // Clear existing data
		if err != nil {
			t.Fatalf("failed to seed test noderegistry data: %v", err)
		}

		if nodeCount != 5 {
			t.Errorf("Expected nodeCount = 5, got %d", nodeCount)
		}

		// Verify correct number of nodes were created
		store := NewNodeRegistryStore(pool, nil)
		nodes, err := store.listNodesWithPagination(ctx, listNodesWithPaginationArgs{
			Page:     1,
			PageSize: 20,
		})
		if err != nil {
			t.Fatalf("failed to list nodes after seed: %v", err)
		}

		if len(nodes.Nodes) != 5 {
			t.Errorf("Expected 5 nodes in database, got %d", len(nodes.Nodes))
		}
	})

	t.Run("seed creates nodes across multiple clusters", func(t *testing.T) {
		_, err := SeedDB(ctx, pool, 6, true) // Clear existing data and create nodes in both clusters
		if err != nil {
			t.Fatalf("failed to seed test noderegistry data: %v", err)
		}

		// Verify nodes exist in multiple clusters
		store := NewNodeRegistryStore(pool, nil)
		nodes, err := store.listNodesWithPagination(ctx, listNodesWithPaginationArgs{
			Page:     1,
			PageSize: 20,
		})
		if err != nil {
			t.Fatalf("failed to list nodes after seed: %v", err)
		}

		clusterCounts := make(map[string]int)
		for _, node := range nodes.Nodes {
			clusterCounts[node.ClusterID]++
		}

		if len(clusterCounts) < 2 {
			t.Errorf("Expected nodes in at least 2 clusters, got clusters: %v", clusterCounts)
		}

		// Verify expected cluster names
		expectedClusters := map[string]bool{
			"local-test":  true,
			"dev-cluster": true,
		}
		for clusterID := range clusterCounts {
			if !expectedClusters[clusterID] {
				t.Errorf("Unexpected cluster ID: %s", clusterID)
			}
		}
	})

	t.Run("seed creates nodes with various tags", func(t *testing.T) {
		_, err := SeedDB(ctx, pool, 10, true) // Clear existing data
		if err != nil {
			t.Fatalf("failed to seed test noderegistry data: %v", err)
		}

		// Verify some nodes have tags
		store := NewNodeRegistryStore(pool, nil)
		nodes, err := store.listNodesWithPagination(ctx, listNodesWithPaginationArgs{
			Page:     1,
			PageSize: 20,
		})
		if err != nil {
			t.Fatalf("failed to list nodes after seed: %v", err)
		}

		hasTaggedNodes := false
		hasUntaggedNodes := false
		for _, node := range nodes.Nodes {
			if len(node.Tags) > 0 {
				hasTaggedNodes = true
			} else {
				hasUntaggedNodes = true
			}
		}

		if !hasTaggedNodes {
			t.Error("Expected some nodes to have tags")
		}
		if !hasUntaggedNodes {
			t.Error("Expected some nodes to have no tags")
		}
	})

	t.Run("negative node count uses default", func(t *testing.T) {
		nodeCount, err := SeedDB(ctx, pool, -5, true) // Negative should use default, clear existing
		if err != nil {
			t.Fatalf("failed to seed test noderegistry data: %v", err)
		}

		if nodeCount != 10 {
			t.Errorf("Expected nodeCount = 10 (default), got %d", nodeCount)
		}
	})

	t.Run("nil pool returns error", func(t *testing.T) {
		// Use a separate context to avoid issues with the main test context
		testCtx := context.Background()
		_, err := SeedDB(testCtx, nil, 5, false)
		if err == nil {
			t.Error("Expected error when using nil pool, got nil")
		}
	})

	t.Run("clearExisting flag clears previous data", func(t *testing.T) {
		// First seed with 5 nodes
		_, err := SeedDB(ctx, pool, 5, true)
		if err != nil {
			t.Fatalf("failed to seed initial data: %v", err)
		}

		// Verify 5 nodes exist
		store := NewNodeRegistryStore(pool, nil)
		result1, err := store.listNodesWithPagination(ctx, listNodesWithPaginationArgs{
			Page:     1,
			PageSize: 20,
		})
		if err != nil {
			t.Fatalf("failed to list nodes: %v", err)
		}
		if len(result1.Nodes) != 5 {
			t.Errorf("Expected 5 nodes after first seed, got %d", len(result1.Nodes))
		}

		// Seed again with 3 nodes and clearExisting=true
		_, err = SeedDB(ctx, pool, 3, true)
		if err != nil {
			t.Fatalf("failed to seed second time: %v", err)
		}

		// Verify only 3 nodes exist (previous were cleared)
		result2, err := store.listNodesWithPagination(ctx, listNodesWithPaginationArgs{
			Page:     1,
			PageSize: 20,
		})
		if err != nil {
			t.Fatalf("failed to list nodes after second seed: %v", err)
		}
		if len(result2.Nodes) != 3 {
			t.Errorf("Expected 3 nodes after second seed with clearExisting=true, got %d", len(result2.Nodes))
		}
	})

	t.Run("clearExisting=false preserves existing data", func(t *testing.T) {
		// Clear and seed with 5 nodes
		_, err := SeedDB(ctx, pool, 5, true)
		if err != nil {
			t.Fatalf("failed to seed initial data: %v", err)
		}

		// Seed again with 3 nodes and clearExisting=false
		// Note: Due to ON CONFLICT DO NOTHING, this won't actually add new nodes
		// since the node IDs will conflict. This test verifies existing data is preserved.
		_, err = SeedDB(ctx, pool, 3, false)
		if err != nil {
			t.Fatalf("failed to seed with clearExisting=false: %v", err)
		}

		// Verify original 5 nodes still exist (not cleared)
		store := NewNodeRegistryStore(pool, nil)
		result, err := store.listNodesWithPagination(ctx, listNodesWithPaginationArgs{
			Page:     1,
			PageSize: 20,
		})
		if err != nil {
			t.Fatalf("failed to list nodes: %v", err)
		}
		if len(result.Nodes) != 5 {
			t.Errorf("Expected 5 nodes preserved with clearExisting=false, got %d", len(result.Nodes))
		}
	})
}
