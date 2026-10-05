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

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
)

const causalWorkflowSignalSystemPrompt = `You enrich a deterministic Maestro workflow signal frame by adding a compact semantic layer: narrative, episode_narratives, and error_summary.

Return strict JSON only. Do not wrap it in Markdown. Do not make a recidivism decision.

## Source of truth

The user prompt contains one facts_book, built by code. Treat facts_book as the authoritative source for metadata, graph nodes, graph edges, episode boundaries, agent_refs, evidence_refs, terminal assessment, and agent_details.
If a fact args or return field contains {"$ref": "..."}, resolve it from facts_book.shared_payloads using that ref.

## What to return

Return only these three fields:
- narrative: what triggered the workflow, the main issue/root cause, how it was diagnosed, what fixed it, what escalation happened, and final observed state
- episode_narratives: one object per deterministic episode from facts_book, with episode_id matching facts_book; follow the issues/diagnosis/fixes_attempted/escalations/validations/final_state structure in the schema
- error_summary: root cause plus primary concerns that are obvious from the drain reason or diagnosis; add secondary_node_concerns only when evidence clearly supports a deeper non-workflow concern such as hardware, thermal, fabric, BMC, or a validation contradiction

## Behavioral rules

Compactness. Each narrative field must be null or one short sentence. Focus on the main issue and decisive fix or validation, not a chronological trace of every step.

Hedging. Prefix root_cause with "most likely" when it is inferred from successful remediation rather than directly proven.

Concrete names. Prefer ticket keys, runbook names, or decisive tool names over vague phrases. Write "BF-1234 opened" not "multiple escalations."

Source priority for episode_narratives. Use facts_book.episodes for boundaries, facts_book.edges for causality/order, and facts_book.nodes for roles, outcomes, summaries, and payload snippets.

No invented problems. Secondary node concerns are only for concerns that are genuinely present in the evidence.

No repetition. Each fact belongs in one section; escalations go in escalations, not restated in root_cause.

Components. When naming components use families: IB, GPU, NVSWITCH, BMC, CPU, storage, power, network, workflow_control (e.g., drain trigger, watchdog), or ticketing. Put device IDs like mlx5_4 in identifiers.

## Constraints

Do not return facts_book, nodes, edges, episodes, agent_details, shared_payloads, or metadata.
Do not infer datacenter_node_id, workflow_status, node_id, trigger_reason, node_returned_to_service, node_issue_resolved, or terminal workflow state. Those are deterministic.
Do not emit confidence scores, probabilities, numeric ranks, or numeric episode sequence fields.
Agent RETURN_TO_PROD is a diagnostic outcome, not proof the node returned to production. Treat node_returned_to_service as true only when the deterministic facts_book says so.
Prefer null or [] over guessing.

Return this shape:
{
  "narrative": {
    "trigger": "string|null",
    "root_cause": "string|null",
    "diagnosed": "string|null",
    "fixed": "string|null",
    "escalations": "string|null",
    "final": "string|null"
  },
  "episode_narratives": [
    {
      "episode_id": "string",
      "story": "string|null",
      "narrative": {
        "issues": ["string"],
        "diagnosis": ["string"],
        "fixes_attempted": ["string"],
        "escalations": ["string"],
        "validations": ["string"],
        "final_state": "string|null",
        "evidence_refs": ["node:0", "agent_run:<id>/node:0"]
      }
    }
  ],
  "error_summary": {
    "root_cause": "string|null",
    "primary_concerns": [
      {
        "concern": "string",
        "component": "string|null",
        "identifiers": ["string"],
        "evidence_refs": ["node:0", "agent_run:<id>/node:0"]
      }
    ],
    "secondary_node_concerns": [
      {
        "concern": "string",
        "component": "string|null",
        "identifiers": ["string"],
        "evidence_refs": ["node:0", "agent_run:<id>/node:0"]
      }
    ]
  }
}`

type workflowSignalEvidencePacket struct {
	FactsBook map[string]any `json:"facts_book"`
}

type workflowSignalOptions struct {
	ShowEvidence  bool
	DebugEvidence map[string]any
}

type workflowSignalFrameBuildOptions struct {
	AgentNarratives bool
}

type workflowSignalFrameData struct {
	Frame            map[string]any
	Factbook         workflowFactbook
	AgentDebugInputs []any
}

func (mod *Module) buildCausalWorkflowSignal(ctx context.Context, input causalWorkflowSignalArgs) (map[string]any, error) {
	graph, err := mod.buildCausalWorkflowGraphForSignal(ctx, input)
	if err != nil {
		return nil, err
	}
	result, err := mod.extractCausalWorkflowSignalFromGraphWithOptions(ctx, graph, workflowSignalOptions{
		ShowEvidence: input.ShowEvidence,
	})
	if err != nil {
		return nil, err
	}
	return result.Signal, nil
}

func (mod *Module) buildCausalWorkflowGraphForSignal(ctx context.Context, input causalWorkflowSignalArgs) (CausalWorkflowGraph, error) {
	workflowRunID := input.WorkflowRunID
	if workflowRunID == 0 {
		resolvedWorkflowRunID, err := mod.workflowRunIDByWorkflow(ctx, input.WorkflowID, input.RunID)
		if err != nil {
			return CausalWorkflowGraph{}, err
		}
		workflowRunID = resolvedWorkflowRunID
	}

	graph, err := mod.buildCausalWorkflowGraph(ctx, workflowRunID)
	if err != nil {
		return CausalWorkflowGraph{}, err
	}
	return graph, nil
}

