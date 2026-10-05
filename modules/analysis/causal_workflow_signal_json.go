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
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

const (
	maxEpisodeNarratives = 3
	maxPrimaryConcerns   = 3
	maxSecondaryConcerns = 3
)

func parseWorkflowSignalJSON(raw string) (map[string]any, error) {
	body := strings.TrimSpace(raw)
	if !strings.HasPrefix(body, "{") || !strings.HasSuffix(body, "}") {
		return nil, fmt.Errorf("response is not a JSON object: %q", shortResponse(raw))
	}

	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.UseNumber()
	var out map[string]any
	if err := decoder.Decode(&out); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("response contains multiple JSON values")
		}
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("response JSON object is empty")
	}
	normalized, ok := normalizeWorkflowSignalJSON(out).(map[string]any)
	if !ok {
		return nil, fmt.Errorf("response JSON object has unexpected type %T", out)
	}
	normalized, ok = normalizeWorkflowSignalOutput(normalized).(map[string]any)
	if !ok {
		return nil, fmt.Errorf("normalized response has unexpected type %T", out)
	}
	return normalized, nil
}

// capLLMNarrativeArrays bounds the LLM-emitted narrative arrays only.
// Deterministic data is never silently truncated.
func capLLMNarrativeArrays(signal map[string]any) {
	truncateMapArray(signal, "episode_narratives", maxEpisodeNarratives)
	if errorSummary, ok := signal["error_summary"].(map[string]any); ok {
		truncateMapArray(errorSummary, "primary_concerns", maxPrimaryConcerns)
		truncateMapArray(errorSummary, "secondary_node_concerns", maxSecondaryConcerns)
	}
}

func truncateMapArray(m map[string]any, key string, limit int) {
	values, ok := m[key].([]any)
	if !ok || len(values) <= limit {
		return
	}
	m[key] = values[:limit]
}

func firstString(values ...any) string {
	for _, value := range values {
		text, ok := value.(string)
		if ok && strings.TrimSpace(text) != "" {
			return text
		}
	}
	return ""
}

func normalizeWorkflowSignalJSON(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, child := range v {
			out[key] = normalizeWorkflowSignalJSON(child)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = normalizeWorkflowSignalJSON(child)
		}
		return out
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i
		}
		if f, err := v.Float64(); err == nil {
			return f
		}
		return string(v)
	default:
		return v
	}
}

func normalizeWorkflowSignalOutput(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, child := range v {
			if workflowSignalScoreKey(key) {
				continue
			}
			if key == "evidence_refs" {
				out[key] = normalizeSourceRefList(child)
				continue
			}
			out[key] = normalizeWorkflowSignalOutput(child)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = normalizeWorkflowSignalOutput(child)
		}
		return out
	default:
		return value
	}
}

func workflowSignalScoreKey(key string) bool {
	switch strings.ToLower(key) {
	case "confidence", "probability", "rank", "score", "sequence":
		return true
	default:
		return false
	}
}

func normalizeSourceRefList(value any) []any {
	values, ok := value.([]any)
	if !ok {
		if ref, ok := sourceRefString(value); ok {
			return []any{ref}
		}
		return []any{}
	}
	out := make([]any, 0, len(values))
	for _, value := range values {
		ref, ok := sourceRefString(value)
		if !ok {
			continue
		}
		out = append(out, ref)
	}
	return out
}

func sourceRefString(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		v = strings.TrimSpace(v)
		if v == "" {
			return "", false
		}
		if strings.HasPrefix(v, "node:") || validSubgraphSourceRef(v) {
			return v, true
		}
		return "", false
	default:
		return "", false
	}
}

func validSubgraphSourceRef(ref string) bool {
	parts := strings.Split(ref, "/node:")
	if len(parts) != 2 {
		return false
	}
	if !strings.HasPrefix(parts[0], "agent_run:") || strings.TrimPrefix(parts[0], "agent_run:") == "" {
		return false
	}
	return parts[1] != ""
}

func shortResponse(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) <= 240 {
		return raw
	}
	return raw[:240] + "..."
}
