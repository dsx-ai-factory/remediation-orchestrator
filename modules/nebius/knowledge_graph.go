// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nebius

import (
	"context"
	"fmt"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	compute "github.com/nebius/gosdk/proto/nebius/compute/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
)

const (
	KnowledgeGraphSyncWorkflowName = "nebius/sync_knowledge_graph"
	KnowledgeGraphSyncScheduleID   = "nebius-sync-knowledge-graph"

	knowledgeGraphSyncInterval = 5 * time.Minute

	// These defaults preserve a BCM-oriented deployment convention. Deployments
	// using different label taxonomies can override both settings in ModuleConfig.
	defaultHostnameLabel = "bcm_hostname"
)

var defaultKnowledgeGraphLabels = []string{
	"bcm_cluster",
	"bcm_cluster_generation",
	"bcm_hostname",
	"bcm_node_class",
	"bcm_node_index",
}

type (
	insertKnowledgeGraphFactsArgs struct {
		Facts []*knowledge.Fact `json:"facts"` // oss-allow: private-surface (grandfathered)
	}
	insertKnowledgeGraphFactsResult struct{}
)

// instancesToFacts converts a list of Nebius instances to knowledge graph facts.
// The labels slice controls which instance labels are emitted as properties; labels
// with empty values are skipped. hostnameLabel specifies which label carries the
// hostname used for cross-system linking (e.g. to SLURM facts); if absent on an
// instance, no hostname property is emitted for that instance.
func instancesToFacts(instances []*compute.Instance, labels []string, hostnameLabel string) []*knowledge.Fact {
	facts := make([]*knowledge.Fact, 0, len(instances))
	for _, instance := range instances {
		properties := []knowledge.Property{
			{Type: "name", Value: instance.GetMetadata().GetName()},
			{Type: "instance_id", Value: instance.GetMetadata().GetId()},
			{Type: "state", Value: instance.GetStatus().GetState().String()},
		}

		for _, label := range labels {
			if v := instance.GetMetadata().GetLabels()[label]; v != "" {
				properties = append(properties, knowledge.Property{Type: label, Value: v})
			}
		}

		if hostname := instance.GetMetadata().GetLabels()[hostnameLabel]; hostname != "" {
			properties = append(properties, knowledge.Property{Type: "hostname", Value: hostname})
		}

		if meid := instance.GetStatus().GetMaintenanceEventId(); meid != "" {
			properties = append(properties, knowledge.Property{Type: "maintenance_event_id", Value: meid})
		}

		facts = append(facts, &knowledge.Fact{
			System:     "nebius",
			SystemKey:  instance.GetMetadata().GetId(),
			Properties: properties,
		})
	}
	return facts
}

func (a *activities) insertKnowledgeGraphFacts(ctx context.Context, kg knowledge.Graph, args insertKnowledgeGraphFactsArgs) (*insertKnowledgeGraphFactsResult, error) {
	if kg == nil {
		return &insertKnowledgeGraphFactsResult{}, nil
	}
	if _, err := kg.Insert(ctx, args.Facts, knowledge.WithFullSnapshot()); err != nil {
		return nil, fmt.Errorf("failed to insert facts: %w", err)
	}
	return &insertKnowledgeGraphFactsResult{}, nil
}

// syncKnowledgeGraphWorkflow periodically syncs Nebius instance state to the
// knowledge graph. If the default property mapping is not flexible enough for
// your use case, reach out to the Remediation Orchestrator team and we'll implement a more
// configurable solution.
func (nm *module) syncKnowledgeGraphWorkflow(wctx workflow.Context) error {
	instances, err := nm.listInstancesFn(wctx, listInstancesArgs{}).Get(wctx)
	if err != nil {
		return fmt.Errorf("failed to list instances: %w", err)
	}

	labels := nm.config.KnowledgeGraphLabels
	if len(labels) == 0 {
		labels = defaultKnowledgeGraphLabels
	}
	hostnameLabel := nm.config.HostnameLabel
	if hostnameLabel == "" {
		hostnameLabel = defaultHostnameLabel
	}

	raw := make([]*compute.Instance, 0, len(instances.Instances))
	for _, inst := range instances.Instances {
		raw = append(raw, inst.Instance)
	}
	facts := instancesToFacts(raw, labels, hostnameLabel)

	_, err = nm.insertKnowledgeGraphFactsFn(wctx, insertKnowledgeGraphFactsArgs{Facts: facts}).Get(wctx)
	return err
}

func (nm *module) ScheduleSpecs(taskQueue string) []client.ScheduleOptions {
	specs := []client.ScheduleOptions{
		nm.maintenanceEventPollerReg.ScheduleOptions(taskQueue),
	}
	if nm.poller != nil {
		specs = append(specs, nm.poller.ScheduleSpec(taskQueue))
	}
	if nm.kg != nil && nm.config.EnableKnowledgeGraphSync {
		specs = append(specs, client.ScheduleOptions{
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
		})
	}
	return specs
}
