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

import "testing"

func TestStitchGraphFiltersNoise(t *testing.T) {
	g := stitchGraph([]CausalGraphNode{
		{SeqID: 5, Function: "done", Role: RoleTerminal, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 2, Function: "print", Role: RoleNoise, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 1, Function: "entry", Role: RoleTrigger, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 4, Function: "fix_it", Role: RoleFix, InferredOutcome: InferredOutcomeSuccess},
	})

	if len(g.Nodes) != 3 || g.Nodes[0].SeqID != 1 || g.Nodes[2].SeqID != 5 {
		t.Fatalf("nodes = %+v, want noise removed and remaining nodes sorted", g.Nodes)
	}
	assertEdge(t, g, 1, 4, EdgeCaused)
	assertEdge(t, g, 4, 5, EdgeValidatedBy)
}

func TestStitchGraphValidationFailureRecoveryRetry(t *testing.T) {
	g := stitchGraph([]CausalGraphNode{
		{SeqID: 1, Role: RoleTrigger, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 2, Role: RoleDiagnosis, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 3, Role: RolePrecheck, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 4, Role: RoleFix, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 5, Role: RoleValidation, InferredOutcome: InferredOutcomeFail},
		{SeqID: 6, Role: RolePostEscalation, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 7, Role: RoleFix, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 8, Role: RoleValidation, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 9, Role: RoleTerminal, InferredOutcome: InferredOutcomeSuccess},
	})

	assertEdge(t, g, 1, 2, EdgeCaused)
	assertEdge(t, g, 2, 3, EdgeAttempted)
	assertEdge(t, g, 4, 5, EdgeValidatedBy)
	assertEdge(t, g, 5, 6, EdgeFailedThen)
	assertEdge(t, g, 6, 7, EdgeAttempted)
	assertEdge(t, g, 7, 8, EdgeValidatedBy)
	assertEdge(t, g, 8, 9, EdgeValidatedBy)
	if got := countEdgeType(g, EdgeThen); got != 0 {
		t.Fatalf("post-escalation retry produced %d THEN edges, want 0", got)
	}
}

func TestStitchGraphProviderEscalationLoop(t *testing.T) {
	g := stitchGraph([]CausalGraphNode{
		{SeqID: 1, Role: RoleTrigger, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 2, Role: RoleDiagnosis, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 3, Role: RoleFix, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 4, Role: RoleValidation, InferredOutcome: InferredOutcomeFail},
		{SeqID: 5, Role: RoleEscalation, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 6, Role: RolePostEscalation, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 7, Role: RoleValidation, InferredOutcome: InferredOutcomeFail},
		{SeqID: 8, Role: RoleEscalation, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 9, Role: RolePostEscalation, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 10, Role: RoleValidation, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 11, Role: RoleTerminal, InferredOutcome: InferredOutcomeSuccess},
	})

	assertEdge(t, g, 4, 5, EdgeEscalatedTo)
	assertEdge(t, g, 5, 6, EdgeThen)
	assertEdge(t, g, 7, 8, EdgeEscalatedTo)
	assertEdge(t, g, 8, 9, EdgeThen)
	assertEdge(t, g, 9, 10, EdgeThen)
	assertEdge(t, g, 10, 11, EdgeValidatedBy)
}

func TestStitchGraphKeepsLatestUnknownValidationForTerminal(t *testing.T) {
	g := stitchGraph([]CausalGraphNode{
		{SeqID: 31, Role: RoleTrigger, InferredOutcome: InferredOutcomeNotInferred},
		{SeqID: 40, Role: RoleDiagnosis, InferredOutcome: InferredOutcomeNotInferred},
		{SeqID: 332, Role: RoleEscalation, InferredOutcome: InferredOutcomeNotInferred},
		{SeqID: 380, Role: RoleEscalation, InferredOutcome: InferredOutcomeNotInferred},
		{SeqID: 419, Role: RolePostEscalation, InferredOutcome: InferredOutcomeNotInferred},
		{SeqID: 490, Role: RoleValidation, InferredOutcome: InferredOutcomeNotInferred},
		{SeqID: 542, Role: RoleTerminal, InferredOutcome: InferredOutcomeNotInferred},
	})

	assertEdge(t, g, 490, 542, EdgeThen)
	assertNoEdge(t, g, 380, 542, EdgeCaused)
}

