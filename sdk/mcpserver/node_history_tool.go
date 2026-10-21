// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mcpserver

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ErrNodeHistoryBackendNotConfigured is returned when node_history or node_history_batch is called but no adapter was set (e.g. history module not loaded).
var ErrNodeHistoryBackendNotConfigured = errors.New("node history backend not configured")

// Default lookback for node history (used when lookback_days is omitted).
const defaultLookbackDays = 7

// nodeHistoryTool is the MCP tool descriptor for node_history.
var nodeHistoryTool = &mcp.Tool{
	Name:        "node_history",
	Description: "Get node history (breakfix and state events for a single node). Request: identifier (required), identifier_type (hostname|serial|auto), lookback_days (default 7), cluster_id (optional; omit to search all clusters), include_tickets (default false), include_diagnostics (default false), include_failure_details (default false), as_of_time (optional ISO 8601 timestamp: history as of this time). Response: host_name, serial_number, cluster_id, current_state, history_window, events, summary, recent_tickets, hostname_history. Requires history module to be loaded.",
}

// NodeHistoryParams is the MCP request for the node_history tool.
type NodeHistoryParams struct {
	// Identifier is the node identifier (hostname or serial). Required.
	Identifier string `json:"identifier" jsonschema:"Node identifier (hostname or serial). Required."`
	// IdentifierType specifies how to interpret the identifier: hostname, serial, or auto (default).
	IdentifierType string `json:"identifier_type,omitempty" jsonschema:"How to interpret identifier: hostname, serial, or auto"`
	// LookbackDays is the number of days to look back. Default 7.
	LookbackDays *int `json:"lookback_days,omitempty" jsonschema:"Number of days to look back"`
	// ClusterID filters by cluster.
	ClusterID string `json:"cluster_id,omitempty" jsonschema:"Filter by cluster"`
	// IncludeTickets includes ticket information in the response. Default false.
	IncludeTickets *bool `json:"include_tickets,omitempty" jsonschema:"Include ticket information"`
	// IncludeDiagnostics includes diagnostic results. Default false.
	IncludeDiagnostics *bool `json:"include_diagnostics,omitempty" jsonschema:"Include diagnostic results"`
	// IncludeFailureDetails includes raw failure data from the DB in the response. Default false.
	IncludeFailureDetails *bool `json:"include_failure_details,omitempty" jsonschema:"Include raw failure data from DB"`
	// AsOfTime is an optional ISO 8601 timestamp: return history as of this time.
	AsOfTime string `json:"as_of_time,omitempty" jsonschema:"Optional ISO 8601 timestamp; history as of this time"`
}

// NodeHistoryHistoryWindow describes the returned event range: first_seen and last_seen are from the actual events (empty if no events).
type NodeHistoryHistoryWindow struct {
	FirstSeen    string `json:"first_seen"`    // RFC3339; time of first event in the response (empty if no events)
	LastSeen     string `json:"last_seen"`     // RFC3339; time of last event in the response (empty if no events)
	LookbackDays int    `json:"lookback_days"` // requested lookback (days) used for the query
}

// NodeHistorySummary is the summary stats for the history window.
type NodeHistorySummary struct {
	// TotalBreakfixEntries is the count of ENTERED_BREAKFIX events in the window (not "repeated failures").
	TotalBreakfixEntries int     `json:"total_breakfix_entries"`
	TimeInBreakfixHours  float64 `json:"time_in_breakfix_hours"`
	IsRecidivist         bool    `json:"is_recidivist"`
}

// NodeHistoryRecentTicket is a recent ticket reference (included when include_tickets is true).
type NodeHistoryRecentTicket struct {
	ID     string `json:"id"`     // ticket number, e.g. from history record Tags["ticket"]
	Status string `json:"status"` // e.g. OPEN/CLOSED, from Tags["status"]
}

// NodeHistoryHostnameEntry is one entry in hostname history for a serial.
type NodeHistoryHostnameEntry struct {
	Hostname  string `json:"hostname"`
	FirstSeen string `json:"first_seen"` // RFC3339
	LastSeen  string `json:"last_seen"`  // RFC3339
}

// NodeHistoryDiagnosticEntry is one diagnostic result (included when include_diagnostics is true).
type NodeHistoryDiagnosticEntry struct {
	Timestamp string `json:"timestamp"` // RFC3339
	Type      string `json:"type"`
	Result    string `json:"result"`
}

// NodeHistoryFailureDetail is one raw failure record from the DB (included when include_failure_details is true).
type NodeHistoryFailureDetail struct {
	ID          int               `json:"id,omitempty"`
	OccurredAt  string            `json:"occurred_at"` // RFC3339; same as history.NodeHistory.OccurredAt
	EventType   string            `json:"event_type"`  // e.g. ENTERED_BREAKFIX; same as history.NodeHistory.EventType
	Hostname    string            `json:"hostname,omitempty"`
	ClusterID   string            `json:"cluster_id,omitempty"`
	WorkflowID  string            `json:"workflow_id,omitempty"`
	RunID       string            `json:"run_id,omitempty"`
	BreakfixID  int               `json:"breakfix_id,omitempty"`
	TriageClass string            `json:"triage_class,omitempty"` // from tags["triage_class"]
	Reason      string            `json:"reason,omitempty"`       // from tags["reason"]
	Tags        map[string]string `json:"tags,omitempty"`         // raw tags from DB when include_failure_details is true
}

// NodeHistoryResult is the MCP response for node_history.
type NodeHistoryResult struct {
	HostName        string                       `json:"host_name"`
	SerialNumber    string                       `json:"serial_number,omitempty"`
	ClusterID       string                       `json:"cluster_id"`
	CurrentState    string                       `json:"current_state"`
	HistoryWindow   NodeHistoryHistoryWindow     `json:"history_window"`
	Events          []string                     `json:"events"`
	Summary         NodeHistorySummary           `json:"summary"`
	RecentTickets   []NodeHistoryRecentTicket    `json:"recent_tickets,omitempty"`
	Diagnostics     []NodeHistoryDiagnosticEntry `json:"diagnostics,omitempty"`     // present when include_diagnostics is true
	FailureDetails  []NodeHistoryFailureDetail   `json:"failure_details,omitempty"` // present when include_failure_details is true
	HostnameHistory []NodeHistoryHostnameEntry   `json:"hostname_history,omitempty"`
}

// handleNodeHistory returns the MCP tool handler for "node_history". When adapter is non-nil, uses the history module; otherwise returns ErrNodeHistoryBackendNotConfigured.
func handleNodeHistory(adapter nodeHistoryAdapter) func(context.Context, *mcp.CallToolRequest, *NodeHistoryParams) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, req *mcp.CallToolRequest, params *NodeHistoryParams) (*mcp.CallToolResult, any, error) {
		if adapter == nil {
			return nil, nil, ErrNodeHistoryBackendNotConfigured
		}
		result, err := adapter.GetNodeHistory(ctx, params)
		if err != nil {
			return nil, nil, err
		}
		return jsonToolResult(result)
	}
}
