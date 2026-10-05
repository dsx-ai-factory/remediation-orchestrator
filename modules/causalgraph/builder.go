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
)

type Builder struct {
	store         *store
	classifier    *classifier
	callPathDepth int
	pruning       pruningRules
}

type builderOption func(*Builder)

func newBuilder(store *store, classifier *classifier, options ...builderOption) *Builder {
	builder := &Builder{
		store:         store,
		classifier:    classifier,
		callPathDepth: defaultCallPathDepth,
		pruning:       ModuleConfig{}.effectivePruningRules(),
	}
	for _, option := range options {
		option(builder)
	}
	return builder
}

func withBuilderCallPathDepth(depth int) builderOption {
	return func(builder *Builder) {
		if depth > 0 {
			builder.callPathDepth = depth
		}
	}
}

func withBuilderPruningRules(rules pruningRules) builderOption {
	return func(builder *Builder) {
		builder.pruning = rules
	}
}

func (b *Builder) effectiveCallPathDepth() int {
	if b.callPathDepth > 0 {
		return b.callPathDepth
	}
	return defaultCallPathDepth
}

func (b *Builder) Build(ctx context.Context, workflowRunID int64) (CausalGraphResult, error) {
	if b == nil || b.store == nil {
		return CausalGraphResult{}, fmt.Errorf("causal graph store is not configured")
	}

	state, err := b.store.loadGraphBuildState(ctx, workflowRunID)
	if err != nil {
		return CausalGraphResult{}, err
	}
	if !state.NeedsBuild() {
		graph, loadErr := b.store.loadGraph(ctx, scriptGraphIdentity(workflowRunID))
		if loadErr != nil {
			return CausalGraphResult{}, loadErr
		}
		graph = restitchGraphEdges(graph)
		return b.finalizeBuildResult(ctx, workflowRunID, state, graph, false)
	}

	events, err := b.store.loadEvents(ctx, workflowRunID)
	if err != nil {
		return CausalGraphResult{}, err
	}
	graph, err := b.buildFromEvents(ctx, events)
	if err != nil {
		return CausalGraphResult{}, err
	}
	if _, storeErr := b.store.storeGraph(ctx, scriptGraphIdentity(workflowRunID), graph, state.CurrentSnapshot()); storeErr != nil {
		return CausalGraphResult{}, storeErr
	}
	return b.finalizeBuildResult(ctx, workflowRunID, state, graph, true)
}

func (b *Builder) finalizeBuildResult(ctx context.Context, workflowRunID int64, state graphBuildState, graph CausalGraph, rebuilt bool) (CausalGraphResult, error) {
	functionCallDetails, err := b.store.loadCausalGraphFunctionCallDetails(ctx, workflowRunID)
	if err != nil {
		return CausalGraphResult{}, err
	}
	result := makeBuildResult(state, graph, functionCallDetails, rebuilt)
	result.Graph, err = b.attachAgentSubgraphs(ctx, workflowRunID, result.Graph)
	if err != nil {
		return CausalGraphResult{}, err
	}
	return result, nil
}

func (b *Builder) buildFromEvents(ctx context.Context, events []WorkflowEvent) (CausalGraph, error) {
	return b.buildFromEventsWithRoleCache(ctx, events, nil, true)
}

func (b *Builder) buildFromEventsWithRoleCache(ctx context.Context, events []WorkflowEvent, roleCache map[roleIdentity]string, writeCache bool) (CausalGraph, error) {
	roots := buildCallTree(events)
	nodes := make([]CausalGraphNode, 0, len(roots))
	callPathDepth := b.effectiveCallPathDepth()
	for _, root := range roots {
		nodes = append(nodes, makeTriggerNode(root, callPathDepth))
	}

	targets := selectTargetsWithDepth(roots, callPathDepth, b.pruning)
	targets = appendDeterministicTargets(roots, targets)
	var deterministic []CausalGraphNode
	targets, deterministic = splitDeterministicTargets(targets, callPathDepth)
	nodes = append(nodes, deterministic...)
	if len(targets) > 0 {
		classified, err := b.classifyTargets(ctx, targets, roleCache, writeCache)
		if err != nil {
			return CausalGraph{}, err
		}
		nodes = append(nodes, classified...)
	}

	return stitchGraph(nodes), nil
}

func (b *Builder) classifyTargets(ctx context.Context, targets []*CallTreeNode, roleCache map[roleIdentity]string, writeCache bool) ([]CausalGraphNode, error) {
	if b.classifier == nil {
		return nil, fmt.Errorf("causal graph classifier is not configured")
	}
	if roleCache == nil {
		if b.store == nil {
			return nil, fmt.Errorf("causal graph store is not configured")
		}
		var err error
		roleCache, err = b.store.loadTrustedRoleCache(ctx, b.classifier.effectiveRoleCacheMinHits())
		if err != nil {
			return nil, err
		}
	}
	classified, err := b.classifier.classifyTargets(ctx, targets, roleCache)
	if err != nil {
		return nil, err
	}
	if writeCache {
		if err := b.cacheClassifications(ctx, classified); err != nil {
			return nil, err
		}
	}
	return classified, nil
}

func appendDeterministicTargets(roots []*CallTreeNode, targets []*CallTreeNode) []*CallTreeNode {
	seen := make(map[int]bool, len(targets))
	for _, target := range targets {
		if target != nil {
			seen[target.CallSeqID] = true
		}
	}
	for _, root := range roots {
		walkDeterministicTargets(root.Children, seen, &targets)
	}
	return targets
}

