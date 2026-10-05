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
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
)

func TestBuilderBuildFromEventsAddsTriggerAndStitches(t *testing.T) {
	classifier := newTestClassifier(func(_ context.Context, args llm.ChatArgs) (*llm.ChatResult, error) {
		if !strings.Contains(args.Messages[0].Content, `"seq": 2`) || !strings.Contains(args.Messages[0].Content, `"seq": 4`) {
			t.Fatalf("classification prompt did not include expected child calls: %s", args.Messages[0].Content)
		}
		return &llm.ChatResult{
			Response: `{"calls":[{"seq":2,"role":"DIAGNOSIS"},{"seq":4,"role":"FIX"}]}`,
		}, nil
	})
	builder := newBuilder(nil, classifier)

	events := []WorkflowEvent{
		evt(1, EventFunctionCall, "break_fix_entry", nil),
		evt(2, EventFunctionCall, "diagnose", nil),
		evt(3, EventFunctionReturn, "diagnose", intp(2)),
		evt(4, EventFunctionCall, "repair", nil),
		evt(5, EventFunctionReturn, "repair", intp(4)),
		evt(6, EventFunctionReturn, "break_fix_entry", intp(1)),
	}

	graph, err := builder.buildFromEventsWithRoleCache(context.Background(), events, map[roleIdentity]string{}, false)
	if err != nil {
		t.Fatalf("BuildFromEvents returned error: %v", err)
	}
	if len(graph.Nodes) != 3 {
		t.Fatalf("BuildFromEvents returned %d nodes, want 3", len(graph.Nodes))
	}

	if graph.Nodes[0].Role != RoleTrigger {
		t.Fatalf("first node role = %s, want TRIGGER", graph.Nodes[0].Role)
	}
	if graph.Nodes[0].ClassifiedBy != "deterministic" {
		t.Fatalf("trigger ClassifiedBy = %s, want deterministic", graph.Nodes[0].ClassifiedBy)
	}

	assertEdge(t, graph, 1, 2, EdgeCaused)
	assertEdge(t, graph, 2, 4, EdgeAttempted)
}

func strp(value string) *string { return &value }

func TestBuilderBuildFromEventsRequiresClassifierOnlyWhenTargetsRemain(t *testing.T) {
	builder := newBuilder(nil, nil)

	t.Run("trigger only", func(t *testing.T) {
		graph, err := builder.buildFromEventsWithRoleCache(context.Background(), []WorkflowEvent{
			evt(1, EventFunctionCall, "break_fix_entry", nil),
			evt(2, EventFunctionReturn, "break_fix_entry", intp(1)),
		}, map[roleIdentity]string{}, false)
		if err != nil {
			t.Fatalf("BuildFromEvents returned error: %v", err)
		}
		if len(graph.Nodes) != 1 || graph.Nodes[0].Role != RoleTrigger {
			t.Fatalf("BuildFromEvents returned %+v, want one trigger", graph.Nodes)
		}
	})

	t.Run("child target", func(t *testing.T) {
		_, err := builder.buildFromEventsWithRoleCache(context.Background(), []WorkflowEvent{
			evt(1, EventFunctionCall, "break_fix_entry", nil),
			evt(2, EventFunctionCall, "diagnose", nil),
			evt(3, EventFunctionReturn, "diagnose", intp(2)),
			evt(4, EventFunctionReturn, "break_fix_entry", intp(1)),
		}, map[roleIdentity]string{}, false)
		if err == nil || !strings.Contains(err.Error(), "classifier is not configured") {
			t.Fatalf("BuildFromEvents error = %v, want classifier error", err)
		}
	})
}

func TestBuilderBuildFromEventsTreatsAgentExecuteAsCausalAnchor(t *testing.T) {
	builder := newBuilder(nil, nil)

	graph, err := builder.buildFromEventsWithRoleCache(context.Background(), []WorkflowEvent{
		evt(1, EventFunctionCall, "entry", nil),
		evt(2, EventFunctionCall, "agent.execute", nil),
		evt(3, EventFunctionReturn, "agent.execute", intp(2)),
		evt(4, EventFunctionReturn, "entry", intp(1)),
	}, map[roleIdentity]string{}, false)
	if err != nil {
		t.Fatalf("BuildFromEvents returned error: %v", err)
	}
	if len(graph.Nodes) != 2 {
		t.Fatalf("len(graph.Nodes) = %d, want trigger + agent.execute", len(graph.Nodes))
	}
	if graph.Nodes[1].Function != "agent.execute" || graph.Nodes[1].Role != RoleDiagnosis || graph.Nodes[1].ClassifiedBy != "deterministic" {
		t.Fatalf("agent node = %+v, want deterministic diagnosis anchor", graph.Nodes[1])
	}
}

