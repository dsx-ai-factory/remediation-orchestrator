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
	"fmt"
	"strings"
	"time"
)

const (
	queryWorkflowCausalGraphViewIndex              = "index"
	queryWorkflowCausalGraphViewBrief              = "graph_brief"
	queryWorkflowCausalGraphViewFailureEvidence    = "failure_evidence"
	queryWorkflowCausalGraphViewResolutionEvidence = "resolution_evidence"
	queryWorkflowCausalGraphViewSymptomClusters    = "symptom_clusters"

	maxCausalGraphQueryChainRows    = 10
	maxCausalGraphQueryEvidenceRows = 12
)

type queryWorkflowCausalGraphArgs struct {
	NodeID            string
	View              string
	Limit             int
	LookbackDays      int
	IncludeCurrent    bool
	CurrentWorkflowID string
	CurrentRunID      string
	Now               time.Time
}

type queryWorkflowCausalGraphResult struct {
	Result map[string]any
}

type workflowCausalGraphQueryRecord struct {
	Ref        nodeWorkflowRef
	Factbook   workflowFactbook
	GraphError string
}

func (mod *Module) queryWorkflowCausalGraphActivity(ctx context.Context, args queryWorkflowCausalGraphArgs) (*queryWorkflowCausalGraphResult, error) {
	args = normalizeQueryWorkflowCausalGraphArgs(args)
	refs, err := mod.loadNodeWorkflowHistoryRefs(ctx, queryWorkflowCausalGraphHistoryArgs(args))
	if err != nil {
		return nil, err
	}

	records := make([]workflowCausalGraphQueryRecord, 0, len(refs))
	withAgentSummaries := queryWorkflowCausalGraphIncludesAgentSummaries(args.View)
	for _, ref := range refs {
		// The causalgraph builder owns per-run cache/rebuild semantics; refs already carry workflow_run_id from the history query.
		records = append(records, mod.workflowCausalGraphQueryRecord(ctx, ref, withAgentSummaries))
	}

	out, err := queryWorkflowCausalGraphOutput(args, records)
	if err != nil {
		return nil, err
	}
	return &queryWorkflowCausalGraphResult{Result: out}, nil
}

func queryWorkflowCausalGraphIncludesAgentSummaries(view string) bool {
	switch view {
	case queryWorkflowCausalGraphViewBrief, queryWorkflowCausalGraphViewFailureEvidence, queryWorkflowCausalGraphViewResolutionEvidence:
		return true
	default:
		return false
	}
}

func (mod *Module) workflowCausalGraphQueryRecord(ctx context.Context, ref nodeWorkflowRef, withAgentSummaries bool) workflowCausalGraphQueryRecord {
	record := workflowCausalGraphQueryRecord{Ref: ref}
	graph, err := mod.buildCausalWorkflowGraphForSignal(ctx, causalWorkflowSignalArgs{
		WorkflowRunID: ref.WorkflowRunID,
		WorkflowID:    ref.WorkflowID,
		RunID:         ref.RunID,
	})
	if err != nil {
		record.GraphError = fmt.Sprintf("build causal workflow graph: %v", err)
		return record
	}

	facts, err := mod.workflowSignalFrameFacts(ctx, graph.Workflow)
	if err != nil {
		record.GraphError = fmt.Sprintf("load workflow facts: %v", err)
		return record
	}

	var agentSignals []map[string]any
	if withAgentSummaries {
		agentSignals, _, err = mod.extractAgentSubgraphSignals(ctx, graph.Workflow.WorkflowRunID, graph.Subgraphs)
		if err != nil {
			record.GraphError = fmt.Sprintf("extract agent subgraph summaries: %v", err)
			return record
		}
	}

	record.Factbook = buildWorkflowFactbook(graph, facts, workflowFactbookOptions{AgentSignals: agentSignals})
	return record
}

func normalizeQueryWorkflowCausalGraphArgs(args queryWorkflowCausalGraphArgs) queryWorkflowCausalGraphArgs {
	historyArgs := normalizeNodeWorkflowHistoryArgs(queryWorkflowCausalGraphHistoryArgs(args))
	args.NodeID = historyArgs.NodeID
	args.Limit = historyArgs.Limit
	args.LookbackDays = historyArgs.LookbackDays
	args.IncludeCurrent = historyArgs.IncludeCurrent
	args.CurrentWorkflowID = historyArgs.CurrentWorkflowID
	args.CurrentRunID = historyArgs.CurrentRunID
	args.Now = historyArgs.Now
	args.View = strings.TrimSpace(args.View)
	if args.View == "" {
		args.View = queryWorkflowCausalGraphViewIndex
	}
	return args
}

func queryWorkflowCausalGraphHistoryArgs(args queryWorkflowCausalGraphArgs) nodeWorkflowHistoryArgs {
	return nodeWorkflowHistoryArgs{
		NodeID:            args.NodeID,
		Limit:             args.Limit,
		LookbackDays:      args.LookbackDays,
		IncludeCurrent:    args.IncludeCurrent,
		CurrentWorkflowID: args.CurrentWorkflowID,
		CurrentRunID:      args.CurrentRunID,
		Now:               args.Now,
	}
}
