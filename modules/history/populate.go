// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package history

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

const hostsPerNVLRack = 18 // Must match Slurm NVL72 topology (see slurm/slurm_seed.go hostsPerNVLRack) for rack-groupable hostnames

// nvl72Hostname returns an NVL72-style hostname for the given zero-based index
// (e.g. 0 -> nvl72001-T01, 17 -> nvl72001-T18, 18 -> nvl72002-T01).
// Used so monitor and Slurm racks pages can group by rack when both are populated with nvl72 data.
func nvl72Hostname(index int) string {
	rackNumber := (index / hostsPerNVLRack) + 1
	nodeInRack := (index % hostsPerNVLRack) + 1
	return fmt.Sprintf("nvl72%03d-T%02d", rackNumber, nodeInRack)
}

// PrepopulateDB loads test data into the node_history table.
// This is useful for testing the UI without needing real node history data.
// If nvl72Racks is true, hostnames are NVL72-style (nvl72001-T01, etc.) so they are groupable by rack on the monitor.
// Existing node_history rows are cleared before insert so each run replaces test data (only NVL or only GPU, depending on nvl72Racks).
// To get more racks when using nvl72Racks, pass a larger node count (e.g. 500 → ~28 racks, 1000 → ~56 racks; 18 nodes per rack).
// Returns the number of history entries created.
func PrepopulateDB(ctx context.Context, pool *pgxpool.Pool, startIndex int, nodeCount int, nvl72Racks bool) (int, error) {
	if nodeCount <= 0 {
		nodeCount = 250 // Same default as in config
	}

	// Clear existing test data so this run is the only source (avoids mixing h100 and nvl72 hostnames when re-running with different flags)
	_, err := pool.Exec(ctx, "DELETE FROM node_history")
	if err != nil {
		return 0, fmt.Errorf("failed to clear node_history before populate: %w", err)
	}

	// Generate the data and sort it by creation date
	now := time.Now()
	var records []*NodeHistory
	breakfixIDCounter := 0
	for index := range nodeCount {
		var hostname string
		seed := int64(index + startIndex)
		if nvl72Racks {
			hostname = nvl72Hostname(index)
		} else {
			// Use same hostname format as Slurm seed for proper matching
			// Mix CPU and GPU nodes (40% CPU, 60% GPU) to match Slurm
			nodeNum := index + startIndex
			if nodeNum%5 < 2 {
				// CPU nodes: alternate between cpu- and cpu1- prefixes
				if nodeNum%2 == 0 {
					hostname = fmt.Sprintf("cpu-%05d", nodeNum+1)
				} else {
					hostname = fmt.Sprintf("cpu1-%05d", nodeNum+1)
				}
			} else {
				// GPU nodes: rotate between gpu-, gpu1-, and pool01- prefixes
				switch nodeNum % 3 {
				case 0:
					hostname = fmt.Sprintf("gpu-%05d", nodeNum+1)
				case 1:
					hostname = fmt.Sprintf("gpu1-%05d", nodeNum+1)
				default:
					hostname = fmt.Sprintf("pool01-%05d", nodeNum+1)
				}
			}
			seed = -1 // Derive from hostname in generateHistoryOfOneNode
		}
		startTime := now.Add(-60 * 24 * time.Hour) // 60 days ago
		newRecords, newBreakfixIDCounter := generateHistoryOfOneNode(hostname, startTime, breakfixIDCounter, seed)
		breakfixIDCounter = newBreakfixIDCounter
		records = append(records, newRecords...)
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].CreatedAt.Before(records[j].CreatedAt)
	})

	mod, err := NewModule(&ModuleConfig{}, "/", pool, worker.NewMockWorker(), slog.Default())
	if err != nil {
		return 0, fmt.Errorf("failed to create new module: %w", err)
	}
	err = mod.BatchInsert(ctx, records)
	if err != nil {
		return 0, fmt.Errorf("failed to insert history: %w", err)
	}

	// need some validation/repair events to be found by record_breakfix_effectiveness
	// Update EXITED_BREAKFIX events to have recent timestamps
	_, err = pool.Exec(ctx, `
		UPDATE node_history 
		SET occurred_at = NOW() 
		WHERE id IN (
			SELECT id FROM node_history 
			WHERE event_type::text LIKE 'EXITED_BREAKFIX' 
			AND EXISTS (
				SELECT 1 FROM node_history verification
				WHERE verification.cluster_id = node_history.cluster_id
				AND verification.hostname = node_history.hostname
				AND verification.event_type::text IN ('VALIDATION', 'REPAIR')
			)
			ORDER BY occurred_at ASC 
			LIMIT 10
		)
	`)
	if err != nil {
		// Log the error but don't fail the populate operation
		slog.Default().Warn("failed to update EXITED_BREAKFIX timestamps", "error", err)
	}

	return len(records), nil
}

