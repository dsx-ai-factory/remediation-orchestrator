// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/hostinventory"
)

// Primary determination constants
const (
	DeterminationUnattended = "UNATTENDED"
	DeterminationFailed     = "FAILED" // deprecated
	DeterminationBroken     = "BROKEN"
	DeterminationHealthy    = "HEALTHY"

	// SubdeterminationBrokenUnassigned is BROKEN from Slurm state without an assigned automation owner (history path uses ENGINEER, AUTOMATION, etc.).
	SubdeterminationBrokenUnassigned = "UNASSIGNED"
	SubdeterminationBrokenProvider   = "PROVIDER"
	SubdeterminationBrokenOperator   = "OPERATOR"
	SubdeterminationBrokenAutomation = "AUTOMATION"
)

// AllPrimaryDeterminations contains all primary determinations in display order
var AllPrimaryDeterminations = []string{
	DeterminationBroken,
	DeterminationHealthy,
	DeterminationUnattended,
}

var determinationTree = map[string]map[string]bool{
	"UNATTENDED": { // nodes are not managed by automation
		"NOT_GPU":     true, // not a GPU node
		"CSPU":        true, // unavailable because of the cloud provider
		"OOS":         true, // out of service but not because of automation
		"DEV":         true, // a dev machine
		"MAINTENANCE": true, // undergoing maintenance by ops
		"EXCLUDED":    true, // excluded from automation
	},
	"FAILED": { // deprecated
		"UNATTENDED":      true, // deprecated
		"REASON_TAG":      true, // deprecated
		"ALLOCATED":       true, // deprecated
		"SLURM_STATE":     true, // deprecated
		"WORKFLOW":        true, // deprecated
		"HISTORY_MISSING": true, // deprecated
	},
	"BROKEN": { // nodes are undergoing a breakfix workflow
		"ENGINEER":   true, // assigned to an engineer
		"QUARANTINE": true, // held for bulk action by engineer
		"OPERATOR":   true, // assigned to an SRE
		"PROVIDER":   true, // assigned to the cloud provider
		"AUTOMATION": true, // undergoing automation
		"UNASSIGNED": true, // down but not picked up by automation
	},
	"HEALTHY": { // nodes are allocatable for running jobs
		"UTILIZED":   true, // running a job
		"UNUTILIZED": true, // idle
		"STUNNED":    true, // the node failed a health check after draining and is given a grace period to recover without automation
	},
}

// HostDetermination includes the determination and subdetermination of a host, along with the Slurm data from which it was derived.
type HostDetermination struct {
	ClusterID        string `json:"clusterID"`
	Hostname         string `json:"hostname"`
	Determination    string `json:"determination"`
	Subdetermination string `json:"subdetermination"`
	Ticket           string `json:"ticket"`

	// ClassificationPath is set only for non-HEALTHY determinations, shaped as
	// determination.<DETERMINATION>.<SUBDETERMINATION>.<optional_subpath>.
	ClassificationPath   string `json:"classificationPath,omitempty"`
	ClassificationDetail string `json:"classificationDetail,omitempty"`

	Partitions    []string  `json:"partitions"`
	Reservations  []string  `json:"reservations"`
	Reason        string    `json:"reason"`
	State         []string  `json:"state"`
	LastBusy      time.Time `json:"last_busy"`
	ReasonChanged time.Time `json:"reason_changed"`
}

// fuseHostname converts clusterID+space+hostname to fullHostname
func fuseHostname(clusterID, hostname string) (fullHostname string) {
	const hostSeparator = " "
	return clusterID + hostSeparator + hostname
}

// determineAllHosts calculates host determination for the provided Slurm nodes, inventory host summaries, and any
// node in the broken node history that is not known to either.
func (mod *Module) determineAllHosts(ctx context.Context, slurmNodes []*slurm.Node, hostSummaries []hostinventory.HostSummary, brokenNodeHistory map[int][]*history.NodeHistory) (result []*HostDetermination) {
	// Index Slurm data by full hostname
	slurmNodeIndex := map[string]*slurm.Node{}
	hostToClusterID := map[string]string{} // For workaround below
	for _, node := range slurmNodes {
		hostname := node.NodeID
		clusterID := node.ClusterID
		hostToClusterID[hostname] = clusterID
		fullHostname := fuseHostname(clusterID, hostname)
		slurmNodeIndex[fullHostname] = node
	}

	// Index inventory summaries by full hostname
	summaryIndex := map[string]hostinventory.HostSummary{}
	for _, summary := range hostSummaries {
		fullHostname := fuseHostname(summary.ClusterID, summary.Hostname)
		summaryIndex[fullHostname] = summary
	}

	// Index broken node history by full hostname
	brokenHistoryIndex := map[string][]*history.NodeHistory{}
	for _, events := range brokenNodeHistory {
		hostname := events[0].Hostname
		clusterID := events[0].ClusterID
		if clusterID == "" {
			// Workaround for history records created before 5/29/2025 that may not have a cluster ID
			clusterID = hostToClusterID[hostname]
			for _, ev := range events {
				ev.ClusterID = hostToClusterID[hostname]
			}
		}
		fullHostname := fuseHostname(clusterID, hostname)
		brokenHistoryIndex[fullHostname] = events
	}

	// Iterate over the nodes known to Slurm
	for fullHostname, node := range slurmNodeIndex {
		events := brokenHistoryIndex[fullHostname]
		determination := mod.determineOneHost(ctx, node, events)
		if determination != nil {
			result = append(result, determination)
		}
	}
	// Iterate over inventory machines
	for fullHostname, summary := range summaryIndex {
		events := brokenHistoryIndex[fullHostname]
		determination := mod.determineOneSummaryHost(summary, events)
		if determination != nil {
			result = append(result, determination)
		}
	}
	// Iterate over broken nodes not known to Slurm or the inventory
	for fullHostname, events := range brokenHistoryIndex {
		_, inSlurm := slurmNodeIndex[fullHostname]
		_, inInventory := summaryIndex[fullHostname]
		if !inSlurm && !inInventory {
			determination := mod.determineOneHost(ctx, nil, events)
			if determination != nil {
				result = append(result, determination)
			}
		}
	}

	return result
}

