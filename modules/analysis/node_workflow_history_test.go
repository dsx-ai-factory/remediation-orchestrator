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

func TestLoadNodeWorkflowHistoryRefsIncludesCurrentAndNewestDistinct(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)
	mod := &Module{dbPool: pool}
	now := time.Date(2026, 5, 7, 18, 0, 0, 0, time.UTC)

	insertNodeWorkflowHistory(t, ctx, pool, nodeWorkflowRef{
		NodeID:      "node-1",
		WorkflowID:  "wf-old",
		RunID:       "run-old",
		BreakfixID:  1,
		OccurredAt:  now.Add(-10 * 24 * time.Hour),
		TriageClass: "old",
		DrainReason: "too old",
	})
	insertNodeWorkflowHistory(t, ctx, pool, nodeWorkflowRef{
		NodeID:      "node-1",
		WorkflowID:  "wf-a",
		RunID:       "run-a",
		BreakfixID:  2,
		OccurredAt:  now.Add(-4 * time.Hour),
		TriageClass: "gpu",
		DrainReason: "GPU XID",
	})
	insertNodeWorkflowHistory(t, ctx, pool, nodeWorkflowRef{
		NodeID:      "node-1",
		WorkflowID:  "wf-b",
		RunID:       "run-b",
		BreakfixID:  3,
		OccurredAt:  now.Add(-3 * time.Hour),
		TriageClass: "ib",
		DrainReason: "mlx5 down",
	})
	insertNodeWorkflowHistory(t, ctx, pool, nodeWorkflowRef{
		NodeID:      "node-1",
		WorkflowID:  "wf-current",
		RunID:       "run-current",
		BreakfixID:  4,
		OccurredAt:  now.Add(-2 * time.Hour),
		TriageClass: "bmc",
		DrainReason: "BMC unavailable",
	})
	insertNodeWorkflowHistoryEvent(t, ctx, pool, nodeWorkflowRef{
		NodeID:     "node-1",
		WorkflowID: "wf-b",
		RunID:      "run-b",
		BreakfixID: 3,
		OccurredAt: now.Add(-1 * time.Hour),
	}, history.EXITED_BREAKFIX, nil)
	insertNodeWorkflowHistoryEvent(t, ctx, pool, nodeWorkflowRef{
		NodeID:     "node-1",
		WorkflowID: "wf-current",
		RunID:      "run-current",
		BreakfixID: 4,
		OccurredAt: now.Add(-90 * time.Minute),
	}, history.EXITED_BREAKFIX, nil)
	insertNodeWorkflowHistory(t, ctx, pool, nodeWorkflowRef{
		NodeID:      "node-1",
		WorkflowID:  "wf-newest",
		RunID:       "run-newest",
		BreakfixID:  5,
		OccurredAt:  now.Add(-30 * time.Minute),
		TriageClass: "other",
		DrainReason: "newest workflow",
	})

	refs, err := mod.loadNodeWorkflowHistoryRefs(ctx, nodeWorkflowHistoryArgs{
		NodeID:            "node-1",
		Limit:             3,
		LookbackDays:      7,
		IncludeCurrent:    true,
		CurrentWorkflowID: "wf-current",
		CurrentRunID:      "run-current",
		Now:               now,
	})
	if err != nil {
		t.Fatalf("loadNodeWorkflowHistoryRefs returned error: %v", err)
	}
	if len(refs) != 3 {
		t.Fatalf("len(refs) = %d, want 3", len(refs))
	}
	if refs[0].WorkflowID != "wf-current" || !refs[0].IsCurrent || refs[0].TriageClass != "bmc" {
		t.Fatalf("current ref = %+v, want current workflow with history metadata first", refs[0])
	}
	if refs[1].WorkflowID != "wf-newest" || refs[1].TriageClass != "other" {
		t.Fatalf("second ref = %+v, want newest distinct workflow", refs[1])
	}
	if refs[2].WorkflowID != "wf-b" || refs[2].TriageClass != "ib" || refs[2].DrainReason != "mlx5 down" {
		t.Fatalf("third ref = %+v, want wf-b with trigger metadata", refs[2])
	}
}

