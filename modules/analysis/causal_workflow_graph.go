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
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/causalgraph"
)

type CausalWorkflowRef struct {
	WorkflowRunID int64      `json:"workflow_run_id"`
	WorkflowID    string     `json:"workflow_id"`
	RunID         string     `json:"run_id"`
	ScriptName    string     `json:"script_name"`
	WorkflowName  string     `json:"workflow_name,omitempty"`
	Status        string     `json:"status"`
	StartedAt     time.Time  `json:"started_at"`
	CompletedAt   *time.Time `json:"completed_at,omitempty"`
	Rebuilt       bool       `json:"rebuilt"`
}

type CausalWorkflowGraph struct {
	Workflow    CausalWorkflowRef `json:"workflow"`
	NodeDetails any               `json:"node_details,omitempty"`
	Graph       CausalGraph       `json:"graph"`
	Subgraphs   CausalSubgraphs   `json:"subgraphs,omitempty"`
}

type CausalGraph struct {
	Nodes []CausalGraphNode `json:"nodes"`
	Edges []CausalGraphEdge `json:"edges"`
}

type CausalGraphEdge struct {
	FromSeq  int    `json:"from_seq"`
	EdgeType string `json:"edge_type"`
	ToSeq    int    `json:"to_seq"`
}

type CausalGraphNode struct {
	SeqID           int    `json:"seq"`
	ReturnSeqID     *int   `json:"return_seq,omitempty"`
	Role            string `json:"role"`
	Function        string `json:"function"`
	InferredOutcome string `json:"inferred_outcome"`
	Summary         string `json:"summary,omitempty"`
	SubgraphRef     string `json:"subgraph_ref,omitempty"`
	Args            any    `json:"args,omitempty"`
	ReturnDetail    any    `json:"return,omitempty"`
}

type CausalSubgraphs map[string]CausalSubgraph

type CausalSubgraph struct {
	Kind      string            `json:"kind"`
	ParentRef string            `json:"parent_ref"`
	AgentRun  AgentRunRef       `json:"agent_run"`
	Nodes     []CausalGraphNode `json:"nodes"`
	Edges     []CausalGraphEdge `json:"edges"`
}

type AgentRunRef struct {
	ID                 int64      `json:"id"`
	WorkflowID         string     `json:"workflow_id"`
	RunID              string     `json:"run_id"`
	Label              string     `json:"label"`
	Status             string     `json:"status"`
	CurrentIteration   int        `json:"current_iteration"`
	WaitingForApproval bool       `json:"waiting_for_approval"`
	LastError          *string    `json:"last_error,omitempty"`
	StartedAt          time.Time  `json:"started_at"`
	CompletedAt        *time.Time `json:"completed_at,omitempty"`
	ElapsedSeconds     *int64     `json:"elapsed_seconds,omitempty"`
	FinalChoice        *string    `json:"final_choice,omitempty"`
	FinalDescription   *string    `json:"final_description,omitempty"`
	TotalErrors        *int       `json:"total_errors,omitempty"`
}

func (mod *Module) buildCausalWorkflowGraph(ctx context.Context, workflowRunID int64) (CausalWorkflowGraph, error) {
	if mod.causalGraphBuilder == nil {
		return CausalWorkflowGraph{}, fmt.Errorf("causalgraph module is not configured")
	}
	result, err := mod.causalGraphBuilder.Build(ctx, workflowRunID)
	if err != nil {
		return CausalWorkflowGraph{}, err
	}
	return makeCausalWorkflowGraph(result), nil
}

func makeCausalWorkflowGraph(result causalgraph.CausalGraphResult) CausalWorkflowGraph {
	graph := causalWorkflowGraph(result.Graph)
	subgraphs := causalWorkflowSubgraphs(result.Graph.Subgraphs)
	return CausalWorkflowGraph{
		Workflow:    workflowRef(result.Metadata),
		NodeDetails: workflowNodeDetails(result.Metadata),
		Graph:       graph,
		Subgraphs:   subgraphs,
	}
}

func workflowRef(meta causalgraph.CausalGraphMetadata) CausalWorkflowRef {
	return CausalWorkflowRef{
		WorkflowRunID: meta.WorkflowRunID,
		WorkflowID:    meta.WorkflowID,
		RunID:         meta.RunID,
		ScriptName:    meta.ScriptName,
		WorkflowName:  meta.WorkflowName,
		Status:        meta.WorkflowStatus,
		StartedAt:     meta.StartedAt,
		CompletedAt:   meta.CompletedAt,
		Rebuilt:       meta.Rebuilt,
	}
}

func workflowNodeDetails(meta causalgraph.CausalGraphMetadata) any {
	if len(meta.ExecutionMetadata) == 0 {
		return nil
	}

	var root map[string]any
	if err := json.Unmarshal(meta.ExecutionMetadata, &root); err != nil {
		return nil
	}
	for _, path := range [][]string{
		{"function_args", "positional", "node"},
		{"function_args", "positional", "node_group"},
		{"function_args", "positional", "nodes"},
	} {
		if value := nestedValue(root, path...); value != nil {
			return value
		}
	}
	return nil
}

