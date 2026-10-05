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
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

func TestExtractCausalWorkflowSignalUsesAgentSummariesAndEndpointShape(t *testing.T) {
	var agentPrompts []string
	var workflowPrompts []string
	llmModule := newTestLLMModule(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("decode request: %v", err)
		}

		response := `{"narrative":{"trigger":"node entered breakfix","root_cause":"most likely transient state","diagnosed":"agent diagnostics","fixed":"reset","escalations":null,"final":"healthy"},"episode_narratives":[{"episode_id":"episode_1","story":"agent.execute ran agent_run:7","narrative":{"issues":["drain reason indicated transient"],"diagnosis":["agent diagnostics"],"fixes_attempted":["reset"],"escalations":[],"validations":["healthy"],"final_state":"healthy","evidence_refs":["node:10"]}}],"error_summary":{"root_cause":"most likely transient state","primary_concerns":[{"concern":"drain reason indicated transient","component":"network","identifiers":["transient"],"evidence_refs":["agent_run:7/node:2"]}],"secondary_node_concerns":[]}}`
		if strings.Contains(request.Messages[0].Content, "compact narrative summary") {
			agentPrompts = append(agentPrompts, request.Messages[1].Content)
			response = `{"agent_ref":"agent_run:7","parent_evidence_ref":"node:10","story":"diagnosed with agent_compact_tool","narrative":{"issues":["temporary network issue"],"fixes_attempted":["agent_compact_tool"],"validations":["validation ok"],"final_state":"RETURN_TO_PROD: ok","evidence_refs":["agent_run:7/node:2"]}}`
		} else {
			workflowPrompts = append(workflowPrompts, request.Messages[1].Content)
		}

		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{
			"id":    "test",
			"model": "test-model",
			"choices": []map[string]any{
				{"index": 0, "message": map[string]string{"role": "assistant", "content": response}, "finish_reason": "stop"},
			},
			"usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20},
		}); err != nil {
			t.Fatalf("encode response: %v", err)
		}
	})
	mod := &Module{llm: llmModule, config: ModuleConfig{}.WithDefaults()}
	graph := CausalWorkflowGraph{
		Workflow: CausalWorkflowRef{WorkflowID: "wf", RunID: "run"},
		Graph: CausalGraph{
			Nodes: []CausalGraphNode{
				{SeqID: 10, Function: "agent.execute", SubgraphRef: "agent_run:7"},
			},
		},
		Subgraphs: CausalSubgraphs{
			"agent_run:7": {
				ParentRef: "node:10",
				Nodes: []CausalGraphNode{
					{SeqID: 2, Function: "raw_agent_tool_marker"},
				},
			},
		},
	}

	result, err := executeActivity(t, func(ctx context.Context, graph CausalWorkflowGraph) (*causalWorkflowSignalResult, error) {
		return mod.extractCausalWorkflowSignalFromGraphWithOptions(ctx, graph, workflowSignalOptions{})
	}, graph)
	if err != nil {
		t.Fatalf("extractCausalWorkflowSignalFromGraphWithOptions() error = %v", err)
	}

	if len(result.Signal) != 4 {
		t.Fatalf("endpoint signal keys = %#v, want narrative, episode_narratives, agent_narratives, and error_summary only", result.Signal)
	}
	if _, present := result.Signal["facts_book"]; present {
		t.Fatalf("endpoint signal should not expose deterministic facts book: %#v", result.Signal)
	}
	serializedSignal, err := json.Marshal(result.Signal)
	if err != nil {
		t.Fatalf("marshal endpoint signal: %v", err)
	}
	if strings.Contains(string(serializedSignal), "raw_agent_tool_marker") || strings.Contains(string(serializedSignal), "evidence_refs") {
		t.Fatalf("default endpoint signal exposed raw evidence: %s", serializedSignal)
	}
	narrative := result.Signal["narrative"].(map[string]any)
	if narrative["fixed"] != "reset" {
		t.Fatalf("narrative = %#v, want compact workflow narrative", narrative)
	}
	agentNarratives := result.Signal["agent_narratives"].([]any)
	agentNarrative := agentNarratives[0].(map[string]any)["narrative"].(map[string]any)
	if !containsAnyString(agentNarrative["fixes_attempted"].([]any), "agent_compact_tool") {
		t.Fatalf("agent narrative = %#v, want compact agent fix", agentNarrative)
	}

	resultWithEvidence, err := executeActivity(t, func(ctx context.Context, graph CausalWorkflowGraph) (*causalWorkflowSignalResult, error) {
		return mod.extractCausalWorkflowSignalFromGraphWithOptions(ctx, graph, workflowSignalOptions{ShowEvidence: true})
	}, graph)
	if err != nil {
		t.Fatalf("extractCausalWorkflowSignalFromGraphWithOptions(show evidence) error = %v", err)
	}
	debugEvidence := resultWithEvidence.Signal["debug_evidence"].(map[string]any)
	if _, ok := debugEvidence["workflow_facts_book"].(map[string]any); !ok {
		t.Fatalf("debug_evidence.workflow_facts_book = %#v, want object", debugEvidence["workflow_facts_book"])
	}
	if packets := debugEvidence["agent_packets"].([]any); len(packets) != 1 {
		t.Fatalf("debug_evidence.agent_packets = %#v, want one agent packet", packets)
	}
	serializedWithEvidence, err := json.Marshal(resultWithEvidence.Signal)
	if err != nil {
		t.Fatalf("marshal show_evidence signal: %v", err)
	}
	if !strings.Contains(string(serializedWithEvidence), "raw_agent_tool_marker") || !strings.Contains(string(serializedWithEvidence), "evidence_refs") {
		t.Fatalf("show_evidence signal should include debug evidence: %s", serializedWithEvidence)
	}

	if len(agentPrompts) != 2 || len(workflowPrompts) != 2 {
		t.Fatalf("captured %d agent prompts and %d workflow prompts, want two of each", len(agentPrompts), len(workflowPrompts))
	}
	if !strings.Contains(agentPrompts[0], "raw_agent_tool_marker") {
		t.Fatalf("agent prompt should receive raw agent subgraph")
	}
	if strings.Contains(workflowPrompts[0], "raw_agent_tool_marker") || !strings.Contains(workflowPrompts[0], "agent_compact_tool") {
		t.Fatalf("workflow prompt should receive compact agent signal only: %q", workflowPrompts[0])
	}
}

