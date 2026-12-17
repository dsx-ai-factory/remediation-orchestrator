// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	knowledgestar "github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge/starlark"
)

const (
	slurmKnowledgeGraphSystem = "slurm"
	slurmNodeStateFactType    = "node_state"
)

func newSlurmFactCatalog() (*knowledgestar.FactCatalog, error) {
	return knowledgestar.NewFactCatalog(map[string]*knowledge.Fact{
		slurmNodeStateFactType: {
			System:     slurmKnowledgeGraphSystem,
			Properties: []knowledge.Property{{Type: "fact_type", Value: slurmNodeStateFactType}},
		},
	})
}

type slurmKnowledgeGraphNode struct {
	nodeID          string
	states          []string
	reason          string
	reasonSetByUser string
	reservations    []string
}

func slurmKnowledgeGraphFact(node slurmKnowledgeGraphNode, publishFactType bool) *knowledge.Fact {
	properties := []knowledge.Property{
		{Type: "hostname", Value: node.nodeID},
	}

	if publishFactType {
		properties = append(properties, knowledge.Property{Type: "fact_type", Value: slurmNodeStateFactType})
	}

	for _, state := range node.states {
		properties = append(properties, knowledge.Property{Type: "state", Value: state})
	}
	if node.reason != "" {
		properties = append(properties, knowledge.Property{Type: "reason", Value: node.reason})
	}
	if node.reasonSetByUser != "" {
		properties = append(properties, knowledge.Property{Type: "reason_set_by_user", Value: node.reasonSetByUser})
	}
	for _, reservation := range node.reservations {
		properties = append(properties, knowledge.Property{Type: "reservation", Value: reservation})
	}

	return &knowledge.Fact{
		System:     slurmKnowledgeGraphSystem,
		SystemKey:  node.nodeID,
		Properties: properties,
	}
}
