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
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/causalgraph"
)

func queryWorkflowCausalGraphOutput(args queryWorkflowCausalGraphArgs, records []workflowCausalGraphQueryRecord) (map[string]any, error) {
	out := map[string]any{
		"node_id":        args.NodeID,
		"view":           args.View,
		"limit":          args.Limit,
		"lookback_days":  args.LookbackDays,
		"workflow_count": len(records),
	}

	switch args.View {
	case queryWorkflowCausalGraphViewIndex:
		out[queryWorkflowCausalGraphViewIndex] = projectGraphIndex(records)
	case queryWorkflowCausalGraphViewBrief:
		out[queryWorkflowCausalGraphViewBrief] = projectGraphBrief(records)
	case queryWorkflowCausalGraphViewFailureEvidence:
		out[queryWorkflowCausalGraphViewFailureEvidence] = projectFailureEvidence(records)
	case queryWorkflowCausalGraphViewResolutionEvidence:
		out[queryWorkflowCausalGraphViewResolutionEvidence] = projectResolutionEvidence(records)
	case queryWorkflowCausalGraphViewSymptomClusters:
		out[queryWorkflowCausalGraphViewSymptomClusters] = projectSymptomClusters(records)
	default:
		return nil, fmt.Errorf("unsupported workflow causal graph query view %q", args.View)
	}
	return out, nil
}

func projectGraphIndex(records []workflowCausalGraphQueryRecord) map[string]any {
	workflows := make([]any, 0, len(records))
	for _, record := range records {
		row := workflowGraphRow(record.Ref)
		if record.GraphError != "" {
			row["graph_error"] = record.GraphError
			workflows = append(workflows, row)
			continue
		}
		row["terminal_assessment"] = workflowTerminalAssessment(record.Factbook)
		row["episodes"] = workflowEpisodeIndex(record.Factbook)
		workflows = append(workflows, row)
	}
	return map[string]any{
		"available_views": []any{
			queryWorkflowCausalGraphViewBrief,
			queryWorkflowCausalGraphViewFailureEvidence,
			queryWorkflowCausalGraphViewResolutionEvidence,
			queryWorkflowCausalGraphViewSymptomClusters,
		},
		"workflows": workflows,
	}
}

func projectGraphBrief(records []workflowCausalGraphQueryRecord) map[string]any {
	workflows := make([]any, 0, len(records))
	for _, record := range records {
		row := workflowGraphRow(record.Ref)
		if record.GraphError != "" {
			row["graph_error"] = record.GraphError
			workflows = append(workflows, row)
			continue
		}
		row["terminal_assessment"] = workflowTerminalAssessment(record.Factbook)
		row["episodes"] = workflowEpisodes(record.Factbook)
		row["failure_chain"] = workflowChainRows(record.Factbook, failureChainEdge, maxCausalGraphQueryChainRows)
		row["resolution_chain"] = workflowChainRows(record.Factbook, resolutionChainEdge, maxCausalGraphQueryChainRows)
		workflows = append(workflows, row)
	}
	return map[string]any{
		"workflows": workflows,
	}
}

func projectFailureEvidence(records []workflowCausalGraphQueryRecord) map[string]any {
	workflows := make([]any, 0, len(records))
	for _, record := range records {
		row := workflowGraphRow(record.Ref)
		if record.GraphError != "" {
			row["graph_error"] = record.GraphError
			workflows = append(workflows, row)
			continue
		}
		row["failure_chain"] = workflowChainRows(record.Factbook, failureChainEdge, maxCausalGraphQueryEvidenceRows)
		workflows = append(workflows, row)
	}
	return map[string]any{
		"workflows": workflows,
	}
}

