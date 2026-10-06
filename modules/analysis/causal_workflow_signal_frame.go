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
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/causalgraph"
)

type workflowSignalFrameFacts struct {
	ReturnedToService bool
}

type workflowFactbookOptions struct {
	AgentSignals []map[string]any
}

type workflowFactbook = map[string]any

func buildWorkflowFactbook(graph CausalWorkflowGraph, facts workflowSignalFrameFacts, options workflowFactbookOptions) workflowFactbook {
	episodeSegments := workflowEpisodeSegments(graph.Graph.Nodes)
	episodeIDs := workflowEpisodeIDsBySeq(episodeSegments)
	return workflowFactbook{
		"metadata":      buildWorkflowFactbookMetadata(graph, facts),
		"nodes":         buildWorkflowFactbookNodes(graph.Graph.Nodes, true),
		"edges":         buildWorkflowFactbookEdges(graph.Graph.Edges, episodeIDs),
		"episodes":      buildWorkflowFactbookEpisodes(graph, facts, episodeSegments),
		"agent_details": buildWorkflowFactbookAgentDetails(graph.Subgraphs, options.AgentSignals),
	}
}

func buildWorkflowSignalFrame(graph CausalWorkflowGraph, agentSignals []map[string]any, facts workflowSignalFrameFacts) map[string]any {
	factbook := buildWorkflowFactbook(graph, facts, workflowFactbookOptions{AgentSignals: agentSignals})
	return workflowSignalFrameFromFactbook(factbook)
}

func workflowSignalFrameFromFactbook(factbook workflowFactbook) map[string]any {
	return map[string]any{"facts_book": copyMap(factbook)}
}

func buildWorkflowFactbookMetadata(graph CausalWorkflowGraph, facts workflowSignalFrameFacts) map[string]any {
	nodeID := firstString(fieldString(graph.NodeDetails, "node_id"), fieldString(graph.NodeDetails, "NodeID"))
	clusterID := firstString(fieldString(graph.NodeDetails, "cluster_id"), fieldString(graph.NodeDetails, "ClusterID"))
	return map[string]any{
		"workflow_id":        graph.Workflow.WorkflowID,
		"run_id":             graph.Workflow.RunID,
		"node_id":            nullableString(nodeID),
		"datacenter_node_id": nullableString(datacenterNodeID(graph, nodeID)),
		"cluster_id":         nullableString(clusterID),
		"started_at":         graph.Workflow.StartedAt.Format(time.RFC3339Nano),
		"completed_at":       optionalTimeString(graph.Workflow.CompletedAt),
		"workflow_status":    graph.Workflow.Status,
		"trigger_reason": map[string]any{
			"raw": nullableString(triggerReasonRaw(graph)),
		},
		"terminal_assessment": map[string]any{
			"workflow_completed":         strings.EqualFold(graph.Workflow.Status, "COMPLETED"),
			"workflow_failed_internally": strings.EqualFold(graph.Workflow.Status, "FAILED"),
			"workflow_expired":           strings.EqualFold(graph.Workflow.Status, "EXPIRED"),
			"node_returned_to_service":   facts.ReturnedToService,
			"node_issue_resolved":        workflowIssueResolved(graph.Graph.Nodes, graph.Subgraphs, facts),
			"evidence_refs":              stringsAsAnyList(nodeRefStringsWhere(graph.Graph.Nodes, func(n CausalGraphNode) bool { return n.Role == causalgraph.RoleTerminal })),
			"agent_refs":                 stringsAsAnyList(nodeAgentRefs(graph.Graph.Nodes)),
		},
	}
}

func buildWorkflowFactbookNodes(nodes []CausalGraphNode, includePayloads bool) []any {
	out := make([]any, 0, len(nodes))
	for _, node := range nodes {
		out = append(out, workflowFactbookNodeMap(node, includePayloads))
	}
	return out
}

func workflowFactbookNodeMap(node CausalGraphNode, includePayloads bool) map[string]any {
	out := map[string]any{
		"ref":              nodeRef(node.SeqID),
		"seq":              node.SeqID,
		"role":             node.Role,
		"function":         node.Function,
		"inferred_outcome": node.InferredOutcome,
	}
	if strings.TrimSpace(node.Summary) != "" {
		out["summary"] = node.Summary
	}
	if strings.TrimSpace(node.SubgraphRef) != "" {
		out["subgraph_ref"] = node.SubgraphRef
	}
	if includePayloads {
		if node.Args != nil {
			out["args"] = node.Args
		}
		if node.ReturnDetail != nil {
			out["return"] = node.ReturnDetail
		}
	}
	return out
}

