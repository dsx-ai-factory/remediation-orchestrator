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
	"encoding/json"
	"testing"
)

func evt(seq int, eventType, fn string, parent *int) WorkflowEvent {
	name := fn
	return WorkflowEvent{
		SequenceID:       seq,
		EventType:        eventType,
		FunctionName:     &name,
		ParentSequenceID: parent,
		EventData:        json.RawMessage(`{}`),
	}
}

func intp(i int) *int { return &i }

func TestBuildCallTree_NestedAndSiblings(t *testing.T) {
	//   P [1..8]
	//     A [2..5]
	//       A1 [3..4]
	//     B [6..7]
	events := []WorkflowEvent{
		evt(1, EventFunctionCall, "P", nil),
		evt(2, EventFunctionCall, "A", nil),
		evt(3, EventFunctionCall, "A1", nil),
		evt(4, EventFunctionReturn, "A1", intp(3)),
		evt(5, EventFunctionReturn, "A", intp(2)),
		evt(6, EventFunctionCall, "B", nil),
		evt(7, EventFunctionReturn, "B", intp(6)),
		evt(8, EventFunctionReturn, "P", intp(1)),
	}

	roots := buildCallTree(events)
	if len(roots) != 1 {
		t.Fatalf("expected 1 root (P), got %d", len(roots))
	}
	p := roots[0]
	if p.FunctionName != "P" {
		t.Fatalf("root should be P, got %s", p.FunctionName)
	}
	if len(p.Children) != 2 {
		t.Fatalf("P should have 2 children, got %d", len(p.Children))
	}
	if p.Children[0].FunctionName != "A" || p.Children[1].FunctionName != "B" {
		t.Errorf("P's children should be [A, B], got [%s, %s]",
			p.Children[0].FunctionName, p.Children[1].FunctionName)
	}
	if len(p.Children[0].Children) != 1 || p.Children[0].Children[0].FunctionName != "A1" {
		t.Errorf("A should have one child A1, got %+v", p.Children[0].Children)
	}
	if len(p.Children[1].Children) != 0 {
		t.Errorf("B should have no children, got %d", len(p.Children[1].Children))
	}
}

func TestBuildCallTree_SyntheticReturnForRunningWorkflow(t *testing.T) {
	// Root has no FunctionReturn (workflow still RUNNING).
	events := []WorkflowEvent{
		evt(10, EventFunctionCall, "break_fix_entry", nil),
		evt(20, EventFunctionCall, "diagnose", nil),
		evt(21, EventFunctionReturn, "diagnose", intp(20)),
		evt(30, EventFunctionCall, "fix", nil),
		evt(31, EventFunctionReturn, "fix", intp(30)),
	}

	roots := buildCallTree(events)
	if len(roots) != 1 {
		t.Fatalf("expected 1 root, got %d", len(roots))
	}
	root := roots[0]
	if root.FunctionName != "break_fix_entry" {
		t.Fatalf("expected break_fix_entry, got %s", root.FunctionName)
	}
	if root.ReturnSeqID == nil {
		t.Fatal("synthetic ReturnSeqID should be assigned for running root")
	}
	if root.ReturnType != EventFunctionRunning {
		t.Fatalf("synthetic ReturnType = %q, want %q", root.ReturnType, EventFunctionRunning)
	}
	if len(root.Children) != 2 {
		t.Fatalf("root should have 2 children (diagnose, fix), got %d", len(root.Children))
	}
}

func TestBuildCallTree_FunctionErrorAsReturn(t *testing.T) {
	// FunctionError should attach just like FunctionReturn.
	events := []WorkflowEvent{
		evt(1, EventFunctionCall, "P", nil),
		evt(2, EventFunctionCall, "A", nil),
		evt(3, EventFunctionError, "A", intp(2)),
		evt(4, EventFunctionReturn, "P", intp(1)),
	}

	roots := buildCallTree(events)
	if len(roots) != 1 {
		t.Fatalf("expected 1 root, got %d", len(roots))
	}
	p := roots[0]
	if len(p.Children) != 1 || p.Children[0].FunctionName != "A" {
		t.Fatalf("P should have child A, got %+v", p.Children)
	}
	a := p.Children[0]
	if a.ReturnType != EventFunctionError {
		t.Errorf("A's ReturnType should be FunctionError, got %q", a.ReturnType)
	}
}

