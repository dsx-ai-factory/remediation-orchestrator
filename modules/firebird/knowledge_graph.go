// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package firebird

import (
	"context"
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
)

type syncKnowledgeGraphFactsArgs struct {
	Config workflowKnowledgeGraphConfig `json:"config"` // oss-allow: private-surface Firebird workflow payload schema
}

type syncKnowledgeGraphFactsResult struct {
	BMsProcessed int `json:"bms_processed"` // oss-allow: private-surface Firebird workflow payload schema
}

type factInserter interface {
	Insert(context.Context, []*knowledge.Fact, ...knowledge.InsertOption) (*knowledge.InsertStats, error)
}

func bmsToFacts(bms []*BM, allowlistedTags []string, hostnameTag string) []*knowledge.Fact {
	facts := make([]*knowledge.Fact, 0, len(bms))
	for _, bm := range bms {
		if bm == nil {
			continue
		}
		properties := []knowledge.Property{
			{Type: "name", Value: bm.Name},
			{Type: "bm_id", Value: bm.ID},
			{Type: "project_id", Value: bm.ProjectID},
			{Type: "lifecycle_state", Value: bm.LifecycleState},
			{Type: "power_state", Value: bm.PowerState},
			{Type: "machine_type_id", Value: bm.MachineTypeID},
		}
		if hostname := bmHostname(bm, hostnameTag); hostname != "" {
			properties = append(properties, knowledge.Property{Type: "hostname", Value: hostname})
		}
		if bm.IPAddress != "" {
			properties = append(properties, knowledge.Property{Type: "ip_address", Value: bm.IPAddress})
		}
		for _, tag := range allowlistedTags {
			if value := bm.Tags[tag]; value != "" {
				properties = append(properties, knowledge.Property{Type: "tag." + tag, Value: value})
			}
		}
		facts = append(facts, &knowledge.Fact{
			System:     ModuleName,
			SystemKey:  bm.ID,
			Properties: properties,
		})
	}
	return facts
}

func syncKnowledgeGraphFacts(
	ctx context.Context,
	activities *activities,
	moduleConfig ModuleConfig,
	graph factInserter,
	args syncKnowledgeGraphFactsArgs,
) (*syncKnowledgeGraphFactsResult, error) {
	result, err := activities.listTenantBMs(ctx, moduleConfig, struct{}{})
	if err != nil {
		return nil, fmt.Errorf("list tenant Firebird BMs: %w", err)
	}
	facts := bmsToFacts(result.BMs, args.Config.Tags, args.Config.HostnameTag)
	// Identifying the system explicitly also closes stale Firebird facts when
	// the current tenant snapshot is empty.
	if _, err := graph.Insert(ctx, facts, knowledge.WithFullSnapshotSystem(ModuleName)); err != nil {
		return nil, fmt.Errorf("insert Firebird knowledge-graph snapshot: %w", err)
	}
	return &syncKnowledgeGraphFactsResult{BMsProcessed: len(result.BMs)}, nil
}

func (m *module) syncKnowledgeGraphWorkflow(ctx workflow.Context) error {
	config, err := m.config.knowledgeGraphConfigForWorkflow(ctx)
	if err != nil {
		return err
	}
	_, err = m.syncKnowledgeGraphFactsFn(ctx, syncKnowledgeGraphFactsArgs{Config: config}).Get(ctx)
	return err
}
