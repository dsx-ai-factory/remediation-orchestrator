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
	"sort"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/hostinventory"
)

// determineOneSummaryHost calculates host determination for a single inventory machine.
// It classifies the inventory status vocabulary documented on hostinventory.HostSummary.
// The inventory_* classification paths are stable identifiers that dashboards and logs query.
func (mod *Module) determineOneSummaryHost(summary hostinventory.HostSummary, brokenHistory []*history.NodeHistory) *HostDetermination {
	result := &HostDetermination{
		ClusterID: summary.ClusterID,
		Hostname:  summary.Hostname,
	}

	if len(brokenHistory) > 0 {
		sort.Slice(brokenHistory, func(i, j int) bool {
			return brokenHistory[i].OccurredAt.After(brokenHistory[j].OccurredAt)
		})
	}

	if summary.CountGPUs == 0 {
		result.Determination = DeterminationUnattended
		result.Subdetermination = "NOT_GPU"
		result.ClassificationPath = "determination.UNATTENDED.NOT_GPU.inventory_no_gpu"
		return result
	}

	// RequestRepair takes precedence over machine status: the inventory sets it when it
	// wants automation to take over the machine for repair, regardless of what status it reports.
	// The subdetermination comes from the breakfix history, same as Slurm broken nodes.
	if summary.IsRequestRepair {
		owner, tkt := ownerOfBrokenNode(brokenHistory)
		result.Determination = DeterminationBroken
		result.Subdetermination = strings.ToUpper(owner)
		result.Ticket = tkt
		result.ClassificationPath = "determination.BROKEN." + result.Subdetermination + ".inventory_request_repair"
		return result
	}

	// Machine is undergoing maintenance by ops
	if summary.IsUnderMaintenance {
		result.Determination = DeterminationUnattended
		result.Subdetermination = "MAINTENANCE"
		result.ClassificationPath = "determination.UNATTENDED.MAINTENANCE.inventory_maintenance"
		return result
	}

	switch summary.Status {
	case "Ready":
		// Ready without RequestRepair means the inventory considers the machine healthy.
		// HasInstance distinguishes whether a tenant workload is running on it.
		result.Determination = DeterminationHealthy
		if summary.HasInstance {
			result.Subdetermination = "UTILIZED"
		} else {
			result.Subdetermination = "UNUTILIZED"
		}
		return result
	case "InUse":
		// InUse is the inventory's explicit signal that the machine is running a tenant workload.
		result.Determination = DeterminationHealthy
		result.Subdetermination = "UTILIZED"
		return result
	case "Maintenance":
		// Maintenance means ops has taken the machine out of the allocatable pool intentionally.
		result.Determination = DeterminationUnattended
		result.Subdetermination = "MAINTENANCE"
		result.ClassificationPath = "determination.UNATTENDED.MAINTENANCE.inventory_maintenance"
		return result
	case "Initializing", "Reset", "Decommissioned":
		// These are transitional or end-of-life states where the machine is not allocatable
		// and is not expected to be managed by automation.
		result.Determination = DeterminationUnattended
		result.Subdetermination = "EXCLUDED"
		result.ClassificationPath = "determination.UNATTENDED.EXCLUDED.inventory_" + strings.ToLower(summary.Status)
		return result
	case "Error", "Unknown":
		// Error/Unknown without RequestRepair means the inventory detected a problem but has not yet
		// requested automation intervention. Equivalent to Slurm's ERROR/UNKNOWN states.
		result.Determination = DeterminationBroken
		result.Subdetermination = SubdeterminationBrokenUnassigned
		result.ClassificationPath = "determination.BROKEN.UNASSIGNED.inventory_" + strings.ToLower(summary.Status)
		return result
	}

	result.Determination = DeterminationBroken
	result.Subdetermination = SubdeterminationBrokenUnassigned
	result.ClassificationPath = "determination.BROKEN.UNASSIGNED.inventory_catchall"
	return result
}