func buildWorkflowFactbookEdges(edges []CausalGraphEdge, episodeIDs map[int]string) []any {
	out := make([]any, 0, len(edges))
	for _, edge := range edges {
		item := map[string]any{
			"edge_type": edge.EdgeType,
			"from_ref":  nodeRef(edge.FromSeq),
			"to_ref":    nodeRef(edge.ToSeq),
		}
		if episodeID := episodeIDs[edge.FromSeq]; episodeID != "" {
			item["from_episode_id"] = episodeID
		}
		if episodeID := episodeIDs[edge.ToSeq]; episodeID != "" {
			item["to_episode_id"] = episodeID
		}
		out = append(out, item)
	}
	return out
}

func buildWorkflowFactbookEpisodes(graph CausalWorkflowGraph, facts workflowSignalFrameFacts, segments [][]CausalGraphNode) []any {
	if len(segments) == 0 {
		return []any{}
	}

	lastNonEmpty := lastNonEmptySegmentIndex(segments)
	episodes := make([]any, 0, len(segments))
	for i, segment := range segments {
		if len(segment) == 0 {
			continue
		}
		episodeFacts := facts
		episodeFacts.ReturnedToService = facts.ReturnedToService && i == lastNonEmpty
		episodes = append(episodes, map[string]any{
			"episode_id":               fmt.Sprintf("episode_%d", i+1),
			"node_refs":                stringsAsAnyList(nodeRefStrings(segment)),
			"phase":                    episodePhase(segment, episodeFacts),
			"terminal_state":           episodeTerminalState(segment, graph.Workflow.Status, episodeFacts),
			"workflow_status":          graph.Workflow.Status,
			"node_returned_to_service": episodeFacts.ReturnedToService,
			"node_issue_resolved":      episodeIssueResolved(segment, graph.Subgraphs, episodeFacts),
			"agent_refs":               stringsAsAnyList(nodeAgentRefs(segment)),
		})
	}
	return episodes
}

func lastNonEmptySegmentIndex(segments [][]CausalGraphNode) int {
	out := -1
	for i, segment := range segments {
		if len(segment) > 0 {
			out = i
		}
	}
	return out
}

func buildWorkflowFactbookAgentDetails(subgraphs CausalSubgraphs, agentSignals []map[string]any) []any {
	signalsByRef := map[string]map[string]any{}
	for _, signal := range agentSignals {
		ref := firstString(signal["agent_ref"])
		if ref != "" {
			signalsByRef[ref] = signal
		}
	}

	refs := make([]string, 0, len(subgraphs))
	for ref := range subgraphs {
		refs = append(refs, ref)
	}
	sort.Strings(refs)

	out := make([]any, 0, len(refs))
	for _, ref := range refs {
		out = append(out, canonicalAgentSubgraphSignal(ref, subgraphs[ref], signalsByRef[ref]))
	}
	return out
}

func workflowEpisodeSegments(nodes []CausalGraphNode) [][]CausalGraphNode {
	segments := make([][]CausalGraphNode, 0)
	current := make([]CausalGraphNode, 0, len(nodes))
	for i, node := range nodes {
		if node.Role == causalgraph.RolePostEscalation && len(current) > 0 {
			segments = append(segments, current)
			current = make([]CausalGraphNode, 0, len(nodes)-i)
		}
		current = append(current, node)
		if workflowControlFailureNode(node) && hasMeaningfulWorkflowNode(nodes[i+1:]) {
			segments = append(segments, current)
			current = make([]CausalGraphNode, 0, len(nodes)-i-1)
		}
	}
	if len(current) > 0 {
		segments = append(segments, current)
	}
	return segments
}

func hasMeaningfulWorkflowNode(nodes []CausalGraphNode) bool {
	for _, node := range nodes {
		switch node.Role {
		case causalgraph.RoleTrigger, causalgraph.RoleNoise:
			continue
		default:
			return true
		}
	}
	return false
}

func workflowControlFailureNode(node CausalGraphNode) bool {
	if node.InferredOutcome != causalgraph.InferredOutcomeFail {
		return false
	}
	return node.Role == causalgraph.RoleTerminal || strings.EqualFold(node.Function, "fail")
}

func nodeRefStringsWhere(nodes []CausalGraphNode, predicate func(CausalGraphNode) bool) []string {
	out := make([]string, 0)
	for _, node := range nodes {
		if predicate(node) {
			out = append(out, nodeRef(node.SeqID))
		}
	}
	return out
}

func nodeRefStrings(nodes []CausalGraphNode) []string {
	return nodeRefStringsWhere(nodes, func(CausalGraphNode) bool { return true })
}

func nodeRef(nodeSeq int) string {
	return fmt.Sprintf("node:%d", nodeSeq)
}

func nodeAgentRefs(nodes []CausalGraphNode) []string {
	out := make([]string, 0)
	for _, node := range nodes {
		if node.SubgraphRef != "" {
			out = append(out, node.SubgraphRef)
		}
	}
	return uniqueStrings(out)
}

