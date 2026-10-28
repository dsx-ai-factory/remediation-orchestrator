// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v3

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	schemav3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

// recordArtifacts maps the record-level artifact list. Results cite these by
// ID, so each artifact is described once. A repeated ID keeps its first entry, as in
// v2, because the store has no unique constraint to absorb the duplicate.
func recordArtifacts(a []schemav3.Artifact) []*parser.ParsedArtifact {
	if len(a) == 0 {
		return nil
	}
	out := make([]*parser.ParsedArtifact, 0, len(a))
	seen := make(map[string]bool, len(a))
	for _, art := range a {
		if seen[art.ArtifactID] {
			continue
		}
		seen[art.ArtifactID] = true
		out = append(out, &parser.ParsedArtifact{
			ArtifactID: art.ArtifactID,
			Name:       art.Name,
			Location:   art.LocationURI,
			Type:       art.ArtifactType,
		})
	}
	return out
}

// resultArtifactIDs includes metric evidence citations, so an artifact cited only
// as evidence is still linked to the result that produced it.
func resultArtifactIDs(r *schemav3.Result) []string {
	var ids []string
	seen := make(map[string]bool)
	addUnique := func(list []string) {
		for _, id := range list {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	addUnique(r.ArtifactIDs)
	for _, m := range r.Metrics {
		if m.Evidence != nil {
			addUnique(m.Evidence.ArtifactIDs)
		}
	}
	return ids
}
