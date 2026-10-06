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

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
)

const causalAgentSubgraphSignalSystemPrompt = `You extract a compact narrative summary from one Maestro agent subgraph.

Return strict JSON only. Do not wrap it in Markdown. Do not make a recidivism decision.

## Source of truth

The agent subgraph is the drill-down under a single parent workflow node. Do not summarize the parent workflow.
If a node args or return_detail field contains {"$ref": "..."}, resolve it from subgraph.shared_payloads using that ref.

## Behavioral rules

Compactness. Each narrative field must be null or one short sentence. Focus on the decisive tool calls and outcome, not a step-by-step trace.

Concrete names. Mention decisive tool or function names when present.

No invented problems. Only report issues present in the subgraph nodes.

## Constraints

Every evidence_refs item must be one of the valid agent source refs listed in the user prompt.
Do not return error or outcome objects.
Do not emit confidence scores, probabilities, numeric ranks, or numeric sequence fields.
Prefer null or [] over guessing.

Return this shape:
{
  "agent_ref": "agent_run:<id>",
  "parent_evidence_ref": "string|null",
  "story": "string|null",
  "narrative": {
    "issues": ["string"],
    "fixes_attempted": ["string"],
    "validations": ["string"],
    "final_state": "string|null",
    "evidence_refs": ["agent_run:<id>/node:0"]
  }
}`

func (mod *Module) extractAgentSubgraphSignals(ctx context.Context, workflowRunID int64, subgraphs CausalSubgraphs) ([]map[string]any, []any, error) {
	if len(subgraphs) == 0 {
		return nil, nil, nil
	}
	refs := make([]string, 0, len(subgraphs))
	for ref := range subgraphs {
		refs = append(refs, ref)
	}
	sort.Strings(refs)

	out := make([]map[string]any, 0, len(refs))
	debugInputs := make([]any, 0, len(refs))
	for _, ref := range refs {
		signal, debugInput, err := mod.extractAgentSubgraphSignal(ctx, workflowRunID, ref, subgraphs[ref])
		if err != nil {
			return nil, nil, err
		}
		out = append(out, signal)
		debugInputs = append(debugInputs, debugInput)
	}
	return out, debugInputs, nil
}

func (mod *Module) extractAgentSubgraphSignal(ctx context.Context, workflowRunID int64, ref string, subgraph CausalSubgraph) (map[string]any, map[string]any, error) {
	refs := causalAgentSubgraphSourceRefs(ref, subgraph)
	evidencePacket := map[string]any{
		"agent_ref": ref,
		"subgraph":  compactSubgraphForLLM(subgraph),
	}
	evidence, err := json.Marshal(evidencePacket)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal agent subgraph %s: %w", ref, err)
	}
	userPrompt, err := causalAgentSubgraphSignalUserPrompt(ref, refs, evidence)
	if err != nil {
		return nil, nil, err
	}
	debugInput := map[string]any{
		"agent_ref":       ref,
		"caller_name":     "analysis.causalAgentSubgraphSignal",
		"system_prompt":   causalAgentSubgraphSignalSystemPrompt,
		"user_prompt":     userPrompt,
		"evidence_packet": evidencePacket,
	}

	cacheKey, cacheable := agentSubgraphSignalCacheKey(workflowRunID, subgraph)
	if cacheable {
		cached, ok, cacheErr := mod.loadLLMSummaryCache(ctx, cacheKey)
		if cacheErr != nil {
			return nil, nil, cacheErr
		}
		if ok {
			return canonicalAgentSubgraphSignal(ref, subgraph, cached), debugInput, nil
		}
	}

	response, err := mod.llm.Chat(ctx, llm.ChatArgs{
		Messages: []llm.Message{
			{Role: "system", Content: causalAgentSubgraphSignalSystemPrompt},
			{Role: "user", Content: userPrompt},
		},
		CallerName: "analysis.causalAgentSubgraphSignal",
		Capability: mod.config.DefaultCapability,
		Model:      mod.config.DefaultModel,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("extract agent subgraph signal %s: %w", ref, err)
	}
	signal, err := parseWorkflowSignalJSON(response.Response)
	if err != nil {
		return nil, nil, fmt.Errorf("parse agent subgraph signal %s: %w", ref, err)
	}
	if cacheable {
		if err := mod.storeLLMSummaryCache(ctx, cacheKey, signal); err != nil {
			return nil, nil, err
		}
	}
	return canonicalAgentSubgraphSignal(ref, subgraph, signal), debugInput, nil
}

func causalAgentSubgraphSignalUserPrompt(ref string, refs []string, evidence []byte) (string, error) {
	validRefs, err := json.Marshal(refs)
	if err != nil {
		return "", fmt.Errorf("marshal agent subgraph refs %s: %w", ref, err)
	}
	return fmt.Sprintf("Extract an agent narrative signal from this subgraph.\n\nValid agent source refs for evidence_refs are these exact strings: %s\n\nEvidence packet:\n\n%s", validRefs, evidence), nil
}