// determineOneHost calculates host determination for one host based on its Slurm data and current broken node history.
// This method may return nil if both input arguments are empty.
func (mod *Module) determineOneHost(ctx context.Context, node *slurm.Node, brokenHistory []*history.NodeHistory) (result *HostDetermination) {
	if node != nil {
		result = &HostDetermination{
			ClusterID:     node.ClusterID,
			Hostname:      node.NodeID,
			Partitions:    node.Partitions,
			Reservations:  node.ActiveReservations,
			Reason:        node.Reason,
			State:         node.ScontrolState,
			LastBusy:      node.LastBusyAt,
			ReasonChanged: node.ReasonChangedAt,
		}
	} else if len(brokenHistory) > 0 {
		// A node in the midst of breakfix workflow that is no longer seen by Slurm
		// This is common in some deployments where nodes disappear from Slurm during breakfix
		result = &HostDetermination{
			ClusterID: brokenHistory[0].ClusterID,
			Hostname:  brokenHistory[0].Hostname,
		}
	} else {
		// Sanity check. Should not happen
		return nil
	}

	// Determine unattended nodes by evaluating the unattended ruleset against the Slurm data
	if node != nil {
		if d, ok := mod.urs.Evaluate(node); ok && d != "" {
			rawSub := strings.ToUpper(d)
			result.Determination = DeterminationUnattended
			result.Subdetermination = rawSub
			if !determinationTree[result.Determination][result.Subdetermination] {
				// Do not allow arbitrary subdeterminations
				result.Subdetermination = "EXCLUDED"
				result.ClassificationPath = "determination.UNATTENDED.EXCLUDED.unattended_ruleset_coerced"
				result.ClassificationDetail = rawSub
			} else {
				result.ClassificationPath = "determination.UNATTENDED." + result.Subdetermination + ".unattended_ruleset"
			}
			return result
		}
	}

	// Handle a node that is undergoing a breakfix workflow right now
	if len(brokenHistory) > 0 {
		// Sort events in reverse chronological order (latest first)
		sort.Slice(brokenHistory, func(i, j int) bool {
			return brokenHistory[i].OccurredAt.After(brokenHistory[j].OccurredAt)
		})

		// Note: node can be nil here if it goes UNSEEN while the workflow is running, which is common in some deployments
		if node != nil {
			// Check if Slurm data suggests that the node is healthy, even though it is undergoing a breakfix workflow
			if slices.Contains(node.ScontrolState, "ALLOCATED") || slices.Contains(node.ScontrolState, "MIXED") {
				result.Determination = DeterminationHealthy
				result.Subdetermination = "UTILIZED"
				return result
			}
			if slices.Contains(node.ScontrolState, "IDLE") &&
				!slices.Contains(node.ScontrolState, "MAINTENANCE") &&
				!slices.Contains(node.ScontrolState, "INVALID_REG") &&
				!slices.Contains(node.ScontrolState, "NOT_RESPONDING") &&
				!slices.Contains(node.ScontrolState, "DRAIN") &&
				node.Reason == "" {
				result.Determination = DeterminationHealthy
				result.Subdetermination = "UNUTILIZED"
				return result
			}
		}
		// Node is broken and assigned to automation or a human owner
		owner, tkt := ownerOfBrokenNode(brokenHistory)
		result.Determination = DeterminationBroken
		result.Subdetermination = strings.ToUpper(owner)
		result.Ticket = tkt
		result.ClassificationPath = "determination.BROKEN." + result.Subdetermination + ".history_owner"
		return result
	}
	if node == nil {
		// Sanity check. Should not happen
		return nil
	}

	// A node always has exactly one state:
	//   ALLOCATED, DOWN, ERROR, FUTURE, IDLE, MIXED, UNKNOWN
	// A node can have zero or more state flags:
	//   CLOUD, COMPLETING, DRAIN, DYNAMIC, INVALID_REG, MAINTENANCE, NOT_RESPONDING, PERFCTRS,
	//   POWER_DOWN, POWERED_DOWN, POWERING_DOWN, POWERING_UP,
	//   PLANNED, REBOOT_ISSUED, REBOOT_REQUESTED, RESERVED
	// https://slurm.schedmd.com/scontrol.html#OPT_State_2
	if slices.Contains(node.ScontrolState, "ERROR") || slices.Contains(node.ScontrolState, "UNKNOWN") {
		// Error Slurm state
		result.Determination = DeterminationBroken
		result.Subdetermination = "UNASSIGNED"
		if slices.Contains(node.ScontrolState, "ERROR") {
			result.ClassificationPath = "determination.BROKEN.UNASSIGNED.slurm_error"
		} else {
			result.ClassificationPath = "determination.BROKEN.UNASSIGNED.slurm_unknown"
		}
		return result
	}
	if slices.Contains(node.ScontrolState, "FUTURE") {
		// Node is reserved for future use and is not currently allocatable
		result.Determination = DeterminationUnattended
		result.Subdetermination = "EXCLUDED"
		result.ClassificationPath = "determination.UNATTENDED.EXCLUDED.slurm_future"
		return result
	}
	if slices.Contains(node.ScontrolState, "ALLOCATED") || slices.Contains(node.ScontrolState, "MIXED") {
		// Node is running a job
		result.Determination = DeterminationHealthy
		result.Subdetermination = "UTILIZED"
		return result
	}
	if slices.Contains(node.ScontrolState, "IDLE") {
		if slices.Contains(node.ScontrolState, "MAINTENANCE") ||
			slices.Contains(node.ScontrolState, "INVALID_REG") ||
			slices.Contains(node.ScontrolState, "NOT_RESPONDING") ||
			slices.Contains(node.ScontrolState, "DRAIN") ||
			node.Reason != "" {

			// Error Slurm state
			result.Determination = DeterminationBroken
			result.Subdetermination = "UNASSIGNED"
			result.ClassificationPath = "determination.BROKEN.UNASSIGNED.slurm_idle_bad_state"
			return result
		}
		// Node is idle
		result.Determination = DeterminationHealthy
		result.Subdetermination = "UNUTILIZED"
		return result
	}
	if slices.Contains(node.ScontrolState, "DOWN") {
		cutoff := node.LastBusyAt
		if node.ReasonChangedAt.After(cutoff) {
			cutoff = node.ReasonChangedAt
		}
		if time.Since(cutoff) <= time.Minute*20 && // 20min grace period
			slices.Contains(node.ScontrolState, "DRAIN") &&
			!slices.Contains(node.ScontrolState, "INVALID_REG") {
			// The node failed a health check recently, give it time to recover before automation enters the picture
			// If it remains in this state long enough, it will be determined to be BROKEN
			result.Determination = DeterminationHealthy
			result.Subdetermination = "STUNNED"
			return result
		}

		// Node is down
		result.Determination = DeterminationBroken
		result.Subdetermination = "UNASSIGNED"
		result.ClassificationPath = "determination.BROKEN.UNASSIGNED.slurm_down"
		return result
	}
	// Catch all
	result.Determination = DeterminationBroken
	result.Subdetermination = "UNASSIGNED"
	result.ClassificationPath = "determination.BROKEN.UNASSIGNED.slurm_catchall"
	return result
}

