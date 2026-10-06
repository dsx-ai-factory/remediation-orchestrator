// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package monitor

import (
	"html/template"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

// Node represents a node in the system
type Node struct {
	NodeID             string
	Hostname           string
	Datacenter         string
	ClusterID          string
	LastSeen           time.Time
	LastSeenStrAgo     string
	BreakfixState      string
	BreakfixStateBadge template.HTML
	Reason             string
	ReasonUpdatedAgo   string
	ReasonChangedAt    time.Time
	Reservation        string
	SlurmState         string
	SlurmDataAge       string // How long ago SLURM data was synced (e.g. "3 minutes ago")
	SlurmSyncInterval  string // How often SLURM data syncs (e.g. "5m")
	WorkflowID         string
	BreakfixID         int
	Timeline           template.HTML
	History            NodeHistory
	Issues             []NodeJiraIssue

	// SLURM data arrays for formatted display
	SlurmStates       []string
	SlurmReservations []string
	SlurmPartitions   []string
	SlurmLastBusyAt   time.Time

	// Historical data extracted from tags
	HistoricalSerials []SerialWithTimestamp // Unique serial numbers with their observation time ranges

	// TeleportConsoleURL is the URL to open a Teleport web console for this node.
	// Empty if the node has no teleport identifier in the registry or the user is unauthenticated.
	TeleportConsoleURL string
	// TeleportConsoleConfigured is true when teleport_console is configured at the instance level.
	// The menu item is shown (possibly disabled) whenever this is true.
	TeleportConsoleConfigured bool
}

// SerialWithTimestamp represents a serial number and the time range it was observed
type SerialWithTimestamp struct {
	Serial    string
	FirstSeen time.Time
	LastSeen  time.Time
}

// NodeHistory represents the history of a node
type NodeHistory struct {
	Events []NodeHistoryEntry
	More   bool
}

// NodeHistoryEntry represents a single history entry for a node
type NodeHistoryEntry struct {
	Timestamp  time.Time
	EventType  string
	Details    string
	IssueKey   string
	Status     string
	Resolved   string
	WorkflowID string
	RunID      string
}

type NodeJiraIssue struct {
	IssueKey string
	Status   string
	URL      string
}

// ticketSettings is now defined in the history module
// This type alias maintains backward compatibility
type ticketSettings = history.TicketSettings
