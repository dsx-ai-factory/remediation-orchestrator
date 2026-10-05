// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurm

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

// PrepopulateConfiguredTenantDBs prepopulates Slurm seed data for the default tenant and active Slurm tenants.
func PrepopulateConfiguredTenantDBs(ctx context.Context, pool *pgxpool.Pool, tenantStore tenantstore.TenantStore, nodeCount int, partitionCount int, reservationCount int, nvl72Racks bool, syncToNodeRegistry bool, addGuaranteedTestNodes bool) (int, error) {
	activeStatus := tenantstore.TenantStatusActive
	slurmClusterType := "slurm"
	tenants, err := tenantStore.List(ctx, &tenantstore.TenantFilter{
		Status:      &activeStatus,
		ClusterType: &slurmClusterType,
	})
	if err != nil {
		return 0, fmt.Errorf("failed to list active tenants for Slurm seed: %w", err)
	}

	tenantUUIDs := []string{tenant.DefaultTenantUUID.String()}
	seen := map[string]struct{}{tenant.DefaultTenantUUID.String(): {}}
	for _, t := range tenants {
		tenantUUID := t.UUID.String()
		if _, ok := seen[tenantUUID]; ok {
			continue
		}
		seen[tenantUUID] = struct{}{}
		tenantUUIDs = append(tenantUUIDs, tenantUUID)
	}

	totalNodeCount := 0
	for _, tenantUUID := range tenantUUIDs {
		seedCtx := tenantcontext.WithTenantUUIDInContext(ctx, tenantUUID)
		createdNodes, err := PrepopulateDB(seedCtx, pool, nodeCount, partitionCount, reservationCount, nvl72Racks, syncToNodeRegistry, addGuaranteedTestNodes)
		if err != nil {
			return 0, fmt.Errorf("failed to populate Slurm seed data for tenant %s: %w", tenantUUID, err)
		}
		totalNodeCount += createdNodes
	}
	return totalNodeCount, nil
}