func walkDeterministicTargets(nodes []*CallTreeNode, seen map[int]bool, targets *[]*CallTreeNode) {
	for _, node := range nodes {
		if node == nil {
			continue
		}
		if isDeterministicTarget(node) && !seen[node.CallSeqID] {
			*targets = append(*targets, node)
			seen[node.CallSeqID] = true
		}
		walkDeterministicTargets(node.Children, seen, targets)
	}
}

func isDeterministicTarget(target *CallTreeNode) bool {
	if target == nil {
		return false
	}
	_, ok := deterministicTargetRole(target.FunctionName)
	return ok
}

func splitDeterministicTargets(targets []*CallTreeNode, callPathDepth int) ([]*CallTreeNode, []CausalGraphNode) {
	remaining := make([]*CallTreeNode, 0, len(targets))
	deterministic := make([]CausalGraphNode, 0)
	for _, target := range targets {
		if node, ok := deterministicTargetNode(target, callPathDepth); ok {
			deterministic = append(deterministic, node)
			continue
		}
		remaining = append(remaining, target)
	}
	return remaining, deterministic
}

func deterministicTargetNode(target *CallTreeNode, callPathDepth int) (CausalGraphNode, bool) {
	if target == nil {
		return CausalGraphNode{}, false
	}
	role, ok := deterministicTargetRole(target.FunctionName)
	if !ok {
		return CausalGraphNode{}, false
	}
	return nodeFromTarget(target, role, "deterministic", callPathDepth), true
}

func deterministicTargetRole(function string) (string, bool) {
	switch {
	case isAgentExecuteFunction(function):
		return RoleDiagnosis, true
	case isAgentChooseFunction(function):
		return RoleTerminal, true
	default:
		return "", false
	}
}

func makeTriggerNode(root *CallTreeNode, callPathDepth int) CausalGraphNode {
	return CausalGraphNode{
		SeqID:           root.CallSeqID,
		ReturnSeqID:     root.ReturnSeqID,
		Function:        root.FunctionName,
		Role:            RoleTrigger,
		InferredOutcome: parseInferredOutcome(root),
		ClassifiedBy:    "deterministic",
		CallPath:        observedCallPath(root, callPathDepth),
	}
}

func nodeFromTarget(target *CallTreeNode, role, classifiedBy string, callPathDepth int) CausalGraphNode {
	subcommand, _ := cacheSubcommand(target)
	return CausalGraphNode{
		SeqID:           target.CallSeqID,
		ReturnSeqID:     target.ReturnSeqID,
		Function:        target.FunctionName,
		Role:            role,
		InferredOutcome: parseInferredOutcome(target),
		ClassifiedBy:    classifiedBy,
		Subcommand:      subcommand,
		CallPath:        observedCallPath(target, callPathDepth),
	}
}

func makeBuildResult(state graphBuildState, graph CausalGraph, functionCallDetails map[int]CausalGraphNode, rebuilt bool) CausalGraphResult {
	graph = attachFunctionCallDetails(graph, functionCallDetails)
	return CausalGraphResult{
		Metadata: CausalGraphMetadata{
			WorkflowRunID:       state.WorkflowRunID,
			WorkflowID:          state.WorkflowID,
			RunID:               state.RunID,
			PreviousRunID:       state.PreviousRunID,
			ScriptID:            state.ScriptID,
			ScriptName:          state.ScriptName,
			WorkflowName:        state.WorkflowName,
			ExecutionMetadata:   state.ExecutionMetadata,
			StartedAt:           state.StartedAt,
			CompletedAt:         state.WorkflowCompletedAt,
			WorkflowStatus:      state.WorkflowStatus,
			WorkflowComplete:    state.CurrentWorkflowComplete(),
			SourceMaxSequenceID: state.CurrentMaxSequenceID,
			Rebuilt:             rebuilt,
		},
		Graph: graph,
	}
}

func attachFunctionCallDetails(graph CausalGraph, functionCallDetails map[int]CausalGraphNode) CausalGraph {
	if len(functionCallDetails) == 0 {
		return graph
	}
	for i := range graph.Nodes {
		detail, ok := functionCallDetails[graph.Nodes[i].SeqID]
		if !ok {
			continue
		}
		graph.Nodes[i].ArgsDetail = detail.ArgsDetail
		graph.Nodes[i].ReturnDetail = detail.ReturnDetail
	}
	return graph
}

func (b *Builder) cacheClassifications(ctx context.Context, nodes []CausalGraphNode) error {
	entries := make([]cacheEntry, 0, len(nodes))
	for _, node := range nodes {
		if node.ClassifiedBy != "llm" {
			continue
		}
		identity := roleIdentityForNode(node)
		if !identity.cacheable() {
			continue
		}
		entries = append(entries, cacheEntry{
			FunctionName: identity.FunctionName,
			Subcommand:   identity.Subcommand,
			CallPath:     identity.CallPath,
			Role:         node.Role,
		})
	}
	if len(entries) == 0 {
		return nil
	}
	if b == nil || b.store == nil {
		return fmt.Errorf("causal graph store is not configured")
	}
	return b.store.cachePutBatch(ctx, entries)
}