func TestExtractCausalWorkflowSignalCachesTerminalLLMSummaries(t *testing.T) {
	var agentCalls, workflowCalls int
	llmModule := newTestLLMModule(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("decode request: %v", err)
		}

		response := `{"narrative":{"trigger":"drain","root_cause":"most likely gpu fault","diagnosed":"agent summary","fixed":"reset","escalations":null,"final":"healthy"},"episode_narratives":[],"error_summary":{"root_cause":"most likely gpu fault","primary_concerns":[],"secondary_node_concerns":[]}}`
		if strings.Contains(request.Messages[0].Content, "compact narrative summary") {
			agentCalls++
			response = `{"story":"agent found gpu fault","narrative":{"issues":["gpu fault"],"fixes_attempted":["reset"],"validations":["healthy"],"final_state":"RETURN_TO_PROD","evidence_refs":["agent_run:7/node:2"]}}`
		} else {
			workflowCalls++
		}

		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{
			"id":    "test",
			"model": "test-model",
			"choices": []map[string]any{
				{"index": 0, "message": map[string]string{"role": "assistant", "content": response}, "finish_reason": "stop"},
			},
		}); err != nil {
			t.Fatalf("encode response: %v", err)
		}
	})
	mod := &Module{
		dbPool: dbtest.NewMaestroTestDB(t),
		llm:    llmModule,
		config: ModuleConfig{}.WithDefaults(),
	}
	workflowRunID := insertWorkflowSignalScriptRun(t, t.Context(), mod.dbPool, "wf", "run")
	finalChoice := "RETURN_TO_PROD"
	graph := CausalWorkflowGraph{
		Workflow: CausalWorkflowRef{WorkflowRunID: workflowRunID, WorkflowID: "wf", RunID: "run", Status: "COMPLETED"},
		Graph: CausalGraph{
			Nodes: []CausalGraphNode{
				{SeqID: 10, Function: "agent.execute", SubgraphRef: "agent_run:7"},
			},
		},
		Subgraphs: CausalSubgraphs{
			"agent_run:7": {
				ParentRef: "node:10",
				AgentRun:  AgentRunRef{ID: 7, Status: "COMPLETED", FinalChoice: &finalChoice},
				Nodes: []CausalGraphNode{
					{SeqID: 2, Role: "TERMINAL", Function: "agent.tool.choose"},
				},
			},
		},
	}

	for i := 0; i < 2; i++ {
		result, err := executeActivity(t, func(ctx context.Context, graph CausalWorkflowGraph) (*causalWorkflowSignalResult, error) {
			return mod.extractCausalWorkflowSignalFromGraphWithOptions(ctx, graph, workflowSignalOptions{})
		}, graph)
		if err != nil {
			t.Fatalf("extractCausalWorkflowSignalFromGraphWithOptions() run %d error = %v", i+1, err)
		}
		if result.Signal["narrative"].(map[string]any)["fixed"] != "reset" {
			t.Fatalf("signal = %#v, want cached workflow narrative to compose", result.Signal)
		}
		mod.llm = nil
	}

	if agentCalls != 1 || workflowCalls != 1 {
		t.Fatalf("agentCalls=%d workflowCalls=%d, want one call each with second run served from cache", agentCalls, workflowCalls)
	}

	if _, err := mod.dbPool.Exec(t.Context(), `DELETE FROM script_workflow_runs WHERE id = @id`, pgx.NamedArgs{"id": workflowRunID}); err != nil {
		t.Fatalf("delete script workflow run: %v", err)
	}
	if got := countWorkflowSignalCacheRows(t, t.Context(), mod.dbPool); got != 0 {
		t.Fatalf("analysis_llm_summary_cache rows after script workflow delete = %d, want 0", got)
	}
}