// PrepopulateDB loads a large amount of realistic test data into the Slurm database tables.
// This is useful for testing the UI without needing a real Slurm cluster.
// If addGuaranteedTestNodes is true, adds specific nodes for validation flow testing.
// Returns the number of nodes created.
func PrepopulateDB(ctx context.Context, pool *pgxpool.Pool, nodeCount int, partitionCount int, reservationCount int, nvl72Racks bool, syncToNodeRegistry bool, addGuaranteedTestNodes bool) (int, error) {
	// how large is NVL domain
	hostsPerNVLRack := 18
	// 18 * 4 = nvl72
	gpuPerHost := 4

	if nodeCount <= 0 {
		nodeCount = 100 // Default to 100 nodes if not specified
	}
	if partitionCount <= 0 {
		partitionCount = 5 // Default to 5 partitions
	}
	if reservationCount <= 0 {
		reservationCount = 10 // Default to 10 reservations
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	// Define possible node states (standard states with optional flags)
	// Each entry must have at least one standard state: ALLOCATED, DOWN, ERROR, FUTURE, IDLE, MIXED, UNKNOWN
	nodeStates := [][]string{
		{"IDLE"},
		{"IDLE", "DRAIN"},
		{"IDLE", "RESERVED"},
		{"ALLOCATED"},
		{"ALLOCATED", "COMPLETING"},
		{"DOWN"},
		{"DOWN", "DRAIN"},
		{"DOWN", "NOT_RESPONDING"},
		{"ERROR"},
		{"ERROR", "DRAIN"},
		{"ERROR", "NOT_RESPONDING"},
		{"MIXED"},
		{"MIXED", "DRAIN"},
		{"FUTURE"},
		{"FUTURE", "POWER_DOWN"},
		{"UNKNOWN"},
		{"PLANNED"},
	}

	// Define possible reasons for nodes to be in DRAIN or DOWN state
	drainReasons := []string{
		"",
		"Hardware issue",
		"Software update",
		"Maintenance scheduled",
		"Performance degradation",
		"Network connectivity issues",
		"Power supply problem",
		"Cooling system malfunction",
		"Disk space critical",
		"Memory errors detected",
		"A really lengthy reason describing in detail why the node is currently drained: " +
			"This node is out of service due to a combination of factors including but not limited to hardware degradation " +
			"identified via SMART monitoring logs, evidence of intermittent network disconnects observed in syslog over the past 72 hours, " +
			"and pending firmware updates required for security compliance. Extensive investigation is ongoing, with memory modules being tested " +
			"individually and coordination with the datacenter team to ensure cooling thresholds are maintained during diagnostics. " +
			"Estimated time to recovery is dependent on parts availability and resolution of a vendor escalated support ticket. " +
			"In the meantime, this node has been proactively drained to prevent any job failures or negative impact to cluster performance. " +
			"Users will be kept informed via cluster announcements and further updates will be posted when progress has been made.",
	}

	// Generate partition names
	partitionNames := make([]string, partitionCount)
	for i := 0; i < partitionCount; i++ {
		partitionNames[i] = fmt.Sprintf("partition%d", i+1)
	}

	// Generate reservation names and times
	// Use realistic production-like reservation names
	realisticReservationNames := []string{
		"oos_triage_breakfix",
		"oos_triage_nemotron_super_v3_poor_performers",
		"oos_val_rackscaleup_reservation",
		"oos_val_fw_132",
		"oos_kernel_crash_debug",
		"oos_val_screentest_failed_reservation",
		"oos_triage_sdc_failures",
		"oos_val_aidot_debug",
		"oos_val_sre_debug_reservation",
		"oos_val_multirack_screen_reservation",
		"oos_triage_kernel_crash",
		"oos_val_nccl_failures",
		"oos_triage_nvlink_errors",
		"oos_val_gpu_memory_errors",
		"oos_triage_pcie_failures",
	}

	reservationNames := make([]string, reservationCount)
	reservationStartTimes := make([]time.Time, reservationCount)
	reservationEndTimes := make([]time.Time, reservationCount)

	now := time.Now()
	for i := 0; i < reservationCount; i++ {
		if i == 0 {
			reservationNames[i] = "cspu_rma"
		} else {
			baseName := realisticReservationNames[(i-1)%len(realisticReservationNames)]
			cycle := (i - 1) / len(realisticReservationNames)
			if cycle > 0 {
				reservationNames[i] = fmt.Sprintf("%s_%d", baseName, cycle)
			} else {
				reservationNames[i] = baseName
			}
		}

		// Some reservations are active, some are in the future, some are in the past
		var startOffset, endOffset time.Duration

		switch i % 3 {
		case 0: // Active reservation
			startOffset = -24 * time.Hour * time.Duration(i%5)  // Started up to 5 days ago
			endOffset = 24 * time.Hour * time.Duration(2+(i%7)) // Will end in 2-9 days
		case 1: // Future reservation
			startOffset = 24 * time.Hour * time.Duration(1+(i%10))         // Will start in 1-10 days
			endOffset = startOffset + 24*time.Hour*time.Duration(5+(i%10)) // Will last 5-15 days
		case 2: // Past reservation
			startOffset = -24 * time.Hour * time.Duration(15+(i%15)) // Started 15-30 days ago
			endOffset = -24 * time.Hour * time.Duration(5+(i%5))     // Ended 5-10 days ago
		}

		reservationStartTimes[i] = now.Add(startOffset)
		reservationEndTimes[i] = now.Add(endOffset)
	}

	// Begin transaction
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to begin transaction: %w", err)
	}

	// Deferred commit or rollback
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	}()

	// Clear existing data
	_, err = tx.Exec(ctx, "DELETE FROM slurm_nodes_reservations WHERE tenant_uuid = @tenant_uuid", pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		return 0, fmt.Errorf("failed to clear slurm_nodes_reservations: %w", err)
	}

	_, err = tx.Exec(ctx, "DELETE FROM slurm_nodes_partitions WHERE tenant_uuid = @tenant_uuid", pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		return 0, fmt.Errorf("failed to clear slurm_nodes_partitions: %w", err)
	}

	_, err = tx.Exec(ctx, "DELETE FROM slurm_nodes WHERE tenant_uuid = @tenant_uuid", pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		return 0, fmt.Errorf("failed to clear slurm_nodes: %w", err)
	}

	_, err = tx.Exec(ctx, "DELETE FROM slurm_reservations WHERE tenant_uuid = @tenant_uuid", pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		return 0, fmt.Errorf("failed to clear slurm_reservations: %w", err)
	}

	_, err = tx.Exec(ctx, "DELETE FROM slurm_partitions WHERE tenant_uuid = @tenant_uuid", pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		return 0, fmt.Errorf("failed to clear slurm_partitions: %w", err)
	}

	_, err = tx.Exec(ctx, "DELETE FROM slurm_topology_blocks WHERE tenant_uuid = @tenant_uuid", pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		return 0, fmt.Errorf("failed to clear slurm_topology_blocks: %w", err)
	}

	clusterID := "cluster01"

	// Insert partitions
	for _, partitionName := range partitionNames {
		_, err = tx.Exec(ctx, "INSERT INTO slurm_partitions (tenant_uuid, cluster_id, name) VALUES (@tenant_uuid, @cluster_id, @name)", pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"cluster_id":  clusterID,
			"name":        partitionName,
		})
		if err != nil {
			return 0, fmt.Errorf("failed to insert partition %s: %w", partitionName, err)
		}
	}

	// Insert reservations
	for i, name := range reservationNames {
		_, err = tx.Exec(ctx,
			"INSERT INTO slurm_reservations (tenant_uuid, cluster_id, name, start_time, end_time, flags) VALUES (@tenant_uuid, @cluster_id, @name, @start_time, @end_time, @flags)",
			pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
				"cluster_id":  clusterID,
				"name":        name,
				"start_time":  reservationStartTimes[i],
				"end_time":    reservationEndTimes[i],
				"flags":       []string{},
			})
		if err != nil {
			return 0, fmt.Errorf("failed to insert reservation %s: %w", name, err)
		}
	}

	// First, insert guaranteed exclusion test nodes that will match with history
	// Only add these if specifically requested for validation flow testing
	var guaranteedExclusionNodes []struct {
		nodeID      string
		state       []string
		reason      string
		reservation string
	}
	var guaranteedNonExcludedNodes []struct {
		nodeID string
		state  []string
	}

	if addGuaranteedTestNodes {
		// These nodes are specifically designed to have each exclusion type.
		// Node IDs MUST match the hostname generation pattern in history/populate.go so that
		// the forced ASSIGNED_TO_ENGINEER history entries and the Slurm exclusion data refer
		// to the same hostnames.
		//
		// history/populate.go uses nodeNum = index + startIndex (0-based within the loop) and
		// generates hostnames as:
		//   nodeNum%5 < 2  → CPU  (nodeNum%2==0 → "cpu-", else "cpu1-"), number = nodeNum+1
		//   nodeNum%5 >= 2 → GPU  (nodeNum%3==0 → "gpu-", nodeNum%3==1 → "gpu1-", else "pool01-"), number = nodeNum+1
		//
		// history/populate.go forces ASSIGNED_TO_ENGINEER for hostNumbers 1, 4, 7, 10, 13, 16, 19, 22, 25, 28
		// (parsed from the numeric suffix of the hostname).  For hostNumber N, nodeNum = N-1.
		//
		// Exclusion node hostname derivation (nodeNum = N-1):
		//   N=1:  nodeNum=0,  0%5=0  (CPU), 0%2=0  → cpu-00001
		//   N=4:  nodeNum=3,  3%5=3  (GPU), 3%3=0  → gpu-00004
		//   N=7:  nodeNum=6,  6%5=1  (CPU), 6%2=0  → cpu-00007
		//   N=10: nodeNum=9,  9%5=4  (GPU), 9%3=0  → gpu-00010
		//   N=13: nodeNum=12, 12%5=2 (GPU), 12%3=0 → gpu-00013
		//   N=16: nodeNum=15, 15%5=0 (CPU), 15%2=1 → cpu1-00016
		//   N=19: nodeNum=18, 18%5=3 (GPU), 18%3=0 → gpu-00019
		//   N=22: nodeNum=21, 21%5=1 (CPU), 21%2=1 → cpu1-00022
		//   N=25: nodeNum=24, 24%5=4 (GPU), 24%3=0 → gpu-00025
		//   N=28: nodeNum=27, 27%5=2 (GPU), 27%3=0 → gpu-00028
		guaranteedExclusionNodes = []struct {
			nodeID      string
			state       []string
			reason      string
			reservation string
		}{
			{"cpu-00001", []string{"DOWN", "DRAIN"}, "[T] Scheduled maintenance - GPU replacement", ""},
			{"gpu-00004", []string{"ERROR"}, "[T] Firmware update required", ""},
			{"cpu-00007", []string{"DOWN"}, "[T] Hardware diagnostics needed", ""},
			{"gpu-00010", []string{"DOWN", "DRAIN"}, "[M] Memory module replacement in progress", ""},
			{"gpu-00013", []string{"ERROR"}, "[M] Hardware diagnostics in progress", ""},
			{"cpu1-00016", []string{"DOWN"}, "[J] SDO ticket pending - awaiting provider response", ""},
			{"gpu-00019", []string{"ERROR", "DRAIN"}, "[J] Escalated to cloud provider for RMA", ""},
			{"cpu1-00022", []string{"DOWN"}, "Hardware failure detected", "cspu_rma"},
			{"gpu-00025", []string{"ERROR"}, "GPU memory errors", "cspu_rma"},
			{"gpu-00028", []string{"DOWN", "DRAIN"}, "Network issues", "cspu_rma"},
		}

		// Non-excluded nodes: ASSIGNED_TO_ENGINEER in history but no maintenance tags/reservations in Slurm.
		// history/populate.go forces ASSIGNED_TO_ENGINEER for hostNumbers 2, 3, 5, 6, 8, 9, 11, 12, 14, 15.
		//
		// Non-exclusion node hostname derivation (nodeNum = N-1):
		//   N=2:  nodeNum=1,  1%5=1  (CPU), 1%2=1  → cpu1-00002
		//   N=3:  nodeNum=2,  2%5=2  (GPU), 2%3=2  → pool01-00003
		//   N=5:  nodeNum=4,  4%5=4  (GPU), 4%3=1  → gpu1-00005
		//   N=6:  nodeNum=5,  5%5=0  (CPU), 5%2=1  → cpu1-00006
		//   N=8:  nodeNum=7,  7%5=2  (GPU), 7%3=1  → gpu1-00008
		//   N=9:  nodeNum=8,  8%5=3  (GPU), 8%3=2  → pool01-00009
		//   N=11: nodeNum=10, 10%5=0 (CPU), 10%2=0 → cpu-00011
		//   N=12: nodeNum=11, 11%5=1 (CPU), 11%2=1 → cpu1-00012
		//   N=14: nodeNum=13, 13%5=3 (GPU), 13%3=1 → gpu1-00014
		//   N=15: nodeNum=14, 14%5=4 (GPU), 14%3=2 → pool01-00015
		guaranteedNonExcludedNodes = []struct {
			nodeID string
			state  []string
		}{
			{"cpu1-00002", []string{"IDLE", "DRAIN"}},
			{"pool01-00003", []string{"DOWN"}},
			{"gpu1-00005", []string{"IDLE", "DRAIN"}},
			{"cpu1-00006", []string{"DOWN"}},
			{"gpu1-00008", []string{"IDLE", "DRAIN"}},
			{"pool01-00009", []string{"DOWN"}},
			{"cpu-00011", []string{"IDLE", "DRAIN"}},
			{"cpu1-00012", []string{"DOWN"}},
			{"gpu1-00014", []string{"IDLE", "DRAIN"}},
			{"pool01-00015", []string{"DOWN"}},
		}
	}

	// Track which node numbers are used by guaranteed exclusion nodes
	usedNodeNumbers := make(map[int]bool)
	for _, testNode := range guaranteedExclusionNodes {
		// Extract node number from nodeID (handles both cpu- and gpu- prefixes with variants)
		// Formats: cpu-NNNNN, cpu1-NNNNN, gpu-NNNNN, gpu1-NNNNN, pool01-NNNNN
		var nodeNum int
		if _, scanErr := fmt.Sscanf(testNode.nodeID, "cpu-%05d", &nodeNum); scanErr != nil {
			if _, scanErr := fmt.Sscanf(testNode.nodeID, "cpu1-%05d", &nodeNum); scanErr != nil {
				if _, scanErr := fmt.Sscanf(testNode.nodeID, "gpu-%05d", &nodeNum); scanErr != nil {
					if _, scanErr := fmt.Sscanf(testNode.nodeID, "gpu1-%05d", &nodeNum); scanErr != nil {
						fmt.Sscanf(testNode.nodeID, "pool01-%05d", &nodeNum)
					}
				}
			}
		}
		usedNodeNumbers[nodeNum] = true
	}

	// Track which node numbers are used by guaranteed non-excluded nodes
	for _, testNode := range guaranteedNonExcludedNodes {
		var nodeNum int
		if _, scanErr := fmt.Sscanf(testNode.nodeID, "cpu-%05d", &nodeNum); scanErr != nil {
			if _, scanErr := fmt.Sscanf(testNode.nodeID, "cpu1-%05d", &nodeNum); scanErr != nil {
				if _, scanErr := fmt.Sscanf(testNode.nodeID, "gpu-%05d", &nodeNum); scanErr != nil {
					if _, scanErr := fmt.Sscanf(testNode.nodeID, "gpu1-%05d", &nodeNum); scanErr != nil {
						fmt.Sscanf(testNode.nodeID, "pool01-%05d", &nodeNum)
					}
				}
			}
		}
		usedNodeNumbers[nodeNum] = true
	}

	for _, testNode := range guaranteedExclusionNodes {
		reasonChangedAt := now.Add(-24 * time.Hour) // 24 hours ago
		lastBusyAt := reasonChangedAt.Add(-time.Minute)

		// Insert the node
		_, err = tx.Exec(ctx,
			"INSERT INTO slurm_nodes (tenant_uuid, cluster_id, node_id, scontrol_state, reason, stale, reason_changed_at, last_busy_at) VALUES (@tenant_uuid, @cluster_id, @node_id, @scontrol_state, @reason, @stale, @reason_changed_at, @last_busy_at)",
			pgx.NamedArgs{
				"tenant_uuid":       tenantUUID,
				"cluster_id":        clusterID,
				"node_id":           testNode.nodeID,
				"scontrol_state":    testNode.state,
				"reason":            testNode.reason,
				"stale":             false,
				"reason_changed_at": reasonChangedAt,
				"last_busy_at":      lastBusyAt,
			})
		if err != nil {
			return 0, fmt.Errorf("failed to insert guaranteed exclusion node %s: %w", testNode.nodeID, err)
		}

		// Assign to first partition
		_, err = tx.Exec(ctx,
			"INSERT INTO slurm_nodes_partitions (tenant_uuid, cluster_id, node_id, partition_name) VALUES (@tenant_uuid, @cluster_id, @node_id, @partition_name)",
			pgx.NamedArgs{
				"tenant_uuid":    tenantUUID,
				"cluster_id":     clusterID,
				"node_id":        testNode.nodeID,
				"partition_name": partitionNames[0],
			})
		if err != nil {
			return 0, fmt.Errorf("failed to assign guaranteed node %s to partition: %w", testNode.nodeID, err)
		}

		// Assign to reservation if specified
		if testNode.reservation != "" {
			_, err = tx.Exec(ctx,
				"INSERT INTO slurm_nodes_reservations (tenant_uuid, cluster_id, node_id, reservation_name) VALUES (@tenant_uuid, @cluster_id, @node_id, @reservation_name)",
				pgx.NamedArgs{
					"tenant_uuid":      tenantUUID,
					"cluster_id":       clusterID,
					"node_id":          testNode.nodeID,
					"reservation_name": testNode.reservation,
				})
			if err != nil {
				return 0, fmt.Errorf("failed to assign guaranteed node %s to reservation: %w", testNode.nodeID, err)
			}
		}
	}

	// Insert guaranteed non-excluded nodes for ENGINEER testing
	for _, testNode := range guaranteedNonExcludedNodes {
		reasonChangedAt := now.Add(-24 * time.Hour) // 24 hours ago
		lastBusyAt := reasonChangedAt.Add(-time.Minute)

		// Insert the node with IDLE+DRAIN or DOWN state
		// Use a non-maintenance reason (no [T], [M], [J] tags) so it's considered broken but not excluded
		reason := "GPU error - under investigation"
		_, err = tx.Exec(ctx,
			"INSERT INTO slurm_nodes (tenant_uuid, cluster_id, node_id, scontrol_state, reason, stale, reason_changed_at, last_busy_at) VALUES (@tenant_uuid, @cluster_id, @node_id, @scontrol_state, @reason, @stale, @reason_changed_at, @last_busy_at)",
			pgx.NamedArgs{
				"tenant_uuid":       tenantUUID,
				"cluster_id":        clusterID,
				"node_id":           testNode.nodeID,
				"scontrol_state":    testNode.state,
				"reason":            reason,
				"stale":             false,
				"reason_changed_at": reasonChangedAt,
				"last_busy_at":      lastBusyAt,
			})
		if err != nil {
			return 0, fmt.Errorf("failed to insert guaranteed non-excluded node %s: %w", testNode.nodeID, err)
		}

		// Assign to first partition
		_, err = tx.Exec(ctx,
			"INSERT INTO slurm_nodes_partitions (tenant_uuid, cluster_id, node_id, partition_name) VALUES (@tenant_uuid, @cluster_id, @node_id, @partition_name)",
			pgx.NamedArgs{
				"tenant_uuid":    tenantUUID,
				"cluster_id":     clusterID,
				"node_id":        testNode.nodeID,
				"partition_name": partitionNames[0],
			})
		if err != nil {
			return 0, fmt.Errorf("failed to assign guaranteed non-excluded node %s to partition: %w", testNode.nodeID, err)
		}
	}

	// Insert regular nodes and their relationships
	for i := 0; i < nodeCount; i++ {
		// Skip node numbers that are already used by guaranteed exclusion nodes
		if usedNodeNumbers[i+1] {
			continue
		}

		var nodeID string
		var rackNumber int
		if nvl72Racks {
			// NVL topology: each rack has hostsPerNVLRack nodes (T01-T18)
			rackNumber = (i / hostsPerNVLRack) + 1
			nodeInRack := (i % hostsPerNVLRack) + 1
			// name rack based on gpu count NVL72, NVL144, etc.
			nodeID = fmt.Sprintf("nvl%d%03d-T%02d", gpuPerHost*hostsPerNVLRack, rackNumber, nodeInRack)
		} else {
			// Mix CPU and GPU nodes (40% CPU, 60% GPU)
			// Uses both cpu-/cpu1- and gpu-/gpu1- formats to match various production naming conventions
			if i%5 < 2 {
				// CPU nodes: alternate between cpu- and cpu1- prefixes
				if i%2 == 0 {
					nodeID = fmt.Sprintf("cpu-%05d", i+1)
				} else {
					nodeID = fmt.Sprintf("cpu1-%05d", i+1)
				}
			} else {
				// GPU nodes: rotate between gpu-, gpu1-, and pool01- prefixes
				switch i % 3 {
				case 0:
					nodeID = fmt.Sprintf("gpu-%05d", i+1)
				case 1:
					nodeID = fmt.Sprintf("gpu1-%05d", i+1)
				default:
					nodeID = fmt.Sprintf("pool01-%05d", i+1)
				}
			}
		}

		// Generate realistic state distribution based on rack profile
		// Rack profiles (based on rack number for determinism):
		// - ~60% of racks: fully healthy (all ALLOCATED or IDLE)
		// - ~25% of racks: mostly healthy with 1-3 problem nodes
		// - ~10% of racks: significant issues (multiple DRAIN/DOWN)
		// - ~5% of racks: high variety (for testing all states)
		var state []string
		rackProfile := (20 - rackNumber%20) % 20 // Creates a deterministic pattern, variations first

		if nvl72Racks {
			nodeInRack := (i % hostsPerNVLRack) + 1

			// Calculate relative positions within the rack for problem nodes
			earlyPos := hostsPerNVLRack / 6    // ~17% through rack (position 3 for 18 nodes)
			midPos := hostsPerNVLRack * 2 / 5  // ~40% through rack (position 7 for 18 nodes)
			latePos := hostsPerNVLRack * 2 / 3 // ~67% through rack (position 12 for 18 nodes)
			quarterPos := hostsPerNVLRack / 4  // ~25% through rack (position 4 for 18 nodes)
			halfPos := hostsPerNVLRack / 2     // ~50% through rack (position 9 for 18 nodes)

			if rackProfile < 12 {
				// 60% of racks: fully healthy - all ALLOCATED
				state = []string{"ALLOCATED"}
			} else if rackProfile < 17 {
				// 25% of racks: mostly healthy with 1-3 problem nodes
				// Problem nodes are at relative positions within the rack
				if nodeInRack == earlyPos || nodeInRack == latePos || (rackProfile >= 15 && nodeInRack == midPos) {
					// Pick a problem state based on rack number
					switch rackProfile % 5 {
					case 0:
						state = []string{"DOWN"}
					case 1:
						state = []string{"IDLE", "DRAIN"}
					case 2:
						state = []string{"ALLOCATED", "DRAIN"}
					case 3:
						state = []string{"DOWN", "NOT_RESPONDING"}
					default:
						state = []string{"ERROR"}
					}
				} else {
					state = []string{"ALLOCATED"}
				}
			} else if rackProfile < 19 {
				// 10% of racks: significant issues - many DRAIN nodes
				if nodeInRack <= quarterPos || nodeInRack == halfPos || nodeInRack == halfPos+1 {
					switch nodeInRack % 3 {
					case 0:
						state = []string{"DOWN", "DRAIN"}
					case 1:
						state = []string{"IDLE", "DRAIN"}
					default:
						state = []string{"DOWN"}
					}
				} else {
					state = []string{"ALLOCATED"}
				}
			} else {
				// 5% of racks: high variety for testing all states
				state = nodeStates[nodeInRack%len(nodeStates)]
			}
		} else {
			// Non-rack mode: use original random distribution
			state = nodeStates[i%len(nodeStates)]
		}

		// For NVL72 racks, make the first rack all IDLE to ensure one available domain
		if nvl72Racks && i < hostsPerNVLRack {
			state = []string{"IDLE"}
		}

		reason := ""
		reasonChangedAt := time.Now()
		lastBusyAt := time.Now()

		// Select a reason if the node is in DOWN or ERROR or DRAIN state
		if slices.Contains(state, "DOWN") || slices.Contains(state, "ERROR") || slices.Contains(state, "DRAIN") {
			// 40% of DOWN/ERROR/DRAIN nodes should have maintenance tags for exclusion testing
			if i%10 < 4 {
				// Assign maintenance tag reasons
				maintenanceReasons := []string{
					"[T] Scheduled maintenance - GPU replacement",
					"[M] Memory module replacement in progress",
					"[J] SDO ticket pending - awaiting provider response",
					"[T] Firmware update required",
					"[M] Hardware diagnostics in progress",
					"[J] Escalated to cloud provider for RMA",
				}
				reason = maintenanceReasons[i%len(maintenanceReasons)]
			} else {
				reason = drainReasons[i%len(drainReasons)]
			}
			reasonChangedAt = time.Now().Add(-time.Duration(i%72) * time.Hour) // 0-72 hours ago
			lastBusyAt = reasonChangedAt.Add(-time.Minute)
		}

		// 2% of nodes are stale (reduced from 5%)
		stale := (i%50 == 0)

		// Insert the node
		_, err = tx.Exec(ctx,
			"INSERT INTO slurm_nodes (tenant_uuid, cluster_id, node_id, scontrol_state, reason, stale, reason_changed_at, last_busy_at) VALUES (@tenant_uuid, @cluster_id, @node_id, @scontrol_state, @reason, @stale, @reason_changed_at, @last_busy_at)",
			pgx.NamedArgs{
				"tenant_uuid":       tenantUUID,
				"cluster_id":        clusterID,
				"node_id":           nodeID,
				"scontrol_state":    state,
				"reason":            reason,
				"stale":             stale,
				"reason_changed_at": reasonChangedAt,
				"last_busy_at":      lastBusyAt,
			})
		if err != nil {
			return 0, fmt.Errorf("failed to insert node %s: %w", nodeID, err)
		}

		// Assign node to random partitions (1-3 partitions per node)
		numPartitions := 1 + (i % 3)
		for j := 0; j < numPartitions && j < len(partitionNames); j++ {
			partitionIndex := (i + j) % len(partitionNames)
			_, err = tx.Exec(ctx,
				"INSERT INTO slurm_nodes_partitions (tenant_uuid, cluster_id, node_id, partition_name) VALUES (@tenant_uuid, @cluster_id, @node_id, @partition_name)",
				pgx.NamedArgs{
					"tenant_uuid":    tenantUUID,
					"cluster_id":     clusterID,
					"node_id":        nodeID,
					"partition_name": partitionNames[partitionIndex],
				})
			if err != nil {
				return 0, fmt.Errorf("failed to assign node %s to partition %s: %w",
					nodeID, partitionNames[partitionIndex], err)
			}
		}

		// Assign some nodes to reservations
		// For cspu_rma (maintenance reservation), assign 20% of DOWN/ERROR/DRAIN nodes
		// For other reservations, assign about 30% of nodes (skip first rack for NVL72)
		if slices.Contains(state, "DOWN") || slices.Contains(state, "ERROR") || slices.Contains(state, "DRAIN") {
			// 20% of problematic nodes go to cspu_rma maintenance reservation
			if i%5 == 0 {
				_, err = tx.Exec(ctx,
					"INSERT INTO slurm_nodes_reservations (tenant_uuid, cluster_id, node_id, reservation_name) VALUES (@tenant_uuid, @cluster_id, @node_id, @reservation_name)",
					pgx.NamedArgs{
						"tenant_uuid":      tenantUUID,
						"cluster_id":       clusterID,
						"node_id":          nodeID,
						"reservation_name": "cspu_rma",
					})
				if err != nil {
					return 0, fmt.Errorf("failed to assign node %s to cspu_rma reservation: %w", nodeID, err)
				}
			}
		}

		// Assign to other regular reservations
		if i%3 == 0 && (!nvl72Racks || i >= hostsPerNVLRack) {
			numReservations := 1 + (i % 2)
			for j := 0; j < numReservations && j < len(reservationNames); j++ {
				reservationIndex := (i + j) % len(reservationNames)
				// Skip cspu_rma since we handle it separately above
				if reservationNames[reservationIndex] == "cspu_rma" {
					continue
				}
				_, err = tx.Exec(ctx,
					"INSERT INTO slurm_nodes_reservations (tenant_uuid, cluster_id, node_id, reservation_name) VALUES (@tenant_uuid, @cluster_id, @node_id, @reservation_name)",
					pgx.NamedArgs{
						"tenant_uuid":      tenantUUID,
						"cluster_id":       clusterID,
						"node_id":          nodeID,
						"reservation_name": reservationNames[reservationIndex],
					})
				if err != nil {
					return 0, fmt.Errorf("failed to assign node %s to reservation %s: %w",
						nodeID, reservationNames[reservationIndex], err)
				}
			}
		}
	}

	// Insert topology blocks if NVL72 racks are being used
	if nvl72Racks {
		// Calculate how many racks we have
		numRacks := (nodeCount + hostsPerNVLRack - 1) / hostsPerNVLRack // Round up to cover partial racks

		for rackNum := 1; rackNum <= numRacks; rackNum++ {
			// Calculate the node range for this rack
			startNode := (rackNum-1)*hostsPerNVLRack + 1
			endNode := rackNum * hostsPerNVLRack
			if endNode > nodeCount {
				endNode = nodeCount
			}
			nodesInRack := endNode - startNode + 1

			// Build the node pattern
			var pattern string
			if nodesInRack == hostsPerNVLRack {
				// Full rack: nvl72001-T[01-18]
				pattern = fmt.Sprintf("nvl%d%03d-T[01-%02d]", gpuPerHost*hostsPerNVLRack, rackNum, hostsPerNVLRack)
			} else {
				// Partial rack: nvl72001-T[01-16]
				pattern = fmt.Sprintf("nvl%d%03d-T[01-%02d]", gpuPerHost*hostsPerNVLRack, rackNum, nodesInRack)
			}

			blockName := fmt.Sprintf("block%03d", rackNum)
			blockIndex := rackNum - 1 // 0-based index

			_, err = tx.Exec(ctx,
				"INSERT INTO slurm_topology_blocks (tenant_uuid, cluster_id, index, name, pattern, size) VALUES (@tenant_uuid, @cluster_id, @block_index, @name, @pattern, @size)",
				pgx.NamedArgs{
					"tenant_uuid": tenantUUID,
					"cluster_id":  clusterID,
					"block_index": blockIndex,
					"name":        blockName,
					"pattern":     pattern,
					"size":        nodesInRack,
				})
			if err != nil {
				return 0, fmt.Errorf("failed to insert topology block %s: %w", blockName, err)
			}
		}
	}

	if syncToNodeRegistry {
		// Sync the datacenter_nodes table as well
		_, err = tx.Exec(ctx, `INSERT INTO datacenter_nodes (
								tenant_uuid,
								datacenter_node_id,
								cluster_id,
								hostname,
								version,
								tags,
								sync_status,
								last_synced_at,
								synced_by,
								updated_at
							)
							SELECT
								@tenant_uuid,
								cluster_id || '-' || node_id as datacenter_node_id,  -- Generate unique ID
								cluster_id,
								node_id as hostname,  -- Slurm node_id is typically the hostname
								0 as version,  -- Default version
								ARRAY[]::text[] as tags,  -- Empty tags array
								'current'::sync_status_enum as sync_status,  -- Mark as current
								now() as last_synced_at,
								'slurm_migration' as synced_by,
								now() as updated_at
							FROM slurm_nodes
							WHERE tenant_uuid = @tenant_uuid
							ON CONFLICT (tenant_uuid, datacenter_node_id, version) DO UPDATE SET
								cluster_id = EXCLUDED.cluster_id,
								hostname = EXCLUDED.hostname,
								sync_status = EXCLUDED.sync_status,
								last_synced_at = EXCLUDED.last_synced_at,
								synced_by = EXCLUDED.synced_by,
								updated_at = EXCLUDED.updated_at`,
			pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
			})
		if err != nil {
			return 0, fmt.Errorf("failed to insert datacenter nodes: %w", err)
		}

		// Also sync the datacenter_node_identifiers table
		_, err = tx.Exec(ctx, `INSERT INTO datacenter_node_identifiers (
								tenant_uuid,
								datacenter_node_id,
								system_name,
								system_node_id,
								version,
								updated_at
							)
							SELECT
								@tenant_uuid,
								cluster_id || '-' || node_id as datacenter_node_id,
								'slurm' as system_name,  -- System identifier for Slurm
								node_id as system_node_id,  -- Original Slurm node_id
								0 as version,
								now() as updated_at
							FROM slurm_nodes
							WHERE tenant_uuid = @tenant_uuid
							ON CONFLICT (tenant_uuid, datacenter_node_id, system_name, version) DO UPDATE SET
								system_node_id = EXCLUDED.system_node_id,
								updated_at = EXCLUDED.updated_at`,
			pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
			})
		if err != nil {
			return 0, fmt.Errorf("failed to insert datacenter node identifiers: %w", err)
		}
	}

	// Commit transaction
	err = tx.Commit(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to commit transaction: %w", err)
	}
	committed = true

	if nvl72Racks {
		kg := knowledge.New(pool)
		if err := syncPopulatedDataToKnowledgeGraph(ctx, pool, kg, tenantUUID); err != nil {
			return nodeCount, fmt.Errorf("failed to sync to knowledge graph: %w", err)
		}
	}

	return nodeCount, nil
}

