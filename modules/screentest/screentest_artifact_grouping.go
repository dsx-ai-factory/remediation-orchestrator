// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"fmt"
	"log/slog"
	"sort"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
)

// ArtifactGroup is a collapsible bucket of artifacts in the report. One
// group per owning test result row (linked via ScreentestRunArtifact.ResultID),
// plus an optional run-level bucket for artifacts that aren't linked to any
// test (ResultID == nil).
type ArtifactGroup struct {
	ResultID             int64                            // owning result row id; 0 for the run-level bucket
	Label                string                           // test name, or "Run-level" for unlinked artifacts
	Status               string                           // result status (PASSED/FAILED/SKIPPED); empty for run-level
	BadgeStatus          string                           // NV Elements badge status value for Status; empty when no badge
	Artifacts            []*results.ScreentestRunArtifact // downloadable artifacts
	UnavailableArtifacts []*results.ScreentestRunArtifact // artifacts that cannot be downloaded
	TotalCount           int                              // len(Artifacts) + len(UnavailableArtifacts)
}

// artifactIsDownloadable reports whether an artifact can be downloaded. This
// is the single extensibility point for downloadability — callers should use
// this rather than inspecting Location directly so future conditions (e.g.
// expired TTL, storage backend unavailable) can be added in one place.
func artifactIsDownloadable(a *results.ScreentestRunArtifact) bool {
	return hasS3Location(a.Location)
}

// runLevelLabel is the synthetic label for artifacts with ResultID == nil
// (run-scoped, not owned by any specific test result).
const runLevelLabel = "Run-level"

// groupArtifacts buckets a flat list of run artifacts into display groups
// keyed by ScreentestRunArtifact.ResultID. Artifacts with a non-nil ResultID
// are grouped under their owning test result (one group per result row, so
// retries of the same test produce separate groups). Artifacts with a nil
// ResultID land in a single "Run-level" bucket.
//
// resultsByID supplies the test name and status for each ResultID; the caller
// is expected to build it from the same summary's results. A ResultID with no
// entry in the map indicates an internal-consistency bug (FK invariants
// should prevent it) — the group still renders with a synthetic label and
// a warning is logged via ctx so the discrepancy is observable.
func groupArtifacts(ctx context.Context, arts []*results.ScreentestRunArtifact, resultsByID map[int64]*results.ScreentestRunResult) []ArtifactGroup {
	if len(arts) == 0 {
		return nil
	}

	testGroups := map[int64]*ArtifactGroup{}
	var runLevel *ArtifactGroup

	for _, a := range arts {
		if a.ResultID == nil {
			if runLevel == nil {
				runLevel = &ArtifactGroup{Label: runLevelLabel}
			}
			appendArtifact(runLevel, a)
			continue
		}
		rid := *a.ResultID
		g, exists := testGroups[rid]
		if !exists {
			label, status := labelForResult(ctx, rid, a, resultsByID)
			g = &ArtifactGroup{
				ResultID:    rid,
				Label:       label,
				Status:      status,
				BadgeStatus: badgeStatusFor(status),
			}
			testGroups[rid] = g
		}
		appendArtifact(g, a)
	}

	return assembleGroups(testGroups, runLevel)
}

// labelForResult returns the display label and status for a result row.
// If the result isn't in resultsByID it logs a warning (FK invariants make
// this an internal-consistency bug) and returns a synthetic label so the
// group still renders rather than silently dropping the artifact.
func labelForResult(ctx context.Context, rid int64, a *results.ScreentestRunArtifact, resultsByID map[int64]*results.ScreentestRunResult) (label, status string) {
	if r, ok := resultsByID[rid]; ok {
		return r.TestName, r.Status
	}
	slog.WarnContext(ctx, "screentest artifact links to result row not present in summary",
		"artifact_id", a.ArtifactID, "result_id", rid, "summary_id", a.SummaryID)
	return fmt.Sprintf("result-%d", rid), ""
}

// badgeStatusFor maps a screentest result status to the NV Elements badge
// status value used in the report template. ERRORED maps to "failed" since
// it's a hard failure mode from the user's perspective. Unknown statuses
// (or empty) return "" so the template suppresses the badge entirely
// instead of silently rendering a misleading "muted" chip.
func badgeStatusFor(status string) string {
	switch status {
	case results.StatusPassed:
		return "finished"
	case results.StatusFailed, results.StatusErrored:
		return "failed"
	case results.StatusSkipped, results.StatusCancelled:
		return "muted"
	default:
		return ""
	}
}

// assembleGroups finalizes the per-result groups (sorted by label, then by
// ResultID so retries render in a stable order) and appends the run-level
// bucket last so it always renders at the bottom of the accordion.
func assembleGroups(testGroups map[int64]*ArtifactGroup, runLevel *ArtifactGroup) []ArtifactGroup {
	groups := make([]ArtifactGroup, 0, len(testGroups)+1)
	for _, g := range testGroups {
		finalizeGroup(g)
		groups = append(groups, *g)
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].Label != groups[j].Label {
			return groups[i].Label < groups[j].Label
		}
		return groups[i].ResultID < groups[j].ResultID
	})
	if runLevel != nil {
		finalizeGroup(runLevel)
		groups = append(groups, *runLevel)
	}
	return groups
}

// appendArtifact routes an artifact into the downloadable or unavailable slice.
func appendArtifact(g *ArtifactGroup, a *results.ScreentestRunArtifact) {
	if artifactIsDownloadable(a) {
		g.Artifacts = append(g.Artifacts, a)
	} else {
		g.UnavailableArtifacts = append(g.UnavailableArtifacts, a)
	}
}

// finalizeGroup sorts both artifact slices and sets TotalCount.
func finalizeGroup(g *ArtifactGroup) {
	sortByName(g.Artifacts)
	sortByName(g.UnavailableArtifacts)
	g.TotalCount = len(g.Artifacts) + len(g.UnavailableArtifacts)
}

func sortByName(arts []*results.ScreentestRunArtifact) {
	sort.SliceStable(arts, func(i, j int) bool { return arts[i].Name < arts[j].Name })
}