func causalAgentSubgraphSourceRefs(ref string, subgraph CausalSubgraph) []string {
	refs := make([]string, 0, len(subgraph.Nodes))
	for _, node := range subgraph.Nodes {
		refs = append(refs, fmt.Sprintf("%s/node:%d", ref, node.SeqID))
	}
	return refs
}

func canonicalAgentSubgraphSignal(ref string, subgraph CausalSubgraph, signal map[string]any) map[string]any {
	narrative, _ := signal["narrative"].(map[string]any)
	return map[string]any{
		"agent_ref":           ref,
		"parent_evidence_ref": subgraph.ParentRef,
		"final_choice":        nullablePointerString(subgraph.AgentRun.FinalChoice),
		"story":               nullableString(firstString(signal["story"])),
		"narrative": map[string]any{
			"issues":          valueOrEmptyArray(narrative["issues"]),
			"fixes_attempted": valueOrEmptyArray(narrative["fixes_attempted"]),
			"validations":     valueOrEmptyArray(narrative["validations"]),
			"final_state":     agentNarrativeFinalState(subgraph, narrative),
			"evidence_refs":   agentNarrativeEvidenceRefs(ref, subgraph, narrative["evidence_refs"]),
		},
	}
}

func agentNarrativeFinalState(subgraph CausalSubgraph, narrative map[string]any) any {
	if finalState := firstString(narrative["final_state"]); finalState != "" {
		return finalState
	}
	choice := firstString(nullablePointerString(subgraph.AgentRun.FinalChoice))
	description := firstString(nullablePointerString(subgraph.AgentRun.FinalDescription))
	switch {
	case choice != "" && description != "":
		return choice + ": " + description
	case choice != "":
		return choice
	case description != "":
		return description
	default:
		return nil
	}
}

func agentNarrativeEvidenceRefs(ref string, subgraph CausalSubgraph, value any) []any {
	refs := filterSourceRefs(value, stringSet(causalAgentSubgraphSourceRefs(ref, subgraph)))
	if len(refs) > 0 {
		return refs
	}
	return agentTerminalEvidenceRefs(ref, subgraph)
}

func agentTerminalEvidenceRefs(ref string, subgraph CausalSubgraph) []any {
	out := make([]any, 0)
	for _, node := range subgraph.Nodes {
		if node.Role == "TERMINAL" {
			out = append(out, fmt.Sprintf("%s/node:%d", ref, node.SeqID))
		}
	}
	return out
}

const (
	agentToolOutputTruncateThresholdBytes = 4096
	agentToolOutputHeadBytes              = 2048
	agentToolOutputTailBytes              = 1024
)

func compactSubgraphForLLM(subgraph CausalSubgraph) CausalSubgraph {
	out := subgraph
	out.Edges = append([]CausalGraphEdge(nil), subgraph.Edges...)

	compacted := make([]CausalGraphNode, len(subgraph.Nodes))
	for i, node := range subgraph.Nodes {
		compacted[i] = compactAgentSubgraphNode(node)
	}
	out.Nodes = compacted
	return out
}

func compactAgentSubgraphNode(node CausalGraphNode) CausalGraphNode {
	if strings.HasPrefix(node.Function, "agent.tool.") {
		node.Args = keepAgentToolArgs(node.Args)
		node.ReturnDetail = truncateAgentToolReturn(node.ReturnDetail)
	}
	return node
}

func stringsAsAnyList(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

func keepAgentToolArgs(args any) any {
	src, ok := args.(map[string]any)
	if !ok {
		return args
	}
	out := map[string]any{}
	if value, ok := src["tool_name"]; ok && value != nil {
		out["tool_name"] = value
	}
	if value, ok := src["tool_input"]; ok && value != nil {
		out["tool_input"] = value
	}
	if value, ok := compactFoldedAgentMessage(src["assistant_message"]); ok {
		out["assistant_message"] = value
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func compactFoldedAgentMessage(value any) (map[string]any, bool) {
	src, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	content := firstString(src["content"], src["Content"])
	if content == "" {
		return nil, false
	}
	return map[string]any{"content": content}, true
}

func truncateAgentToolReturn(detail any) any {
	src, ok := detail.(map[string]any)
	if !ok {
		return detail
	}
	if value, hasUserMessage := compactFoldedAgentMessage(src["user_message"]); hasUserMessage {
		src, _ = copyMap(src).(map[string]any)
		src["user_message"] = value
	}
	toolOutput, hasToolOutput := src["tool_output"].(string)
	if !hasToolOutput || len(toolOutput) <= agentToolOutputTruncateThresholdBytes {
		return src
	}
	head := toolOutput[:agentToolOutputHeadBytes]
	tail := toolOutput[len(toolOutput)-agentToolOutputTailBytes:]
	omitted := len(toolOutput) - agentToolOutputHeadBytes - agentToolOutputTailBytes
	out := make(map[string]any, len(src))
	for key, value := range src {
		out[key] = value
	}
	out["tool_output"] = fmt.Sprintf("%s\n... [%d bytes omitted] ...\n%s", head, omitted, tail)
	return out
}