func TestLLMSummaryCacheScopesSkipRunning(t *testing.T) {
	if _, ok := workflowSignalCacheKey(CausalWorkflowRef{WorkflowRunID: 42, Status: "RUNNING"}); ok {
		t.Fatalf("workflowSignalCacheKey(RUNNING) cacheable = true, want false")
	}
	if _, ok := agentSubgraphSignalCacheKey(42, CausalSubgraph{AgentRun: AgentRunRef{ID: 7, Status: "RUNNING"}}); ok {
		t.Fatalf("agentSubgraphSignalCacheKey(RUNNING) cacheable = true, want false")
	}
	if _, ok := workflowSignalCacheKey(CausalWorkflowRef{WorkflowRunID: 42, Status: ""}); ok {
		t.Fatalf("workflowSignalCacheKey(empty status) cacheable = true, want false")
	}
	if _, ok := agentSubgraphSignalCacheKey(42, CausalSubgraph{AgentRun: AgentRunRef{ID: 7, Status: "INDEXING_ERROR"}}); ok {
		t.Fatalf("agentSubgraphSignalCacheKey(INDEXING_ERROR) cacheable = true, want false")
	}
	if got, ok := workflowSignalCacheKey(CausalWorkflowRef{WorkflowRunID: 42, Status: "FAILED"}); !ok || got.workflowRunID != 42 || got.subjectRunID != 42 || got.summaryKind != llmSummaryKindWorkflowSignal {
		t.Fatalf("workflowSignalCacheKey(FAILED) = %+v, %v; want workflow summary key", got, ok)
	}
	if got, ok := agentSubgraphSignalCacheKey(42, CausalSubgraph{AgentRun: AgentRunRef{ID: 7, Status: "ERROR"}}); !ok || got.workflowRunID != 42 || got.subjectRunID != 7 || got.summaryKind != llmSummaryKindAgentSubgraphSignal {
		t.Fatalf("agentSubgraphSignalCacheKey(ERROR) = %+v, %v; want agent summary key", got, ok)
	}
}

func TestWorkflowSignalFrameFactsUseExitedBreakfixHistory(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)
	mod := &Module{dbPool: pool}

	insertWorkflowSignalHistoryEvent(t, ctx, pool, workflowSignalHistoryEventRef{
		NodeID:     "node-1",
		ClusterID:  "cluster-a",
		WorkflowID: "wf",
		RunID:      "run",
		BreakfixID: 1,
		OccurredAt: time.Date(2026, 5, 8, 12, 0, 0, 0, time.UTC),
	}, history.EXITED_BREAKFIX, nil)

	facts, err := mod.workflowSignalFrameFacts(ctx, CausalWorkflowRef{WorkflowID: "wf", RunID: "run"})
	if err != nil {
		t.Fatalf("workflowSignalFrameFacts returned error: %v", err)
	}
	if !facts.ReturnedToService {
		t.Fatalf("ReturnedToService = false, want true from EXITED_BREAKFIX history")
	}

	otherWorkflow, err := mod.workflowSignalFrameFacts(ctx, CausalWorkflowRef{WorkflowID: "other-wf", RunID: "run"})
	if err != nil {
		t.Fatalf("workflowSignalFrameFacts(other) returned error: %v", err)
	}
	if otherWorkflow.ReturnedToService {
		t.Fatalf("ReturnedToService = true for mismatched workflow_id")
	}
}

func TestWorkflowSignalFactsBookReflectsReturnedToService(t *testing.T) {
	graph := CausalWorkflowGraph{
		Workflow: CausalWorkflowRef{WorkflowID: "wf", RunID: "run"},
		Graph: CausalGraph{
			Nodes: []CausalGraphNode{
				{SeqID: 1, Role: "TRIGGER", Function: "break_fix_entry", InferredOutcome: "NOT_INFERRED"},
			},
		},
	}

	frame := buildWorkflowSignalFrame(graph, nil, workflowSignalFrameFacts{ReturnedToService: true})
	factsBook := workflowSignalFactsBook(frame)
	metadata := factsBook["metadata"].(map[string]any)
	terminalAssessment := metadata["terminal_assessment"].(map[string]any)
	if terminalAssessment["node_returned_to_service"] != true {
		t.Fatalf("node_returned_to_service = %#v, want true", terminalAssessment["node_returned_to_service"])
	}
	if terminalAssessment["node_issue_resolved"] != true {
		t.Fatalf("node_issue_resolved = %#v, want true when returned to service", terminalAssessment["node_issue_resolved"])
	}
}

