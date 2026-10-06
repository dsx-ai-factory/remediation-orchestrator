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
	"fmt"
	"sort"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/causalgraph"
)

func projectSymptomClusters(records []workflowCausalGraphQueryRecord) map[string]any {
	features := map[string][]nodeWorkflowRef{}
	for _, record := range records {
		for _, feature := range workflowGraphFeatures(record) {
			features[feature] = append(features[feature], record.Ref)
		}
	}

	keys := make([]string, 0, len(features))
	for feature, refs := range features {
		if len(refs) >= 2 {
			keys = append(keys, feature)
		}
	}
	sort.SliceStable(keys, func(i, j int) bool {
		left := len(features[keys[i]])
		right := len(features[keys[j]])
		if left != right {
			return left > right
		}
		return keys[i] < keys[j]
	})

	clusters := make([]any, 0, len(keys))
	for _, feature := range keys {
		clusters = append(clusters, map[string]any{
			"feature":        feature,
			"workflow_count": len(features[feature]),
			"workflows":      workflowRefRows(features[feature]),
		})
		if len(clusters) >= maxCausalGraphQueryEvidenceRows {
			break
		}
	}
	return map[string]any{
		"basis":    "exact causal graph features repeated across workflows",
		"clusters": clusters,
	}
}

func workflowGraphFeatures(record workflowCausalGraphQueryRecord) []string {
	features := make([]string, 0)
	if record.Ref.TriageClass != "" {
		features = append(features, "triage_class:"+record.Ref.TriageClass)
	}
	if record.GraphError != "" {
		return uniqueSortedStrings(features)
	}

	for _, item := range factbookChildList(record.Factbook, "nodes") {
		node, ok := item.(map[string]any)
		if !ok {
			continue
		}
		role := graphNodeRole(node)
		function := firstString(node["function"])
		if graphNodeFailed(node) {
			if role != "" {
				features = append(features, "failed_role:"+role)
			}
			if function != "" {
				features = append(features, "failed_function:"+function)
			}
		}
		if role == causalgraph.RoleValidation && firstString(node["inferred_outcome"]) == causalgraph.InferredOutcomeSuccess && function != "" {
			features = append(features, "successful_validation:"+function)
		}
	}

	nodes := factbookNodesByRef(record.Factbook)
	for _, item := range factbookChildList(record.Factbook, "edges") {
		edge, ok := item.(map[string]any)
		if !ok {
			continue
		}
		edgeType := firstString(edge["edge_type"])
		if edgeType == "" || edgeType == causalgraph.EdgeThen {
			continue
		}
		from := nodes[firstString(edge["from_ref"])]
		to := nodes[firstString(edge["to_ref"])]
		if from == nil || to == nil {
			continue
		}
		features = append(features, fmt.Sprintf("edge:%s-%s-%s", graphNodeRole(from), edgeType, graphNodeRole(to)))
	}
	return uniqueSortedStrings(features)
}
