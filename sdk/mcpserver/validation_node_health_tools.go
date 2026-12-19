// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"errors"
	"net/url"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
)

const validationNodeHealthHistoryDefaultLimit = 100

var validationNodeHealthHistoryTool = &mcp.Tool{
	Name: "validation_node_health_history",
	Description: "Get the node health marks of the tenant, oldest first. A mark is a pass or fail decision about a node, made by a validation workflow script after it tests the node. " +
		"Remediation Orchestrator does not make marks from test results by itself. Other Remediation Orchestrator instances copy the marks, and use them to send a node to production or to break-fix. " +
		"health is passed, failed or reset. reset removes the current mark of the node, for example before the node is tested again. The latest record of a node gives its current mark. " +
		"Nodes are identified by datacenter_node_id, not by hostname. reason is absent when the script gave no reason. " +
		"Only an instance whose scripts record marks has records. An instance that copies marks from another instance has no records here. " +
		"The tool has no node filter. To get all records, start without offset_id. Then send next_offset_id of each page as offset_id. " +
		"When has_more is false, no more records exist and next_offset_id is null.",
}

type ValidationNodeHealthHistoryParams struct {
	OffsetID int64 `json:"offset_id,omitempty" jsonschema:"Return only the records with an id greater than this value. Send next_offset_id of the previous page. Default 0."`
	Limit    *int  `json:"limit,omitempty" jsonschema:"Number of records on one page, from 1 to 1000. Default 100."`
}

// ValidationNodeHealthHistoryResult is one page of node health history
// records. NextOffsetID is nil when no more records exist.
type ValidationNodeHealthHistoryResult struct {
	Data         []*results.NodeHealthHistory `json:"data"`
	HasMore      bool                         `json:"has_more"`
	NextOffsetID *int64                       `json:"next_offset_id"`
}

// handleValidationNodeHealthHistory returns the MCP tool handler for
// validation_node_health_history. It reads the same data as
// GET /api/v1/screen-test/node-health-history, with a smaller default limit.
func handleValidationNodeHealthHistory(reader validationReader) func(context.Context, *mcp.CallToolRequest, *ValidationNodeHealthHistoryParams) (*mcp.CallToolResult, any, error) {
	return func(ctx context.Context, req *mcp.CallToolRequest, params *ValidationNodeHealthHistoryParams) (*mcp.CallToolResult, any, error) {
		if params == nil {
			params = &ValidationNodeHealthHistoryParams{}
		}
		if params.OffsetID < 0 {
			return nil, nil, errors.New("offset_id must be 0 or more")
		}
		query := url.Values{}
		if params.OffsetID != 0 {
			query.Set("offsetId", strconv.FormatInt(params.OffsetID, 10))
		}
		limit := validationNodeHealthHistoryDefaultLimit
		if params.Limit != nil {
			limit = *params.Limit
		}
		query.Set("limit", strconv.Itoa(limit))
		page, err := reader.NodeHealthHistory(ctx, query)
		if err != nil {
			return nil, nil, err
		}
		result := ValidationNodeHealthHistoryResult{Data: page.Data, HasMore: page.HasMore}
		if page.HasMore {
			result.NextOffsetID = &page.NextOffsetID
		}
		return jsonToolResult(result)
	}
}
