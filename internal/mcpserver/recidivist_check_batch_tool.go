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

// recidivistCheckBatchTool is the MCP tool descriptor for recidivist_check_batch.
var recidivistCheckBatchTool = &mcp.Tool{
	Name:        "recidivist_check_batch",
	Description: "Check recidivist status for multiple nodes in one request. Request: identifiers (required), identifier_type (hostname|serial|auto), cluster_id, time_window (e.g. 72h, 7d), total_failure_threshold, repeat_failure_threshold. Response: results object keyed by identifier, each value is the same shape as recidivist_check. Requires recidivism module to be loaded.",
}

// RecidivistCheckBatchParams is the MCP request for the recidivist_check_batch tool.
type RecidivistCheckBatchParams struct {
	// Identifiers is the list of node identifiers (e.g. hostnames or serials). Required.
	Identifiers []string `json:"identifiers" jsonschema:"List of node identifiers (hostnames or serials). Required."`
	// IdentifierType specifies how to interpret each identifier: hostname, serial, or auto (default).
	IdentifierType string `json:"identifier_type,omitempty" jsonschema:"How to interpret identifiers: hostname, serial, or auto"`
	// ClusterID defines the cluster scope. Required in multi-cluster deployments.
	ClusterID string `json:"cluster_id,omitempty" jsonschema:"Cluster scope for multi-cluster deployments"`
	// TimeWindow sets the lookback duration for recidivism (e.g. 72h, 7d). Uses module default if empty.
	TimeWindow string `json:"time_window,omitempty" jsonschema:"Lookback duration (e.g. 72h, 7d)"`
	// TotalFailureThreshold: if there are at least this many failures within TimeWindow, is_recidivist is true (real backend only).
	TotalFailureThreshold *int `json:"total_failure_threshold,omitempty" jsonschema:"Threshold for total failures in time window"`
	// RepeatFailureThreshold: if there are at least this many failures of the same triage class within TimeWindow, is_recidivist is true (real backend only).
	RepeatFailureThreshold *int `json:"repeat_failure_threshold,omitempty" jsonschema:"Threshold for same triage class failures in time window"`
}

// RecidivistCheckBatchResult is the MCP response for recidivist_check_batch.
// Results keyed by identifier; each value is the same status shape as recidivist_check (REST: results object).
type RecidivistCheckBatchResult struct {
	Results map[string]RecidivistCheckResult `json:"results"`
}

// handleRecidivistCheckBatch returns the MCP tool handler for "recidivist_check_batch". The returned handler uses checker when non-nil (one Check per identifier; first error fails the batch); when checker is nil returns ErrRecidivistBackendNotConfigured. Empty identifiers returns empty results without calling the checker.
func handleRecidivistCheckBatch(checker RecidivismChecker) func(context.Context, *mcp.CallToolRequest, *RecidivistCheckBatchParams) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, req *mcp.CallToolRequest, params *RecidivistCheckBatchParams) (*mcp.CallToolResult, any, error) {
		if len(params.Identifiers) == 0 {
			return jsonToolResult(RecidivistCheckBatchResult{Results: map[string]RecidivistCheckResult{}})
		}
		if checker == nil {
			return nil, nil, ErrRecidivistBackendNotConfigured
		}
		results := make(map[string]RecidivistCheckResult, len(params.Identifiers))
		single := RecidivistCheckParams{
			IdentifierType:         params.IdentifierType,
			ClusterID:              params.ClusterID,
			TimeWindow:             params.TimeWindow,
			TotalFailureThreshold:  params.TotalFailureThreshold,
			RepeatFailureThreshold: params.RepeatFailureThreshold,
		}
		for _, id := range params.Identifiers {
			single.Identifier = id
			result, err := checker.Check(ctx, &single)
			if err != nil {
				return nil, nil, err
			}
			results[id] = result
		}
		return jsonToolResult(RecidivistCheckBatchResult{Results: results})
	}
}
