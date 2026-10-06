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
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflownames"
)

func TestGraphBuildStateNeedsBuild(t *testing.T) {
	completedAt := time.Unix(100, 0).UTC()
	laterCompletedAt := time.Unix(200, 0).UTC()

	tests := []struct {
		name  string
		state graphBuildState
		want  bool
	}{
		{
			name: "no graph",
			state: graphBuildState{
				WorkflowStatus:       "RUNNING",
				CurrentMaxSequenceID: 10,
			},
			want: true,
		},
		{
			name: "running graph unchanged",
			state: graphBuildState{
				WorkflowStatus:           "RUNNING",
				CurrentMaxSequenceID:     10,
				HasGraph:                 true,
				BuiltWorkflowStatus:      "RUNNING",
				BuiltSourceMaxSequenceID: 10,
			},
			want: false,
		},
		{
			name: "running graph has newer events",
			state: graphBuildState{
				WorkflowStatus:           "RUNNING",
				CurrentMaxSequenceID:     11,
				HasGraph:                 true,
				BuiltWorkflowStatus:      "RUNNING",
				BuiltSourceMaxSequenceID: 10,
			},
			want: true,
		},
		{
			name: "workflow completed after running graph",
			state: graphBuildState{
				WorkflowStatus:           "COMPLETED",
				WorkflowCompletedAt:      &completedAt,
				CurrentMaxSequenceID:     10,
				HasGraph:                 true,
				BuiltWorkflowStatus:      "RUNNING",
				BuiltSourceMaxSequenceID: 10,
			},
			want: true,
		},
		{
			name: "terminal graph unchanged",
			state: graphBuildState{
				WorkflowStatus:           "COMPLETED",
				WorkflowCompletedAt:      &completedAt,
				CurrentMaxSequenceID:     10,
				HasGraph:                 true,
				BuiltWorkflowStatus:      "COMPLETED",
				BuiltWorkflowCompletedAt: &completedAt,
				BuiltWorkflowComplete:    true,
				BuiltSourceMaxSequenceID: 10,
			},
			want: false,
		},
		{
			name: "terminal completion timestamp changed",
			state: graphBuildState{
				WorkflowStatus:           "COMPLETED",
				WorkflowCompletedAt:      &laterCompletedAt,
				CurrentMaxSequenceID:     10,
				HasGraph:                 true,
				BuiltWorkflowStatus:      "COMPLETED",
				BuiltWorkflowCompletedAt: &completedAt,
				BuiltWorkflowComplete:    true,
				BuiltSourceMaxSequenceID: 10,
			},
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.state.NeedsBuild(); got != tc.want {
				t.Fatalf("NeedsBuild() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGraphSourceSnapshotComplete(t *testing.T) {
	completedAt := time.Unix(100, 0).UTC()

	tests := []struct {
		name     string
		snapshot graphSourceSnapshot
		want     bool
	}{
		{
			name: "running",
			snapshot: graphSourceSnapshot{
				WorkflowStatus: "RUNNING",
			},
			want: false,
		},
		{
			name: "timestamp",
			snapshot: graphSourceSnapshot{
				WorkflowStatus:      "RUNNING",
				WorkflowCompletedAt: &completedAt,
			},
			want: true,
		},
		{
			name: "status",
			snapshot: graphSourceSnapshot{
				WorkflowStatus: "FAILED",
			},
			want: true,
		},
		{
			name: "explicit complete",
			snapshot: graphSourceSnapshot{
				WorkflowStatus:   "RUNNING",
				WorkflowComplete: true,
			},
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.snapshot.Complete(); got != tc.want {
				t.Fatalf("Complete() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoadGraphBuildStateTracksOnlyFunctionEvents(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)
	store := newStore(pool)

	rootRunID := insertScriptWorkflowRun(t, ctx, pool, "script-wf", "script-run")
	insertScriptWorkflowEvent(t, ctx, pool, rootRunID, 1, EventFunctionCall, `{}`)
	insertScriptWorkflowEvent(t, ctx, pool, rootRunID, 2, EventFunctionReturn, `{}`)
	insertChildWorkflowEventsWithType(t, ctx, pool, rootRunID, 99, workflownames.AgentWorkflow, "agent-wf", "agent-run")

	state, err := store.loadGraphBuildState(ctx, rootRunID)
	if err != nil {
		t.Fatalf("loadGraphBuildState returned error: %v", err)
	}
	if state.CurrentMaxSequenceID != 2 {
		t.Fatalf("CurrentMaxSequenceID = %d, want latest function event seq 2", state.CurrentMaxSequenceID)
	}
}

func TestAgentGraphSourceSnapshotTracksMessages(t *testing.T) {
	run := agentRunRecord{
		AgentRunReference: AgentRunReference{Status: "RUNNING"},
		ToolCalls: []agentToolCallRecord{
			{SequenceID: 3, ToolName: "inspect"},
		},
		Messages: []agentMessageRecord{
			{SequenceID: 5, Role: "user", Content: "new output"},
		},
	}

	got := agentGraphSourceSnapshot(run)
	if got.MaxSequenceID != 5 {
		t.Fatalf("MaxSequenceID = %d, want latest message/tool sequence 5", got.MaxSequenceID)
	}
}

func TestCausalGraphStoreRows(t *testing.T) {
	nodes := filteredGraphNodes([]CausalGraphNode{
		{
			SeqID:           1,
			ReturnSeqID:     intp(10),
			Function:        "break_fix_entry",
			Role:            RoleTrigger,
			InferredOutcome: InferredOutcomeSuccess,
		},
		{
			SeqID:        2,
			Function:     "diagnose",
			Role:         RoleDiagnosis,
			ClassifiedBy: "cache",
		},
		{
			SeqID:    3,
			Function: "runtime.noise",
			Role:     RoleNoise,
		},
	})
	nodeRows := causalGraphNodeRows(99, nodes)
	wantNodeRows := [][]any{
		{int64(99), 1, 10, "break_fix_entry", RoleTrigger, InferredOutcomeSuccess, "deterministic"},
		{int64(99), 2, nil, "diagnose", RoleDiagnosis, nil, "cache"},
	}
	if !reflect.DeepEqual(nodeRows, wantNodeRows) {
		t.Fatalf("causalGraphNodeRows() = %#v, want %#v", nodeRows, wantNodeRows)
	}

	edgeRows := causalGraphEdgeRows(99, []CausalEdge{
		{FromSeq: 1, ToSeq: 2, EdgeType: EdgeCaused},
	})
	wantEdgeRows := [][]any{
		{int64(99), 1, 2, EdgeCaused},
	}
	if !reflect.DeepEqual(edgeRows, wantEdgeRows) {
		t.Fatalf("causalGraphEdgeRows() = %#v, want %#v", edgeRows, wantEdgeRows)
	}
}

func TestStoreGraphLinksAndScriptCascade(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)
	store := newStore(pool)

	rootRunID := insertScriptWorkflowRun(t, ctx, pool, "script-wf", "script-run")
	agentRunID := insertAgentRun(t, ctx, pool, "agent-wf", "agent-run", "script-wf", "script-run")

	scriptGraph := CausalGraph{
		Nodes: []CausalGraphNode{
			{SeqID: 1, Function: "break_fix_entry", Role: RoleTrigger, InferredOutcome: InferredOutcomeNotInferred},
			{SeqID: 10, ReturnSeqID: intp(20), Function: "agent.execute", Role: RoleDiagnosis, InferredOutcome: InferredOutcomeSuccess},
		},
		Edges: []CausalEdge{{FromSeq: 1, ToSeq: 10, EdgeType: EdgeThen}},
	}
	agentGraph := CausalGraph{
		Nodes: []CausalGraphNode{
			{SeqID: 2, Function: "agent.tool.choose", Role: RoleTerminal, InferredOutcome: InferredOutcomeSuccess},
		},
	}

	if _, err := store.storeGraph(ctx, scriptGraphIdentity(rootRunID), scriptGraph, graphSourceSnapshot{WorkflowStatus: "COMPLETED", WorkflowComplete: true, MaxSequenceID: 20}); err != nil {
		t.Fatalf("storeGraph(script) returned error: %v", err)
	}
	if _, err := store.storeGraph(ctx, agentGraphIdentity(rootRunID, agentRunID), agentGraph, graphSourceSnapshot{WorkflowStatus: "COMPLETED", WorkflowComplete: true, MaxSequenceID: 2}); err != nil {
		t.Fatalf("storeGraph(agent) returned error: %v", err)
	}
	if err := store.upsertGraphLink(ctx, scriptGraphIdentity(rootRunID), agentGraphIdentity(rootRunID, agentRunID), 10); err != nil {
		t.Fatalf("UpsertGraphLink returned error: %v", err)
	}

	loadedAgent, err := store.loadGraph(ctx, agentGraphIdentity(rootRunID, agentRunID))
	if err != nil {
		t.Fatalf("loadGraph(agent) returned error: %v", err)
	}
	if len(loadedAgent.Nodes) != 1 || loadedAgent.Nodes[0].Function != "agent.tool.choose" {
		t.Fatalf("loaded agent graph = %+v, want stored choose terminal", loadedAgent)
	}
	if got := countRows(t, ctx, pool, "causal_graph_run_links"); got != 1 {
		t.Fatalf("causal_graph_run_links count = %d, want 1", got)
	}

	if _, err := pool.Exec(ctx, `DELETE FROM script_workflow_runs WHERE id = $1`, rootRunID); err != nil {
		t.Fatalf("delete script_workflow_runs: %v", err)
	}
	for _, table := range []string{"causal_graph_run_links", "causal_graph_edges", "causal_graph_nodes", "causal_graph_runs"} {
		if got := countRows(t, ctx, pool, table); got != 0 {
			t.Fatalf("%s count after script cascade = %d, want 0", table, got)
		}
	}
}

func TestReplaceAgentSubgraphsRollsBackOnFailure(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)
	store := newStore(pool)

	rootRunID := insertScriptWorkflowRun(t, ctx, pool, "script-wf", "script-run")
	oldAgentID := insertAgentRun(t, ctx, pool, "old-agent-wf", "old-agent-run", "script-wf", "script-run")
	newAgentID := insertAgentRun(t, ctx, pool, "new-agent-wf", "new-agent-run", "script-wf", "script-run")
	parent := scriptGraphIdentity(rootRunID)
	oldChild := agentGraphIdentity(rootRunID, oldAgentID)

	parentGraph := CausalGraph{Nodes: []CausalGraphNode{{SeqID: 10, ReturnSeqID: intp(20), Function: "agent.execute", Role: RoleDiagnosis}}}
	childGraph := CausalGraph{Nodes: []CausalGraphNode{{SeqID: 2, Function: "agent.tool.choose", Role: RoleTerminal}}}
	snapshot := graphSourceSnapshot{WorkflowStatus: "COMPLETED", WorkflowComplete: true, MaxSequenceID: 2}
	if _, err := store.storeGraph(ctx, parent, parentGraph, graphSourceSnapshot{WorkflowStatus: "COMPLETED", WorkflowComplete: true, MaxSequenceID: 20}); err != nil {
		t.Fatalf("storeGraph(parent) returned error: %v", err)
	}
	if _, err := store.storeGraph(ctx, oldChild, childGraph, snapshot); err != nil {
		t.Fatalf("storeGraph(old child) returned error: %v", err)
	}
	if err := store.upsertGraphLink(ctx, parent, oldChild, 10); err != nil {
		t.Fatalf("upsertGraphLink(old child) returned error: %v", err)
	}

	err := store.replaceAgentSubgraphs(ctx, parent, []agentSubgraphBuild{
		{
			ParentSeq: 20,
			Identity:  agentGraphIdentity(rootRunID, newAgentID),
			Source:    snapshot,
			Graph:     childGraph,
			Store:     true,
		},
		{
			ParentSeq: 30,
			Identity:  agentGraphIdentity(rootRunID+999, newAgentID+1),
			Source:    snapshot,
			Graph:     childGraph,
			Store:     true,
		},
	})
	if err == nil {
		t.Fatalf("replaceAgentSubgraphs returned nil error, want failure")
	}
	if got := countRows(t, ctx, pool, "causal_graph_run_links"); got != 1 {
		t.Fatalf("causal_graph_run_links count = %d, want original link rolled back", got)
	}
	if got := countRows(t, ctx, pool, "causal_graph_runs"); got != 2 {
		t.Fatalf("causal_graph_runs count = %d, want only original parent and child graphs", got)
	}

	var childGraphRunID int64
	var parentSeq int
	if err := pool.QueryRow(ctx, `
		SELECT child.graph_run_id, l.parent_call_sequence_id
		FROM causal_graph_run_links l
		INNER JOIN causal_graph_runs child ON child.id = l.child_causal_graph_run_id
	`).Scan(&childGraphRunID, &parentSeq); err != nil {
		t.Fatalf("query remaining graph link: %v", err)
	}
	if childGraphRunID != oldAgentID || parentSeq != 10 {
		t.Fatalf("remaining link = child %d parent seq %d, want child %d parent seq 10", childGraphRunID, parentSeq, oldAgentID)
	}
}

func TestAttachAgentSubgraphsUsesFreshStoredAgentGraph(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)
	store := newStore(pool)
	builder := newBuilder(store, nil)

	rootRunID := insertScriptWorkflowRun(t, ctx, pool, "script-wf", "script-run")
	agentRunID := insertAgentRun(t, ctx, pool, "agent-wf", "agent-run", "script-wf", "script-run")
	insertAgentToolCall(t, ctx, pool, agentRunID, 1, "inspect")
	insertChildWorkflowEventsWithType(t, ctx, pool, rootRunID, 12, workflownames.AgentWorkflow, "agent-wf", "agent-run")

	parentGraph := CausalGraph{Nodes: []CausalGraphNode{{SeqID: 10, ReturnSeqID: intp(20), Function: "agent.execute", Role: RoleDiagnosis}}}
	if _, err := store.storeGraph(ctx, scriptGraphIdentity(rootRunID), parentGraph, graphSourceSnapshot{WorkflowStatus: "COMPLETED", WorkflowComplete: true, MaxSequenceID: 20}); err != nil {
		t.Fatalf("storeGraph(parent) returned error: %v", err)
	}
	run, err := store.loadAgentRun(ctx, agentRunID)
	if err != nil {
		t.Fatalf("loadAgentRun returned error: %v", err)
	}
	storedAgentGraph := CausalGraph{
		Nodes: []CausalGraphNode{{SeqID: 1, Function: "cached.agent.graph", Role: RoleAction, InferredOutcome: InferredOutcomeSuccess}},
	}
	if _, storeErr := store.storeGraph(ctx, agentGraphIdentity(rootRunID, agentRunID), storedAgentGraph, agentGraphSourceSnapshot(run)); storeErr != nil {
		t.Fatalf("storeGraph(agent) returned error: %v", storeErr)
	}

	got, err := builder.attachAgentSubgraphs(ctx, rootRunID, parentGraph)
	if err != nil {
		t.Fatalf("attachAgentSubgraphs returned error: %v", err)
	}
	ref := fmt.Sprintf("agent_run:%d", agentRunID)
	subgraph, ok := got.Subgraphs[ref]
	if !ok {
		t.Fatalf("subgraph %q missing from result", ref)
	}
	if len(subgraph.Nodes) != 1 || subgraph.Nodes[0].Function != "cached.agent.graph" {
		t.Fatalf("subgraph nodes = %+v, want cached stored graph", subgraph.Nodes)
	}
	if got := countRows(t, ctx, pool, "causal_graph_runs"); got != 2 {
		t.Fatalf("causal_graph_runs count = %d, want parent and cached agent graph only", got)
	}
	if got := countRows(t, ctx, pool, "causal_graph_run_links"); got != 1 {
		t.Fatalf("causal_graph_run_links count = %d, want refreshed link", got)
	}
}

func TestLoadAgentAttachmentsUsesExactChildWorkflowRange(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)
	store := newStore(pool)

	rootRunID := insertScriptWorkflowRun(t, ctx, pool, "script-wf", "script-run")
	firstAgentID := insertAgentRun(t, ctx, pool, "agent-wf-1", "agent-run-1", "script-wf", "script-run")
	secondAgentID := insertAgentRun(t, ctx, pool, "agent-wf-2", "agent-run-2", "script-wf", "script-run")
	insertChildWorkflowEventsWithType(t, ctx, pool, rootRunID, 12, workflownames.AgentWorkflow, "agent-wf-1", "agent-run-1")
	insertChildWorkflowEventsWithType(t, ctx, pool, rootRunID, 33, workflownames.AgentWorkflow, "agent-wf-2", "agent-run-2")

	nodes := []CausalGraphNode{
		{SeqID: 10, ReturnSeqID: intp(20), Function: "agent.execute"},
		{SeqID: 30, ReturnSeqID: intp(40), Function: "agent.execute"},
	}
	attachments, err := store.loadAgentAttachmentsForGraph(ctx, rootRunID, nodes)
	if err != nil {
		t.Fatalf("loadAgentAttachmentsForGraph returned error: %v", err)
	}
	if len(attachments) != 2 {
		t.Fatalf("len(attachments) = %d, want 2", len(attachments))
	}
	if attachments[0].ParentSeq != 10 || attachments[0].Run.ID != firstAgentID {
		t.Fatalf("first attachment = %+v, want parent 10 agent %d", attachments[0], firstAgentID)
	}
	if attachments[1].ParentSeq != 30 || attachments[1].Run.ID != secondAgentID {
		t.Fatalf("second attachment = %+v, want parent 30 agent %d", attachments[1], secondAgentID)
	}

	noMatch, err := store.loadAgentAttachmentsForGraph(ctx, rootRunID, []CausalGraphNode{
		{SeqID: 50, ReturnSeqID: intp(60), Function: "agent.execute"},
	})
	if err != nil {
		t.Fatalf("loadAgentAttachmentsForGraph(no match) returned error: %v", err)
	}
	if len(noMatch) != 0 {
		t.Fatalf("len(noMatch) = %d, want 0 exact attachments", len(noMatch))
	}
}

func TestLoadAgentAttachmentsFiltersChildWorkflowTypes(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)
	store := newStore(pool)

	rootRunID := insertScriptWorkflowRun(t, ctx, pool, "script-wf", "script-run")
	dynamicAgentRunID := insertAgentRun(t, ctx, pool, "dynamic-agent-wf", "dynamic-agent-run", "script-wf", "script-run")
	insertAgentRun(t, ctx, pool, "unrelated-wf", "unrelated-run", "script-wf", "script-run")
	insertChildWorkflowEventsWithType(t, ctx, pool, rootRunID, 12, "agent/agent-workflow", "dynamic-agent-wf", "dynamic-agent-run")
	insertChildWorkflowEventsWithType(t, ctx, pool, rootRunID, 33, "unrelated-workflow", "unrelated-wf", "unrelated-run")

	nodes := []CausalGraphNode{
		{SeqID: 10, ReturnSeqID: intp(20), Function: "agent.execute"},
		{SeqID: 30, ReturnSeqID: intp(40), Function: "agent.execute"},
	}
	attachments, err := store.loadAgentAttachmentsForGraph(ctx, rootRunID, nodes)
	if err != nil {
		t.Fatalf("loadAgentAttachmentsForGraph returned error: %v", err)
	}
	if len(attachments) != 1 {
		t.Fatalf("len(attachments) = %d, want 1", len(attachments))
	}
	if attachments[0].ParentSeq != 10 || attachments[0].Run.ID != dynamicAgentRunID {
		t.Fatalf("attachment = %+v, want parent 10 dynamic Agent run %d", attachments[0], dynamicAgentRunID)
	}
}

func TestLoadAgentAttachmentsUsesTenantOwnedAgentRun(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := newStore(pool)

	const (
		tenantAUUID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
		tenantBUUID = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
		workflowID  = "shared-agent-workflow"
		runID       = "shared-agent-run"
	)
	ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantAUUID)
	ctxB := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantBUUID)
	rootRunID := insertScriptWorkflowRun(t, ctxA, pool, "script-wf", "script-run")
	insertAgentRun(t, ctxB, pool, workflowID, runID, "script-wf", "script-run")
	insertChildWorkflowEventsWithType(t, ctxA, pool, rootRunID, 12, workflownames.AgentWorkflow, workflowID, runID)
	nodes := []CausalGraphNode{{SeqID: 10, ReturnSeqID: intp(20), Function: "agent.execute"}}

	attachments, err := store.loadAgentAttachmentsForGraph(ctxA, rootRunID, nodes)
	if err != nil {
		t.Fatalf("loadAgentAttachmentsForGraph with other-tenant Agent run returned error: %v", err)
	}
	if len(attachments) != 0 {
		t.Fatalf("len(attachments) = %d, want 0 for other-tenant Agent run", len(attachments))
	}

	agentRunID := insertAgentRun(t, ctxA, pool, workflowID, runID, "script-wf", "script-run")
	attachments, err = store.loadAgentAttachmentsForGraph(ctxA, rootRunID, nodes)
	if err != nil {
		t.Fatalf("loadAgentAttachmentsForGraph with tenant-owned Agent run returned error: %v", err)
	}
	if len(attachments) != 1 {
		t.Fatalf("len(attachments) = %d, want 1 tenant-owned attachment", len(attachments))
	}
	if attachments[0].Run.ID != agentRunID {
		t.Fatalf("attachment Agent run ID = %d, want tenant-owned run %d", attachments[0].Run.ID, agentRunID)
	}
}

func TestAttachAgentSubgraphsClearsStaleLinksWithoutAgentExecute(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)
	store := newStore(pool)
	builder := newBuilder(store, nil)

	rootRunID := insertScriptWorkflowRun(t, ctx, pool, "script-wf", "script-run")
	agentRunID := insertAgentRun(t, ctx, pool, "agent-wf", "agent-run", "script-wf", "script-run")
	parent := scriptGraphIdentity(rootRunID)
	child := agentGraphIdentity(rootRunID, agentRunID)

	parentGraph := CausalGraph{Nodes: []CausalGraphNode{{SeqID: 1, Function: "break_fix_entry", Role: RoleTrigger}}}
	childGraph := CausalGraph{Nodes: []CausalGraphNode{{SeqID: 2, Function: "agent.tool.choose", Role: RoleTerminal}}}
	if _, err := store.storeGraph(ctx, parent, parentGraph, graphSourceSnapshot{WorkflowStatus: "COMPLETED", WorkflowComplete: true, MaxSequenceID: 1}); err != nil {
		t.Fatalf("storeGraph(parent) returned error: %v", err)
	}
	if _, err := store.storeGraph(ctx, child, childGraph, graphSourceSnapshot{WorkflowStatus: "COMPLETED", WorkflowComplete: true, MaxSequenceID: 1}); err != nil {
		t.Fatalf("storeGraph(child) returned error: %v", err)
	}
	if err := store.upsertGraphLink(ctx, parent, child, 10); err != nil {
		t.Fatalf("UpsertGraphLink returned error: %v", err)
	}

	got, err := builder.attachAgentSubgraphs(ctx, rootRunID, parentGraph)
	if err != nil {
		t.Fatalf("attachAgentSubgraphs returned error: %v", err)
	}
	if len(got.Subgraphs) != 0 {
		t.Fatalf("len(Subgraphs) = %d, want 0", len(got.Subgraphs))
	}
	if got := countRows(t, ctx, pool, "causal_graph_run_links"); got != 0 {
		t.Fatalf("causal_graph_run_links count = %d, want stale links cleared", got)
	}
}

