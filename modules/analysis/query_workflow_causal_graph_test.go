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

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/causalgraph"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

func TestQueryWorkflowCausalGraphOutputUsesGraphStructure(t *testing.T) {
	start := time.Date(2026, 5, 11, 7, 0, 0, 0, time.UTC)
	records := []workflowCausalGraphQueryRecord{
		{
			Ref: nodeWorkflowRef{
				NodeID:      "pool0-00041",
				WorkflowID:  "wf",
				RunID:       "run-1",
				OccurredAt:  start,
				TriageClass: "gpu",
				DrainReason: "nvidia-smi reset-gpu-clocks failed; reboot timed out",
			},
			Factbook: testCausalGraphQueryFactbook(true),
		},
		{
			Ref: nodeWorkflowRef{
				NodeID:      "pool0-00041",
				WorkflowID:  "wf",
				RunID:       "run-2",
				OccurredAt:  start.Add(20 * time.Hour),
				TriageClass: "gpu",
				DrainReason: "nvidia-smi reset-applications-clocks failed; reboot timed out",
			},
			Factbook: testCausalGraphQueryFactbook(false),
		},
	}

	index, err := queryWorkflowCausalGraphOutput(queryWorkflowCausalGraphArgs{
		NodeID:       "pool0-00041",
		View:         queryWorkflowCausalGraphViewIndex,
		Limit:        5,
		LookbackDays: 7,
	}, records)
	if err != nil {
		t.Fatalf("queryWorkflowCausalGraphOutput() error = %v", err)
	}
	indexRows := index[queryWorkflowCausalGraphViewIndex].(map[string]any)["workflows"].([]any)
	indexWorkflow := indexRows[0].(map[string]any)
	if _, present := indexWorkflow["failure_chain"]; present {
		t.Fatalf("index workflow includes evidence chain: %#v", indexWorkflow)
	}
	if len(indexWorkflow["episodes"].([]any)) == 0 {
		t.Fatalf("index workflow missing episode refs: %#v", indexWorkflow)
	}

	graphBrief, err := queryWorkflowCausalGraphOutput(queryWorkflowCausalGraphArgs{
		NodeID:       "pool0-00041",
		View:         queryWorkflowCausalGraphViewBrief,
		Limit:        5,
		LookbackDays: 7,
	}, records)
	if err != nil {
		t.Fatalf("queryWorkflowCausalGraphOutput(graph_brief) error = %v", err)
	}
	brief := graphBrief[queryWorkflowCausalGraphViewBrief].(map[string]any)
	firstWorkflow := brief["workflows"].([]any)[0].(map[string]any)
	failureChain := firstWorkflow["failure_chain"].([]any)
	if len(failureChain) == 0 {
		t.Fatalf("failure_chain is empty; want graph edge evidence")
	}
	if len(firstWorkflow["resolution_chain"].([]any)) == 0 {
		t.Fatalf("resolution_chain is empty; want graph edge evidence")
	}
	agentNode := failureChain[0].(map[string]any)["to"].(map[string]any)
	agentSummary := agentNode["agent_summary"].(map[string]any)
	if agentSummary["final_choice"] != "RETURN_TO_PROD" {
		t.Fatalf("agent_summary = %#v, want compact agent annotation on chain node", agentSummary)
	}

	symptoms, err := queryWorkflowCausalGraphOutput(queryWorkflowCausalGraphArgs{
		NodeID:       "pool0-00041",
		View:         queryWorkflowCausalGraphViewSymptomClusters,
		Limit:        5,
		LookbackDays: 7,
	}, records)
	if err != nil {
		t.Fatalf("queryWorkflowCausalGraphOutput(symptom_clusters) error = %v", err)
	}
	clusters := symptoms[queryWorkflowCausalGraphViewSymptomClusters].(map[string]any)["clusters"].([]any)
	if !workflowCausalGraphClusterPresent(clusters, "failed_function:runbooks.triage_gpu") {
		t.Fatalf("clusters = %#v, want repeated failed function feature", clusters)
	}
}

