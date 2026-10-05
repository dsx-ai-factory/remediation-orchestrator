// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package noderegistry

import (
	"context"
	"fmt"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/knowledge"
)

const (
	KnowledgeGraphSyncWorkflowName = "noderegistry/sync_knowledge_graph"
	KnowledgeGraphSyncScheduleID   = "noderegistry-sync-knowledge-graph"

	knowledgeGraphSyncInterval = 5 * time.Minute
	knowledgeGraphListPageSize = 1000
)

type (
	syncKnowledgeGraphFactsArgs   struct{}
	syncKnowledgeGraphFactsResult struct {
		NodesProcessed int `json:"nodes_processed"`
	}
)

// nodesToFacts converts datacenter nodes to knowledge graph facts.
// Each node becomes a fact with System "noderegistry" and SystemKey set to
// DatacenterNodeID. Properties include hostname, datacenter_node_id, and
// cluster_id, enabling temporal tracking of hardware-to-hostname mappings.
func nodesToFacts(nodes []*DatacenterNode) []*knowledge.Fact {
	facts := make([]*knowledge.Fact, 0, len(nodes))
	for _, node := range nodes {
		if node.DatacenterNodeID == "" || node.Hostname == "" {
			continue
		}
		properties := []knowledge.Property{
			{Type: "hostname", Value: node.Hostname},
			{Type: "datacenter_node_id", Value: node.DatacenterNodeID},
		}
		if node.ClusterID != "" {
			properties = append(properties, knowledge.Property{Type: "cluster_id", Value: node.ClusterID})
		}
		facts = append(facts, &knowledge.Fact{
			System:     "noderegistry",
			SystemKey:  node.DatacenterNodeID,
			Properties: properties,
		})
	}
	return facts
}

// syncKnowledgeGraphFacts reads all nodes from the node registry and inserts
// them as facts into the knowledge graph using a full snapshot.
func syncKnowledgeGraphFacts(ctx context.Context, store *NodeRegistryStore, kg knowledge.Graph, _ syncKnowledgeGraphFactsArgs) (*syncKnowledgeGraphFactsResult, error) {
	var allNodes []*DatacenterNode
	page := 1
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("sync cancelled: %w", ctx.Err())
		default:
		}
		result, err := store.listNodesWithPagination(ctx, listNodesWithPaginationArgs{
			Page:     page,
			PageSize: knowledgeGraphListPageSize,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to list nodes page %d: %w", page, err)
		}
		allNodes = append(allNodes, result.Nodes...)
		if len(result.Nodes) < knowledgeGraphListPageSize {
			break
		}
		page++
	}

	facts := nodesToFacts(allNodes)
	if _, err := kg.Insert(ctx, facts, knowledge.WithFullSnapshot()); err != nil {
		return nil, fmt.Errorf("failed to insert knowledge graph facts: %w", err)
	}

	return &syncKnowledgeGraphFactsResult{NodesProcessed: len(allNodes)}, nil
}

func (n *Module) syncKnowledgeGraphWorkflow(wctx workflow.Context) error {
	_, err := n.syncKnowledgeGraphFactsFn(wctx, syncKnowledgeGraphFactsArgs{}).Get(wctx)
	return err
}

// ScheduleSpecs returns the Temporal schedule for the KG sync workflow.
// Returns nil when KG sync is not enabled, which disables the schedule.
func (n *Module) ScheduleSpecs(taskQueue string) []client.ScheduleOptions {
	if n.kg == nil || n.config == nil || !n.config.EnableKnowledgeGraphSync {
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