// ownerOfBrokenNode iterates over the history records of a broken node and extracts the owner and the ticket assigned to them.
func ownerOfBrokenNode(events []*history.NodeHistory) (owner string, ticket string) {
	event := history.CurrentOwnershipEvent(events)
	if event == nil {
		return "AUTOMATION", ""
	}
	switch event.EventType {
	case history.QUARANTINE:
		return "QUARANTINE", event.Tags["ticket"]
	case history.ASSIGNED_TO_ENGINEER:
		return "ENGINEER", event.Tags["ticket"]
	case history.ASSIGNED_TO_OPERATOR:
		return "OPERATOR", event.Tags["ticket"]
	case history.ASSIGNED_TO_PROVIDER:
		return "PROVIDER", event.Tags["ticket"]
	}
	return "AUTOMATION", ""
}

// getBrokenNodeCounts returns counts for broken nodes and a map of all subdeterminations
func (mod *Module) getBrokenNodeCounts(ctx context.Context) (total int, breakdown map[string]int, err error) {
	breakdown = make(map[string]int)
	if brokenSubdeterminations, exists := determinationTree[DeterminationBroken]; exists {
		for subdetermination := range brokenSubdeterminations {
			breakdown[subdetermination] = 0
		}
	}

	if mod.historyModule == nil {
		return 0, nil, fmt.Errorf("history module not configured")
	}

	determinations, err := mod.HostDetermination(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("failed to get host determinations: %w", err)
	}

	for _, det := range determinations {
		if det.Determination == DeterminationBroken {
			total++
			if _, exists := breakdown[det.Subdetermination]; exists {
				breakdown[det.Subdetermination]++
			}
		}
	}
	return total, breakdown, nil
}
