// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	serverName    = "nro-read-flows"
	serverVersion = "0.1.0"

	defaultLookupWait = 45 * time.Second
	defaultWatchWait  = 15 * time.Second
	maxWait           = 120 * time.Second
)

// NodeLookupParams is the request of nro_node_lookup.
type NodeLookupParams struct {
	Node        string `json:"node" jsonschema:"The node's hostname, as the orchestrator's node registry knows it."`
	Question    string `json:"question,omitempty" jsonschema:"Optional. What you want to know about the node, in plain words. Empty gives the standard answer."`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"How long to wait for the answer before returning the run id instead (0 to 120, default 45)."`
}

// NodeWatchParams is the request of nro_node_watch.
type NodeWatchParams struct {
	Conditions  string `json:"conditions" jsonschema:"One or more conditions in plain words. Name each node, job and reservation exactly as it is called; say how often to check and when to give up if every minute and six hours do not fit."`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"How long to wait for an early end, such as a refusal, before returning the run id (0 to 120, default 15)."`
}

// FlowResultParams is the request of nro_flow_result.
type FlowResultParams struct {
	Flow        string `json:"flow" jsonschema:"Which flow the run belongs to: node_lookup or node_watch."`
	RunID       string `json:"run_id" jsonschema:"The run_id an earlier call returned."`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"How long to wait for the run to end (0 to 120, default 0)."`
}

var (
	nodeLookupTool = &mcp.Tool{
		Name: "nro_node_lookup",
		Description: "Look up one compute node through the Remediation Orchestrator: its Slurm state and reason, who set it and when, its jobs and reservations, and what further read-only checks on the node show. " +
			"Read-only: the orchestrator reads through Teleport with an identity that cannot change a host. Returns a verdict, a short answer, the facts and the Teleport session of every read; " +
			"if the lookup is still running when wait_seconds is over, returns its run_id for nro_flow_result.",
	}
	nodeWatchTool = &mcp.Tool{
		Name: "nro_node_watch",
		Description: "Ask the Remediation Orchestrator to wait until conditions on nodes, jobs, reservations or services hold, then report. Read-only. " +
			"Examples of conditions: \"Tell me when gpu-node-07 is drained and has no jobs left. Check every 2 minutes, stop after 6 hours.\" or " +
			"\"Let me know once gpu-node-12 is back in service, reservation maint-gpu12 is gone from it, and job 884213 has started. Give it 12 hours.\" " +
			"A watch runs for minutes to hours: this returns its run_id (or, if the text cannot be turned into checks, the refusal); fetch the report later with nro_flow_result.",
	}
	flowResultTool = &mcp.Tool{
		Name:        "nro_flow_result",
		Description: "Get the state of a node lookup or a watch started earlier and, once it ended, its result: the lookup's answer or the watch's report.",
	}
)

func jsonToolResult(v any) (*mcp.CallToolResult, any, error) {
	text, err := json.Marshal(v)
	if err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(text)}}}, nil, nil
}

func waitFor(seconds *int, fallback time.Duration) (time.Duration, error) {
	if seconds == nil {
		return fallback, nil
	}
	wait := time.Duration(*seconds) * time.Second
	if wait < 0 || wait > maxWait {
		return 0, errors.New("wait_seconds must be between 0 and 120")
	}
	return wait, nil
}

func handleNodeLookup(api *flowsClient) mcp.ToolHandlerFor[*NodeLookupParams, any] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, params *NodeLookupParams) (*mcp.CallToolResult, any, error) {
		node := strings.TrimSpace(params.Node)
		if node == "" {
			return nil, nil, errors.New("node is required")
		}
		wait, err := waitFor(params.WaitSeconds, defaultLookupWait)
		if err != nil {
			return nil, nil, err
		}
		runID, err := api.start(ctx, lookupFlow, map[string]any{"node": node, "question": strings.TrimSpace(params.Question)})
		if err != nil {
			return nil, nil, err
		}
		answer, err := api.await(ctx, lookupFlow, runID, wait)
		if err != nil {
			return nil, nil, err
		}
		return jsonToolResult(answer)
	}
}

func handleNodeWatch(api *flowsClient) mcp.ToolHandlerFor[*NodeWatchParams, any] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, params *NodeWatchParams) (*mcp.CallToolResult, any, error) {
		conditions := strings.TrimSpace(params.Conditions)
		if conditions == "" {
			return nil, nil, errors.New("conditions is required")
		}
		wait, err := waitFor(params.WaitSeconds, defaultWatchWait)
		if err != nil {
			return nil, nil, err
		}
		runID, err := api.start(ctx, watchFlow, map[string]any{"conditions": conditions})
		if err != nil {
			return nil, nil, err
		}
		answer, err := api.await(ctx, watchFlow, runID, wait)
		if err != nil {
			return nil, nil, err
		}
		return jsonToolResult(answer)
	}
}

func handleFlowResult(api *flowsClient) mcp.ToolHandlerFor[*FlowResultParams, any] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, params *FlowResultParams) (*mcp.CallToolResult, any, error) {
		f, err := flowByName(strings.TrimSpace(params.Flow))
		if err != nil {
			return nil, nil, err
		}
		runID := strings.TrimSpace(params.RunID)
		if runID == "" {
			return nil, nil, errors.New("run_id is required")
		}
		wait, err := waitFor(params.WaitSeconds, 0)
		if err != nil {
			return nil, nil, err
		}
		answer, err := api.await(ctx, f, runID, wait)
		if err != nil {
			return nil, nil, err
		}
		return jsonToolResult(answer)
	}
}

// newServer returns the MCP server with its three tools bound to one orchestrator.
func newServer(api *flowsClient) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: serverName, Version: serverVersion}, nil)
	mcp.AddTool(server, nodeLookupTool, handleNodeLookup(api))
	mcp.AddTool(server, nodeWatchTool, handleNodeWatch(api))
	mcp.AddTool(server, flowResultTool, handleFlowResult(api))
	return server
}
