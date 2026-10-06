// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package analysis

import (
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/causalgraph"
)

func TestMakeCausalWorkflowGraph(t *testing.T) {
	now := time.Date(2026, 4, 30, 12, 0, 0, 0, time.UTC)
	graph := causalgraph.CausalGraph{
		Nodes: []causalgraph.CausalGraphNode{
			{SeqID: 20, Function: "run_healthcheck", Role: causalgraph.RoleValidation, InferredOutcome: causalgraph.InferredOutcomeFail, ReturnDetail: `"[{\"signature\":\"INVALID_INFINIBAND_PORT_STATUS\"}]"`},
			{SeqID: 1, Function: "break_fix_entry", Role: causalgraph.RoleTrigger, InferredOutcome: causalgraph.InferredOutcomeSuccess, ArgsDetail: `[{"node_id":"node-1","cluster_id":"cluster-1"}]`},
			{SeqID: 10, Function: "try_power_on_and_return", Role: causalgraph.RoleFix, InferredOutcome: causalgraph.InferredOutcomeSuccess, Summary: "powered on"},
		},
		Edges: []causalgraph.CausalEdge{
			{FromSeq: 10, ToSeq: 20, EdgeType: causalgraph.EdgeValidatedBy},
			{FromSeq: 1, ToSeq: 10, EdgeType: causalgraph.EdgeAttempted},
		},
	}

	out := makeCausalWorkflowGraph(causalgraph.CausalGraphResult{
		Metadata: causalgraph.CausalGraphMetadata{
			WorkflowRunID:     123,
			WorkflowID:        "wf",
			RunID:             "run",
			ScriptName:        "break_fix.star",
			WorkflowName:      "break_fix_entry",
			WorkflowStatus:    "COMPLETED",
			StartedAt:         now,
			ExecutionMetadata: []byte(`{"function_args":{"positional":{"node":{"node_id":"node-1","cluster_id":"cluster-1"}}}}`),
		},
		Graph: graph,
	})

	if out.Workflow.WorkflowRunID != 123 {
		t.Fatalf("WorkflowRunID = %d, want 123", out.Workflow.WorkflowRunID)
	}
	nodeDetails, ok := out.NodeDetails.(map[string]any)
	if !ok {
		t.Fatalf("NodeDetails = %T, want map[string]any", out.NodeDetails)
	}
	if nodeDetails["node_id"] != "node-1" {
		t.Fatalf("node_id = %v, want node-1", nodeDetails["node_id"])
	}
	if out.Graph.Nodes[0].SeqID != 1 || out.Graph.Nodes[2].SeqID != 20 {
		t.Fatalf("nodes = %#v, want sorted by sequence", out.Graph.Nodes)
	}
	if edge := out.Graph.Edges[1]; edge.EdgeType != causalgraph.EdgeValidatedBy || edge.FromSeq != 10 || edge.ToSeq != 20 {
		t.Fatalf("edge = %#v, want sorted 10 -> 20 %q edge", edge, causalgraph.EdgeValidatedBy)
	}
	if fixNode := graphNodeBySeq(t, out.Graph.Nodes, 10); fixNode.Summary != "powered on" {
		t.Fatalf("summary = %q, want powered on", fixNode.Summary)
	}
	node := graphNodeBySeq(t, out.Graph.Nodes, 20)
	returnDetail, ok := node.ReturnDetail.([]any)
	if !ok || len(returnDetail) != 1 {
		t.Fatalf("return detail = %#v, want parsed nested JSON array", node.ReturnDetail)
	}
	first, ok := returnDetail[0].(map[string]any)
	if !ok || first["signature"] != "INVALID_INFINIBAND_PORT_STATUS" {
		t.Fatalf("first return detail = %#v, want parsed recommendation object", returnDetail[0])
	}
}

func TestMakeCausalWorkflowGraphKeepsAgentSubgraphsSeparate(t *testing.T) {
	startedAt := time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC)
	choice := "ISSUE_FOUND"
	result := makeCausalWorkflowGraph(causalgraph.CausalGraphResult{
		Metadata: causalgraph.CausalGraphMetadata{WorkflowRunID: 123, WorkflowID: "wf", RunID: "run", ScriptName: "break_fix.star", WorkflowStatus: "COMPLETED", StartedAt: startedAt},
		Graph: causalgraph.CausalGraph{
			Nodes: []causalgraph.CausalGraphNode{
				{SeqID: 1, Function: "entry", Role: causalgraph.RoleTrigger, InferredOutcome: causalgraph.InferredOutcomeSuccess},
				{SeqID: 10, Function: "agent.execute", Role: causalgraph.RoleDiagnosis, InferredOutcome: causalgraph.InferredOutcomeSuccess, SubgraphRef: "agent_run:7"},
			},
			Subgraphs: map[string]causalgraph.CausalSubgraph{
				"agent_run:7": {
					Kind:      "agent_run",
					ParentSeq: 10,
					AgentRun:  causalgraph.AgentRunReference{ID: 7, WorkflowID: "agent-wf", RunID: "agent-run", Label: "diagnostic", Status: "COMPLETED", StartedAt: startedAt, FinalChoice: &choice},
					Nodes: []causalgraph.CausalGraphNode{
						{SeqID: 2, Function: "agent.tool.check_ib", Role: causalgraph.RoleAction, InferredOutcome: causalgraph.InferredOutcomeSuccess, ReturnDetail: `{"tool_output":"mlx5_4 down"}`},
					},
				},
			},
		},
	})

	if parent := graphNodeBySeq(t, result.Graph.Nodes, 10); parent.SubgraphRef != "agent_run:7" {
		t.Fatalf("parent SubgraphRef = %q, want agent_run:7", parent.SubgraphRef)
	}
	subgraph, ok := result.Subgraphs["agent_run:7"]
	if !ok {
		t.Fatalf("missing agent_run:7 subgraph")
	}
	if len(result.Graph.Nodes) != 2 || subgraph.ParentRef != "node:10" {
		t.Fatalf("graph/subgraph projection leaked agent internals: graph=%#v subgraph=%#v", result.Graph, subgraph)
	}
	if len(subgraph.Nodes) != 1 || subgraph.Nodes[0].Function != "agent.tool.check_ib" {
		t.Fatalf("subgraph nodes = %#v, want agent tool node", subgraph.Nodes)
	}
}

func graphNodeBySeq(t *testing.T, nodes []CausalGraphNode, seq int) CausalGraphNode {
	t.Helper()
	for _, node := range nodes {
		if node.SeqID == seq {
			return node
		}
	}
	t.Fatalf("missing graph node with seq %d", seq)
	return CausalGraphNode{}
}