func TestLoadNodeBreakfixChronologyPairsEntriesAndExits(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)
	mod := &Module{dbPool: pool}
	now := time.Date(2026, 5, 12, 12, 0, 0, 0, time.UTC)

	insertNodeWorkflowHistory(t, ctx, pool, nodeWorkflowRef{
		NodeID:      "pool0-00041",
		WorkflowID:  "wf-old",
		RunID:       "run-old",
		BreakfixID:  10,
		OccurredAt:  now.Add(-10 * 24 * time.Hour),
		TriageClass: "gpu",
		DrainReason: "too old",
	})
	insertNodeWorkflowHistory(t, ctx, pool, nodeWorkflowRef{
		NodeID:      "pool0-00041",
		WorkflowID:  "wf-a",
		RunID:       "run-a",
		BreakfixID:  11,
		OccurredAt:  now.Add(-4 * time.Hour),
		TriageClass: "gpu",
		DrainReason: "gpu xid",
	})
	insertNodeWorkflowHistoryEvent(t, ctx, pool, nodeWorkflowRef{
		NodeID:     "pool0-00041",
		WorkflowID: "wf-a",
		RunID:      "run-a",
		BreakfixID: 11,
		OccurredAt: now.Add(-3 * time.Hour),
	}, history.EXITED_BREAKFIX, map[string]string{"reason": "returned"})
	insertNodeWorkflowHistory(t, ctx, pool, nodeWorkflowRef{
		NodeID:      "pool0-00041",
		WorkflowID:  "wf-b",
		RunID:       "run-b",
		BreakfixID:  12,
		OccurredAt:  now.Add(-2 * time.Hour),
		TriageClass: "gpu",
		DrainReason: "gpu xid again",
	})
	insertNodeWorkflowHistory(t, ctx, pool, nodeWorkflowRef{
		NodeID:      "pool0-00041",
		WorkflowID:  "wf-b-replay",
		RunID:       "run-b-replay",
		BreakfixID:  12,
		OccurredAt:  now.Add(-1 * time.Hour),
		TriageClass: "gpu",
		DrainReason: "gpu xid replay",
	})

	rows, err := mod.loadNodeBreakfixChronology(ctx, nodeBreakfixChronologyArgs{
		NodeID:       "pool0-00041",
		Limit:        5,
		LookbackDays: 7,
		Now:          now,
	})
	if err != nil {
		t.Fatalf("loadNodeBreakfixChronology() error = %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2 recent entries", len(rows))
	}
	if rows[0].BreakfixID != 11 || rows[0].Exited == nil {
		t.Fatalf("first row = %+v, want paired exited event for breakfix 11", rows[0])
	}
	if rows[1].BreakfixID != 12 || rows[1].Exited != nil {
		t.Fatalf("second row = %+v, want open breakfix 12", rows[1])
	}
	if rows[1].Entered.WorkflowID != "wf-b-replay" {
		t.Fatalf("second row entered workflow = %s, want newest ENTERED row for breakfix 12", rows[1].Entered.WorkflowID)
	}
}

func TestParseHistoryTagsRejectsInvalidJSON(t *testing.T) {
	if _, err := parseHistoryTags(`{"reason":`); err == nil {
		t.Fatalf("parseHistoryTags() error = nil, want invalid JSON error")
	}
}

func testCausalGraphQueryFactbook(returnedToService bool) workflowFactbook {
	return workflowFactbook{
		"metadata": map[string]any{
			"terminal_assessment": map[string]any{
				"node_returned_to_service": returnedToService,
				"node_issue_resolved":      returnedToService,
			},
		},
		"agent_details": []any{
			map[string]any{
				"agent_ref":           "agent_run:7",
				"parent_evidence_ref": "node:2",
				"final_choice":        "RETURN_TO_PROD",
				"narrative": map[string]any{
					"issues":          []any{"GPU triage failed"},
					"fixes_attempted": []any{},
					"validations":     []any{"single_node_validation passed"},
					"final_state":     "RETURN_TO_PROD: validation passed",
					"evidence_refs":   []any{"agent_run:7/node:9"},
				},
			},
		},
		"episodes": []any{
			map[string]any{
				"episode_id":               "episode_1",
				"node_returned_to_service": returnedToService,
				"terminal_state":           "RETURNED_TO_SERVICE",
			},
		},
		"nodes": []any{
			map[string]any{"ref": "node:1", "role": causalgraph.RoleTrigger, "function": "entry", "inferred_outcome": causalgraph.InferredOutcomeSuccess},
			map[string]any{"ref": "node:2", "role": causalgraph.RoleDiagnosis, "function": "runbooks.triage_gpu", "inferred_outcome": causalgraph.InferredOutcomeFail, "summary": "GPU triage failed", "subgraph_ref": "agent_run:7"},
			map[string]any{"ref": "node:3", "role": causalgraph.RoleEscalation, "function": "handle_support_ticket", "inferred_outcome": causalgraph.InferredOutcomeSuccess},
			map[string]any{"ref": "node:4", "role": causalgraph.RolePostEscalation, "function": "handle_ticket_close_reason", "inferred_outcome": causalgraph.InferredOutcomeSuccess},
			map[string]any{"ref": "node:5", "role": causalgraph.RoleValidation, "function": "single_node_validation", "inferred_outcome": causalgraph.InferredOutcomeSuccess, "summary": "validation passed"},
			map[string]any{"ref": "node:6", "role": causalgraph.RoleTerminal, "function": "return_to_prod", "inferred_outcome": causalgraph.InferredOutcomeSuccess},
		},
		"edges": []any{
			map[string]any{"from_ref": "node:1", "to_ref": "node:2", "edge_type": causalgraph.EdgeCaused},
			map[string]any{"from_ref": "node:2", "to_ref": "node:3", "edge_type": causalgraph.EdgeEscalatedTo},
			map[string]any{"from_ref": "node:4", "to_ref": "node:5", "edge_type": causalgraph.EdgeThen},
			map[string]any{"from_ref": "node:5", "to_ref": "node:6", "edge_type": causalgraph.EdgeValidatedBy},
		},
	}
}

func workflowCausalGraphClusterPresent(clusters []any, feature string) bool {
	for _, item := range clusters {
		cluster, ok := item.(map[string]any)
		if ok && cluster["feature"] == feature {
			return true
		}
	}
	return false
}