func workflowEpisodeIDsBySeq(segments [][]CausalGraphNode) map[int]string {
	out := map[int]string{}
	for i, segment := range segments {
		episodeID := fmt.Sprintf("episode_%d", i+1)
		for _, node := range segment {
			out[node.SeqID] = episodeID
		}
	}
	return out
}

func episodePhase(nodes []CausalGraphNode, facts workflowSignalFrameFacts) string {
	if facts.ReturnedToService {
		return "validation"
	}
	for _, node := range nodes {
		if node.Role == causalgraph.RoleEscalation {
			return "escalation"
		}
		if workflowControlFailureNode(node) {
			return "terminal"
		}
		if node.Role == causalgraph.RoleFix {
			return "repair_attempt"
		}
	}
	return "initial_failure"
}

func episodeTerminalState(nodes []CausalGraphNode, workflowStatus string, facts workflowSignalFrameFacts) string {
	if facts.ReturnedToService {
		return "returned_to_service"
	}
	for _, node := range nodes {
		if workflowControlFailureNode(node) {
			return "control_failed"
		}
		if node.Role == causalgraph.RoleEscalation {
			return "escalated"
		}
	}
	if strings.EqualFold(workflowStatus, "EXPIRED") {
		return "expired"
	}
	return "unknown"
}

func nodesResolveIssue(nodes []CausalGraphNode, facts workflowSignalFrameFacts) bool {
	if facts.ReturnedToService {
		return true
	}
	for _, node := range nodes {
		if node.Role == causalgraph.RoleValidation && node.InferredOutcome == causalgraph.InferredOutcomeSuccess {
			return true
		}
	}
	return false
}

func episodeIssueResolved(nodes []CausalGraphNode, subgraphs CausalSubgraphs, facts workflowSignalFrameFacts) bool {
	if nodesResolveIssue(nodes, facts) {
		return true
	}
	for _, ref := range nodeAgentRefs(nodes) {
		if agentSubgraphResolvedIssue(subgraphs[ref]) {
			return true
		}
	}
	return false
}

func workflowIssueResolved(nodes []CausalGraphNode, subgraphs CausalSubgraphs, facts workflowSignalFrameFacts) bool {
	if nodesResolveIssue(nodes, facts) {
		return true
	}
	for _, subgraph := range subgraphs {
		if agentSubgraphResolvedIssue(subgraph) {
			return true
		}
	}
	return false
}

func agentSubgraphResolvedIssue(subgraph CausalSubgraph) bool {
	if subgraph.AgentRun.FinalChoice == nil || !strings.EqualFold(*subgraph.AgentRun.FinalChoice, "RETURN_TO_PROD") {
		return false
	}
	for _, node := range subgraph.Nodes {
		if node.Role == causalgraph.RoleValidation && node.InferredOutcome == causalgraph.InferredOutcomeSuccess {
			return true
		}
	}
	return false
}

func triggerReasonRaw(graph CausalWorkflowGraph) string {
	if reason := firstString(fieldString(graph.NodeDetails, "reason"), fieldString(graph.NodeDetails, "Reason")); reason != "" {
		return reason
	}
	if len(graph.Graph.Nodes) == 0 {
		return ""
	}
	return firstString(fieldString(graph.Graph.Nodes[0].Args, "reason"), fieldString(graph.Graph.Nodes[0].Args, "Reason"))
}

func fieldString(value any, key string) string {
	switch typed := value.(type) {
	case map[string]any:
		if out := firstString(typed[key]); out != "" {
			return out
		}
		keys := make([]string, 0, len(typed))
		for childKey := range typed {
			keys = append(keys, childKey)
		}
		sort.Strings(keys)
		for _, childKey := range keys {
			if out := fieldString(typed[childKey], key); out != "" {
				return out
			}
		}
	case []any:
		for _, child := range typed {
			if out := fieldString(child, key); out != "" {
				return out
			}
		}
	}
	return ""
}

func datacenterNodeID(graph CausalWorkflowGraph, nodeID string) string {
	for _, key := range datacenterIDKeys {
		if value := fieldString(graph.NodeDetails, key); value != "" && value != nodeID {
			return value
		}
	}
	for _, node := range graph.Graph.Nodes {
		for _, key := range datacenterIDKeys {
			if value := fieldString(node.Args, key); value != "" && value != nodeID {
				return value
			}
			if value := fieldString(node.ReturnDetail, key); value != "" && value != nodeID {
				return value
			}
		}
	}
	return ""
}

var datacenterIDKeys = []string{
	"datacenter_node_id",
	"DatacenterNodeID",
	"serial_number",
	"SerialNumber",
}

func optionalTimeString(value *time.Time) any {
	if value == nil {
		return nil
	}
	return value.Format(time.RFC3339Nano)
}