func TestExtractNodeWorkflowHistorySummaryBuildsAgentBrief(t *testing.T) {
	var userPrompt string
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
		userPrompt = request.Messages[1].Content
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{
			"id":    "test",
			"model": "test-model",
			"choices": []map[string]any{
				{"index": 0, "message": map[string]string{"role": "assistant", "content": `{"agent_brief":{"past_current_workflow_summary":"Repeated fabric failures with BMC noise.","error_theme":"IB link failures recur with different drain signatures.","fix_theme":"Resets temporarily restore service but do not prove hardware health.","escalation_theme":"Recent runs escalated to MC after automation could not prove recovery.","related_failure_pattern":"mlx5 and healthcheck signatures point at the same fabric path.","current_workflow_takeaway":"Current run should verify IB, BMC, and recent SEL before recommending repair.","recommended_current_checks":["ibstat/mst status for down ports","BMC SEL and sensor state","nvidia-smi nvlink state"],"unknowns":["whether failures follow the same physical NIC"]},"ticket_text":"Past + current workflow summary: repeated fabric failures with BMC noise.\n\nCurrent diagnostic focus: verify IB, BMC SEL, and NVLink state."}`}, "finish_reason": "stop"},
			},
			"usage": map[string]int{"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20},
		}); err != nil {
			t.Fatalf("encode response: %v", err)
		}
	})
	mod := &Module{llm: llmModule, config: ModuleConfig{}.WithDefaults()}
	signals := []nodeWorkflowSignal{
		{
			nodeWorkflowRef: nodeWorkflowRef{
				NodeID:      "node-1",
				WorkflowID:  "wf-current",
				RunID:       "run-current",
				OccurredAt:  time.Date(2026, 5, 7, 18, 0, 0, 0, time.UTC),
				TriageClass: "ib",
				DrainReason: "mlx5 down",
				IsCurrent:   true,
			},
			Signal: map[string]any{
				"narrative":     map[string]any{"root_cause": "most likely IB link instability"},
				"error_summary": map[string]any{"primary_concerns": []any{map[string]any{"concern": "mlx5_4 down", "component": "IB"}}},
				"debug_evidence": map[string]any{
					"agent_packets": []any{
						map[string]any{"caller_name": "analysis.causalAgentSubgraphSignal", "user_prompt": "agent prompt"},
					},
					"workflow_input": map[string]any{"caller_name": "analysis.causalWorkflowSignal", "user_prompt": "workflow prompt"},
				},
			},
		},
	}

	result, err := executeActivity(t, func(ctx context.Context, signals []nodeWorkflowSignal) (*nodeWorkflowHistoryResult, error) {
		summary, err := mod.extractNodeWorkflowHistorySummary(ctx, nodeWorkflowHistoryArgs{
			NodeID:       "node-1",
			Limit:        5,
			LookbackDays: 14,
			ShowEvidence: true,
		}, signals)
		if err != nil {
			return nil, err
		}
		return &nodeWorkflowHistoryResult{Summary: summary}, nil
	}, signals)
	if err != nil {
		t.Fatalf("extractNodeWorkflowHistorySummary returned error: %v", err)
	}

	if !strings.Contains(userPrompt, "wf-current") || !strings.Contains(userPrompt, "mlx5_4 down") {
		t.Fatalf("user prompt missing workflow signal context: %s", userPrompt)
	}
	if strings.Contains(userPrompt, "debug_evidence") || strings.Contains(userPrompt, "agent prompt") {
		t.Fatalf("user prompt leaked debug evidence: %s", userPrompt)
	}
	brief := result.Summary["agent_brief"].(map[string]any)
	if brief["error_theme"] != "IB link failures recur with different drain signatures." {
		t.Fatalf("agent_brief = %#v, want parsed error theme", brief)
	}
	checks := brief["recommended_current_checks"].([]any)
	if len(checks) != 3 {
		t.Fatalf("recommended_current_checks = %#v, want three checks", checks)
	}
	if result.Summary["ticket_text"] == nil || !strings.Contains(result.Summary["ticket_text"].(string), "Past + current workflow summary") {
		t.Fatalf("ticket_text = %#v, want ticket-ready text", result.Summary["ticket_text"])
	}
	workflows := result.Summary["workflows"].([]any)
	if len(workflows) != 1 || !workflows[0].(map[string]any)["is_current"].(bool) {
		t.Fatalf("workflows = %#v, want current workflow output", workflows)
	}
	if _, ok := workflows[0].(map[string]any)["signal"].(map[string]any)["debug_evidence"]; ok {
		t.Fatalf("workflow signal output should not contain nested debug evidence: %#v", workflows[0])
	}
	evidence := result.Summary["evidence"].([]any)
	if len(evidence) != 3 {
		t.Fatalf("evidence = %#v, want agent, workflow, and history LLM inputs", evidence)
	}
	if evidence[2].(map[string]any)["caller_name"] != "analysis.summarizeNodeWorkflowHistory" {
		t.Fatalf("last evidence = %#v, want node history summary LLM input", evidence[2])
	}
}

func TestParseNodeWorkflowHistorySummaryJSONNormalizesLLMMetadata(t *testing.T) {
	got, err := parseNodeWorkflowHistorySummaryJSON(`{
		"agent_brief": {
			"past_current_workflow_summary": "Repeated GPU temp drains.",
			"confidence": 0.9,
			"evidence_refs": "node:1",
			"diagnostic_count": 3
		},
		"ticket_text": "Check GPU thermals.",
		"score": 0.8
	}`)
	if err != nil {
		t.Fatalf("parseNodeWorkflowHistorySummaryJSON returned error: %v", err)
	}

	assertNoScoreKeys(t, got)
	brief := got["agent_brief"].(map[string]any)
	refs := brief["evidence_refs"].([]any)
	if len(refs) != 1 || refs[0] != "node:1" {
		t.Fatalf("evidence_refs = %#v, want normalized source ref", refs)
	}
	if _, ok := brief["diagnostic_count"].(int64); !ok {
		t.Fatalf("diagnostic_count = %T, want int64 from json.Number normalization", brief["diagnostic_count"])
	}
}

func insertNodeWorkflowHistory(t *testing.T, ctx context.Context, pool *pgxpool.Pool, ref nodeWorkflowRef) {
	t.Helper()
	insertNodeWorkflowHistoryEvent(t, ctx, pool, ref, history.ENTERED_BREAKFIX, map[string]string{
		"triage_class": ref.TriageClass,
		"reason":       ref.DrainReason,
	})
}

func insertNodeWorkflowHistoryEvent(t *testing.T, ctx context.Context, pool *pgxpool.Pool, ref nodeWorkflowRef, eventType string, tags map[string]string) {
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
		"cluster_id":  "cluster-a",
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
