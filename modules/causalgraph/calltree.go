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

import "sort"

// buildCallTree turns a flat list of workflow events into a tree of
// CallTreeNodes.
func buildCallTree(events []WorkflowEvent) []*CallTreeNode {
	nodeBySeq := make(map[int]*CallTreeNode)

	for _, e := range events {
		if e.EventType != EventFunctionCall {
			continue
		}
		name := ""
		if e.FunctionName != nil {
			name = *e.FunctionName
		}
		nodeBySeq[e.SequenceID] = &CallTreeNode{
			FunctionName:  name,
			CallSeqID:     e.SequenceID,
			CallEventData: e.EventData,
		}
	}

	for _, e := range events {
		if e.EventType != EventFunctionReturn && e.EventType != EventFunctionError {
			continue
		}
		if e.ParentSequenceID == nil {
			continue
		}
		if node, ok := nodeBySeq[*e.ParentSequenceID]; ok {
			seqID := e.SequenceID
			node.ReturnSeqID = &seqID
			node.ReturnType = e.EventType
			node.ReturnEventData = e.EventData
		}
	}

	// For still-running workflows a call may have no return yet.
	maxSeq := 0
	for _, n := range nodeBySeq {
		if n.CallSeqID > maxSeq {
			maxSeq = n.CallSeqID
		}
		if n.ReturnSeqID != nil && *n.ReturnSeqID > maxSeq {
			maxSeq = *n.ReturnSeqID
		}
	}
	syntheticEnd := maxSeq + 1
	for _, n := range nodeBySeq {
		if n.ReturnSeqID == nil {
			n.ReturnSeqID = &syntheticEnd
			n.ReturnType = EventFunctionRunning
		}
	}

	sorted := make([]*CallTreeNode, 0, len(nodeBySeq))
	for _, n := range nodeBySeq {
		sorted = append(sorted, n)
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].CallSeqID < sorted[j].CallSeqID })

	var roots []*CallTreeNode
	var stack []*CallTreeNode
	for _, node := range sorted {
		for len(stack) > 0 && *stack[len(stack)-1].ReturnSeqID <= node.CallSeqID {
			stack = stack[:len(stack)-1]
		}
		if len(stack) > 0 {
			parent := stack[len(stack)-1]
			node.Parent = parent
			parent.Children = append(parent.Children, node)
		} else {
			roots = append(roots, node)
		}
		stack = append(stack, node)
	}
	return roots
}

// selectTargetsWithDepth walks the tree for classification targets. An unset
// rules value resolves to the package defaults, so every caller passes its
// pruning decision explicitly without risking an unpruned target set.
func selectTargetsWithDepth(roots []*CallTreeNode, maxDepth int, rules pruningRules) []*CallTreeNode {
	var targets []*CallTreeNode
	for _, root := range roots {
		walkTargets(root.Children, 1, maxDepth, rules, &targets)
	}
	return targets
}

func walkTargets(nodes []*CallTreeNode, depth, maxDepth int, rules pruningRules, targets *[]*CallTreeNode) {
	if depth > maxDepth {
		return
	}
	for _, n := range nodes {
		if shouldPruneTarget(n, rules) {
			walkTargets(n.Children, depth, maxDepth, rules, targets)
			continue
		}
		*targets = append(*targets, n)
		walkTargets(n.Children, depth+1, maxDepth, rules, targets)
	}
}