func TestWorkflowSignalFactsBookReturnedToServiceFalseByDefault(t *testing.T) {
	graph := CausalWorkflowGraph{
		Workflow: CausalWorkflowRef{WorkflowID: "wf", RunID: "run"},
		Graph: CausalGraph{
			Nodes: []CausalGraphNode{
				{SeqID: 1, Role: "TRIGGER", Function: "break_fix_entry", InferredOutcome: "NOT_INFERRED"},
				{SeqID: 20, Role: "TERMINAL", Function: "agent.tool.choose", InferredOutcome: "SUCCESS"},
			},
		},
	}

	frame := buildWorkflowSignalFrame(graph, nil, workflowSignalFrameFacts{})
	factsBook := workflowSignalFactsBook(frame)
	metadata := factsBook["metadata"].(map[string]any)
	terminalAssessment := metadata["terminal_assessment"].(map[string]any)
	if terminalAssessment["node_returned_to_service"] != false {
		t.Fatalf("node_returned_to_service = %#v, want false when returnedToService=false", terminalAssessment["node_returned_to_service"])
	}
}

func TestWorkflowSignalFrameBuildsDeterministicEpisodes(t *testing.T) {
	finalChoice := "RETURN_TO_PROD"
	graph := CausalWorkflowGraph{
		Workflow: CausalWorkflowRef{
			WorkflowID: "wf",
			RunID:      "run",
			Status:     "COMPLETED",
			StartedAt:  time.Date(2026, 4, 28, 22, 50, 35, 0, time.UTC),
		},
		NodeDetails: map[string]any{
			"node_id":    "pool0-00171",
			"cluster_id": "192.0.2.10",
			"reason":     "[HC] NONE hw_sys_gpu_pci_bus_speed: GPU Tray device;",
		},
		Graph: CausalGraph{
			Nodes: []CausalGraphNode{
				{SeqID: 31, Role: "TRIGGER", Function: "break_fix_entry"},
				{SeqID: 318, Role: "DIAGNOSIS", Function: "recidivism_check", ReturnDetail: "failed twice in 168 hours"},
				{SeqID: 336, Role: "ESCALATION", Function: "handle_support_ticket"},
				{SeqID: 384, Role: "ESCALATION", Function: "ticketing.create_request"},
				{SeqID: 423, Role: "POST_ESCALATION", Function: "handle_ticket_close_reason"},
				{SeqID: 510, Role: "DIAGNOSIS", Function: "agent.execute", InferredOutcome: "SUCCESS", SubgraphRef: "agent_run:859"},
				{SeqID: 642, Role: "ESCALATION", Function: "update_ticket_with_agent_results_and_reopen"},
			},
			Edges: []CausalGraphEdge{
				{FromSeq: 31, EdgeType: "CAUSED", ToSeq: 318},
				{FromSeq: 318, EdgeType: "ESCALATED_TO", ToSeq: 336},
				{FromSeq: 336, EdgeType: "THEN", ToSeq: 384},
				{FromSeq: 384, EdgeType: "THEN", ToSeq: 423},
				{FromSeq: 423, EdgeType: "THEN", ToSeq: 510},
				{FromSeq: 510, EdgeType: "ESCALATED_TO", ToSeq: 642},
			},
		},
		Subgraphs: CausalSubgraphs{
			"agent_run:859": {
				ParentRef: "node:510",
				AgentRun:  AgentRunRef{ID: 859, FinalChoice: &finalChoice},
				Nodes: []CausalGraphNode{
					{SeqID: 7, Role: "ACTION", Function: "agent_healthcheck", InferredOutcome: "FAIL"},
					{SeqID: 58, Role: "VALIDATION", Function: "agent_single_node_validation", InferredOutcome: "SUCCESS"},
				},
			},
		},
	}

	frame := buildWorkflowSignalFrame(graph, nil, workflowSignalFrameFacts{})
	factsBook := workflowSignalFactsBook(frame)
	metadata := factsBook["metadata"].(map[string]any)
	triggerReason := metadata["trigger_reason"].(map[string]any)
	if triggerReason["raw"] != "[HC] NONE hw_sys_gpu_pci_bus_speed: GPU Tray device;" {
		t.Fatalf("trigger_reason.raw = %#v", triggerReason["raw"])
	}
	if _, present := triggerReason["normalized_components"]; present {
		t.Fatalf("trigger_reason should not expose guessed components: %#v", triggerReason)
	}
	terminalAssessment := metadata["terminal_assessment"].(map[string]any)
	if terminalAssessment["node_returned_to_service"] != false {
		t.Fatalf("node_returned_to_service = %#v, want false without top-level terminal success", terminalAssessment["node_returned_to_service"])
	}
	if terminalAssessment["node_issue_resolved"] != true {
		t.Fatalf("node_issue_resolved = %#v, want true from agent validation evidence", terminalAssessment["node_issue_resolved"])
	}

	episodes := factsBook["episodes"].([]any)
	if len(episodes) != 2 {
		t.Fatalf("episodes = %#v, want trigger episode and post-escalation episode", episodes)
	}
	if _, present := factsBook["graph"]; present {
		t.Fatalf("facts book should not duplicate graph summaries: %#v", factsBook["graph"])
	}
	edges := factsBook["edges"].([]any)
	if !hasCausalEdge(edges, "node:384", "node:423", "THEN") {
		t.Fatalf("edges = %#v, want stitched cross-episode edge", edges)
	}

	first := episodes[0].(map[string]any)
	for _, key := range []string{"facts", "causal_chain", "error", "escalations"} {
		if _, present := first[key]; present {
			t.Fatalf("episode should only contain boundaries and state, found %q in %#v", key, first)
		}
	}
	firstRefs := first["node_refs"].([]any)
	if len(firstRefs) == 0 || firstRefs[0] != "node:31" {
		t.Fatalf("first episode refs = %#v, want trigger node first", firstRefs)
	}
	if first["terminal_state"] != "escalated" {
		t.Fatalf("first terminal_state = %#v, want escalated", first["terminal_state"])
	}

	second := episodes[1].(map[string]any)
	secondRefs := second["node_refs"].([]any)
	if len(secondRefs) == 0 || secondRefs[0] != "node:423" {
		t.Fatalf("second episode refs = %#v, want post-escalation node first", secondRefs)
	}
	nodes := factsBook["nodes"].([]any)
	agentNode := findNode(t, nodes, "agent.execute")
	if agentNode["subgraph_ref"] != "agent_run:859" {
		t.Fatalf("agent node subgraph_ref = %#v, want agent_run:859", agentNode["subgraph_ref"])
	}
}