func nestedValue(root any, path ...string) any {
	current := root
	for _, key := range path {
		next, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = next[key]
		if current == nil {
			return nil
		}
	}
	return current
}

func causalWorkflowGraph(graph causalgraph.CausalGraph) CausalGraph {
	nodes := sortedNodes(graph.Nodes)
	return CausalGraph{
		Nodes: nodes,
		Edges: sortedGraphEdges(graph.Edges),
	}
}

func sortedNodes(nodes []causalgraph.CausalGraphNode) []CausalGraphNode {
	bySeq := make(map[int]causalgraph.CausalGraphNode, len(nodes))
	for _, node := range nodes {
		bySeq[node.SeqID] = node
	}
	seqs := make([]int, 0, len(bySeq))
	for seq := range bySeq {
		seqs = append(seqs, seq)
	}
	sort.Ints(seqs)

	out := make([]CausalGraphNode, 0, len(seqs))
	for _, seq := range seqs {
		out = append(out, graphNode(bySeq[seq]))
	}
	return out
}

func graphNode(node causalgraph.CausalGraphNode) CausalGraphNode {
	return CausalGraphNode{
		SeqID:           node.SeqID,
		ReturnSeqID:     node.ReturnSeqID,
		Role:            node.Role,
		Function:        node.Function,
		InferredOutcome: node.InferredOutcome,
		Summary:         node.Summary,
		SubgraphRef:     node.SubgraphRef,
		Args:            jsonDetail(node.ArgsDetail),
		ReturnDetail:    jsonDetail(node.ReturnDetail),
	}
}

func causalWorkflowSubgraphs(subgraphs map[string]causalgraph.CausalSubgraph) CausalSubgraphs {
	if len(subgraphs) == 0 {
		return nil
	}
	refs := make([]string, 0, len(subgraphs))
	for ref := range subgraphs {
		refs = append(refs, ref)
	}
	sort.Strings(refs)

	out := make(CausalSubgraphs, len(subgraphs))
	for _, ref := range refs {
		subgraph := subgraphs[ref]
		out[ref] = CausalSubgraph{
			Kind:      subgraph.Kind,
			ParentRef: fmt.Sprintf("node:%d", subgraph.ParentSeq),
			AgentRun:  agentRunRef(subgraph.AgentRun),
			Nodes:     sortedNodes(subgraph.Nodes),
			Edges:     sortedGraphEdges(subgraph.Edges),
		}
	}
	return out
}

func sortedGraphEdges(edges []causalgraph.CausalEdge) []CausalGraphEdge {
	edges = append([]causalgraph.CausalEdge(nil), edges...)
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].FromSeq != edges[j].FromSeq {
			return edges[i].FromSeq < edges[j].FromSeq
		}
		if edges[i].ToSeq != edges[j].ToSeq {
			return edges[i].ToSeq < edges[j].ToSeq
		}
		return edges[i].EdgeType < edges[j].EdgeType
	})

	out := make([]CausalGraphEdge, 0, len(edges))
	for _, edge := range edges {
		out = append(out, CausalGraphEdge{
			FromSeq:  edge.FromSeq,
			EdgeType: edge.EdgeType,
			ToSeq:    edge.ToSeq,
		})
	}
	return out
}

func agentRunRef(run causalgraph.AgentRunReference) AgentRunRef {
	return AgentRunRef{
		ID:                 run.ID,
		WorkflowID:         run.WorkflowID,
		RunID:              run.RunID,
		Label:              run.Label,
		Status:             run.Status,
		CurrentIteration:   run.CurrentIteration,
		WaitingForApproval: run.WaitingForApproval,
		LastError:          run.LastError,
		StartedAt:          run.StartedAt,
		CompletedAt:        run.CompletedAt,
		ElapsedSeconds:     run.ElapsedSeconds,
		FinalChoice:        run.FinalChoice,
		FinalDescription:   run.FinalDescription,
		TotalErrors:        run.TotalErrors,
	}
}

func jsonDetail(raw string) any {
	if raw == "" {
		return nil
	}

	var out any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return raw
	}
	return parseNestedJSONStrings(out)
}

func parseNestedJSONStrings(value any) any {
	switch typed := value.(type) {
	case string:
		trimmed := strings.TrimSpace(typed)
		if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
			return typed
		}
		var out any
		if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
			return typed
		}
		return parseNestedJSONStrings(out)
	case []any:
		for i, item := range typed {
			typed[i] = parseNestedJSONStrings(item)
		}
		return typed
	case map[string]any:
		for key, item := range typed {
			typed[key] = parseNestedJSONStrings(item)
		}
		return typed
	default:
		return value
	}
}
