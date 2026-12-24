// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

func TestNodeGroupRunStatus(t *testing.T) {
	passed := HostStatusPassed
	failed := HostStatusFailed
	errored := HostStatusErrored

	tests := []struct {
		name string
		ngr  NodeGroupRun
		want string
	}{
		{
			name: "not started maps to queuing",
			ngr:  NodeGroupRun{Status: ScreenTestRunStatusNotStarted},
			want: displayStatusQueuing,
		},
		{
			name: "unknown status lowercases",
			ngr:  NodeGroupRun{Status: "SOME_FUTURE_STATUS"},
			want: "some_future_status",
		},
		{
			name: "running maps to running",
			ngr:  NodeGroupRun{Status: ScreenTestRunStatusRunning},
			want: displayStatusRunning,
		},
		{
			name: "completed with passed test_status maps to passed",
			ngr:  NodeGroupRun{Status: ScreenTestRunStatusCompleted, TestStatus: &passed},
			want: displayStatusPassed,
		},
		{
			name: "completed with failed test_status maps to failed",
			ngr:  NodeGroupRun{Status: ScreenTestRunStatusCompleted, TestStatus: &failed},
			want: displayStatusFailed,
		},
		{
			name: "completed with nil test_status maps to failed",
			ngr:  NodeGroupRun{Status: ScreenTestRunStatusCompleted, TestStatus: nil},
			want: displayStatusFailed,
		},
		{
			name: "failed maps to failed",
			ngr:  NodeGroupRun{Status: ScreenTestRunStatusFailed, TestStatus: &errored},
			want: displayStatusFailed,
		},
		{
			name: "canceled maps to canceled",
			ngr:  NodeGroupRun{Status: ScreenTestRunStatusCanceled},
			want: "canceled",
		},
		{
			name: "terminated maps to terminated",
			ngr:  NodeGroupRun{Status: ScreenTestRunStatusTerminated},
			want: "terminated",
		},
		{
			name: "timed out maps to timed_out",
			ngr:  NodeGroupRun{Status: ScreenTestRunStatusTimedOut},
			want: "timed_out",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := nodeGroupRunStatus(tt.ngr)
			if got != tt.want {
				t.Errorf("nodeGroupRunStatus()=%q, want %q", got, tt.want)
			}
		})
	}
}