func TestComposeWorkflowSignalKeepsFrameAndFiltersEvidenceRefs(t *testing.T) {
	frame := buildWorkflowSignalFrame(CausalWorkflowGraph{
		Workflow: CausalWorkflowRef{Status: "COMPLETED"},
		Graph: CausalGraph{
			Nodes: []CausalGraphNode{
				{SeqID: 1, Role: "TRIGGER", Function: "entry"},
				{SeqID: 2, Role: "DIAGNOSIS", Function: "diagnose"},
			},
		},
		Subgraphs: CausalSubgraphs{
			"agent_run:7": {
				Nodes: []CausalGraphNode{{SeqID: 3, Role: "TERMINAL", Function: "agent.tool.choose"}},
			},
		},
	}, nil, workflowSignalFrameFacts{})
	enrichment := map[string]any{
		"metadata": map[string]any{"workflow_status": "FAILED"},
		"episode_narratives": []any{
			map[string]any{
				"episode_id": "episode_1",
				"narrative": map[string]any{
					"evidence_refs": []any{"node:1", "node:999", "agent_run:7/node:3", "agent_run:7/node:999"},
				},
			},
		},
		"error_summary": map[string]any{
			"primary_concerns": []any{
				map[string]any{"evidence_refs": []any{"node:2", "node:999"}},
			},
		},
	}

	got := composeWorkflowSignal(frame, enrichment)
	metadata := workflowSignalFactsBook(got)["metadata"].(map[string]any)
	if metadata["workflow_status"] != "COMPLETED" {
		t.Fatalf("workflow_status = %#v, want deterministic frame value", metadata["workflow_status"])
	}
	narrative := got["episode_narratives"].([]any)[0].(map[string]any)["narrative"].(map[string]any)
	episodeRefs := narrative["evidence_refs"].([]any)
	if len(episodeRefs) != 2 || episodeRefs[0] != "node:1" || episodeRefs[1] != "agent_run:7/node:3" {
		t.Fatalf("episode evidence_refs = %#v, want only deterministic source refs", episodeRefs)
	}
	concernRefs := got["error_summary"].(map[string]any)["primary_concerns"].([]any)[0].(map[string]any)["evidence_refs"].([]any)
	if len(concernRefs) != 1 || concernRefs[0] != "node:2" {
		t.Fatalf("concern evidence_refs = %#v, want valid ref kept and invalid ref dropped", concernRefs)
	}
}

func TestParseWorkflowSignalJSONNormalizesStrictObject(t *testing.T) {
	raw := `{
		"rank": 1,
		"confidence": 0.9,
		"evidence_refs": ["node:362", "agent_run:7/node:2", 999],
		"narrative": {"trigger": "drain", "confidence": 0.9},
		"primary_concerns": [{"component": "IB", "evidence_refs": ["node:362"], "confidence": 0.9}],
		"mixed": [1, 1.5]
	}`

	got, err := parseWorkflowSignalJSON(raw)
	if err != nil {
		t.Fatalf("parseWorkflowSignalJSON() error = %v", err)
	}
	assertNoScoreKeys(t, got)
	refs := got["evidence_refs"].([]any)
	if len(refs) != 2 || refs[0] != "node:362" || refs[1] != "agent_run:7/node:2" {
		t.Fatalf("evidence_refs = %#v, want valid workflow and agent refs", refs)
	}
	mixed := got["mixed"].([]any)
	if _, ok := mixed[0].(int64); !ok {
		t.Fatalf("mixed[0] = %#v (%T), want int64", mixed[0], mixed[0])
	}
	if _, ok := mixed[1].(float64); !ok {
		t.Fatalf("mixed[1] = %#v (%T), want float64", mixed[1], mixed[1])
	}

	for _, raw := range []string{
		"```json\n{\"narrative\":{}}\n```",
		"prefix {\"narrative\":{}}",
		"{\"narrative\":{}}{}",
	} {
		if _, err := parseWorkflowSignalJSON(raw); err == nil {
			t.Fatalf("parseWorkflowSignalJSON(%q) returned nil error", raw)
		}
	}
}

