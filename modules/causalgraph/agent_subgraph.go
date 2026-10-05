// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package causalgraph

import (
	"context"
	"fmt"
	"time"
)

const agentSubgraphKind = "agent_run"

type agentRunRecord struct {
	AgentRunReference
	Messages  []agentMessageRecord
	ToolCalls []agentToolCallRecord
}

type agentMessageRecord struct {
	SequenceID int
	Iteration  int
	Role       string
	Content    string
	CreatedAt  time.Time
}

type agentToolCallRecord struct {
	SequenceID int
	Iteration  int
	ToolName   string
	ToolInput  *string
	ToolOutput *string
	Error      *string
	DurationMs *int
	CreatedAt  time.Time
}

type agentTimelineItem struct {
	seq       int
	createdAt time.Time
	iteration int
	toolCall  *agentToolCallRecord
	messages  agentToolCallMessages
}

type agentToolCallMessages struct {
	Assistant *agentMessageRecord
	User      *agentMessageRecord
}

type agentAttachment struct {
	ParentSeq int
	Run       agentRunRecord
}

type agentSubgraphBuild struct {
	ParentSeq int
	Identity  graphIdentity
	Source    graphSourceSnapshot
	Graph     CausalGraph
	Store     bool
}

type childWorkflowEvent struct {
	StartSeq     int
	WorkflowType string
	WorkflowID   string
	RunID        string
}

func (b *Builder) attachAgentSubgraphs(ctx context.Context, workflowRunID int64, graph CausalGraph) (CausalGraph, error) {
	parent := scriptGraphIdentity(workflowRunID)
	if countAgentExecuteNodes(graph.Nodes) == 0 {
		if err := b.store.replaceAgentSubgraphs(ctx, parent, nil); err != nil {
			return CausalGraph{}, err
		}
		return graph, nil
	}
	attachments, err := b.store.loadAgentAttachmentsForGraph(ctx, workflowRunID, graph.Nodes)
	if err != nil {
		return CausalGraph{}, err
	}
	if len(attachments) > 0 && graph.Subgraphs == nil {
		graph.Subgraphs = map[string]CausalSubgraph{}
	}
	nodeBySeq := graphNodeIndexes(graph.Nodes)
	subgraphs := make([]agentSubgraphBuild, 0, len(attachments))
	for _, attachment := range attachments {
		built, err := b.loadOrBuildAgentSubgraph(ctx, workflowRunID, attachment)
		if err != nil {
			return CausalGraph{}, err
		}
		subgraphs = append(subgraphs, built)
		ref := fmt.Sprintf("agent_run:%d", attachment.Run.ID)
		if idx, ok := nodeBySeq[attachment.ParentSeq]; ok {
			graph.Nodes[idx].SubgraphRef = ref
			graph.Nodes[idx].Summary = summarizeAgentRun(attachment.Run)
		}
		subgraph := CausalSubgraph{
			Kind:      agentSubgraphKind,
			ParentSeq: attachment.ParentSeq,
			AgentRun:  attachment.Run.AgentRunReference,
			Nodes:     built.Graph.Nodes,
			Edges:     built.Graph.Edges,
		}
		graph.Subgraphs[ref] = subgraph
	}
	if err := b.store.replaceAgentSubgraphs(ctx, parent, subgraphs); err != nil {
		return CausalGraph{}, err
	}
	return graph, nil
}

func (b *Builder) loadOrBuildAgentSubgraph(ctx context.Context, rootWorkflowRunID int64, attachment agentAttachment) (agentSubgraphBuild, error) {
	if b == nil || b.store == nil {
		return agentSubgraphBuild{}, fmt.Errorf("causal graph store is not configured")
	}
	identity := agentGraphIdentity(rootWorkflowRunID, attachment.Run.ID)
	source := agentGraphSourceSnapshot(attachment.Run)
	stored, err := b.store.loadStoredGraphSnapshot(ctx, identity)
	if err != nil {
		return agentSubgraphBuild{}, err
	}
	if !needsGraphBuild(source, stored) {
		graph, loadErr := b.store.loadGraph(ctx, identity)
		if loadErr != nil {
			return agentSubgraphBuild{}, loadErr
		}
		return agentSubgraphBuild{
			ParentSeq: attachment.ParentSeq,
			Identity:  identity,
			Source:    source,
			Graph:     attachFunctionCallDetails(restitchGraphEdges(graph), agentFunctionCallDetails(attachment.Run)),
		}, nil
	}

	graph, err := b.buildAgentGraph(ctx, attachment.Run)
	if err != nil {
		return agentSubgraphBuild{}, err
	}
	return agentSubgraphBuild{
		ParentSeq: attachment.ParentSeq,
		Identity:  identity,
		Source:    source,
		Graph:     graph,
		Store:     true,
	}, nil
}