func projectResolutionEvidence(records []workflowCausalGraphQueryRecord) map[string]any {
	workflows := make([]any, 0, len(records))
	for _, record := range records {
		row := workflowGraphRow(record.Ref)
		if record.GraphError != "" {
			row["graph_error"] = record.GraphError
			workflows = append(workflows, row)
			continue
		}
		row["returned_to_service"] = workflowReturnedToService(record.Factbook)
		row["resolution_chain"] = workflowChainRows(record.Factbook, resolutionChainEdge, maxCausalGraphQueryEvidenceRows)
		workflows = append(workflows, row)
	}
	return map[string]any{
		"workflows": workflows,
	}
}

func workflowGraphRow(ref nodeWorkflowRef) map[string]any {
	row := map[string]any{
		"node_id":      ref.NodeID,
		"workflow_id":  ref.WorkflowID,
		"run_id":       ref.RunID,
		"breakfix_id":  ref.BreakfixID,
		"occurred_at":  ref.OccurredAt.Format(time.RFC3339),
		"is_current":   ref.IsCurrent,
		"triage_class": nullableString(ref.TriageClass),
		"drain_reason": nullableString(ref.DrainReason),
	}
	return row
}

func workflowRefRows(refs []nodeWorkflowRef) []any {
	out := make([]any, 0, len(refs))
	for _, ref := range refs {
		out = append(out, workflowGraphRow(ref))
	}
	return out
}

func workflowReturnedToService(factbook workflowFactbook) bool {
	assessment := workflowTerminalAssessment(factbook)
	if value, ok := assessment["node_returned_to_service"].(bool); ok && value {
		return true
	}
	for _, episode := range workflowEpisodes(factbook) {
		episodeMap, ok := episode.(map[string]any)
		if !ok {
			continue
		}
		if value, ok := episodeMap["node_returned_to_service"].(bool); ok && value {
			return true
		}
	}
	return false
}

func workflowTerminalAssessment(factbook workflowFactbook) map[string]any {
	metadata := factbookChildMap(factbook, "metadata")
	assessment, _ := copyMap(metadata["terminal_assessment"]).(map[string]any)
	if assessment == nil {
		return map[string]any{}
	}
	return assessment
}

func workflowEpisodeIndex(factbook workflowFactbook) []any {
	episodes := workflowEpisodes(factbook)
	out := make([]any, 0, len(episodes))
	for _, episode := range episodes {
		episodeMap, ok := episode.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, map[string]any{
			"episode_id":               nullableString(firstString(episodeMap["episode_id"])),
			"phase":                    nullableString(firstString(episodeMap["phase"])),
			"terminal_state":           nullableString(firstString(episodeMap["terminal_state"])),
			"node_issue_resolved":      episodeMap["node_issue_resolved"],
			"node_returned_to_service": episodeMap["node_returned_to_service"],
		})
	}
	return out
}

func workflowEpisodes(factbook workflowFactbook) []any {
	episodes := factbookChildList(factbook, "episodes")
	out := make([]any, 0, len(episodes))
	for _, episode := range episodes {
		episodeMap, ok := copyMap(episode).(map[string]any)
		if ok {
			out = append(out, episodeMap)
		}
	}
	return out
}