func TestCanonicalAgentSubgraphSignalKeepsOnlyCurrentRefs(t *testing.T) {
	finalChoice := "RETURN_TO_PROD"
	subgraph := CausalSubgraph{
		ParentRef: "node:10",
		AgentRun:  AgentRunRef{FinalChoice: &finalChoice},
		Nodes: []CausalGraphNode{
			{SeqID: 2, Role: "TERMINAL", Function: "agent.tool.choose"},
		},
	}
	signal := map[string]any{
		"story": "agent finished",
		"narrative": map[string]any{
			"evidence_refs": []any{"agent_run:7/node:2", "agent_run:8/node:2", "node:2", 999},
		},
	}

	got := canonicalAgentSubgraphSignal("agent_run:7", subgraph, signal)
	if got["parent_evidence_ref"] != "node:10" {
		t.Fatalf("parent_evidence_ref = %#v, want node:10", got["parent_evidence_ref"])
	}
	if got["final_choice"] != "RETURN_TO_PROD" {
		t.Fatalf("final_choice = %#v, want RETURN_TO_PROD", got["final_choice"])
	}
	narrative := got["narrative"].(map[string]any)
	refs := narrative["evidence_refs"].([]any)
	if len(refs) != 1 || refs[0] != "agent_run:7/node:2" {
		t.Fatalf("evidence_refs = %#v, want only refs from current agent subgraph", refs)
	}
	if narrative["final_state"] != "RETURN_TO_PROD" {
		t.Fatalf("final_state = %#v, want fallback from agent run", narrative["final_state"])
	}
}

func TestCompactSubgraphForLLMPreservesCitationsAndTrimsNoise(t *testing.T) {
	bigToolOutput := strings.Repeat("A", 5000) + "MIDDLE_CONTENT_SHOULD_BE_OMITTED" + strings.Repeat("B", 5000)
	finalChoice := "RETURN_TO_PROD"
	subgraph := CausalSubgraph{
		Kind:      "agent_run",
		ParentRef: "node:510",
		AgentRun:  AgentRunRef{ID: 859, Label: "default", Status: "COMPLETED", FinalChoice: &finalChoice},
		Edges: []CausalGraphEdge{
			{FromSeq: 1, EdgeType: "THEN", ToSeq: 2},
		},
		Nodes: []CausalGraphNode{
			{
				SeqID:           1,
				Role:            "DIAGNOSIS",
				Function:        "agent.tool.agent_healthcheck",
				InferredOutcome: "SUCCESS",
				Args: map[string]any{
					"tool_name":  "agent_healthcheck",
					"tool_input": "agent_healthcheck()",
					"debug":      "SHOULD_NOT_APPEAR",
					"assistant_message": map[string]any{
						"content":     "Run healthcheck.",
						"sequence_id": "ASSISTANT_TRANSPORT_SHOULD_NOT_APPEAR",
					},
				},
				ReturnDetail: map[string]any{
					"tool_output": bigToolOutput,
					"user_message": map[string]any{
						"content":     "healthcheck completed",
						"sequence_id": "USER_TRANSPORT_SHOULD_NOT_APPEAR",
					},
				},
			},
			{
				SeqID:    2,
				Role:     "TERMINAL",
				Function: "agent.tool.choose",
				Args:     map[string]any{"tool_name": "choose", "tool_input": `choose("RETURN_TO_PROD", "ok")`},
				ReturnDetail: map[string]any{
					"final_choice": "RETURN_TO_PROD",
					"success":      true,
				},
			},
		},
	}

	compacted := compactSubgraphForLLM(subgraph)
	if len(compacted.Nodes) != len(subgraph.Nodes) || len(compacted.Edges) != len(subgraph.Edges) {
		t.Fatalf("compacted graph shape changed: %#v", compacted)
	}
	refs := causalAgentSubgraphSourceRefs("agent_run:859", compacted)
	if len(refs) != 2 || refs[0] != "agent_run:859/node:1" || refs[1] != "agent_run:859/node:2" {
		t.Fatalf("compacted refs = %#v, want every node to stay citable", refs)
	}

	args := compacted.Nodes[0].Args.(map[string]any)
	if args["tool_name"] != "agent_healthcheck" || args["tool_input"] != "agent_healthcheck()" {
		t.Fatalf("agent tool args trimmed incorrectly: %#v", args)
	}
	if _, present := args["debug"]; present {
		t.Fatalf("agent tool args kept debug payload: %#v", args)
	}
	assistantMessage := args["assistant_message"].(map[string]any)
	if assistantMessage["content"] != "Run healthcheck." || len(assistantMessage) != 1 {
		t.Fatalf("assistant message = %#v, want content only", assistantMessage)
	}

	ret := compacted.Nodes[0].ReturnDetail.(map[string]any)
	out := ret["tool_output"].(string)
	if !strings.Contains(out, "bytes omitted") || strings.Contains(out, "MIDDLE_CONTENT_SHOULD_BE_OMITTED") {
		t.Fatalf("large tool_output was not compacted correctly: %q", out)
	}
	userMessage := ret["user_message"].(map[string]any)
	if userMessage["content"] != "healthcheck completed" || len(userMessage) != 1 {
		t.Fatalf("user message = %#v, want content only", userMessage)
	}
	terminalReturn := compacted.Nodes[1].ReturnDetail.(map[string]any)
	if terminalReturn["final_choice"] != "RETURN_TO_PROD" {
		t.Fatalf("terminal return mutated: %#v", terminalReturn)
	}
}

