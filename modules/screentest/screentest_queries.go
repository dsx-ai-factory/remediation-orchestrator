// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/tracker"
)

// NodeCounts holds the count breakdown of nodes in a screentest run.
type NodeCounts struct {
	Total     int `json:"total"`
	Passed    int `json:"passed"`
	Failed    int `json:"failed"`
	Processed int `json:"processed"`
	Unknown   int `json:"unknown"`
}

// TrackerStateQuery represents the complete state returned by the "tracker_state" query
type TrackerStateQuery struct {
	Phases              []*tracker.Phase              `json:"phases"`
	NodeResults         map[string]tracker.NodeResult `json:"node_results"`
	Converged           []*SimpleNodeGroup            `json:"converged"`
	PhaseWorkflows      map[string]string             `json:"phase_workflows"`        // phase number -> workflow ID
	PhaseWorkflowRunIDs map[string]string             `json:"phase_workflow_run_ids"` // phase number -> run ID (child)
	PhaseTiming         map[string]*PhaseTimingInfo   `json:"phase_timing"`           // phase number -> timing info
	AwaitingNodeLocks   bool                          `json:"awaiting_node_locks"`
	NodeCounts          NodeCounts                    `json:"node_counts"`
}

// WorkflowInfo holds WorkflowID and RunID for a group's child workflow.
type WorkflowInfo struct {
	WorkflowID string `json:"workflow_id"`
	RunID      string `json:"run_id"`
}

// PhaseResultQuery represents the result returned by the "phase_result" query
type PhaseResultQuery struct {
	Input            PhaseRunInput           `json:"input"`
	Results          map[string]GroupResults `json:"results"`
	RunningWorkflows map[string]WorkflowInfo `json:"running_workflows,omitempty"`
	StartedGroups    map[string]bool         `json:"started_groups"`
}

// FailSummary represents a summary of failures grouped by reason
type FailSummary struct {
	Reason    string   `json:"reason"`
	Nodes     []string `json:"nodes"`
	NodeRange string   `json:"node_range"`
}

// UnknownNodeInfo represents information about nodes that couldn't be grouped in a phase
type UnknownNodeInfo struct {
	Reason      string   `json:"reason"`       // Why these nodes are unknown
	Nodes       []string `json:"nodes"`        // List of node names
	NodeList    string   `json:"node_list"`    // SLURM syntax node list
	Count       int      `json:"count"`        // Number of nodes
	IsPermanent bool     `json:"is_permanent"` // Whether these are permanently failed
}

// PhaseUnknownSummary contains all unknown node information for a phase
type PhaseUnknownSummary struct {
	TotalUnknown    int               `json:"total_unknown"`
	UnknownGroups   []UnknownNodeInfo `json:"unknown_groups"`
	HasUnknownNodes bool              `json:"has_unknown_nodes"`
}
