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
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
)

var factbookHighSignalRoles = map[string]bool{
	"TRIGGER":    true,
	"ESCALATION": true,
	"TERMINAL":   true,
	"FIX":        true,
	"VALIDATION": true,
}

const (
	minSharedLLMPayloadBytes       = 1024
	minSharedLLMPayloadOccurrences = 2
)

type sharedLLMPayloadRef struct {
	Ref   string `json:"$ref"`
	Kind  string `json:"kind"`
	Bytes int    `json:"bytes"`
}

type sharedLLMPayloadStats struct {
	ref   string
	kind  string
	bytes int
	count int
	value any
}

func workflowFactbookForLLM(factbook workflowFactbook) map[string]any {
	out, _ := copyMap(factbook).(map[string]any)
	if out == nil {
		return map[string]any{}
	}
	nodes, _ := out["nodes"].([]any)
	compacted := make([]any, 0, len(nodes))
	for _, item := range nodes {
		node, ok := item.(map[string]any)
		if !ok {
			continue
		}
		compacted = append(compacted, compactWorkflowFactbookNodeForLLM(node))
	}
	out["nodes"] = compacted
	return workflowFactbookWithDedupedPayloadsForLLM(out)
}

func compactWorkflowFactbookNodeForLLM(node map[string]any) map[string]any {
	out := map[string]any{
		"ref":              node["ref"],
		"seq":              node["seq"],
		"role":             node["role"],
		"function":         node["function"],
		"inferred_outcome": node["inferred_outcome"],
	}
	if summary := firstString(node["summary"]); summary != "" {
		out["summary"] = summary
	}
	subgraphRef := firstString(node["subgraph_ref"])
	if subgraphRef != "" {
		out["subgraph_ref"] = subgraphRef
	}
	if subgraphRef != "" || factbookHighSignalRoles[firstString(node["role"])] {
		if value, present := node["args"]; present {
			out["args"] = value
		}
		if value, present := node["return"]; present {
			out["return"] = value
		}
	}
	return out
}

func workflowFactbookWithDedupedPayloadsForLLM(factsBook map[string]any) map[string]any {
	stats := collectWorkflowFactbookPayloadStats(factsBook)
	sharedByHash := assignSharedLLMPayloadRefs(stats)
	if len(sharedByHash) == 0 {
		return factsBook
	}

	out, _ := copyMap(factsBook).(map[string]any)
	if out == nil {
		return map[string]any{}
	}

	nodes, _ := out["nodes"].([]any)
	for _, item := range nodes {
		node, _ := item.(map[string]any)
		if value, ok := node["args"]; ok {
			node["args"] = replaceSharedLLMPayloads(value, sharedByHash)
		}
		if value, ok := node["return"]; ok {
			node["return"] = replaceSharedLLMPayloads(value, sharedByHash)
		}
	}

	shared := make(map[string]any, len(sharedByHash))
	for _, stat := range sharedByHash {
		shared[stat.ref] = map[string]any{
			"kind":        stat.kind,
			"bytes":       stat.bytes,
			"occurrences": stat.count,
			"value":       stat.value,
		}
	}
	out["shared_payloads"] = shared
	return out
}

func collectWorkflowFactbookPayloadStats(factsBook map[string]any) map[string]*sharedLLMPayloadStats {
	stats := map[string]*sharedLLMPayloadStats{}
	nodes, _ := factsBook["nodes"].([]any)
	for _, item := range nodes {
		node, _ := item.(map[string]any)
		collectSharedLLMPayloadStats(node["args"], stats)
		collectSharedLLMPayloadStats(node["return"], stats)
	}
	return stats
}

func collectSharedLLMPayloadStats(value any, stats map[string]*sharedLLMPayloadStats) {
	kind, ok := sharedLLMPayloadKind(value)
	if !ok {
		return
	}

	canonical, err := json.Marshal(value)
	if err == nil && len(canonical) >= minSharedLLMPayloadBytes {
		hash := sharedLLMPayloadHash(canonical)
		stat := stats[hash]
		if stat == nil {
			stat = &sharedLLMPayloadStats{
				kind:  kind,
				bytes: len(canonical),
				value: value,
			}
			stats[hash] = stat
		}
		stat.count++
	}

	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			collectSharedLLMPayloadStats(item, stats)
		}
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			collectSharedLLMPayloadStats(typed[key], stats)
		}
	}
}

func assignSharedLLMPayloadRefs(stats map[string]*sharedLLMPayloadStats) map[string]*sharedLLMPayloadStats {
	hashes := make([]string, 0, len(stats))
	for hash, stat := range stats {
		if stat.count >= minSharedLLMPayloadOccurrences {
			hashes = append(hashes, hash)
		}
	}
	sort.Strings(hashes)

	out := make(map[string]*sharedLLMPayloadStats, len(hashes))
	for i, hash := range hashes {
		stat := stats[hash]
		stat.ref = fmt.Sprintf("shared.payload_%d", i+1)
		out[hash] = stat
	}
	return out
}

func replaceSharedLLMPayloads(value any, sharedByHash map[string]*sharedLLMPayloadStats) any {
	if _, ok := sharedLLMPayloadKind(value); !ok {
		return value
	}
	canonical, err := json.Marshal(value)
	if err == nil {
		if stat := sharedByHash[sharedLLMPayloadHash(canonical)]; stat != nil {
			return sharedLLMPayloadRef{
				Ref:   stat.ref,
				Kind:  stat.kind,
				Bytes: stat.bytes,
			}
		}
	}

	switch typed := value.(type) {
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = replaceSharedLLMPayloads(item, sharedByHash)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key] = replaceSharedLLMPayloads(item, sharedByHash)
		}
		return out
	default:
		return value
	}
}

func sharedLLMPayloadKind(value any) (string, bool) {
	switch value.(type) {
	case []any:
		return "array", true
	case map[string]any:
		return "object", true
	default:
		return "", false
	}
}

func sharedLLMPayloadHash(canonical []byte) string {
	sum := sha256.Sum256(canonical)
	return fmt.Sprintf("%x", sum)
}
