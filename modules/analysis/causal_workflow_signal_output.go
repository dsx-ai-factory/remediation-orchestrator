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
	"sort"
	"strings"
)

func composeWorkflowSignal(frame map[string]any, enrichment map[string]any) map[string]any {
	out, _ := copyMap(frame).(map[string]any)
	if out == nil {
		out = map[string]any{}
	}
	if sanitized, ok := restrictEvidenceRefs(enrichment, stringSet(sourceRefsFromSignalFrame(frame))).(map[string]any); ok {
		enrichment = sanitized
	}
	if narrative, ok := enrichment["narrative"].(map[string]any); ok {
		out["narrative"] = narrative
	}
	if episodeNarratives, ok := enrichment["episode_narratives"].([]any); ok {
		out["episode_narratives"] = episodeNarratives
	}
	if errorSummary, ok := enrichment["error_summary"].(map[string]any); ok {
		out["error_summary"] = errorSummary
	}

	return out
}

func copyMap(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, child := range typed {
			out[key] = copyMap(child)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, child := range typed {
			out[i] = copyMap(child)
		}
		return out
	default:
		return value
	}
}

func sourceRefsFromSignalFrame(frame map[string]any) []string {
	refs := make([]string, 0)
	collectSourceRefs(frame, &refs)
	return uniqueSortedStrings(refs)
}

func agentRefsFromSignalFrame(frame map[string]any) []string {
	refs := make([]string, 0)
	collectAgentRefs(frame, &refs)
	return uniqueSortedStrings(refs)
}

func collectAgentRefs(value any, refs *[]string) {
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			collectAgentRefs(item, refs)
		}
	case map[string]any:
		for key, item := range typed {
			if key == "agent_ref" {
				if ref := firstString(item); strings.HasPrefix(ref, "agent_run:") {
					*refs = append(*refs, ref)
				}
				continue
			}
			if key == "agent_refs" {
				values, _ := item.([]any)
				for _, value := range values {
					if ref := firstString(value); strings.HasPrefix(ref, "agent_run:") {
						*refs = append(*refs, ref)
					}
				}
				continue
			}
			collectAgentRefs(item, refs)
		}
	}
}

func uniqueAnyStrings(values []any) []any {
	seen := map[string]bool{}
	out := make([]any, 0, len(values))
	for _, value := range values {
		text := firstString(value)
		if text == "" || seen[text] {
			continue
		}
		seen[text] = true
		out = append(out, text)
	}
	return out
}

func nullableString(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func nullablePointerString(value *string) any {
	if value == nil {
		return nil
	}
	return nullableString(*value)
}

func valueOrEmptyArray(value any) []any {
	values, ok := value.([]any)
	if !ok {
		return []any{}
	}
	return values
}

func collectSourceRefs(value any, refs *[]string) {
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			collectSourceRefs(item, refs)
		}
	case map[string]any:
		for _, item := range typed {
			collectSourceRefs(item, refs)
		}
	case string:
		if strings.HasPrefix(typed, "node:") || validSubgraphSourceRef(typed) {
			*refs = append(*refs, typed)
		}
	}
}

func restrictEvidenceRefs(value any, allowed map[string]bool) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, child := range typed {
			if key == "evidence_refs" {
				out[key] = filterSourceRefs(child, allowed)
				continue
			}
			out[key] = restrictEvidenceRefs(child, allowed)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, child := range typed {
			out[i] = restrictEvidenceRefs(child, allowed)
		}
		return out
	default:
		return value
	}
}

func filterSourceRefs(value any, allowed map[string]bool) []any {
	refs := normalizeSourceRefList(value)
	out := make([]any, 0, len(refs))
	for _, item := range refs {
		ref := firstString(item)
		if allowed[ref] {
			out = append(out, ref)
		}
	}
	return uniqueAnyStrings(out)
}

