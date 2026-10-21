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

// ErrRecidivistBackendNotConfigured is returned when recidivist_check or recidivist_check_batch is called but no adapter was set at server construction (e.g. registry had no recidivism module).
var ErrRecidivistBackendNotConfigured = errors.New("recidivist check backend not configured")

// RecidivismChecker is the interface for recidivism check (e.g. recidivism module).
// When set on the MCP server, recidivist_check and recidivist_check_batch use it; otherwise those tools return ErrRecidivistBackendNotConfigured.
type RecidivismChecker interface {
	Check(ctx context.Context, params *RecidivistCheckParams) (RecidivistCheckResult, error)
}

// IdentifierType specifies how to interpret the recidivist_check identifier.
// Values: "hostname", "serial", "auto" (auto tries hostname first, then serial).
const (
	IdentifierTypeHostname = "hostname"
	IdentifierTypeSerial   = "serial"
	IdentifierTypeAuto     = "auto"
)

// recidivistCheckTool is the MCP tool descriptor for recidivist_check. Used when registering the tool with the server.
// is_recidivist is computed from time_window + total_failure_threshold/repeat_failure_threshold. Response returns failure_count and failure_history so callers can apply their own threshold.
var recidivistCheckTool = &mcp.Tool{
	Name:        "recidivist_check",
	Description: "Check whether a node is a recidivist. Request: identifier (required), identifier_type (hostname|serial|auto), cluster_id, time_window (e.g. 72h, 7d), total_failure_threshold, repeat_failure_threshold. Response: cluster_id, failure_count, is_recidivist, recidivist_id_field, recidivist_id, time_window_duration, total_failure_threshold, failure_history, repeat_failure_threshold, repeat_class. Requires recidivism module to be loaded.",
}

// RecidivistCheckParams is the MCP request for the recidivist_check tool.
// Node identified by a single identifier with optional query-style parameters.
type RecidivistCheckParams struct {
	// Identifier is the node identifier (e.g. hostname or serial). Required.
	Identifier string `json:"identifier" jsonschema:"Node identifier (e.g. hostname or serial). Required."`
	// IdentifierType specifies how to interpret the identifier: hostname, serial, or auto (default).
	IdentifierType string `json:"identifier_type,omitempty" jsonschema:"How to interpret identifier: hostname, serial, or auto"`
	// ClusterID defines the cluster scope. Required in multi-cluster deployments.
	ClusterID string `json:"cluster_id,omitempty" jsonschema:"Cluster scope for multi-cluster deployments"`
	// TimeWindow sets the lookback duration for recidivism (e.g. 72h, 7d). Uses module default if empty. Used together with thresholds to compute is_recidivist.
	TimeWindow string `json:"time_window,omitempty" jsonschema:"Lookback duration (e.g. 72h, 7d)"`
	// TotalFailureThreshold: if there are at least this many failures (any class) within TimeWindow, is_recidivist is true.
	TotalFailureThreshold *int `json:"total_failure_threshold,omitempty" jsonschema:"Threshold for total failures in time window"`
	// RepeatFailureThreshold: if there are at least this many failures of the same triage class within TimeWindow, is_recidivist is true.
	RepeatFailureThreshold *int `json:"repeat_failure_threshold,omitempty" jsonschema:"Threshold for same triage class failures in time window"`
}

// FailureHistoryEntry is one entry in the recidivist check failure history.
type FailureHistoryEntry struct {
	Timestamp   string `json:"timestamp"` // RFC3339
	TriageClass string `json:"triage_class"`
}

// RecidivistCheckResult is the MCP response for recidivist_check.
// is_recidivist is computed from time_window and the request thresholds; failure_count and failure_history are raw data in the time window so callers can apply their own threshold.
type RecidivistCheckResult struct {
	ClusterID              string                `json:"cluster_id"`
	FailureCount           int                   `json:"failure_count"`
	IsRecidivist           bool                  `json:"is_recidivist"`
	RecidivistIDField      string                `json:"recidivist_id_field"`
	RecidivistID           string                `json:"recidivist_id"`
	TimeWindowDuration     string                `json:"time_window_duration"`
	TotalFailureThreshold  int                   `json:"total_failure_threshold"`
	FailureHistory         []FailureHistoryEntry `json:"failure_history"`
	RepeatFailureThreshold int                   `json:"repeat_failure_threshold"`
	RepeatClass            string                `json:"repeat_class"`
}

// handleRecidivistCheck returns the MCP tool handler for "recidivist_check". The returned handler calls checker.Check when checker is non-nil; otherwise it returns ErrRecidivistBackendNotConfigured.
func handleRecidivistCheck(checker RecidivismChecker) func(context.Context, *mcp.CallToolRequest, *RecidivistCheckParams) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, req *mcp.CallToolRequest, params *RecidivistCheckParams) (*mcp.CallToolResult, any, error) {
		if checker == nil {
			return nil, nil, ErrRecidivistBackendNotConfigured
		}
		result, err := checker.Check(ctx, params)
		if err != nil {
			return nil, nil, err
		}
		return jsonToolResult(result)
	}
}
