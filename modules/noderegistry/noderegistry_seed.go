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
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

// SeedDB loads test data into the datacenter_nodes table.
// This is useful for testing the UI without needing real node registry data.
// If clearExisting is true, all existing data will be deleted before seeding.
// Returns the number of nodes created.
func SeedDB(ctx context.Context, pool *pgxpool.Pool, nodeCount int, clearExisting bool) (int, error) {
	if pool == nil {
		return 0, fmt.Errorf("pool cannot be nil")
	}

	if nodeCount <= 0 {
		nodeCount = 10 // Default to 10 nodes if not specified
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	// Clear existing data if requested
	if clearExisting {
		// Delete system identifiers first due to foreign key constraint
		_, err := pool.Exec(ctx, "DELETE FROM datacenter_node_identifiers WHERE tenant_uuid = $1", tenantUUID)
		if err != nil {
			return 0, fmt.Errorf("failed to clear existing system identifiers: %w", err)
		}
		_, err = pool.Exec(ctx, "DELETE FROM datacenter_nodes WHERE tenant_uuid = $1", tenantUUID)
		if err != nil {
			return 0, fmt.Errorf("failed to clear existing data: %w", err)
		}
	}

	// Restrict the maximum number of nodes so we don't accidentally generate invalid IP addresses.
	maxNodes := 64000
	if nodeCount > maxNodes {
		nodeCount = maxNodes
	}

	// Define test clusters and datacenters
	clusters := []struct {
		clusterID  string
		datacenter string
	}{
		{"local-test", "local"},
		{"dev-cluster", "local"},
	}

	// Define possible node states and tags
	syncStatuses := []string{"current", "stale", "unknown"}
	nodeTags := [][]string{
		{"scontrol-host", "gpu-node"},
		{"gpu-node", "h100"},
		{"cpu-node"},
		{"storage-node"},
		{"scontrol-host"},
		{}, // Empty tags are needed for tests to pass
	}

	var totalNodes int
	now := time.Now()

	for _, cluster := range clusters {
		nodesPerCluster := nodeCount / len(clusters)
		if cluster.clusterID == "local-test" {
			// Put more nodes in the local-test cluster for better testing
			nodesPerCluster = nodeCount - (nodeCount / len(clusters))
		}

		for i := 0; i < nodesPerCluster; i++ {
			hostname := fmt.Sprintf("test-node-%03d", totalNodes+1)
			datacenterNodeID := fmt.Sprintf("%s-%s", cluster.datacenter, hostname)
			// Assign invalid IPs to the first few nodes so the UI can showcase red styling/tooltips
			var ip string
			switch totalNodes {
			case 0:
				ip = "127.0.0.1" // loopback
			case 1:
				ip = "169.254.1.1" // link-local
			case 2:
				ip = "224.0.0.1" // multicast
			default:
				thirdOctet := (totalNodes / 254) + 1  // Subnet: 1-255
				fourthOctet := (totalNodes % 254) + 1 // Host: 1-254
				ip = fmt.Sprintf("10.0.%d.%d", thirdOctet, fourthOctet)
			}

			// Assign a single-element category per node. Exactly one node total
			// is given each role (fact / login / head-node); all remaining nodes
			// are gpu-compute.
			var categories []string
			switch totalNodes {
			case 0:
				categories = []string{"fact"}
			case 1:
				categories = []string{"login"}
			case 2:
				categories = []string{"head-node"}
			default:
				categories = []string{"gpu-compute"}
			}

			// Vary the sync status and tags. Force the three role nodes
			// (fact / login / head-node) to be "current" for local testing so
			// the screentest Category preview (which filters on SyncStatusCurrent)
			// can match them.
			syncStatus := syncStatuses[totalNodes%len(syncStatuses)]
			switch totalNodes {
			case 0, 1, 2:
				syncStatus = "current"
			}
			tags := nodeTags[totalNodes%len(nodeTags)]

			// Vary the sync source
			var syncedBy string
			switch totalNodes % 10 {
			case 0, 1, 2, 3, 4, 5, 6, 7: // 80% of nodes
				syncedBy = SyncSourceNodeRegistry
			case 8: // 10% of nodes
				syncedBy = SyncSourceDangerousInsert
			case 9: // 10% of nodes
				syncedBy = "" // Legacy data, will show as "System"
			}

			// Vary the last synced time
			var lastSyncedAt time.Time
			switch syncStatus {
			case "current":
				lastSyncedAt = now.Add(-time.Duration(totalNodes%60) * time.Minute) // 0-59 minutes ago
			case "stale":
				lastSyncedAt = now.Add(-time.Duration(2+totalNodes%24) * time.Hour) // 2-25 hours ago
			case "unknown":
				lastSyncedAt = now.Add(-time.Duration(1+totalNodes%7) * 24 * time.Hour) // 1-7 days ago
			}

			// Insert the node into datacenter_nodes table
			_, err := pool.Exec(ctx, `
			INSERT INTO datacenter_nodes (
				tenant_uuid, datacenter_node_id, cluster_id, hostname, ip, version,
				tags, sync_status, last_synced_at, synced_by, categories
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			ON CONFLICT (tenant_uuid, datacenter_node_id, version) DO NOTHING
		`, tenantUUID, datacenterNodeID, cluster.clusterID, hostname, ip, 0,
				tags, syncStatus, lastSyncedAt, syncedBy, categories)
			if err != nil {
				return totalNodes, fmt.Errorf("failed to insert test node %s: %w", datacenterNodeID, err)
			}

			// Add system node identifiers with varied system types and realistic IDs
			systemNames := getSystemNamesForNode(totalNodes)

			for _, systemName := range systemNames {
				systemNodeID := generateSystemNodeID(systemName, totalNodes)

				_, err := pool.Exec(ctx, `
					INSERT INTO datacenter_node_identifiers (
						tenant_uuid, datacenter_node_id, system_name, system_node_id, updated_at, version
					) VALUES ($1, $2, $3, $4, $5, $6)
					ON CONFLICT (tenant_uuid, datacenter_node_id, system_name, version) DO NOTHING
				`, tenantUUID, datacenterNodeID, systemName, systemNodeID, now, 0)
				if err != nil {
					return totalNodes, fmt.Errorf("failed to insert system node identifier for %s: %w", datacenterNodeID, err)
				}
			}

			totalNodes++
		}
	}

	return totalNodes, nil
}

// getSystemNamesForNode returns the list of system names for a given node index
// to create varied system configurations (1-3 systems per node)
func getSystemNamesForNode(nodeIndex int) []string {
	switch nodeIndex % 5 {
	case 0:
		return []string{"slurm"}
	case 1:
		return []string{"slurm", "k8s"}
	case 2:
		return []string{"pbspro"}
	case 3:
		return []string{"slurm", "k8s", "lsf"}
	case 4:
		return []string{"k8s"}
	default:
		return []string{"slurm"}
	}
}

// generateSystemNodeID generates realistic node IDs based on system type and node index
func generateSystemNodeID(systemName string, nodeIndex int) string {
	switch systemName {
	case "slurm":
		return generateSlurmNodeID(nodeIndex)
	case "k8s":
		return fmt.Sprintf("k8s-node-%03d.cluster.local", nodeIndex)
	case "pbspro":
		return fmt.Sprintf("pbspro-compute-%03d", nodeIndex)
	case "lsf":
		return fmt.Sprintf("lsf-host-%03d", nodeIndex)
	default:
		return fmt.Sprintf("node-%03d", nodeIndex)
	}
}

// generateSlurmNodeID generates realistic Slurm node IDs in various formats
func generateSlurmNodeID(nodeIndex int) string {
	switch nodeIndex % 3 {
	case 0:
		// Format: example-dc-cpu1-003-020-009
		return fmt.Sprintf("example-dc-cpu%d-%03d-%03d-%03d",
			(nodeIndex%2)+1,
			(nodeIndex/100)%10,
			(nodeIndex/10)%10,
			nodeIndex%10)
	case 1:
		// Format: cpu1-00030
		return fmt.Sprintf("cpu%d-%05d", (nodeIndex%4)+1, nodeIndex+1)
	case 2:
		// Format: example-dc-cs-001-test-01
		return fmt.Sprintf("example-dc-cs-%03d-test-%02d",
			(nodeIndex/10)%100,
			nodeIndex%100)
	default:
		return fmt.Sprintf("slurm-node-%03d", nodeIndex)
	}
}
