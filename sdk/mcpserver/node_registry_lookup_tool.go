// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"errors"
	"net/url"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

type nodeRegistryReader interface {
	GetNodeCtx(context.Context, string) (*noderegistry.DatacenterNode, error)
	GetNodeByHostnameCtx(context.Context, string, string) (*noderegistry.DatacenterNode, error)
	Nodes(context.Context, url.Values) (noderegistry.NodesPage, error)
}

var nodeRegistryLookupTool = &mcp.Tool{
	Name:        "node_registry_lookup",
	Description: "Get the latest matching node registry record, including system identifiers and sync status. Supply exactly one of hostname or datacenter_node_id.",
}

type nodeRegistryLookupParams struct {
	Hostname         string `json:"hostname,omitempty" jsonschema:"Hostname to look up. Supply exactly one identifier."`
	DatacenterNodeID string `json:"datacenter_node_id,omitempty" jsonschema:"Datacenter node ID to look up. Supply exactly one identifier."`
}

func handleNodeRegistryLookup(registry nodeRegistryReader) mcp.ToolHandlerFor[*nodeRegistryLookupParams, any] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, params *nodeRegistryLookupParams) (*mcp.CallToolResult, any, error) {
		if params == nil {
			params = &nodeRegistryLookupParams{}
		}
		var node *noderegistry.DatacenterNode
		var err error
		switch {
		case params.Hostname != "" && params.DatacenterNodeID == "":
			node, err = registry.GetNodeByHostnameCtx(ctx, "", params.Hostname)
		case params.DatacenterNodeID != "" && params.Hostname == "":
			node, err = registry.GetNodeCtx(ctx, params.DatacenterNodeID)
		default:
			return nil, nil, errors.New("provide exactly one of hostname or datacenter_node_id")
		}
		if err != nil {
			return nil, nil, err
		}
		return jsonToolResult(node)
	}
}