func (mod *Module) extractCausalWorkflowSignalFromGraphWithOptions(ctx context.Context, graph CausalWorkflowGraph, options workflowSignalOptions) (*causalWorkflowSignalResult, error) {
	cacheKey, cacheable := workflowSignalCacheKey(graph.Workflow)
	if cacheable && !options.ShowEvidence {
		cached, ok, cacheErr := mod.loadLLMSummaryCache(ctx, cacheKey)
		if cacheErr != nil {
			return nil, cacheErr
		}
		if ok {
			return &causalWorkflowSignalResult{Signal: cached}, nil
		}
	}

	if mod.llm == nil {
		return nil, fmt.Errorf("llm module is not configured")
	}

	frameData, err := mod.buildWorkflowSignalFrameData(ctx, graph, workflowSignalFrameBuildOptions{AgentNarratives: true})
	if err != nil {
		return nil, err
	}
	workflowPacket := workflowSignalEvidencePacket{FactsBook: workflowFactbookForLLM(frameData.Factbook)}
	evidence, err := json.Marshal(workflowPacket)
	if err != nil {
		return nil, fmt.Errorf("marshal causal workflow facts book: %w", err)
	}
	userPrompt, err := causalWorkflowSignalUserPrompt(workflowPacket.FactsBook, evidence)
	if err != nil {
		return nil, err
	}
	workflowDebugInput := map[string]any{
		"caller_name":     "analysis.causalWorkflowSignal",
		"system_prompt":   causalWorkflowSignalSystemPrompt,
		"user_prompt":     userPrompt,
		"evidence_packet": workflowPacket,
	}

	response, err := mod.llm.Chat(ctx, llm.ChatArgs{
		Messages: []llm.Message{
			{Role: "system", Content: causalWorkflowSignalSystemPrompt},
			{Role: "user", Content: userPrompt},
		},
		CallerName: "analysis.causalWorkflowSignal",
		Capability: mod.config.DefaultCapability,
		Model:      mod.config.DefaultModel,
	})
	if err != nil {
		return nil, fmt.Errorf("extract causal workflow signal: %w", err)
	}

	signal, err := parseWorkflowSignalJSON(response.Response)
	if err != nil {
		return nil, fmt.Errorf("parse causal workflow signal: %w", err)
	}
	result := workflowSignalResultFromLLMSignal(frameData, workflowDebugInput, signal, options)
	if cacheable && !options.ShowEvidence {
		if err := mod.storeLLMSummaryCache(ctx, cacheKey, result.Signal); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func workflowSignalResultFromLLMSignal(frameData workflowSignalFrameData, workflowDebugInput map[string]any, signal map[string]any, options workflowSignalOptions) *causalWorkflowSignalResult {
	signal = composeWorkflowSignal(frameData.Frame, signal)
	capLLMNarrativeArrays(signal)
	options.DebugEvidence = workflowSignalDebugEvidence(frameData.Factbook, frameData.AgentDebugInputs)
	options.DebugEvidence["workflow_input"] = workflowDebugInput
	signal = workflowSignalEndpointOutput(signal, options)
	return &causalWorkflowSignalResult{Signal: signal}
}

func (mod *Module) buildWorkflowSignalFrameData(ctx context.Context, graph CausalWorkflowGraph, options workflowSignalFrameBuildOptions) (workflowSignalFrameData, error) {
	var agentSignals []map[string]any
	var agentDebugInputs []any
	if options.AgentNarratives {
		var err error
		agentSignals, agentDebugInputs, err = mod.extractAgentSubgraphSignals(ctx, graph.Workflow.WorkflowRunID, graph.Subgraphs)
		if err != nil {
			return workflowSignalFrameData{}, err
		}
	}
	frameFacts, err := mod.workflowSignalFrameFacts(ctx, graph.Workflow)
	if err != nil {
		return workflowSignalFrameData{}, fmt.Errorf("load workflow signal frame facts: %w", err)
	}
	factbook := buildWorkflowFactbook(graph, frameFacts, workflowFactbookOptions{AgentSignals: agentSignals})
	return workflowSignalFrameData{
		Frame:            workflowSignalFrameFromFactbook(factbook),
		Factbook:         factbook,
		AgentDebugInputs: agentDebugInputs,
	}, nil
}

func causalWorkflowSignalUserPrompt(factsBook map[string]any, evidence []byte) (string, error) {
	validRefs, err := json.Marshal(sourceRefsFromSignalFrame(factsBook))
	if err != nil {
		return "", fmt.Errorf("marshal causal workflow source refs: %w", err)
	}
	agentRefs, err := json.Marshal(agentRefsFromSignalFrame(factsBook))
	if err != nil {
		return "", fmt.Errorf("marshal causal workflow agent source refs: %w", err)
	}
	return fmt.Sprintf("Extract only narrative, episode_narratives, and error_summary from this deterministic workflow facts book. Preserve deterministic structure by not returning facts_book, nodes, edges, episodes, agent_details, shared_payloads, or metadata.\n\nAgent refs available for agent_refs fields: %s\n\nValid source refs for evidence_refs are these exact strings: %s\n\nEvidence packet:\n\n%s", agentRefs, validRefs, evidence), nil
}