func TestBuilderBuildFromEventsKeepsDeepAgentExecuteAnchor(t *testing.T) {
	classifier := newTestClassifier(func(_ context.Context, _ llm.ChatArgs) (*llm.ChatResult, error) {
		return &llm.ChatResult{
			Response: `{"calls":[{"seq":2,"role":"ESCALATION"},{"seq":3,"role":"ACTION"},{"seq":4,"role":"DIAGNOSIS"}]}`,
		}, nil
	})
	builder := newBuilder(nil, classifier)

	graph, err := builder.buildFromEventsWithRoleCache(context.Background(), []WorkflowEvent{
		evt(1, EventFunctionCall, "entry", nil),
		evt(2, EventFunctionCall, "handle_ticket_close_reason", nil),
		evt(3, EventFunctionCall, "run_agents", nil),
		evt(4, EventFunctionCall, "run_agent_triage", nil),
		evt(5, EventFunctionCall, "agent.execute", nil),
		evt(6, EventFunctionReturn, "agent.execute", intp(5)),
		evt(7, EventFunctionReturn, "run_agent_triage", intp(4)),
		evt(8, EventFunctionReturn, "run_agents", intp(3)),
		evt(9, EventFunctionReturn, "handle_ticket_close_reason", intp(2)),
		evt(10, EventFunctionReturn, "entry", intp(1)),
	}, map[roleIdentity]string{}, false)
	if err != nil {
		t.Fatalf("BuildFromEvents returned error: %v", err)
	}

	for _, node := range graph.Nodes {
		if node.Function == "agent.execute" {
			if node.SeqID != 5 || node.Role != RoleDiagnosis || node.ClassifiedBy != "deterministic" {
				t.Fatalf("agent node = %+v, want deep deterministic diagnosis anchor", node)
			}
			return
		}
	}
	t.Fatalf("graph.Nodes = %+v, missing deep agent.execute anchor", graph.Nodes)
}

func TestAttachFunctionCallDetails(t *testing.T) {
	graph := CausalGraph{
		Nodes: []CausalGraphNode{
			{SeqID: 1, Function: "entry"},
			{SeqID: 2, Function: "diagnose"},
		},
	}
	functionCallDetails := map[int]CausalGraphNode{
		2: {SeqID: 2, ArgsDetail: `["node-a"]`, ReturnDetail: `["result"]`},
	}

	got := attachFunctionCallDetails(graph, functionCallDetails)
	if got.Nodes[0].ArgsDetail != "" || got.Nodes[0].ReturnDetail != "" {
		t.Fatalf("attachFunctionCallDetails unexpectedly changed node 1: %+v", got.Nodes[0])
	}
	if got.Nodes[1].ArgsDetail != `["node-a"]` || got.Nodes[1].ReturnDetail != `["result"]` {
		t.Fatalf("attachFunctionCallDetails node 2 = %+v", got.Nodes[1])
	}
}

func TestBuildAgentGraphClassifiesToolsAndUsesChooseTerminal(t *testing.T) {
	startedAt := time.Date(2026, 5, 2, 12, 0, 0, 0, time.UTC)
	choice := "ISSUE_FOUND"
	description := "Found mlx5_4 down"
	run := agentRunRecord{
		AgentRunReference: AgentRunReference{
			ID:               7,
			WorkflowID:       "agent-wf",
			RunID:            "agent-run",
			Label:            "diagnostic",
			Status:           "COMPLETED",
			StartedAt:        startedAt,
			FinalChoice:      &choice,
			FinalDescription: &description,
		},
		Messages: []agentMessageRecord{
			{SequenceID: 1, Iteration: 0, Role: "system", Content: "tool docs", CreatedAt: startedAt},
			{SequenceID: 2, Iteration: 0, Role: "user", Content: "inspect node", CreatedAt: startedAt.Add(time.Second)},
			{SequenceID: 3, Iteration: 1, Role: "assistant", Content: "I will check IB", CreatedAt: startedAt.Add(2 * time.Second)},
			{SequenceID: 4, Iteration: 1, Role: "user", Content: "**Execution Output**\n\n```console\nmlx5_4 down\n```", CreatedAt: startedAt.Add(3*time.Second + time.Millisecond)},
		},
		ToolCalls: []agentToolCallRecord{
			{SequenceID: 1, Iteration: 1, ToolName: "check_ib", ToolOutput: strp("mlx5_4 down"), CreatedAt: startedAt.Add(3 * time.Second)},
			{SequenceID: 2, Iteration: 2, ToolName: "choose", ToolOutput: strp("ChoiceResult"), CreatedAt: startedAt.Add(4 * time.Second)},
		},
	}
	builder := newBuilder(nil, newTestClassifier(func(_ context.Context, args llm.ChatArgs) (*llm.ChatResult, error) {
		if strings.Contains(args.Messages[0].Content, `"seq": 2`) {
			t.Fatalf("choose terminal should not be sent to llm: %s", args.Messages[0].Content)
		}
		return &llm.ChatResult{Response: `{"calls":[{"seq":1,"role":"VALIDATION"}]}`}, nil
	}))

	got, err := builder.buildAgentGraphWithRoleCache(context.Background(), run, map[roleIdentity]string{}, false)
	if err != nil {
		t.Fatalf("buildAgentGraph returned error: %v", err)
	}
	if len(got.Nodes) != 2 {
		t.Fatalf("len(graph.Nodes) = %d, want tool + choose", len(got.Nodes))
	}
	if got.Nodes[0].Function != "agent.tool.check_ib" || got.Nodes[0].Role != RoleValidation {
		t.Fatalf("tool node = %+v, want classified validation tool", got.Nodes[0])
	}
	if got.Nodes[1].Function != "agent.tool.choose" || got.Nodes[1].Role != RoleTerminal || got.Nodes[1].InferredOutcome != InferredOutcomeSuccess {
		t.Fatalf("choose node = %+v, want successful terminal choose", got.Nodes[1])
	}
	if !strings.Contains(got.Nodes[0].ArgsDetail, `"assistant_message"`) || !strings.Contains(got.Nodes[0].ArgsDetail, `I will check IB`) {
		t.Fatalf("tool args did not fold assistant message: %s", got.Nodes[0].ArgsDetail)
	}
	if !strings.Contains(got.Nodes[0].ReturnDetail, `"user_message"`) || !strings.Contains(got.Nodes[0].ReturnDetail, `mlx5_4 down`) {
		t.Fatalf("tool return did not fold user execution output: %s", got.Nodes[0].ReturnDetail)
	}
}