func workflowChainRows(factbook workflowFactbook, include func(map[string]any, map[string]any, map[string]any) bool, limit int) []any {
	nodes := factbookNodesByRef(factbook)
	agentDetails := factbookAgentDetailsByRef(factbook)
	edges := factbookChildList(factbook, "edges")
	out := make([]any, 0, min(limit, len(edges)))
	for _, item := range edges {
		edge, ok := item.(map[string]any)
		if !ok {
			continue
		}
		from := nodes[firstString(edge["from_ref"])]
		to := nodes[firstString(edge["to_ref"])]
		if from == nil || to == nil || !include(edge, from, to) {
			continue
		}
		row := map[string]any{
			"edge_type": firstString(edge["edge_type"]),
			"from":      workflowNodeEvidence(from, agentDetails),
			"to":        workflowNodeEvidence(to, agentDetails),
		}
		if value := firstString(edge["from_episode_id"]); value != "" {
			row["from_episode_id"] = value
		}
		if value := firstString(edge["to_episode_id"]); value != "" {
			row["to_episode_id"] = value
		}
		out = append(out, row)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func failureChainEdge(edge, from, to map[string]any) bool {
	edgeType := firstString(edge["edge_type"])
	if edgeType == causalgraph.EdgeFailedThen || edgeType == causalgraph.EdgeEscalatedTo {
		return true
	}
	if graphNodeFailed(from) || graphNodeFailed(to) {
		return true
	}
	return graphNodeRole(from) == causalgraph.RoleTrigger && graphNodeRole(to) == causalgraph.RoleDiagnosis
}

func resolutionChainEdge(edge, from, to map[string]any) bool {
	edgeType := firstString(edge["edge_type"])
	if edgeType == causalgraph.EdgeValidatedBy || edgeType == causalgraph.EdgeResolvedVia {
		return true
	}
	return resolutionRole(graphNodeRole(from)) || resolutionRole(graphNodeRole(to))
}

func resolutionRole(role string) bool {
	switch role {
	case causalgraph.RoleEscalation, causalgraph.RolePostEscalation, causalgraph.RoleFix, causalgraph.RoleValidation, causalgraph.RoleTerminal:
		return true
	default:
		return false
	}
}

func workflowNodeEvidence(node map[string]any, agentDetails map[string]map[string]any) map[string]any {
	out := map[string]any{
		"ref":              firstString(node["ref"]),
		"role":             graphNodeRole(node),
		"function":         nullableString(firstString(node["function"])),
		"inferred_outcome": nullableString(firstString(node["inferred_outcome"])),
	}
	if value := firstString(node["summary"]); value != "" {
		out["summary"] = value
	}
	if value := firstString(node["subgraph_ref"]); value != "" {
		out["subgraph_ref"] = value
		if detail := agentDetails[value]; detail != nil {
			out["agent_summary"] = workflowAgentSummary(detail)
		}
	}
	return out
}

func workflowAgentSummary(detail map[string]any) map[string]any {
	narrative, _ := detail["narrative"].(map[string]any)
	return map[string]any{
		"agent_ref":           nullableString(firstString(detail["agent_ref"])),
		"parent_evidence_ref": nullableString(firstString(detail["parent_evidence_ref"])),
		"final_choice":        nullableString(firstString(detail["final_choice"])),
		"issues":              valueOrEmptyArray(narrative["issues"]),
		"fixes_attempted":     valueOrEmptyArray(narrative["fixes_attempted"]),
		"validations":         valueOrEmptyArray(narrative["validations"]),
		"final_state":         nullableString(firstString(narrative["final_state"])),
		"evidence_refs":       valueOrEmptyArray(narrative["evidence_refs"]),
	}
}

func factbookNodesByRef(factbook workflowFactbook) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, item := range factbookChildList(factbook, "nodes") {
		node, ok := item.(map[string]any)
		if !ok {
			continue
		}
		ref := firstString(node["ref"])
		if ref != "" {
			out[ref] = node
		}
	}
	return out
}

func factbookAgentDetailsByRef(factbook workflowFactbook) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, item := range factbookChildList(factbook, "agent_details") {
		detail, ok := item.(map[string]any)
		if !ok {
			continue
		}
		ref := firstString(detail["agent_ref"])
		if ref != "" {
			out[ref] = detail
		}
	}
	return out
}

func factbookChildMap(factbook workflowFactbook, key string) map[string]any {
	if factbook == nil {
		return map[string]any{}
	}
	value, ok := factbook[key].(map[string]any)
	if !ok {
		return map[string]any{}
	}
	return value
}

func factbookChildList(factbook workflowFactbook, key string) []any {
	if factbook == nil {
		return []any{}
	}
	value, ok := factbook[key].([]any)
	if !ok {
		return []any{}
	}
	return value
}

func graphNodeRole(node map[string]any) string {
	return firstString(node["role"])
}

func graphNodeFailed(node map[string]any) bool {
	return firstString(node["inferred_outcome"]) == causalgraph.InferredOutcomeFail
}