func TestWorkflowFactbookForLLMKeepsSignalPayloadsOnly(t *testing.T) {
	keptArgs := map[string]any{"keep": "ME"}
	keptReturn := []any{"keep-return"}
	droppedArgs := map[string]any{"drop": "this-decision-payload"}
	droppedReturn := []any{"drop-return"}
	factbook := workflowFactbook{
		"metadata": map[string]any{"workflow_id": "wf"},
		"edges": []any{
			map[string]any{"from_ref": "node:1", "to_ref": "node:2", "edge_type": "THEN"},
		},
		"agent_details": []any{map[string]any{"agent_ref": "agent_run:7", "story": "agent stayed compact"}},
		"episodes": []any{
			map[string]any{"episode_id": "episode_1", "node_refs": []any{"node:1", "node:2", "node:3", "node:4", "node:5", "node:6", "node:7"}},
		},
		"nodes": []any{
			map[string]any{"ref": "node:1", "role": "TRIGGER", "function": "break_fix_entry", "inferred_outcome": "NOT_INFERRED", "args": keptArgs, "return": keptReturn},
			map[string]any{"ref": "node:2", "role": "DIAGNOSIS", "function": "get_triage_runbook_for_reason", "inferred_outcome": "NOT_INFERRED", "args": droppedArgs, "return": droppedReturn},
			map[string]any{"ref": "node:3", "role": "DECISION", "function": "is_node_in_production", "inferred_outcome": "NOT_INFERRED", "args": droppedArgs, "return": droppedReturn},
			map[string]any{"ref": "node:4", "role": "ESCALATION", "function": "handle_support_ticket", "inferred_outcome": "NOT_INFERRED", "args": keptArgs, "return": keptReturn},
			map[string]any{"ref": "node:5", "role": "VALIDATION", "function": "runbooks.health_check", "inferred_outcome": "SUCCESS", "args": keptArgs, "return": keptReturn},
			map[string]any{"ref": "node:6", "role": "DIAGNOSIS", "function": "agent.execute", "inferred_outcome": "SUCCESS", "summary": "agent ran", "subgraph_ref": "agent_run:7", "args": keptArgs, "return": keptReturn},
			map[string]any{"ref": "node:7", "role": "TERMINAL", "function": "fail", "inferred_outcome": "FAIL", "args": keptArgs, "return": keptReturn},
		},
	}

	compacted := workflowFactbookForLLM(factbook)
	if compacted["metadata"].(map[string]any)["workflow_id"] != "wf" {
		t.Fatalf("metadata mutated: %#v", compacted["metadata"])
	}
	if details := compacted["agent_details"].([]any); len(details) != 1 {
		t.Fatalf("agent_details mutated: %#v", compacted["agent_details"])
	}
	if nodes := factbook["nodes"].([]any); len(nodes) != 7 {
		t.Fatalf("LLM view mutated original factbook: %d nodes, want 7", len(nodes))
	}

	nodes := compacted["nodes"].([]any)
	wantKept := map[string]bool{
		"node:1": true,
		"node:2": false,
		"node:3": false,
		"node:4": true,
		"node:5": true,
		"node:6": true,
		"node:7": true,
	}
	for _, item := range nodes {
		node := item.(map[string]any)
		ref := node["ref"].(string)
		if node["role"] == nil || node["function"] == nil || node["inferred_outcome"] == nil {
			t.Fatalf("node %s missing core fields: %#v", ref, node)
		}
		_, hasArgs := node["args"]
		_, hasReturn := node["return"]
		if wantKept[ref] != (hasArgs && hasReturn) {
			t.Fatalf("node %s args/return kept = %v/%v, want kept=%v: %#v", ref, hasArgs, hasReturn, wantKept[ref], node)
		}
		if ref == "node:6" {
			if node["subgraph_ref"] != "agent_run:7" || node["summary"] != "agent ran" {
				t.Fatalf("agent node lost subgraph summary: %#v", node)
			}
			continue
		}
		if _, present := node["subgraph_ref"]; present {
			t.Fatalf("node %s leaked empty subgraph_ref: %#v", ref, node)
		}
		if _, present := node["summary"]; present {
			t.Fatalf("node %s leaked empty summary: %#v", ref, node)
		}
	}
}