func TestDedupeCacheEntries(t *testing.T) {
	got := dedupeCacheEntries([]cacheEntry{
		{FunctionName: "diagnose", CallPath: "entry -> diagnose", Role: RoleAction},
		{FunctionName: "diagnose", CallPath: "entry -> diagnose", Role: RoleDiagnosis},
		{FunctionName: "ssh.bash", CallPath: "entry -> ssh.bash", Role: RoleAction},
		{FunctionName: "repair", Role: RoleFix},
	})

	if len(got) != 1 {
		t.Fatalf("dedupeCacheEntries returned %d entries, want 1", len(got))
	}
	if got[0].FunctionName != "diagnose" || got[0].Role != RoleDiagnosis {
		t.Fatalf("dedupeCacheEntries first entry = %+v, want latest diagnose role", got[0])
	}
}

func insertScriptWorkflowRun(t *testing.T, ctx context.Context, pool *pgxpool.Pool, workflowID, runID string) int64 {
	t.Helper()
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	var id int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO script_workflow_runs (
			tenant_uuid, workflow_id, run_id, script_name, script_sha256,
			started_at, completed_at, status, indexed_by_version
		)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'workflow.star', 'sha', NOW(), NOW(), 'COMPLETED', 1)
		RETURNING id
	`, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"workflow_id": workflowID,
		"run_id":      runID,
	}).Scan(&id); err != nil {
		t.Fatalf("insert script workflow run: %v", err)
	}
	return id
}

func insertAgentRun(t *testing.T, ctx context.Context, pool *pgxpool.Pool, workflowID, runID, parentWorkflowID, parentRunID string) int64 {
	t.Helper()
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	var id int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO agent_runs (
			tenant_uuid, workflow_id, run_id, parent_workflow_id, parent_run_id, agent_label,
			initial_prompt, choices, tools, status, current_iteration,
			started_at, completed_at, final_choice, final_description, indexed_by_version
		)
		VALUES (@tenant_uuid, @workflow_id, @run_id, @parent_workflow_id, @parent_run_id, 'default', 'inspect', '{}', '[]',
			'COMPLETED', 1, NOW(), NOW(), 'RETURN_TO_PROD', 'healthy', 1)
		RETURNING id
	`, pgx.NamedArgs{
		"tenant_uuid":        tenantUUID,
		"workflow_id":        workflowID,
		"run_id":             runID,
		"parent_workflow_id": parentWorkflowID,
		"parent_run_id":      parentRunID,
	}).Scan(&id); err != nil {
		t.Fatalf("insert agent run: %v", err)
	}
	return id
}