// generateHistoryOfOneNode creates history records for one node. seed is used for the RNG; if seed < 0,
// it is derived from the hostname (numeric part after last '-') for backward compatibility with h100-style mixed hostnames.
func generateHistoryOfOneNode(hostname string, startTime time.Time, initialBreakfixID int, seed int64) (records []*NodeHistory, finalBreakfixID int) {
	now := time.Now()
	p := strings.LastIndex(hostname, "-")
	workflowID := "wf" + hostname[p:]
	hostNumber, _ := strconv.Atoi(hostname[p+1:]) // used for force-engineer logic in DIAGNOSED case
	if seed < 0 {
		seed = int64(hostNumber)
	}

	// use a single clusterID to populate nodes in history module.
	clusterID := "cluster01"

	// temporal runIDs are always UUIDs: no user control over them
	runID := uuid.New().String()
	rnd := rand.New(rand.NewSource(seed))
	// Generate initial serial number - may change after hardware replacements
	generateSerial := func() string {
		return fmt.Sprintf("S%06dX%07d", rnd.Intn(10000000), rnd.Intn(100000000))
	}
	serial := generateSerial()

	// Track breakfix IDs for each breakfix cycle
	currentBreakfixID := initialBreakfixID

	// Randomizers
	drainReasons := []string{
		"[HC] attempt_power_cycle",
		"[HC] gpu_temp_history",
		"epilogue; attempt_healthcheck",
		"[HC] bmc_reset",
		"epilogue; gpu",
		"[HC] ib_interface",
		"[HC] SEND TO PROVIDER hw_drv_gpu_nvlink_active: found 'inActive; hw_drv_gpu_nvlink_error_counters: expected 18 lan; hw_drv_gpu_nvlink_bandwidth_count_speed: expected bandwi; hw_drv_gpu_topology: Topo incorrect ; hw_drv_gpu_link_capability: expected 18 lin; sw_sys_logs_nvidia_xid: gpu @c1 XID 149; sw_sys_logs_general_error: Found 2 lines m;",
		"",
		"   ",
	}
	randomDrainReason := func() string { return drainReasons[rnd.Intn(len(drainReasons))] }
	components := []string{
		"Cold Swap",
		"CPU",
		"Device Overheat",
		"Fan",
		"Full System",
		"GPU",
		"HDD/SSD",
		"Memory",
		"NIC",
		"Other/Unknown",
		"PSU",
		"System Board",
	}
	randomComponent := func() string { return components[rnd.Intn(len(components))] }
	randomDuration := func(minMinutes, maxMinutes int) time.Duration {
		return time.Minute*time.Duration(rnd.Intn(maxMinutes-minMinutes)+minMinutes) +
			time.Millisecond*time.Duration(rnd.Intn(60*1000))
	}
	exceptions := []string{
		"Nil reference",
		"Unexpected error",
		"Invalid state",
		"Record not found",
	}
	randomException := func() string { return exceptions[rnd.Intn(len(exceptions))] }
	randomTicket := func(group string) string { return fmt.Sprintf("%s-%d", group, rnd.Intn(9000)+1000) }
	fixes := []string{
		"Replace disk",
		"Replace fan",
		"Cold boot",
		"No power",
		"Unreachable",
		"Upgrade firmware",
		"Replace GPU",
	}
	randomFix := func() string { return fixes[rnd.Intn(len(fixes))] }

	// Initial event
	eventType := SEEN
	tags := map[string]string{}
	currentTime := startTime
	var occurredOffset time.Duration

loop:
	for currentTime.Before(now) {
		tags["datacenter"] = "cw-xxx-cs-000"
		tags["model"] = "X100"
		if eventType != ENTERED_BREAKFIX && eventType != ASSIGNED_TO_ENGINEER && eventType != SEEN && eventType != UNSEEN {
			// We don't have the serial number of the host for some of the events (this could change, but for now, simulate reality)
			tags["serial"] = serial
		}
		// Add failure tags for ASSIGNED_TO_PROVIDER events testing
		if eventType == ASSIGNED_TO_PROVIDER && tags["failure"] == "" {
			// Always set to healthcheck for testing
			tags["failure"] = "healthcheck"

			// Add failure_message for healthcheck
			healthCheckFailures := []string{
				"3/108 checks failed. (sw_sys_mem_free,hw_drv_gpu_compute_apps)",
				"5/108 checks failed. (hw_sys_net_ib_link_downed,hw_drv_gpu_temperature)",
			}
			tags["failure_message"] = healthCheckFailures[rnd.Intn(len(healthCheckFailures))]
		}

		nh := &NodeHistory{
			CreatedAt:  currentTime,
			OccurredAt: currentTime.Add(-occurredOffset),
			ClusterID:  clusterID,
			Hostname:   hostname,
			WorkflowID: workflowID,
			RunID:      runID,
			EventType:  eventType,
			Tags:       tags,
			BreakfixID: currentBreakfixID,
		}
		if eventType == SEEN || eventType == UNSEEN {
			// These events are not generated as part of the main workflow
			nh.RunID = uuid.New().String()
		}
		// Skip appending for validation-like events as they are handled in the switch case
		if eventType != VALIDATION && eventType != REPAIR {
			records = append(records, nh)
		}

		occurredOffset = 0 // By default, occurred_at==created_at
		switch eventType {
		case SEEN:
			currentTime = startTime.Add(randomDuration(4*60, 10*24*60)) // 4 hr to 10 days
			eventType = ENTERED_BREAKFIX
			tags = map[string]string{
				"reason": randomDrainReason(),
			}
			// Assign a new breakfix ID when entering breakfix
			currentBreakfixID++
		case ENTERED_BREAKFIX:
			chance := rnd.Intn(100) + 1
			currentTime = currentTime.Add(randomDuration(10, 20)) // 10-20 min to run health check
			if chance <= 10 {
				// 10% to be deemed healthy by initial health check
				eventType = EXITED_BREAKFIX
				// 5% chance to make this EXITED_BREAKFIX recent for testing
				if rnd.Intn(20) == 0 {
					currentTime = time.Now().Add(-time.Duration(rnd.Intn(3)+2) * time.Minute) // 2-5 minutes ago
				}
				tags = map[string]string{}
			} else {
				// 90% to be diagnosed as bad
				currentTime = currentTime.Add(randomDuration(5, 10)) // 5-10 min to run diagnostics
				eventType = DIAGNOSED
				component := randomComponent()
				tags = map[string]string{
					"component": component,
					"signature": func() string {
						sha := sha256.New()
						sha.Write([]byte(component))
						return hex.EncodeToString(sha.Sum(nil))[:16]
					}(),
				}
			}
		case DIAGNOSED:
			currentTime = currentTime.Add(time.Second)

			// Force ASSIGNED_TO_ENGINEER for specific test nodes
			// Excluded nodes (will have maintenance tags/reservations in Slurm): 1, 4, 7, 10, 13, 16, 19, 22, 25, 28
			// Non-excluded nodes (normal IDLE/ALLOCATED in Slurm): 2, 3, 5, 6, 8, 9, 11, 12, 14, 15, 17, 18, 20, 21, 23, 24, 26, 27, 29, 30
			forceEngineerExcluded := hostNumber == 1 || hostNumber == 4 || hostNumber == 7 ||
				hostNumber == 10 || hostNumber == 13 || hostNumber == 16 ||
				hostNumber == 19 || hostNumber == 22 || hostNumber == 25 || hostNumber == 28

			forceEngineerNonExcluded := hostNumber == 2 || hostNumber == 3 || hostNumber == 5 ||
				hostNumber == 6 || hostNumber == 8 || hostNumber == 9 ||
				hostNumber == 11 || hostNumber == 12 || hostNumber == 14 || hostNumber == 15

			if forceEngineerExcluded || forceEngineerNonExcluded {
				// Force these nodes to be assigned to ENGINEER
				eventType = ASSIGNED_TO_ENGINEER
				tags = map[string]string{
					"reason":   randomException(),
					"ticket":   randomTicket("OPS"),
					"status":   "OPEN",
					"resolved": "false",
				}
			} else {
				chance := rnd.Intn(100) + 1
				if chance <= 30 {
					// 30% there's a bug (increased from 5% for better test data)
					eventType = ASSIGNED_TO_ENGINEER
					tags = map[string]string{
						"reason":   randomException(),
						"ticket":   randomTicket("OPS"),
						"status":   "OPEN",
						"resolved": "false",
					}
				} else if chance <= 33 {
					// 3% are quarantined for bulk action
					eventType = QUARANTINE
					quarantineReasons := []string{
						"Bulk GPU replacement scheduled",
						"Awaiting CSP maintenance window",
					}
					tags = map[string]string{
						"reason": quarantineReasons[rnd.Intn(len(quarantineReasons))],
						"ticket": randomTicket("OPS"),
					}
				} else if chance <= 58 {
					// 25% assigned to SRE (adjusted from 33 to account for new ENGINEER percentage)
					eventType = ASSIGNED_TO_OPERATOR
					tags = map[string]string{
						"reason":   randomFix(),
						"ticket":   randomTicket("OPS"),
						"status":   "OPEN",
						"resolved": "false",
					}
				} else {
					// 67% assigned to provider
					currentTime = currentTime.Add(randomDuration(9*60, 12*60)) // 9-12 hr to collect logs
					eventType = ASSIGNED_TO_PROVIDER
					tags = map[string]string{
						"reason":   randomFix(),
						"ticket":   randomTicket("SDO"),
						"status":   "OPEN",
						"resolved": "false",
					}
				}
			}
		case ASSIGNED_TO_ENGINEER, ASSIGNED_TO_OPERATOR, ASSIGNED_TO_PROVIDER:
			occurredOffset = randomDuration(1, 5) // 1-5 min to detect ticket change
			switch tags["status"] {
			case "OPEN":
				currentTime = currentTime.Add(randomDuration(15, 4*60)) // 15 min to 4 hr to be assigned
				tags = map[string]string{
					"reason":   tags["reason"],
					"ticket":   tags["ticket"],
					"status":   "ASSIGNED",
					"resolved": "false",
				}
			case "ASSIGNED":
				currentTime = currentTime.Add(randomDuration(1*60, 8*60)) // 1-8 hr to get started
				tags = map[string]string{
					"reason":   tags["reason"],
					"ticket":   tags["ticket"],
					"status":   "IN_PROGRESS",
					"resolved": "false",
				}
			case "IN_PROGRESS":
				currentTime = currentTime.Add(randomDuration(1*60, 7*24*60)) // 1 hr to 7 days to get resolved
				tags = map[string]string{
					"reason":   tags["reason"],
					"ticket":   tags["ticket"],
					"status":   "CLOSED",
					"resolved": "true",
				}
			case "CLOSED":
				currentTime = currentTime.Add(randomDuration(1, 5))
				// Alternate verification stages across breakfix cycles so prepopulation includes REPAIR states.
				if currentBreakfixID%2 == 1 {
					eventType = REPAIR
				} else {
					eventType = VALIDATION
				}
				tags = map[string]string{}
			}
		case VALIDATION, REPAIR:
			// Generate START validation event
			validationType := "single_node_validation"

			// Record START validation event
			startTags := map[string]string{
				"status":          "START",
				"validation_type": validationType,
			}
			nh := &NodeHistory{
				CreatedAt:  currentTime,
				OccurredAt: currentTime.Add(-occurredOffset),
				ClusterID:  clusterID,
				Hostname:   hostname,
				WorkflowID: workflowID,
				RunID:      runID,
				EventType:  eventType,
				Tags:       startTags,
				BreakfixID: currentBreakfixID,
			}
			records = append(records, nh)

			// Run validation (12-20 hr to run SNV)
			currentTime = currentTime.Add(randomDuration(12*60, 20*60))
			chance := rnd.Intn(100) + 1

			if chance <= 90 {
				// 90% healthy - record PASS validation
				resultTags := map[string]string{
					"status":          "PASS",
					"validation_type": validationType,
				}
				nh = &NodeHistory{
					CreatedAt:  currentTime,
					OccurredAt: currentTime,
					ClusterID:  clusterID,
					Hostname:   hostname,
					WorkflowID: workflowID,
					RunID:      runID,
					EventType:  eventType,
					Tags:       resultTags,
					BreakfixID: currentBreakfixID,
				}
				records = append(records, nh)
				eventType = EXITED_BREAKFIX
				// 5% chance to make this EXITED_BREAKFIX recent for testing
				if rnd.Intn(20) == 0 {
					currentTime = time.Now().Add(-time.Duration(rnd.Intn(3)+2) * time.Minute) // 2-5 minutes ago
				}
				tags = map[string]string{}
			} else {
				// 10% chance that failed validation - record FAIL validation
				// Add validation message and runbook for FAIL events
				validationMessages := []string{
					"3/108 checks failed. (sw_sys_mem_free,hw_drv_gpu_compute_apps)",
					"1/108 checks failed. (hw_sys_net_ib_link_downed)",
				}
				validationRunbooks := []string{
					"healthcheck",
					"healthcheck",
				}

				resultTags := map[string]string{
					"status":          "FAIL",
					"validation_type": validationType,
					"message":         validationMessages[rnd.Intn(len(validationMessages))],
					"runbook":         validationRunbooks[rnd.Intn(len(validationRunbooks))],
				}
				nh = &NodeHistory{
					CreatedAt:  currentTime,
					OccurredAt: currentTime,
					ClusterID:  clusterID,
					Hostname:   hostname,
					WorkflowID: workflowID,
					RunID:      runID,
					EventType:  eventType,
					Tags:       resultTags,
					BreakfixID: currentBreakfixID,
				}
				records = append(records, nh)

				// Return for further diagnosis
				eventType = DIAGNOSED
				currentTime = currentTime.Add(randomDuration(5, 10)) // 5-10 min to run diagnostics
				component := randomComponent()
				tags = map[string]string{
					"component": component,
					"signature": func() string {
						sha := sha256.New()
						sha.Write([]byte(component))
						return hex.EncodeToString(sha.Sum(nil))[:16]
					}(),
				}
			}
		case EXITED_BREAKFIX:
			chance := rnd.Intn(100) + 1
			if chance <= 1 {
				// 1% to go unseen
				currentTime = currentTime.Add(randomDuration(5*24*60, 30*24*60)) // 5-30 days
				eventType = UNSEEN
				tags = map[string]string{}
			} else {
				// 30% chance the hardware was replaced (serial number changes)
				if rnd.Intn(100) < 30 {
					serial = generateSerial()
				}
				// Break again
				currentTime = currentTime.Add(randomDuration(1*24*60, 90*24*60)) // 1-90 days to break again
				eventType = ENTERED_BREAKFIX
				tags = map[string]string{
					"reason": randomDrainReason(),
				}
				// Assign a new breakfix ID when re-entering breakfix
				currentBreakfixID++
			}
		case QUARANTINE:
			// Quarantine is pending a known bulk action - after resolution, sent to provider
			currentTime = currentTime.Add(randomDuration(7*24*60, 30*24*60)) // 7-30 days in quarantine
			eventType = ASSIGNED_TO_PROVIDER
			tags = map[string]string{
				"reason":   tags["reason"], // Carry forward quarantine reason
				"ticket":   randomTicket("SDO"),
				"status":   "OPEN",
				"resolved": "false",
			}
		case UNSEEN:
			// Resolved
			break loop
		}
	}
	return records, currentBreakfixID
}
