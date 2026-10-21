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

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// nodeHistoryBatchTool is the MCP tool descriptor for node_history_batch.
var nodeHistoryBatchTool = &mcp.Tool{
	Name:        "node_history_batch",
	Description: "Get node history for multiple nodes in one request. Request: identifiers (required), identifier_type (hostname|serial|auto), lookback_days (default 7), cluster_id, include_tickets (default false), include_diagnostics (default false), include_failure_details (default false), as_of_time (optional ISO 8601 timestamp: history as of this time). Response: results and errors (partial success). Requires history module to be loaded.",
}

// NodeHistoryBatchParams is the MCP request for the node_history_batch tool.
type NodeHistoryBatchParams struct {
	// Identifiers is the list of node identifiers (hostnames or serials). Required.
	Identifiers []string `json:"identifiers" jsonschema:"List of node identifiers. Required."`
	// IdentifierType specifies how to interpret each identifier: hostname, serial, or auto (default).
	IdentifierType string `json:"identifier_type,omitempty" jsonschema:"How to interpret identifiers: hostname, serial, or auto"`
	// LookbackDays is the number of days to look back. Default 7.
	LookbackDays *int `json:"lookback_days,omitempty" jsonschema:"Number of days to look back"`
	// ClusterID filters by cluster.
	ClusterID string `json:"cluster_id,omitempty" jsonschema:"Filter by cluster"`
	// IncludeTickets includes ticket information. Default false.
	IncludeTickets *bool `json:"include_tickets,omitempty" jsonschema:"Include ticket information"`
	// IncludeDiagnostics includes diagnostic results. Default false.
	IncludeDiagnostics *bool `json:"include_diagnostics,omitempty" jsonschema:"Include diagnostic results"`
	// IncludeFailureDetails includes raw failure data from the DB in each result. Default false.
	IncludeFailureDetails *bool `json:"include_failure_details,omitempty" jsonschema:"Include raw failure data from DB"`
	// AsOfTime is an optional ISO 8601 timestamp: return history as of this time.
	AsOfTime string `json:"as_of_time,omitempty" jsonschema:"Optional ISO 8601 timestamp; history as of this time"`
}

// NodeHistoryBatchResultItem is one successful result in the batch response.
type NodeHistoryBatchResultItem struct {
	Identifier     string            `json:"identifier"`
	IdentifierType string            `json:"identifier_type"` // "hostname" or "serial" after resolution
	Data           NodeHistoryResult `json:"data"`
}

// NodeHistoryBatchErrorItem is one error entry in the batch response.
type NodeHistoryBatchErrorItem struct {
	Identifier string `json:"identifier"`
	Error      string `json:"error"`
}

// NodeHistoryBatchResult is the MCP response for node_history_batch.
type NodeHistoryBatchResult struct {
	Results []NodeHistoryBatchResultItem `json:"results"`
	Errors  []NodeHistoryBatchErrorItem  `json:"errors"`
}

// handleNodeHistoryBatch returns the MCP tool handler for "node_history_batch". When adapter is non-nil, uses the history module per identifier; otherwise returns ErrNodeHistoryBackendNotConfigured. Partial success: failed identifiers go to errors.
func handleNodeHistoryBatch(adapter nodeHistoryAdapter) func(context.Context, *mcp.CallToolRequest, *NodeHistoryBatchParams) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, req *mcp.CallToolRequest, params *NodeHistoryBatchParams) (*mcp.CallToolResult, any, error) {
		out := NodeHistoryBatchResult{
			Results: nil,
			Errors:  nil,
		}
		if len(params.Identifiers) == 0 {
			return jsonToolResult(out)
		}
		if adapter == nil {
			return nil, nil, ErrNodeHistoryBackendNotConfigured
		}
		results := make([]NodeHistoryBatchResultItem, 0, len(params.Identifiers))
		errors := make([]NodeHistoryBatchErrorItem, 0)
		single := NodeHistoryParams{
			IdentifierType:        params.IdentifierType,
			LookbackDays:          params.LookbackDays,
			ClusterID:             params.ClusterID,
			IncludeTickets:        params.IncludeTickets,
			IncludeDiagnostics:    params.IncludeDiagnostics,
			IncludeFailureDetails: params.IncludeFailureDetails,
			AsOfTime:              params.AsOfTime,
		}
		for _, id := range params.Identifiers {
			single.Identifier = id
			data, err := adapter.GetNodeHistory(ctx, &single)
			if err != nil {
				errors = append(errors, NodeHistoryBatchErrorItem{Identifier: id, Error: err.Error()})
				continue
			}
			idType := single.IdentifierType
			if idType == "" || idType == IdentifierTypeAuto {
				idType = IdentifierTypeHostname
			}
			results = append(results, NodeHistoryBatchResultItem{
				Identifier:     id,
				IdentifierType: idType,
				Data:           data,
			})
		}
		out.Results = results
		out.Errors = errors
		return jsonToolResult(out)
	}
}