func stringSet(values []string) map[string]bool {
	out := make(map[string]bool, len(values))
	for _, value := range values {
		out[value] = true
	}
	return out
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func uniqueSortedStrings(values []string) []string {
	out := uniqueStrings(values)
	sort.Strings(out)
	return out
}

func workflowSignalEndpointOutput(signal map[string]any, options workflowSignalOptions) map[string]any {
	out := map[string]any{
		"narrative":          signal["narrative"],
		"episode_narratives": workflowSignalEpisodeNarratives(signal, options.ShowEvidence),
		"agent_narratives":   workflowSignalAgentNarratives(signal, options.ShowEvidence),
		"error_summary":      signal["error_summary"],
	}
	if options.ShowEvidence {
		out["debug_evidence"] = options.DebugEvidence
		return out
	}
	stripped, ok := stripEvidenceRefs(out).(map[string]any)
	if !ok {
		return out
	}
	return stripped
}

func workflowSignalEpisodeNarratives(signal map[string]any, showEvidence bool) []any {
	episodes := valueOrEmptyArray(signal["episode_narratives"])
	out := make([]any, 0, len(episodes))
	for _, episode := range episodes {
		normalized := canonicalWorkflowEpisodeNarrative(episode)
		if !showEvidence {
			if stripped, ok := stripEvidenceRefs(normalized).(map[string]any); ok {
				normalized = stripped
			}
		}
		out = append(out, normalized)
	}
	return out
}

func canonicalWorkflowEpisodeNarrative(value any) map[string]any {
	episode, _ := copyMap(value).(map[string]any)
	if episode == nil {
		return map[string]any{
			"episode_id": nil,
			"story":      nil,
			"narrative":  emptyWorkflowEpisodeNarrative(nil),
		}
	}
	narrative, ok := episode["narrative"].(map[string]any)
	if ok {
		return map[string]any{
			"episode_id": episode["episode_id"],
			"story":      nullableString(firstString(episode["story"])),
			"narrative": map[string]any{
				"issues":          valueOrEmptyArray(narrative["issues"]),
				"diagnosis":       valueOrEmptyArray(narrative["diagnosis"]),
				"fixes_attempted": valueOrEmptyArray(narrative["fixes_attempted"]),
				"escalations":     valueOrEmptyArray(narrative["escalations"]),
				"validations":     valueOrEmptyArray(narrative["validations"]),
				"final_state":     nullableString(firstString(narrative["final_state"])),
				"evidence_refs":   valueOrEmptyArray(narrative["evidence_refs"]),
			},
		}
	}
	story := firstString(episode["story"], episode["narrative"])
	return map[string]any{
		"episode_id": episode["episode_id"],
		"story":      nullableString(story),
		"narrative":  emptyWorkflowEpisodeNarrative(episode["evidence_refs"]),
	}
}

func emptyWorkflowEpisodeNarrative(evidenceRefs any) map[string]any {
	return map[string]any{
		"issues":          []any{},
		"diagnosis":       []any{},
		"fixes_attempted": []any{},
		"escalations":     []any{},
		"validations":     []any{},
		"final_state":     nil,
		"evidence_refs":   valueOrEmptyArray(evidenceRefs),
	}
}

func workflowSignalAgentNarratives(signal map[string]any, showEvidence bool) []any {
	agentDetails := valueOrEmptyArray(workflowSignalFactsBook(signal)["agent_details"])
	out := make([]any, 0, len(agentDetails))
	for _, detail := range agentDetails {
		if copied, ok := copyMap(detail).(map[string]any); ok {
			if !showEvidence {
				if stripped, ok := stripEvidenceRefs(copied).(map[string]any); ok {
					copied = stripped
				}
			}
			out = append(out, copied)
			continue
		}
		if !showEvidence {
			detail = stripEvidenceRefs(detail)
		}
		out = append(out, detail)
	}
	return out
}

func workflowSignalDebugEvidence(factbook workflowFactbook, agentDebugInputs []any) map[string]any {
	agentPackets := make([]any, 0, len(agentDebugInputs))
	for _, input := range agentDebugInputs {
		if copied, ok := copyMap(input).(map[string]any); ok {
			agentPackets = append(agentPackets, copied)
		}
	}
	return map[string]any{
		"workflow_facts_book": copyMap(factbook),
		"agent_packets":       agentPackets,
	}
}

func stripEvidenceRefs(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, child := range typed {
			if key == "evidence_refs" {
				continue
			}
			out[key] = stripEvidenceRefs(child)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, child := range typed {
			out[i] = stripEvidenceRefs(child)
		}
		return out
	default:
		return value
	}
}

func workflowSignalFactsBook(signal map[string]any) map[string]any {
	factsBook, _ := copyMap(signal["facts_book"]).(map[string]any)
	if factsBook == nil {
		factsBook = map[string]any{}
	}
	return factsBook
}
