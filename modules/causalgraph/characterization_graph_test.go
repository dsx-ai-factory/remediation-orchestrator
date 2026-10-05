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
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
)

func characterizationEvent(seq int, eventType, fn string, parent *int, data string) WorkflowEvent {
	name := fn
	return WorkflowEvent{
		SequenceID:       seq,
		EventType:        eventType,
		FunctionName:     &name,
		ParentSequenceID: parent,
		EventData:        json.RawMessage(data),
	}
}

// characterizationEvents is one synthetic run exercising every observable the
// script pipeline produces: a trigger, a call pruned by the low-signal table, a
// failing call, a call the model marks NOISE, and a terminal.
func characterizationEvents() []WorkflowEvent {
	const passResult = `{"details":{"result":{"status":"PASS"}}}`
	return []WorkflowEvent{
		characterizationEvent(1, EventFunctionCall, "alpha_entry", nil, `{}`),
		characterizationEvent(2, EventFunctionCall, "beta_check", nil, `{}`),
		characterizationEvent(3, EventFunctionReturn, "beta_check", intp(2), passResult),
		characterizationEvent(4, EventFunctionCall, "gamma_repair", nil, `{}`),
		characterizationEvent(5, EventFunctionCall, "json.decode", nil, `{}`),
		characterizationEvent(6, EventFunctionReturn, "json.decode", intp(5), `{}`),
		characterizationEvent(7, EventFunctionError, "gamma_repair", intp(4), `{"details":{"error":"repair did not take"}}`),
		characterizationEvent(8, EventFunctionCall, "delta_verify", nil, `{}`),
		characterizationEvent(9, EventFunctionReturn, "delta_verify", intp(8), passResult),
		characterizationEvent(10, EventFunctionCall, "theta_log", nil, `{}`),
		characterizationEvent(11, EventFunctionReturn, "theta_log", intp(10), `{}`),
		characterizationEvent(12, EventFunctionCall, "omega_finish", nil, `{}`),
		characterizationEvent(13, EventFunctionReturn, "omega_finish", intp(12), `{}`),
		characterizationEvent(14, EventFunctionReturn, "alpha_entry", intp(1), `{}`),
	}
}

func TestCharacterizeGraphForSyntheticRun(t *testing.T) {
	var classified []int
	classifier := newTestClassifier(func(_ context.Context, args llm.ChatArgs) (*llm.ChatResult, error) {
		for seq := 1; seq <= 14; seq++ {
			if strings.Contains(args.Messages[0].Content, fmt.Sprintf(`"seq": %d,`, seq)) {
				classified = append(classified, seq)
			}
		}
		return &llm.ChatResult{Response: `{"calls":[
			{"seq":2,"role":"PRECHECK"},
			{"seq":4,"role":"FIX"},
			{"seq":8,"role":"VALIDATION"},
			{"seq":10,"role":"NOISE"},
			{"seq":12,"role":"TERMINAL"}
		]}`}, nil
	})

	graph, err := newBuilder(nil, classifier).buildFromEventsWithRoleCache(t.Context(), characterizationEvents(), map[roleIdentity]string{}, false)
	if err != nil {
		t.Fatalf("buildFromEventsWithRoleCache returned error: %v", err)
	}

	slices.Sort(classified)
	if want := []int{2, 4, 8, 10, 12}; !reflect.DeepEqual(classified, want) {
		t.Fatalf("targets sent to the model = %v, want %v; json.decode must be pruned and contribute no target", classified, want)
	}

	wantNodes := []CausalGraphNode{
		{SeqID: 1, ReturnSeqID: intp(14), Function: "alpha_entry", Role: RoleTrigger, InferredOutcome: InferredOutcomeNotInferred, ClassifiedBy: "deterministic", CallPath: "alpha_entry"},
		{SeqID: 2, ReturnSeqID: intp(3), Function: "beta_check", Role: RolePrecheck, InferredOutcome: InferredOutcomeSuccess, ClassifiedBy: "llm", CallPath: "alpha_entry -> beta_check"},
		{SeqID: 4, ReturnSeqID: intp(7), Function: "gamma_repair", Role: RoleFix, InferredOutcome: InferredOutcomeFail, ClassifiedBy: "llm", CallPath: "alpha_entry -> gamma_repair"},
		{SeqID: 8, ReturnSeqID: intp(9), Function: "delta_verify", Role: RoleValidation, InferredOutcome: InferredOutcomeSuccess, ClassifiedBy: "llm", CallPath: "alpha_entry -> delta_verify"},
		{SeqID: 12, ReturnSeqID: intp(13), Function: "omega_finish", Role: RoleTerminal, InferredOutcome: InferredOutcomeNotInferred, ClassifiedBy: "llm", CallPath: "alpha_entry -> omega_finish"},
	}
	if !reflect.DeepEqual(graph.Nodes, wantNodes) {
		t.Fatalf("graph.Nodes = %+v, want %+v", graph.Nodes, wantNodes)
	}

	wantEdges := []CausalEdge{
		{FromSeq: 1, ToSeq: 2, EdgeType: EdgeCaused},
		{FromSeq: 2, ToSeq: 4, EdgeType: EdgeAttempted},
		{FromSeq: 4, ToSeq: 8, EdgeType: EdgeFailedThen},
		{FromSeq: 8, ToSeq: 12, EdgeType: EdgeValidatedBy},
	}
	if !reflect.DeepEqual(graph.Edges, wantEdges) {
		t.Fatalf("graph.Edges = %+v, want %+v", graph.Edges, wantEdges)
	}

	// Stitching drops NOISE, so the persistence filter has nothing left to do,
	// and a graph reloaded from storage restitches to the same edges.
	if kept := filteredGraphNodes(graph.Nodes); !reflect.DeepEqual(kept, graph.Nodes) {
		t.Errorf("filteredGraphNodes(graph.Nodes) = %+v, want the stitched nodes unchanged", kept)
	}
	restitched := restitchGraphEdges(CausalGraph{Nodes: graph.Nodes})
	if !reflect.DeepEqual(restitched.Nodes, wantNodes) || !reflect.DeepEqual(restitched.Edges, wantEdges) {
		t.Errorf("restitchGraphEdges produced nodes %+v edges %+v, want the freshly built graph", restitched.Nodes, restitched.Edges)
	}
}

