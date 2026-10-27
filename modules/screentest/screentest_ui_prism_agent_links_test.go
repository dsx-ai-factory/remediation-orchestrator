// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/agent"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func agentRunRow(t *testing.T, id int64, workflowID, runID, status string, metadata map[string]any) agent.AgentRunRow {
	t.Helper()
	row := agent.AgentRunRow{ID: id, WorkflowID: workflowID, RunID: runID, Status: status}
	if metadata != nil {
		raw, err := json.Marshal(metadata)
		if err != nil {
			t.Fatalf("marshal debug_metadata: %v", err)
		}
		row.DebugMetadata = raw
	}
	return row
}

func TestPrismFailureAgentRunLines(t *testing.T) {
	runs := []agent.AgentRunRow{
		agentRunRow(t, 11, "wf-shadow", "run-shadow", "COMPLETED", map[string]any{"failure_id": 7, "mode": "shadow"}),
		agentRunRow(t, 12, "wf-prod", "run-prod", "TIMED_OUT", map[string]any{"failure_id": 7, "mode": "production"}),
		agentRunRow(t, 13, "wf-untagged", "run-untagged", "COMPLETED", nil),
	}

	lines, err := prismFailureAgentRunLines(runs)
	if err != nil {
		t.Fatalf("prismFailureAgentRunLines() error: %v", err)
	}
	if len(lines) != 1 {
		t.Fatalf("got %d lines, want 1 (production only): %+v", len(lines), lines)
	}
	want := prismAgentRunLine{
		WorkflowID: "wf-prod",
		Status:     "TIMED_OUT",
		Href:       "/system/agents/wf-prod?run_id=run-prod",
	}
	if lines[0] != want {
		t.Errorf("lines[0] = %+v, want %+v", lines[0], want)
	}
}

func TestPrismDeliberationAgentRunLines(t *testing.T) {
	// Recommendation runs write no mode key, so the deliberation filter must
	// keep untagged rows and only drop explicit shadow rows.
	runs := []agent.AgentRunRow{
		agentRunRow(t, 21, "wf-old", "run-old", "COMPLETED", map[string]any{"summary_id": 9}),
		agentRunRow(t, 22, "wf-shadow", "run-shadow", "COMPLETED", map[string]any{"summary_id": 9, "mode": "shadow"}),
		agentRunRow(t, 23, "wf-new", "run-new", "RUNNING", nil),
	}

	lines, err := prismDeliberationAgentRunLines(runs)
	if err != nil {
		t.Fatalf("prismDeliberationAgentRunLines() error: %v", err)
	}
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2 (shadow dropped, untagged kept): %+v", len(lines), lines)
	}
	// Store order (oldest first) must be preserved.
	if want := "wf-old"; lines[0].WorkflowID != want {
		t.Errorf("lines[0].WorkflowID = %q, want %q", lines[0].WorkflowID, want)
	}
	if want := "RUNNING"; lines[1].Status != want {
		t.Errorf("lines[1].Status = %q, want %q", lines[1].Status, want)
	}
	if want := "/system/agents/wf-old?run_id=run-old"; lines[0].Href != want {
		t.Errorf("lines[0].Href = %q, want %q", lines[0].Href, want)
	}
}

func TestPrismAgentRunStatusTone(t *testing.T) {
	cases := map[string]string{
		"COMPLETED":  "accent",
		"RUNNING":    "warning",
		"TIMED_OUT":  "danger",
		"FAILED":     "danger",
		"TERMINATED": "danger",
		"CANCELLED":  "danger",
		"CANCELED":   "danger",
	}
	for status, want := range cases {
		if got := (prismAgentRunLine{Status: status}).StatusTone(); got != want {
			t.Errorf("StatusTone(%s) = %q, want %q", status, got, want)
		}
	}
}

func TestPrismAgentRunLinesRejectMalformedMetadata(t *testing.T) {
	// Non-object debug_metadata must error, not silently pass either filter.
	runs := []agent.AgentRunRow{
		agentRunRow(t, 41, "wf-bad", "run-bad", "COMPLETED", nil),
	}
	runs[0].DebugMetadata = json.RawMessage(`"scalar, not an object"`)

	if _, err := prismFailureAgentRunLines(runs); err == nil {
		t.Error("prismFailureAgentRunLines() = nil error, want one for non-object debug_metadata")
	}
	if _, err := prismDeliberationAgentRunLines(runs); err == nil {
		t.Error("prismDeliberationAgentRunLines() = nil error, want one for non-object debug_metadata")
	}
}