func (b *Builder) buildAgentGraph(ctx context.Context, run agentRunRecord) (CausalGraph, error) {
	return b.buildAgentGraphWithRoleCache(ctx, run, nil, true)
}

func (b *Builder) buildAgentGraphWithRoleCache(ctx context.Context, run agentRunRecord, roleCache map[roleIdentity]string, writeCache bool) (CausalGraph, error) {
	roots := buildAgentCallTree(run)
	nodes := make([]CausalGraphNode, 0, len(run.ToolCalls))
	callPathDepth := b.effectiveCallPathDepth()
	targets := selectTargetsWithDepth(roots, callPathDepth, b.pruning)
	targets = appendDeterministicTargets(roots, targets)
	var deterministic []CausalGraphNode
	targets, deterministic = splitDeterministicTargets(targets, callPathDepth)
	nodes = append(nodes, deterministic...)
	if len(targets) > 0 {
		classified, err := b.classifyTargets(ctx, targets, roleCache, writeCache)
		if err != nil {
			return CausalGraph{}, err
		}
		nodes = append(nodes, classified...)
	}
	return attachFunctionCallDetails(stitchGraph(nodes), agentFunctionCallDetails(run)), nil
}

func buildAgentCallTree(run agentRunRecord) []*CallTreeNode {
	root := &CallTreeNode{}
	timeline := agentTimeline(run)
	for _, item := range timeline {
		node := agentTimelineCallNode(item, run)
		node.Parent = root
		root.Children = append(root.Children, node)
	}
	return []*CallTreeNode{root}
}

func agentTimelineCallNode(item agentTimelineItem, run agentRunRecord) *CallTreeNode {
	returnSeq := item.seq
	toolCall := *item.toolCall
	returnType := EventFunctionReturn
	returnData := agentJSONResultEnvelope(agentToolCallReturnDetail(toolCall, run, item.messages))
	if toolCall.Error != nil && *toolCall.Error != "" {
		returnType = EventFunctionError
		returnData = agentJSONErrorEnvelope(*toolCall.Error)
	}
	return &CallTreeNode{
		FunctionName:    "agent.tool." + toolCall.ToolName,
		CallSeqID:       item.seq,
		ReturnSeqID:     &returnSeq,
		ReturnType:      returnType,
		CallEventData:   agentJSONArgsEnvelope(agentToolCallArgsDetail(toolCall, item.messages)),
		ReturnEventData: returnData,
	}
}

func agentGraphSourceSnapshot(run agentRunRecord) graphSourceSnapshot {
	return graphSourceSnapshot{
		WorkflowStatus:      run.Status,
		WorkflowCompletedAt: run.CompletedAt,
		WorkflowComplete:    isTerminalAgentStatus(run.Status),
		MaxSequenceID:       maxAgentSequenceID(run),
	}
}

func maxAgentSequenceID(run agentRunRecord) int {
	maxSeq := 0
	for _, toolCall := range run.ToolCalls {
		if toolCall.SequenceID > maxSeq {
			maxSeq = toolCall.SequenceID
		}
	}
	for _, message := range run.Messages {
		if message.SequenceID > maxSeq {
			maxSeq = message.SequenceID
		}
	}
	return maxSeq
}

func countAgentExecuteNodes(nodes []CausalGraphNode) int {
	count := 0
	for _, node := range nodes {
		if isAgentExecuteFunction(node.Function) {
			count++
		}
	}
	return count
}

func graphNodeIndexes(nodes []CausalGraphNode) map[int]int {
	out := make(map[int]int, len(nodes))
	for i, node := range nodes {
		out[node.SeqID] = i
	}
	return out
}
