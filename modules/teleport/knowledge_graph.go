// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package teleport

import (
	"context"
	"fmt"
	"slices"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/knowledge"
)

const (
	KnowledgeGraphSyncWorkflowName = "teleport/sync_knowledge_graph"
	KnowledgeGraphSyncScheduleID   = "teleport-sync-knowledge-graph"

	knowledgeGraphSyncInterval = 5 * time.Minute
)

type (
	// insertKnowledgeGraphFactsArgs passes raw nodes to the activity for conversion
	// to facts. This avoids map iteration (node.Labels) inside the workflow, which
	// workflowcheck flags as non-deterministic.
	insertKnowledgeGraphFactsArgs struct {
		Nodes []*Node `json:"nodes"`
	}
	insertKnowledgeGraphFactsResult struct{}
)

// nodesToFacts converts Teleport nodes to knowledge graph facts.
// Only label keys present in allowedLabels are emitted as properties; all others
// are dropped. The hostname and teleport_node_id properties are always included.
func nodesToFacts(nodes []*Node, allowedLabels []string) []*knowledge.Fact {
	facts := make([]*knowledge.Fact, 0, len(nodes))
	for _, node := range nodes {
		properties := []knowledge.Property{
			{Type: "hostname", Value: node.Hostname},
			{Type: "teleport_node_id", Value: node.Name},
		}
		if node.FriendlyName != "" {
			properties = append(properties, knowledge.Property{Type: "friendly_name", Value: node.FriendlyName})
		}
		for k, v := range node.Labels {
			if slices.Contains(allowedLabels, k) && v != "" {
				properties = append(properties, knowledge.Property{Type: k, Value: v})
			}
		}
		facts = append(facts, &knowledge.Fact{
			System:     "teleport",
			SystemKey:  node.Name,
			Properties: properties,
		})
	}
	return facts
}

func (a *activities) insertKnowledgeGraphFacts(ctx context.Context, kg knowledge.Graph, args insertKnowledgeGraphFactsArgs) (*insertKnowledgeGraphFactsResult, error) {
	if kg == nil {
		return &insertKnowledgeGraphFactsResult{}, nil
	}
	facts := nodesToFacts(args.Nodes, a.config.effectivePropertyLabels())
	if _, err := kg.Insert(ctx, facts, knowledge.WithFullSnapshot()); err != nil {
		return nil, fmt.Errorf("failed to insert facts: %w", err)
	}
	return &insertKnowledgeGraphFactsResult{}, nil
}

// syncKnowledgeGraphWorkflow periodically syncs Teleport node state to the
// knowledge graph. If the default property mapping is not flexible enough for
// your use case, reach out to the Remediation Orchestrator team and we'll implement a more
// configurable solution.
func (m *Module) syncKnowledgeGraphWorkflow(wctx workflow.Context) error {
	nodes, err := m.GetNodes(wctx, "", m.config.KnowledgeGraphLabels)
	if err != nil {
		return fmt.Errorf("failed to get teleport nodes: %w", err)
	}

	_, err = m.insertKnowledgeGraphFactsFn(wctx, insertKnowledgeGraphFactsArgs{Nodes: nodes}).Get(wctx)
	return err
}

func (m *Module) ScheduleSpecs(taskQueue string) []client.ScheduleOptions {
	if m.kg == nil || !m.config.EnableKnowledgeGraphSync {
		return nil
	}
	return []client.ScheduleOptions{{
		ID: KnowledgeGraphSyncScheduleID,
		Spec: client.ScheduleSpec{
			Intervals: []client.ScheduleIntervalSpec{{Every: knowledgeGraphSyncInterval}},
		},
		Action: &client.ScheduleWorkflowAction{
			ID:       KnowledgeGraphSyncScheduleID,
			Workflow: KnowledgeGraphSyncWorkflowName,
			RetryPolicy: &temporal.RetryPolicy{
				MaximumAttempts:    3,
				InitialInterval:    5 * time.Second,
				BackoffCoefficient: 2,
			},
			TaskQueue: taskQueue,
		},
	}}
}