func TestPrismAgentRunLinesEscapeHref(t *testing.T) {
	runs := []agent.AgentRunRow{
		agentRunRow(t, 31, "wf/one two", "run&id", "COMPLETED", map[string]any{"mode": "production"}),
	}

	lines, err := prismFailureAgentRunLines(runs)
	if err != nil {
		t.Fatalf("prismFailureAgentRunLines() error: %v", err)
	}
	if len(lines) != 1 {
		t.Fatalf("got %d lines, want 1", len(lines))
	}
	if want := "/system/agents/wf%2Fone%20two?run_id=run%26id"; lines[0].Href != want {
		t.Errorf("Href = %q, want %q", lines[0].Href, want)
	}
}

// seedAgentRun inserts a minimal agent_runs row tagged with the given
// debug_metadata, offset from a fixed base time so ordering is deterministic.
func seedAgentRun(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, workflowID, runID, status string, startOffset time.Duration, metadata map[string]any) {
	t.Helper()
	raw, err := json.Marshal(metadata)
	if err != nil {
		t.Fatalf("marshal debug_metadata: %v", err)
	}
	base := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO agent_runs (tenant_uuid, workflow_id, run_id, initial_prompt, debug_metadata, status, started_at, indexed_by_version)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'prompt', @debug_metadata, @status, @started_at, 1)`,
		pgx.NamedArgs{
			"tenant_uuid":    tenantUUID,
			"workflow_id":    workflowID,
			"run_id":         runID,
			"debug_metadata": raw,
			"status":         status,
			"started_at":     base.Add(startOffset),
		}); err != nil {
		t.Fatalf("seed agent run %q: %v", workflowID, err)
	}
}

// Matches the retired "agent run {row id}" format; the digit keeps the rail's
// "no agent run was dispatched" note from tripping it.
var runIDPattern = regexp.MustCompile(`agent run \d`)

func TestHandlePrismRunDetailAgentRunLinks(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	m, tenantUUID := newPrismRunsModuleOn(t, pool, true)

	summaryID := seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
		workflowID: "wf-agent-links", childRunID: "child-agent-links",
		hostnames: []string{"host-a"}, testType: results.TestTypeSNST,
		totalTests: 3, failedTest: 3,
		status: runAnalysisStatusCompleted, recommendation: RunRecommendationRetest,
		summaryText: "agent-classified failures, retest",
		classificationStates: []string{
			results.ClassificationStateAgentClassified,
			results.ClassificationStateAgentClassified,
			results.ClassificationStateRegexMatched,
		},
	})

	var failureIDs []int64
	rows, err := pool.Query(t.Context(), `
		SELECT f.id FROM screentest_test_failures f
		JOIN screentest_run_results r ON r.id = f.result_id
		WHERE r.summary_id = $1 ORDER BY f.id`, summaryID)
	if err != nil {
		t.Fatalf("look up seeded failures: %v", err)
	}
	if failureIDs, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil {
		t.Fatalf("collect failure ids: %v", err)
	}
	if len(failureIDs) != 3 {
		t.Fatalf("got %d seeded failures, want 3", len(failureIDs))
	}

	// First agent-path failure: two production runs plus a hidden shadow run.
	// Second: nothing indexed. The regex failure gets no lookup at all.
	seedAgentRun(t, pool, tenantUUID, "wf-classify-prod", "run-classify-prod", "TIMED_OUT", 0,
		map[string]any{"failure_id": failureIDs[0], "mode": "production"})
	seedAgentRun(t, pool, tenantUUID, "wf-classify-retry", "run-classify-retry", "COMPLETED", 30*time.Second,
		map[string]any{"failure_id": failureIDs[0], "mode": "production"})
	seedAgentRun(t, pool, tenantUUID, "wf-classify-shadow", "run-classify-shadow", "COMPLETED", time.Minute,
		map[string]any{"failure_id": failureIDs[0], "mode": "shadow"})

	// Deliberation: two untagged-mode runs (oldest first) plus a shadow row.
	seedAgentRun(t, pool, tenantUUID, "wf-delib-old", "run-delib-old", "COMPLETED", 2*time.Minute,
		map[string]any{"summary_id": summaryID})
	seedAgentRun(t, pool, tenantUUID, "wf-delib-new", "run-delib-new", "RUNNING", 3*time.Minute,
		map[string]any{"summary_id": summaryID})
	seedAgentRun(t, pool, tenantUUID, "wf-delib-shadow", "run-delib-shadow", "COMPLETED", 4*time.Minute,
		map[string]any{"summary_id": summaryID, "mode": "shadow"})

	// Another tenant's runs collide on both indexed keys and must never render.
	otherTenant := uuid.New()
	seedAgentRun(t, pool, otherTenant, "wf-classify-other-tenant", "run-classify-other", "COMPLETED", 5*time.Minute,
		map[string]any{"failure_id": failureIDs[0], "mode": "production"})
	seedAgentRun(t, pool, otherTenant, "wf-delib-other-tenant", "run-delib-other", "COMPLETED", 6*time.Minute,
		map[string]any{"summary_id": summaryID})

	render := func(t *testing.T) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/screen-test/prism-runs/%d", summaryID), nil)
		req = req.WithContext(ctxForTenant(t, tenantUUID))
		req.SetPathValue("summaryID", fmt.Sprint(summaryID))
		rec := httptest.NewRecorder()
		m.handlePrismRunDetail(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		return rec.Body.String()
	}

	t.Run("failure card links every production run in the body", func(t *testing.T) {
		body := render(t)
		for _, want := range []string{
			`value="wf-classify-prod"`,
			`value="wf-classify-retry"`,
			"status TIMED_OUT",
			"status COMPLETED",
			"agent workflow id",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("body missing %q", want)
			}
		}
		if strings.Contains(body, "wf-classify-shadow") {
			t.Error("shadow classification run leaked into the page")
		}
		// Every run row links from the expanded body; headers carry no link.
		for _, want := range []string{
			"/system/agents/wf-classify-prod?run_id=run-classify-prod",
			"/system/agents/wf-classify-retry?run_id=run-classify-retry",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("body missing run link %q", want)
			}
		}
		// One link per surviving run and nothing else.
		if got := strings.Count(body, "open in /system/agents"); got != 4 {
			t.Errorf("rendered %d /system/agents links, want 4 (2 card runs + 2 deliberation runs)", got)
		}
		// The numeric run row ID renders nowhere.
		if runIDPattern.MatchString(body) {
			t.Error("numeric agent run ID rendered; want workflow ID only")
		}
	})

	t.Run("agent-path card without an indexed run falls back", func(t *testing.T) {
		body := render(t)
		if got := strings.Count(body, prismCardNoRunFallback); got != 1 {
			t.Errorf("fallback rendered %d times, want 1 (only the runless agent-path card)", got)
		}
	})

	t.Run("deliberation lists runs oldest first without shadow rows", func(t *testing.T) {
		body := render(t)
		oldIdx := strings.Index(body, "/system/agents/wf-delib-old?run_id=run-delib-old")
		newIdx := strings.Index(body, "/system/agents/wf-delib-new?run_id=run-delib-new")
		if oldIdx == -1 || newIdx == -1 {
			t.Fatalf("deliberation run links missing (old=%d new=%d)", oldIdx, newIdx)
		}
		if oldIdx > newIdx {
			t.Error("deliberation runs rendered newest first, want oldest first")
		}
		// The verbatim status renders as a badge in the accordion header.
		if !strings.Contains(body, ">RUNNING</nve-badge") {
			t.Error("body missing the RUNNING status badge on the deliberation run")
		}
		if strings.Contains(body, "wf-delib-shadow") {
			t.Error("shadow deliberation run leaked into the page")
		}
	})

	t.Run("another tenant's colliding runs never render", func(t *testing.T) {
		body := render(t)
		for _, leaked := range []string{"wf-classify-other-tenant", "wf-delib-other-tenant"} {
			if strings.Contains(body, leaked) {
				t.Errorf("cross-tenant run %s leaked into the page", leaked)
			}
		}
	})
}
