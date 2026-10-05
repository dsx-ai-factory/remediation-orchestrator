// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurm

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/knowledge"
)

const slurmKnowledgeGraphSystem = "slurm"

type slurmKnowledgeGraphNode struct {
	nodeID          string
	states          []string
	reason          string
	reasonSetByUser string
	reservations    []string
}

func slurmKnowledgeGraphFact(node slurmKnowledgeGraphNode) *knowledge.Fact {
	properties := []knowledge.Property{
		{Type: "hostname", Value: node.nodeID},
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