func TestBuildReasonGroups(t *testing.T) {
	t.Run("empty input returns empty slice", func(t *testing.T) {
		got := buildReasonGroups(nil)
		if len(got) != 0 {
			t.Errorf("len=%d, want 0", len(got))
		}
	})

	t.Run("sort order: passed running queuing failed error-reason", func(t *testing.T) {
		groups := []phaseDetailUIGroup{
			{Status: displayStatusFailed, Error: "oom killer"},
			{Status: displayStatusQueuing},
			{Status: displayStatusPassed},
			{Status: displayStatusRunning},
			{Status: displayStatusFailed, Error: ""},
		}
		got := buildReasonGroups(groups)

		wantReasons := []string{displayStatusPassed, displayStatusRunning, displayStatusQueuing, displayStatusFailed, "oom killer"}
		if len(got) != len(wantReasons) {
			t.Fatalf("len=%d, want %d", len(got), len(wantReasons))
		}
		for i, rg := range got {
			if rg.Reason != wantReasons[i] {
				t.Errorf("[%d] Reason=%q, want %q", i, rg.Reason, wantReasons[i])
			}
		}
	})

	t.Run("failed group with empty error is keyed as 'failed'", func(t *testing.T) {
		groups := []phaseDetailUIGroup{
			{Status: displayStatusFailed, Error: ""},
		}
		got := buildReasonGroups(groups)
		if len(got) != 1 {
			t.Fatalf("len=%d, want 1", len(got))
		}
		if got[0].Reason != displayStatusFailed {
			t.Errorf("Reason=%q, want %q", got[0].Reason, displayStatusFailed)
		}
		if !got[0].IsFailure {
			t.Error("IsFailure should be true")
		}
	})

	t.Run("failed group with error string is keyed by error", func(t *testing.T) {
		groups := []phaseDetailUIGroup{
			{Status: displayStatusFailed, Error: "ECC error"},
		}
		got := buildReasonGroups(groups)
		if len(got) != 1 {
			t.Fatalf("len=%d, want 1", len(got))
		}
		if got[0].Reason != "ECC error" {
			t.Errorf("Reason=%q, want %q", got[0].Reason, "ECC error")
		}
		if !got[0].IsFailure {
			t.Error("IsFailure should be true")
		}
	})

	t.Run("non-failed groups have IsFailure false", func(t *testing.T) {
		for _, status := range []string{displayStatusPassed, displayStatusRunning, displayStatusQueuing} {
			got := buildReasonGroups([]phaseDetailUIGroup{{Status: status}})
			if got[0].IsFailure {
				t.Errorf("status=%q: IsFailure should be false", status)
			}
		}
	})

	t.Run("groups with same reason are bucketed together", func(t *testing.T) {
		groups := []phaseDetailUIGroup{
			{ID: "g1", Status: displayStatusPassed},
			{ID: "g2", Status: displayStatusPassed},
			{ID: "g3", Status: displayStatusFailed, Error: "timeout"},
			{ID: "g4", Status: displayStatusFailed, Error: "timeout"},
		}
		got := buildReasonGroups(groups)
		if len(got) != 2 {
			t.Fatalf("len=%d, want 2", len(got))
		}
		if len(got[0].Groups) != 2 {
			t.Errorf("passed bucket: len=%d, want 2", len(got[0].Groups))
		}
		if len(got[1].Groups) != 2 {
			t.Errorf("timeout bucket: len=%d, want 2", len(got[1].Groups))
		}
	})

	t.Run("multiple error reasons sorted alphabetically after failed", func(t *testing.T) {
		groups := []phaseDetailUIGroup{
			{Status: displayStatusFailed, Error: "zebra error"},
			{Status: displayStatusFailed, Error: ""},
			{Status: displayStatusFailed, Error: "alpha error"},
		}
		got := buildReasonGroups(groups)
		if len(got) != 3 {
			t.Fatalf("len=%d, want 3", len(got))
		}
		wantReasons := []string{displayStatusFailed, "alpha error", "zebra error"}
		for i, rg := range got {
			if rg.Reason != wantReasons[i] {
				t.Errorf("[%d] Reason=%q, want %q", i, rg.Reason, wantReasons[i])
			}
		}
	})
}