func TestRestitchGraphEdgesUsesCurrentRulesForCachedGraphs(t *testing.T) {
	graph := CausalGraph{
		Nodes: []CausalGraphNode{
			{SeqID: 31, Role: RoleTrigger, InferredOutcome: InferredOutcomeNotInferred},
			{SeqID: 332, Role: RoleDiagnosis, InferredOutcome: InferredOutcomeNotInferred},
			{SeqID: 337, Role: RoleEscalation, InferredOutcome: InferredOutcomeNotInferred},
			{SeqID: 342, Role: RoleAction, Function: "slurm.remove_all_and_add_new_reservation", InferredOutcome: InferredOutcomeNotInferred},
		},
		Edges: []CausalEdge{{FromSeq: 337, ToSeq: 342, EdgeType: EdgeResolvedVia}},
	}

	got := restitchGraphEdges(graph)

	assertEdge(t, got, 337, 342, EdgeThen)
	assertNoEdge(t, got, 337, 342, EdgeResolvedVia)
}

func TestStitchGraphValidationAfterPostEscalationFollowsLatestAction(t *testing.T) {
	g := stitchGraph([]CausalGraphNode{
		{SeqID: 31, Role: RoleTrigger, InferredOutcome: InferredOutcomeNotInferred},
		{SeqID: 384, Role: RoleEscalation, InferredOutcome: InferredOutcomeNotInferred},
		{SeqID: 423, Role: RolePostEscalation, Function: "handle_ticket_close_reason", InferredOutcome: InferredOutcomeNotInferred},
		{SeqID: 440, Role: RoleAction, Function: "slurm.remove_all_and_add_new_reservation", InferredOutcome: InferredOutcomeNotInferred},
		{SeqID: 494, Role: RoleValidation, Function: "run_agents", InferredOutcome: InferredOutcomeNotInferred},
	})

	assertEdge(t, g, 423, 440, EdgeThen)
	assertEdge(t, g, 440, 494, EdgeThen)
	assertNoEdge(t, g, 423, 494, EdgeValidatedBy)
}

func TestStitchGraphOperationalWorkflowSpine(t *testing.T) {
	g := stitchGraph([]CausalGraphNode{
		{SeqID: 87, Role: RoleTrigger, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 88, Role: RoleAction, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 583, Role: RoleCollection, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 2999, Role: RoleParsing, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 3015, Role: RoleDecision, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 3016, Role: RoleAction, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 3058, Role: RoleTerminal, InferredOutcome: InferredOutcomeSuccess},
	})

	assertEdge(t, g, 87, 88, EdgeCaused)
	assertEdge(t, g, 88, 583, EdgeThen)
	assertEdge(t, g, 583, 2999, EdgeThen)
	assertEdge(t, g, 2999, 3015, EdgeThen)
	assertEdge(t, g, 3015, 3016, EdgeAttempted)
	assertEdge(t, g, 3016, 3058, EdgeThen)
}

func TestStitchGraphFailedTriggerStillCausesFirstOperationalNode(t *testing.T) {
	g := stitchGraph([]CausalGraphNode{
		{SeqID: 87, Role: RoleTrigger, InferredOutcome: InferredOutcomeFail},
		{SeqID: 137, Role: RoleAction, InferredOutcome: InferredOutcomeNotInferred},
		{SeqID: 632, Role: RoleCollection, InferredOutcome: InferredOutcomeFail},
		{SeqID: 3158, Role: RoleParsing, InferredOutcome: InferredOutcomeNotInferred},
	})

	assertEdge(t, g, 87, 137, EdgeCaused)
	assertNoEdge(t, g, 87, 137, EdgeFailedThen)
	assertEdge(t, g, 632, 3158, EdgeFailedThen)
}