func TestBuildCallTree_MultipleRoots(t *testing.T) {
	events := []WorkflowEvent{
		evt(1, EventFunctionCall, "first", nil),
		evt(2, EventFunctionReturn, "first", intp(1)),
		evt(3, EventFunctionCall, "second", nil),
		evt(4, EventFunctionReturn, "second", intp(3)),
	}

	roots := buildCallTree(events)
	if len(roots) != 2 {
		t.Fatalf("expected 2 roots, got %d", len(roots))
	}
	if roots[0].FunctionName != "first" || roots[1].FunctionName != "second" {
		t.Errorf("roots should be [first, second], got [%s, %s]",
			roots[0].FunctionName, roots[1].FunctionName)
	}
}

func TestSelectTargetsWithDepth_WalksChildrenOfSkippedNodes(t *testing.T) {
	roots := []*CallTreeNode{
		{
			FunctionName: "entry",
			Children: []*CallTreeNode{
				{
					FunctionName: "print",
					Children: []*CallTreeNode{
						{FunctionName: "diagnose"},
					},
				},
			},
		},
	}

	got := selectTargetsWithDepth(roots, defaultCallPathDepth, ModuleConfig{}.effectivePruningRules())
	if len(got) != 1 {
		t.Fatalf("selectTargetsWithDepth returned %d targets, want 1", len(got))
	}
	if got[0].FunctionName != "diagnose" {
		t.Fatalf("selectTargetsWithDepth target = %s, want diagnose", got[0].FunctionName)
	}
}

func TestSelectTargetsWithDepth_FiltersLowSignalInfrastructure(t *testing.T) {
	roots := []*CallTreeNode{
		{
			FunctionName: "entry",
			Children: []*CallTreeNode{
				{FunctionName: "_fetch_and_aggregate_results"},
				{FunctionName: "objectstore.list"},
				{FunctionName: "objectstore.get_file"},
				{FunctionName: "metrics.define_int_counter"},
				{FunctionName: "temporal.run_id"},
				{FunctionName: "globals.set"},
				{FunctionName: "_create_result_dict"},
				{FunctionName: "validation.aggregate_results_to_file"},
				{FunctionName: "screentest.validator"},
			},
		},
	}

	got := selectTargetsWithDepth(roots, defaultCallPathDepth, ModuleConfig{}.effectivePruningRules())
	if len(got) != 3 {
		t.Fatalf("selectTargetsWithDepth returned %d targets, want 3", len(got))
	}
	want := []string{"_fetch_and_aggregate_results", "validation.aggregate_results_to_file", "screentest.validator"}
	for i := range want {
		if got[i].FunctionName != want[i] {
			t.Fatalf("target[%d] = %s, want %s; got %#v", i, got[i].FunctionName, want[i], got)
		}
	}
}

func TestSelectTargetsWithDepth_KeepsContextualSignals(t *testing.T) {
	roots := []*CallTreeNode{
		{
			FunctionName: "entry",
			Children: []*CallTreeNode{
				{FunctionName: "slurm.parse_drain_reason"},
				{FunctionName: "slurm.remove_all_and_add_new_reservation"},
				{FunctionName: "slurm.set_slurm_state"},
				{FunctionName: "get_serial"},
				{FunctionName: "is_node_excluded_from_break_fix"},
				{FunctionName: "is_node_in_production"},
			},
		},
	}

	got := selectTargetsWithDepth(roots, defaultCallPathDepth, ModuleConfig{}.effectivePruningRules())
	if len(got) != 6 {
		t.Fatalf("selectTargetsWithDepth returned %d targets, want 6", len(got))
	}
}

func TestSelectTargetsWithDepth_SkipsKnownNoiseCarrierCommands(t *testing.T) {
	roots := []*CallTreeNode{
		{
			FunctionName: "entry",
			Children: []*CallTreeNode{
				{
					FunctionName:  "ssh.bash",
					CallEventData: json.RawMessage(`{"details":{"args":["mgmt-host","printenv CLUSTER_NAME"]}}`),
				},
				{
					FunctionName:  "ssh.bash",
					CallEventData: json.RawMessage(`{"details":{"args":["node-a","sudo systemctl stop slurmd"]}}`),
				},
			},
		},
	}

	got := selectTargetsWithDepth(roots, defaultCallPathDepth, ModuleConfig{}.effectivePruningRules())
	if len(got) != 1 {
		t.Fatalf("selectTargetsWithDepth returned %d targets, want 1", len(got))
	}
	if got[0].FunctionName != "ssh.bash" {
		t.Fatalf("selectTargetsWithDepth target = %s, want ssh.bash", got[0].FunctionName)
	}
}