func TestBuildPhaseTimingFromRun(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	end := now.Add(5 * time.Minute)

	t.Run("running phase has no end time or duration", func(t *testing.T) {
		pt := buildPhaseTimingFromRun(&ScreenTestPhaseRun{
			Status:    ScreenTestRunStatusRunning,
			StartedAt: &now,
		}, 1)

		if pt.Status != "running" {
			t.Errorf("Status=%q, want %q", pt.Status, "running")
		}
		if pt.StartTime != now {
			t.Errorf("StartTime=%v, want %v", pt.StartTime, now)
		}
		if !pt.EndTime.IsZero() {
			t.Errorf("EndTime should be zero, got %v", pt.EndTime)
		}
		if pt.Duration != 0 {
			t.Errorf("Duration should be 0, got %v", pt.Duration)
		}
		if pt.PhaseNumber != 1 {
			t.Errorf("PhaseNumber=%d, want 1", pt.PhaseNumber)
		}
	})

	t.Run("completed phase computes duration", func(t *testing.T) {
		pt := buildPhaseTimingFromRun(&ScreenTestPhaseRun{
			Status:      ScreenTestRunStatusCompleted,
			StartedAt:   &now,
			CompletedAt: &end,
		}, 2)

		if pt.Status != "completed" {
			t.Errorf("Status=%q, want %q", pt.Status, "completed")
		}
		if pt.Duration != 5*time.Minute {
			t.Errorf("Duration=%v, want 5m", pt.Duration)
		}
		if pt.PhaseNumber != 2 {
			t.Errorf("PhaseNumber=%d, want 2", pt.PhaseNumber)
		}
	})

	t.Run("failed phase maps status correctly", func(t *testing.T) {
		pt := buildPhaseTimingFromRun(&ScreenTestPhaseRun{
			Status:      ScreenTestRunStatusFailed,
			StartedAt:   &now,
			CompletedAt: &end,
		}, 3)

		if pt.Status != "failed" {
			t.Errorf("Status=%q, want %q", pt.Status, "failed")
		}
	})

	t.Run("canceled phase maps status correctly", func(t *testing.T) {
		pt := buildPhaseTimingFromRun(&ScreenTestPhaseRun{
			Status:      ScreenTestRunStatusCanceled,
			StartedAt:   &now,
			CompletedAt: &end,
		}, 4)

		if pt.Status != "canceled" {
			t.Errorf("Status=%q, want %q", pt.Status, "canceled")
		}
	})

	t.Run("nil timestamps produce zero times and no duration", func(t *testing.T) {
		pt := buildPhaseTimingFromRun(&ScreenTestPhaseRun{
			Status: ScreenTestRunStatusRunning,
		}, 1)

		if !pt.StartTime.IsZero() {
			t.Errorf("StartTime should be zero, got %v", pt.StartTime)
		}
		if pt.Duration != 0 {
			t.Errorf("Duration should be 0, got %v", pt.Duration)
		}
	})
}

func TestPhaseDetailShowsValidatorReportedPassedNodes(t *testing.T) {
	const label = "Validator-Reported Passed Nodes:"
	render := func(t *testing.T, verdict *ValidatorResult) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/screen-test/run/wf/phase/1?tenant=default", nil)
		groups := []phaseDetailUIGroup{{
			ID: "group-1", Status: displayStatusFailed, Error: "validator returned a failure",
			Nodes: []string{"node-a", "node-b", "node-c"}, NodeList: "node-[a-c]", Size: 3,
			ValidatorResult: verdict,
		}}
		// The template fails to render without every key the handler sets.
		page, err := htmlutil.RenderTemplateBytesWithFuncs(req.Context(), templateFS, "templates/screen_test_phase_detail.html", htmlutil.MapPage{
			"Title":            "Screen Test Phase 1",
			"WorkflowID":       "wf-phase",
			"RunID":            "run-phase",
			"ParentWorkflowID": "wf",
			"PhaseNum":         1,
			"Groups":           buildReasonGroups(groups),
			"UnknownSummary":   PhaseUnknownSummary{},
			"PhaseTiming":      buildPhaseTimingFromRun(&ScreenTestPhaseRun{Status: ScreenTestRunStatusCompleted}, 1),
			"Links":            (&Module{}).externalLinks(),
			"PassedNodes":      "",
			"PassedNodesCount": 0,
		}, template.FuncMap{
			"formatDuration": htmlutil.FormatDuration,
			"preWrap":        htmlutil.PreWrap,
		})
		if err != nil {
			t.Fatalf("render phase detail: %v", err)
		}
		return string(page)
	}

	body := render(t, &ValidatorResult{PassedNodes: []string{"node-c", "node-a"}})
	section := strings.Index(body, label)
	if section < 0 {
		t.Fatalf("page has no %q section", label)
	}
	first := strings.Index(body[section:], "node-c")
	second := strings.Index(body[section:], "node-a")
	if first < 0 || second < 0 || first > second {
		t.Errorf("passed hosts at %d and %d after the label, want node-c before node-a", first, second)
	}

	if strings.Contains(render(t, &ValidatorResult{}), label) {
		t.Errorf("page shows %q for a verdict with no passed hosts", label)
	}
}