func syncPopulatedDataToKnowledgeGraph(ctx context.Context, pool *pgxpool.Pool, kg knowledge.Graph, tenantUUID uuid.UUID) error {
	if kg == nil {
		return nil
	}

	rows, err := pool.Query(ctx, `
		SELECT 
			n.node_id,
			n.scontrol_state,
			COALESCE(
				ARRAY_AGG(DISTINCT r.reservation_name) FILTER (WHERE r.reservation_name IS NOT NULL),
				'{}'
			) as reservations
		FROM slurm_nodes n
		LEFT JOIN slurm_nodes_reservations r ON n.tenant_uuid = r.tenant_uuid AND n.cluster_id = r.cluster_id AND n.node_id = r.node_id
		WHERE n.tenant_uuid = @tenant_uuid
		GROUP BY n.node_id, n.scontrol_state
	`, pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		return fmt.Errorf("failed to query slurm nodes: %w", err)
	}
	defer rows.Close()

	var facts []*knowledge.Fact
	for rows.Next() {
		var nodeID string
		var states []string
		var reservations []string

		if scanErr := rows.Scan(&nodeID, &states, &reservations); scanErr != nil {
			return fmt.Errorf("failed to scan row: %w", scanErr)
		}

		facts = append(facts, slurmKnowledgeGraphFact(slurmKnowledgeGraphNode{
			nodeID:       nodeID,
			states:       states,
			reservations: reservations,
		}))
	}

	if rowsErr := rows.Err(); rowsErr != nil {
		return fmt.Errorf("error iterating rows: %w", rowsErr)
	}

	_, err = kg.Insert(ctx, facts, knowledge.WithFullSnapshotSystem(slurmKnowledgeGraphSystem))
	if err != nil {
		return fmt.Errorf("failed to insert facts into knowledge graph: %w", err)
	}

	return nil
}
