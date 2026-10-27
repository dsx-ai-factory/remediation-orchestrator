// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"reflect"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
)

func mkArtifact(name, location, typ string, resultID *int64) *results.ScreentestRunArtifact {
	return &results.ScreentestRunArtifact{
		ParsedArtifact: parser.ParsedArtifact{
			Name:     name,
			Location: location,
			Type:     typ,
		},
		ResultID: resultID,
	}
}

func mkResult(id int64, testName, status string) *results.ScreentestRunResult {
	return &results.ScreentestRunResult{
		ID: id,
		ParsedTest: parser.ParsedTest{
			TestName: testName,
			Status:   status,
		},
	}
}

func ptrInt64(v int64) *int64 { return &v }

func TestGroupArtifacts(t *testing.T) {
	ctx := context.Background()

	t.Run("groups by ResultID with label and status from result", func(t *testing.T) {
		arts := []*results.ScreentestRunArtifact{
			mkArtifact("a.log", "s3://bucket/a.log", "", ptrInt64(1)),
			mkArtifact("b.log", "s3://bucket/b.log", "", ptrInt64(1)),
		}
		resultsByID := map[int64]*results.ScreentestRunResult{
			1: mkResult(1, "Foo", "PASSED"),
		}
		got := groupArtifacts(ctx, arts, resultsByID)
		if len(got) != 1 {
			t.Fatalf("groups = %d, want 1", len(got))
		}
		if got[0].Label != "Foo" || got[0].Status != "PASSED" || got[0].BadgeStatus != "finished" {
			t.Fatalf("group = %+v", got[0])
		}
		if got[0].ResultID != 1 {
			t.Errorf("ResultID = %d, want 1", got[0].ResultID)
		}
		if got[0].TotalCount != 2 || len(got[0].Artifacts) != 2 {
			t.Errorf("artifacts = %+v, totalCount=%d", got[0].Artifacts, got[0].TotalCount)
		}
		if got[0].Artifacts[0].Name != "a.log" || got[0].Artifacts[1].Name != "b.log" {
			t.Errorf("artifacts not sorted by name: %+v", got[0].Artifacts)
		}
	})

	t.Run("non-downloadable artifacts go into UnavailableArtifacts with TotalCount as sum", func(t *testing.T) {
		arts := []*results.ScreentestRunArtifact{
			mkArtifact("good.log", "s3://bucket/good.log", "", ptrInt64(1)),
			mkArtifact("bad.log", "/local/bad.log", "", ptrInt64(1)),
			mkArtifact("also-bad.log", "/local/also-bad.log", "", ptrInt64(1)),
		}
		resultsByID := map[int64]*results.ScreentestRunResult{
			1: mkResult(1, "Foo", "PASSED"),
		}
		got := groupArtifacts(ctx, arts, resultsByID)
		if len(got) != 1 {
			t.Fatalf("groups = %d, want 1", len(got))
		}
		g := got[0]
		if g.TotalCount != 3 {
			t.Errorf("TotalCount = %d, want 3", g.TotalCount)
		}
		if len(g.Artifacts) != 1 || g.Artifacts[0].Name != "good.log" {
			t.Errorf("Artifacts = %+v, want [good.log]", g.Artifacts)
		}
		if len(g.UnavailableArtifacts) != 2 {
			t.Fatalf("UnavailableArtifacts len = %d, want 2", len(g.UnavailableArtifacts))
		}
		if g.UnavailableArtifacts[0].Name != "also-bad.log" || g.UnavailableArtifacts[1].Name != "bad.log" {
			t.Errorf("UnavailableArtifacts not sorted by name: %+v", g.UnavailableArtifacts)
		}
	})

	t.Run("separate groups per ResultID for test retries sort by ResultID", func(t *testing.T) {
		// Same test name, two distinct result rows (retry) -> two groups,
		// ordered by ResultID so the rendering is stable.
		arts := []*results.ScreentestRunArtifact{
			mkArtifact("pass.log", "s3://bucket/pass.log", "", ptrInt64(2)),
			mkArtifact("fail.log", "s3://bucket/fail.log", "", ptrInt64(1)),
		}
		resultsByID := map[int64]*results.ScreentestRunResult{
			1: mkResult(1, "Foo", "FAILED"),
			2: mkResult(2, "Foo", "PASSED"),
		}
		got := groupArtifacts(ctx, arts, resultsByID)
		if len(got) != 2 {
			t.Fatalf("groups = %d, want 2 (one per result row)", len(got))
		}
		if got[0].ResultID != 1 || got[0].Status != "FAILED" {
			t.Errorf("first group = %+v, want ResultID=1 FAILED", got[0])
		}
		if got[1].ResultID != 2 || got[1].Status != "PASSED" {
			t.Errorf("second group = %+v, want ResultID=2 PASSED", got[1])
		}
	})

	t.Run("artifacts with nil ResultID go in Run-level bucket sorted last", func(t *testing.T) {
		arts := []*results.ScreentestRunArtifact{
			mkArtifact("runlevel.log", "s3://bucket/runlevel.log", "", nil),
			mkArtifact("test.log", "s3://bucket/test.log", "", ptrInt64(1)),
		}
		resultsByID := map[int64]*results.ScreentestRunResult{
			1: mkResult(1, "Foo", "PASSED"),
		}
		got := groupArtifacts(ctx, arts, resultsByID)
		if len(got) != 2 {
			t.Fatalf("groups = %d, want 2", len(got))
		}
		if got[0].Label != "Foo" {
			t.Errorf("first group = %+v, want Foo", got[0])
		}
		if got[1].Label != runLevelLabel || got[1].Status != "" || got[1].BadgeStatus != "" {
			t.Errorf("second group = %+v, want Run-level with empty status/badge", got[1])
		}
	})

	t.Run("test groups sort by label", func(t *testing.T) {
		arts := []*results.ScreentestRunArtifact{
			mkArtifact("c.log", "s3://bucket/c.log", "", ptrInt64(1)),
			mkArtifact("a.log", "s3://bucket/a.log", "", ptrInt64(2)),
			mkArtifact("b.log", "s3://bucket/b.log", "", ptrInt64(3)),
		}
		resultsByID := map[int64]*results.ScreentestRunResult{
			1: mkResult(1, "Charlie", "PASSED"),
			2: mkResult(2, "Alpha", "PASSED"),
			3: mkResult(3, "Bravo", "PASSED"),
		}
		got := groupArtifacts(ctx, arts, resultsByID)
		gotLabels := []string{got[0].Label, got[1].Label, got[2].Label}
		wantLabels := []string{"Alpha", "Bravo", "Charlie"}
		if !reflect.DeepEqual(gotLabels, wantLabels) {
			t.Errorf("labels = %v, want %v", gotLabels, wantLabels)
		}
	})

	t.Run("ResultID with no matching result falls back to synthetic label", func(t *testing.T) {
		// Logged warning is best-effort; this test only asserts the
		// rendering doesn't drop the artifact and uses a synthetic label.
		arts := []*results.ScreentestRunArtifact{
			mkArtifact("orphan.log", "s3://bucket/orphan.log", "", ptrInt64(999)),
		}
		got := groupArtifacts(ctx, arts, map[int64]*results.ScreentestRunResult{})
		if len(got) != 1 {
			t.Fatalf("groups = %d, want 1", len(got))
		}
		if got[0].Label != "result-999" || got[0].Status != "" || got[0].BadgeStatus != "" {
			t.Errorf("group = %+v, want synthetic label and no badge", got[0])
		}
	})

	t.Run("deterministic ordering", func(t *testing.T) {
		arts := []*results.ScreentestRunArtifact{
			mkArtifact("c", "s3://bucket/c", "", ptrInt64(1)),
			mkArtifact("a", "s3://bucket/a", "", ptrInt64(1)),
			mkArtifact("b", "s3://bucket/b", "", ptrInt64(1)),
		}
		resultsByID := map[int64]*results.ScreentestRunResult{
			1: mkResult(1, "Foo", "PASSED"),
		}
		got1 := groupArtifacts(ctx, arts, resultsByID)
		got2 := groupArtifacts(ctx, arts, resultsByID)
		if !reflect.DeepEqual(got1, got2) {
			t.Fatalf("non-deterministic output:\nfirst:  %+v\nsecond: %+v", got1, got2)
		}
	})

	t.Run("run-level bucket splits downloadable and unavailable artifacts", func(t *testing.T) {
		arts := []*results.ScreentestRunArtifact{
			mkArtifact("good.log", "s3://bucket/good.log", "", nil),
			mkArtifact("pending.log", "/tmp/pending.log", "", nil),
		}
		got := groupArtifacts(ctx, arts, map[int64]*results.ScreentestRunResult{})
		if len(got) != 1 {
			t.Fatalf("groups = %d, want 1", len(got))
		}
		g := got[0]
		if g.Label != runLevelLabel {
			t.Errorf("Label = %q, want %q", g.Label, runLevelLabel)
		}
		if g.TotalCount != 2 {
			t.Errorf("TotalCount = %d, want 2", g.TotalCount)
		}
		if len(g.Artifacts) != 1 || g.Artifacts[0].Name != "good.log" {
			t.Errorf("Artifacts = %+v, want [good.log]", g.Artifacts)
		}
		if len(g.UnavailableArtifacts) != 1 || g.UnavailableArtifacts[0].Name != "pending.log" {
			t.Errorf("UnavailableArtifacts = %+v, want [pending.log]", g.UnavailableArtifacts)
		}
	})

	t.Run("empty input returns nil", func(t *testing.T) {
		if got := groupArtifacts(ctx, nil, nil); got != nil {
			t.Errorf("got = %+v, want nil", got)
		}
	})
}

func TestBadgeStatusFor(t *testing.T) {
	cases := []struct {
		status string
		want   string
	}{
		{results.StatusPassed, "finished"},
		{results.StatusFailed, "failed"},
		{results.StatusErrored, "failed"},
		{results.StatusSkipped, "muted"},
		{results.StatusCancelled, "muted"},
		{results.StatusUnknown, ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := badgeStatusFor(tc.status); got != tc.want {
			t.Errorf("badgeStatusFor(%q) = %q, want %q", tc.status, got, tc.want)
		}
	}
}