func TestStitchGraphFailedTerminalDoesNotLookValidated(t *testing.T) {
	g := stitchGraph([]CausalGraphNode{
		{SeqID: 1, Role: RoleTrigger, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 2, Role: RoleFix, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 3, Role: RoleValidation, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 4, Role: RoleTerminal, InferredOutcome: InferredOutcomeFail},
	})

	assertEdge(t, g, 2, 3, EdgeValidatedBy)
	assertEdge(t, g, 3, 4, EdgeFailedThen)
}

func TestStitchGraphNoOrphans(t *testing.T) {
	g := stitchGraph([]CausalGraphNode{
		{SeqID: 1, Role: RoleTrigger, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 2, Role: RoleDiagnosis, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 3, Role: RoleDiagnosis, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 4, Role: RolePrecheck, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 5, Role: RoleAction, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 6, Role: RoleFix, InferredOutcome: InferredOutcomeFail},
		{SeqID: 7, Role: RoleFix, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 8, Role: RoleValidation, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 9, Role: RoleEscalation, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 10, Role: RoleEscalation, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 11, Role: RolePostEscalation, InferredOutcome: InferredOutcomeSuccess},
		{SeqID: 12, Role: RoleTerminal, InferredOutcome: InferredOutcomeSuccess},
	})

	incoming := make(map[int]int)
	for _, edge := range g.Edges {
		incoming[edge.ToSeq]++
	}
	for _, node := range g.Nodes {
		if node.Role != RoleTrigger && incoming[node.SeqID] == 0 {
			t.Errorf("node seq=%d role=%s has no incoming edge", node.SeqID, node.Role)
		}
	}
}

func TestPickEdgeTypeRepresentativeTransitions(t *testing.T) {
	cases := []struct {
		prev, prevOut, curr, want string
	}{
		{RoleTrigger, "", RoleDiagnosis, EdgeCaused},
		{RoleDiagnosis, "", RoleFix, EdgeAttempted},
		{RoleDiagnosis, "", RoleEscalation, EdgeEscalatedTo},
		{RoleFix, InferredOutcomeSuccess, RoleValidation, EdgeValidatedBy},
		{RoleFix, InferredOutcomeFail, RoleAction, EdgeFailedThen},
		{RoleValidation, InferredOutcomeFail, RoleEscalation, EdgeEscalatedTo},
		{RoleAction, InferredOutcomeSuccess, RoleValidation, EdgeValidatedBy},
		{RoleDecision, InferredOutcomeSuccess, RoleAction, EdgeAttempted},
		{RoleEscalation, "", RoleDiagnosis, EdgeResolvedVia},
		{RoleEscalation, "", RoleAction, EdgeThen},
		{RolePostEscalation, "", RoleFix, EdgeAttempted},
		{RolePostEscalation, "", RoleTerminal, EdgeCaused},
	}
	for _, tc := range cases {
		if got := pickEdgeType(tc.prev, tc.prevOut, tc.curr); got != tc.want {
			t.Errorf("pickEdgeType(%s/%s, %s) = %s, want %s", tc.prev, tc.prevOut, tc.curr, got, tc.want)
		}
	}
}

func assertEdge(t *testing.T, g CausalGraph, from, to int, edgeType string) {
	t.Helper()
	for _, edge := range g.Edges {
		if edge.FromSeq == from && edge.ToSeq == to && edge.EdgeType == edgeType {
			return
		}
	}
	t.Fatalf("missing edge %d --%s--> %d; got %+v", from, edgeType, to, g.Edges)
}

func assertNoEdge(t *testing.T, g CausalGraph, from, to int, edgeType string) {
	t.Helper()
	for _, edge := range g.Edges {
		if edge.FromSeq == from && edge.ToSeq == to && edge.EdgeType == edgeType {
			t.Fatalf("unexpected edge %d --%s--> %d; got %+v", from, edgeType, to, g.Edges)
		}
	}
}

func countEdgeType(g CausalGraph, edgeType string) int {
	count := 0
	for _, edge := range g.Edges {
		if edge.EdgeType == edgeType {
			count++
		}
	}
	return count
}