// syntheticPrunedDepthTree returns a two-branch tree whose right branch is
// wrapped in wrapper. walkTargets does not spend a depth level on a pruned
// node, so the wrapper's name alone decides how deep the right branch reaches.
func syntheticPrunedDepthTree(wrapper string) []*CallTreeNode {
	root := &CallTreeNode{FunctionName: "alpha_entry", CallSeqID: 1}
	left := chainNodes(root, 10, "beta_check", "gamma_repair", "delta_verify", "epsilon_deep")
	right := chainNodes(root, 50, wrapper, "zeta_inner", "eta_nested", "theta_leaf", "iota_too_deep")
	root.Children = []*CallTreeNode{left, right}
	return []*CallTreeNode{root}
}

func chainNodes(parent *CallTreeNode, firstSeq int, names ...string) *CallTreeNode {
	var head *CallTreeNode
	current := parent
	for i, name := range names {
		node := &CallTreeNode{FunctionName: name, CallSeqID: firstSeq + 10*i, Parent: current}
		if head == nil {
			head = node
		} else {
			current.Children = []*CallTreeNode{node}
		}
		current = node
	}
	return head
}

func TestCharacterizeSelectTargetsPromotesDescendantsOfPrunedNodes(t *testing.T) {
	// json.decode is in the low-signal table, so it is pruned and its subtree
	// keeps the depth level the wrapper would otherwise have consumed. That is
	// what lets theta_leaf, four frames below the root, still become a target.
	pruned := selectTargetsWithDepth(syntheticPrunedDepthTree("json.decode"), defaultCallPathDepth, ModuleConfig{}.effectivePruningRules())
	wantPruned := []string{"beta_check", "gamma_repair", "delta_verify", "zeta_inner", "eta_nested", "theta_leaf"}
	if got := targetFunctionNames(pruned); !reflect.DeepEqual(got, wantPruned) {
		t.Fatalf("targets with a pruned wrapper = %v, want %v", got, wantPruned)
	}

	// Same tree, wrapper no longer pruned: it now consumes a level, so the
	// deepest descendant drops out of the target set entirely.
	kept := selectTargetsWithDepth(syntheticPrunedDepthTree("kappa_wrapper"), defaultCallPathDepth, ModuleConfig{}.effectivePruningRules())
	wantKept := []string{"beta_check", "gamma_repair", "delta_verify", "kappa_wrapper", "zeta_inner", "eta_nested"}
	if got := targetFunctionNames(kept); !reflect.DeepEqual(got, wantKept) {
		t.Fatalf("targets with an unpruned wrapper = %v, want %v", got, wantKept)
	}
}

func targetFunctionNames(targets []*CallTreeNode) []string {
	names := make([]string, 0, len(targets))
	for _, target := range targets {
		names = append(names, target.FunctionName)
	}
	return names
}