func insertAgentToolCall(t *testing.T, ctx context.Context, pool *pgxpool.Pool, agentRunID int64, seq int, toolName string) {
	t.Helper()
	if _, err := pool.Exec(ctx, `
		INSERT INTO agent_tool_calls (agent_run_id, sequence_id, iteration, tool_name, tool_input, tool_output)
		VALUES ($1, $2, 1, $3, '{}', 'ok')
	`, agentRunID, seq, toolName); err != nil {
		t.Fatalf("insert agent tool call: %v", err)
	}
}

func insertChildWorkflowEventsWithType(t *testing.T, ctx context.Context, pool *pgxpool.Pool, workflowRunID int64, startSeq int, workflowType, workflowID, runID string) {
	t.Helper()
	insertScriptWorkflowEvent(t, ctx, pool, workflowRunID, startSeq, EventChildWorkflowStart, fmt.Sprintf(`{
		"details": {"workflowType": %q, "workflowId": %q}
	}`, workflowType, workflowID))
	insertScriptWorkflowEvent(t, ctx, pool, workflowRunID, startSeq+1, EventChildWorkflowComplete, fmt.Sprintf(`{
		"details": {
			"workflowType": %q,
			"workflowId": %q,
			"runId": %q,
			"childWorkflowStartSequenceID": %d
		}
	}`, workflowType, workflowID, runID, startSeq))
}

func insertScriptWorkflowEvent(t *testing.T, ctx context.Context, pool *pgxpool.Pool, workflowRunID int64, seq int, eventType, eventData string) {
	t.Helper()
	if _, err := pool.Exec(ctx, `
		INSERT INTO script_workflow_events (workflow_run_id, sequence_id, event_type, event_data)
		VALUES ($1, $2, $3, $4::jsonb)
	`, workflowRunID, seq, eventType, eventData); err != nil {
		t.Fatalf("insert script workflow event %d: %v", seq, err)
	}
}

func countRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool, table string) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(ctx, "SELECT COUNT(*) FROM "+table).Scan(&count); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return count
}