func TestWorkflowFactbookForLLMDedupesRepeatedLargePayloads(t *testing.T) {
	largePayload := map[string]any{
		"name": "repeated-config",
		"blob": strings.Repeat("x", minSharedLLMPayloadBytes),
	}
	factbook := workflowFactbook{
		"nodes": []any{
			map[string]any{"ref": "node:1", "role": "TRIGGER", "function": "entry", "inferred_outcome": "NOT_INFERRED", "args": []any{largePayload, "node-a"}},
			map[string]any{"ref": "node:2", "role": "VALIDATION", "function": "validate", "inferred_outcome": "SUCCESS", "return": []any{largePayload, "ok"}},
		},
	}

	compacted := workflowFactbookForLLM(factbook)
	shared, ok := compacted["shared_payloads"].(map[string]any)
	if !ok || len(shared) != 1 {
		t.Fatalf("shared_payloads = %#v, want one shared payload", compacted["shared_payloads"])
	}
	nodes := compacted["nodes"].([]any)
	args := nodes[0].(map[string]any)["args"].([]any)
	ref, ok := args[0].(sharedLLMPayloadRef)
	if !ok || ref.Ref == "" {
		t.Fatalf("first arg = %#v, want shared payload ref", args[0])
	}
	returnDetail := nodes[1].(map[string]any)["return"].([]any)
	if returnDetail[0] != ref {
		t.Fatalf("return detail ref = %#v, want same ref %#v", returnDetail[0], ref)
	}
	sharedPayload := shared[ref.Ref].(map[string]any)
	if sharedPayload["occurrences"] != 2 || sharedPayload["kind"] != "object" {
		t.Fatalf("shared payload = %#v, want object with two occurrences", sharedPayload)
	}
}

func containsAnyString(values []any, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func hasCausalEdge(edges []any, fromRef string, toRef string, edgeType string) bool {
	for _, edge := range edges {
		edgeMap, ok := edge.(map[string]any)
		if !ok {
			continue
		}
		if edgeMap["from_ref"] == fromRef && edgeMap["to_ref"] == toRef && edgeMap["edge_type"] == edgeType {
			return true
		}
	}
	return false
}

func findNode(t *testing.T, nodes []any, function string) map[string]any {
	t.Helper()
	for _, node := range nodes {
		nodeMap, ok := node.(map[string]any)
		if !ok {
			continue
		}
		if nodeMap["function"] == function {
			return nodeMap
		}
	}
	t.Fatalf("nodes = %#v, want function %q", nodes, function)
	return nil
}

type workflowSignalHistoryEventRef struct {
	NodeID     string
	ClusterID  string
	WorkflowID string
	RunID      string
	BreakfixID int
	OccurredAt time.Time
}

func insertWorkflowSignalHistoryEvent(t *testing.T, ctx context.Context, pool *pgxpool.Pool, ref workflowSignalHistoryEventRef, eventType string, tags map[string]string) {
	t.Helper()
	if tags == nil {
		tags = map[string]string{}
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO node_history (
			tenant_uuid, hostname, cluster_id, workflow_id, run_id, event_type,
			tags, breakfix_id, occurred_at, created_at
		)
		VALUES (
			@tenant_uuid, @hostname, @cluster_id, @workflow_id, @run_id, @event_type,
			@tags, @breakfix_id, @occurred_at, @created_at
		)
	`, pgx.NamedArgs{
		"tenant_uuid": tenant.DefaultTenantUUID,
		"hostname":    ref.NodeID,
		"cluster_id":  ref.ClusterID,
		"workflow_id": ref.WorkflowID,
		"run_id":      ref.RunID,
		"event_type":  eventType,
		"tags":        tags,
		"breakfix_id": ref.BreakfixID,
		"occurred_at": ref.OccurredAt,
		"created_at":  ref.OccurredAt,
	}); err != nil {
		t.Fatalf("insert node workflow history: %v", err)
	}
}

func insertWorkflowSignalScriptRun(t *testing.T, ctx context.Context, pool *pgxpool.Pool, workflowID, runID string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO script_workflow_runs (
			tenant_uuid, workflow_id, run_id, script_name, script_sha256,
			started_at, completed_at, status, indexed_by_version
		)
		VALUES (
			@tenant_uuid, @workflow_id, @run_id, 'workflow.star', 'sha',
			NOW(), NOW(), 'COMPLETED', 1
		)
		RETURNING id
	`, pgx.NamedArgs{
		"tenant_uuid": tenant.DefaultTenantUUID,
		"workflow_id": workflowID,
		"run_id":      runID,
	}).Scan(&id); err != nil {
		t.Fatalf("insert script workflow run: %v", err)
	}
	return id
}

func countWorkflowSignalCacheRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM analysis_llm_summary_cache`).Scan(&count); err != nil {
		t.Fatalf("count analysis llm summary cache rows: %v", err)
	}
	return count
}

func assertNoScoreKeys(t *testing.T, value any) {
	t.Helper()
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			if workflowSignalScoreKey(key) {
				t.Fatalf("found score key %q in %#v", key, v)
			}
			assertNoScoreKeys(t, child)
		}
	case []any:
		for _, child := range v {
			assertNoScoreKeys(t, child)
		}
	}
}
