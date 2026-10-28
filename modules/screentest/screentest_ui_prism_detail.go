// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// UI endpoint for the PRISM run detail page: GET /screen-test/prism-runs/{summaryID}.
package screentest

import (
	"fmt"
	"html/template"
	"net/http"
	"strconv"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

// prismBasis is the one-line explanation under the header. Quoted marks the
// agent's own prose: quotation marks assert "the agent said this", so
// machine-written text must never carry them.
type prismBasis struct {
	Label  string
	Text   string
	Muted  bool
	Quoted bool
}

func prismStatedBasis(d *PrismTraceDetail) prismBasis {
	failed := d.AnalysisStatus != nil && *d.AnalysisStatus == runAnalysisStatusFailed
	switch {
	case failed && d.StatusReason != nil && *d.StatusReason != "":
		return prismBasis{Label: "failure reason", Text: *d.StatusReason, Muted: true}
	case !failed && d.SummaryText != nil && *d.SummaryText != "":
		// Quoted prose asserts the agent reached a conclusion, so a failed
		// analysis never renders it even if a partial write left prose behind.
		return prismBasis{Label: "stated basis", Text: *d.SummaryText, Quoted: true}
	case (d.Recommendation == nil || *d.Recommendation == "") && d.StatusReason != nil && *d.StatusReason != "":
		// A completed analysis can end without a verdict (nothing to
		// analyze); the machine reason in status_reason is the only
		// explanation. When a verdict exists, the verdict note owns the
		// status_reason caveat, so rendering it here too would double it.
		return prismBasis{Label: "reason", Text: *d.StatusReason, Muted: true}
	case d.AnalysisStatus == nil && d.OverallPassed && !d.Overridden:
		return prismBasis{Label: "stated basis", Text: "— no analysis: the run passed", Muted: true}
	case d.AnalysisStatus == nil:
		return prismBasis{Label: "stated basis", Text: "— no analysis row", Muted: true}
	case d.FailedTests == 0 && d.Recommendation != nil && *d.Recommendation != "":
		return prismBasis{Label: "stated basis", Text: "— none: written by rule (no failures to analyze), not by the agent", Muted: true}
	default:
		return prismBasis{Label: "stated basis", Text: "—", Muted: true}
	}
}

// The list page shows this state as a muted dash; naming it here is deliberate.
const prismNoVerdict = "NO VERDICT"

func prismDetailPill(d *PrismTraceDetail) template.HTML {
	switch {
	case d.AnalysisStatus == nil:
		return prismChoiceCell(prismNotAnalyzed)
	case d.Recommendation == nil || *d.Recommendation == "":
		return prismChoiceCell(prismNoVerdict)
	default:
		return prismChoiceCell(*d.Recommendation)
	}
}

func prismVerdictNote(d *PrismTraceDetail) string {
	switch {
	case d.AnalysisStatus == nil && d.OverallPassed && !d.Overridden:
		return "runs that pass are not analyzed"
	case d.AnalysisStatus == nil:
		return "no verdict recorded"
	case *d.AnalysisStatus == runAnalysisStatusFailed:
		return "no verdict recorded — analysis failed"
	case *d.AnalysisStatus == runAnalysisStatusPending || *d.AnalysisStatus == runAnalysisStatusRunning:
		return "no verdict yet — the analysis is still running"
	case d.Recommendation == nil || *d.Recommendation == "":
		return "no verdict recorded"
	case d.StatusReason != nil && *d.StatusReason != "":
		// A status_reason next to a verdict qualifies it (e.g. the agent hit
		// its iteration cap and a fallback decided).
		return *d.StatusReason
	case (d.SummaryText == nil || *d.SummaryText == "") && d.FailedTests == 0:
		return "written by rule, no agent"
	default:
		return ""
	}
}

var prismTestTypeLabels = map[string]string{
	results.TestTypeSNST:    "SNST (single-node)",
	results.TestTypeMNST:    "MNST (multi-node)",
	results.TestTypeMRST:    "MRST (multi-rack)",
	results.TestTypeWLST:    "WLST (workload)",
	results.TestTypeUnknown: "UNKNOWN",
}

func prismTestTypeLabel(testType string) string {
	if label, ok := prismTestTypeLabels[testType]; ok {
		return label
	}
	return testType
}

const prismDetailTemplatePath = "templates/screen_test_prism_detail.html"

func (m *Module) handlePrismRunDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	summaryID, err := strconv.ParseInt(r.PathValue("summaryID"), 10, 64)
	if err != nil || summaryID <= 0 {
		http.NotFound(w, r)
		return
	}

	detail, err := m.runAnalysisStore.GetPrismTraceDetail(ctx, summaryID)
	if err != nil {
		m.logger.ErrorContext(ctx, "PRISM detail: failed to load the summary", "summary_id", summaryID, "error", err)
		http.Error(w, "Failed to load PRISM run detail", http.StatusInternalServerError)
		return
	}
	if detail == nil {
		http.NotFound(w, r)
		return
	}

	failures, err := m.classificationStore.GetFailuresWithClassificationsForSummary(ctx, summaryID)
	if err != nil {
		m.logger.ErrorContext(ctx, "PRISM detail: failed to load the failures", "summary_id", summaryID, "error", err)
		http.Error(w, "Failed to load PRISM run detail", http.StatusInternalServerError)
		return
	}

	var cardsByStage [3][]prismFailureCardVM
	for _, card := range prismGroupedFailureCards(failures) {
		// Only agent fan-out cards were classified by an agent run. A
		// grouped card's runs live on its sub-cards — each row had its own.
		if card.Stage == prismStageAgentFanOut {
			leaves := []*prismFailureCardVM{&card}
			if len(card.SubCards) > 0 {
				leaves = leaves[:0]
				for i := range card.SubCards {
					leaves = append(leaves, &card.SubCards[i])
				}
			}
			for _, leaf := range leaves {
				runs, runsErr := m.agentIndexStore.GetRunsByFailureID(ctx, leaf.FailureID)
				if runsErr == nil {
					leaf.AgentRuns, runsErr = prismFailureAgentRunLines(runs)
				}
				if runsErr != nil {
					m.logger.ErrorContext(ctx, "PRISM detail: failed to load the failure agent runs", "summary_id", summaryID, "failure_id", leaf.FailureID, "error", runsErr)
					http.Error(w, "Failed to load PRISM run detail", http.StatusInternalServerError)
					return
				}
			}
		}
		cardsByStage[card.Stage] = append(cardsByStage[card.Stage], card)
	}
	parseFailedTests, parseAffects, parseAffectsMuted := prismParseFacts(detail, failures)

	// Analyses without failure rows dispatch no agent, and the stage meta
	// (keyed on the same failure-row count) already says "skipped" — a
	// fallback line there would contradict it.
	var deliberationRuns []prismAgentRunLine
	deliberationHasAnalysis := detail.AnalysisStatus != nil && detail.FailureCount > 0
	if deliberationHasAnalysis {
		runs, runsErr := m.agentIndexStore.GetRunsBySummaryID(ctx, summaryID)
		if runsErr == nil {
			deliberationRuns, runsErr = prismDeliberationAgentRunLines(runs)
		}
		if runsErr != nil {
			m.logger.ErrorContext(ctx, "PRISM detail: failed to load the deliberation agent runs", "summary_id", summaryID, "error", runsErr)
			http.Error(w, "Failed to load PRISM run detail", http.StatusInternalServerError)
			return
		}
	}

	analysisStatusLabel := "—"
	analysisFailed := false
	if detail.AnalysisStatus != nil {
		analysisStatusLabel = prismAnalysisStatusLabel(*detail.AnalysisStatus)
		analysisFailed = *detail.AnalysisStatus == runAnalysisStatusFailed
	}

	page, err := htmlutil.RenderTemplateBytes(ctx, templateFS, prismDetailTemplatePath, htmlutil.MapPage{
		"Title":                     fmt.Sprintf("PRISM Run Summary %d", detail.SummaryID),
		"Detail":                    detail,
		"Pill":                      prismDetailPill(detail),
		"Basis":                     prismStatedBasis(detail),
		"VerdictNote":               prismVerdictNote(detail),
		"TestTypeLabel":             prismTestTypeLabel(detail.TestType),
		"AnalysisStatusLabel":       analysisStatusLabel,
		"AnalysisFailed":            analysisFailed,
		"BasePath":                  prismRunsBasePath,
		"Rail":                      prismRailStages(detail),
		"ParseFailedTests":          parseFailedTests,
		"ParseAffects":              parseAffects,
		"ParseAffectsMuted":         parseAffectsMuted,
		"CardsByStage":              cardsByStage,
		"DeliberationRuns":          deliberationRuns,
		"DeliberationHasAnalysis":   deliberationHasAnalysis,
		"DeliberationNoRunFallback": prismDelibNoRunFallback,
		"Links":                     m.externalLinks(),
	})
	if err != nil {
		m.logger.ErrorContext(ctx, "PRISM detail: failed to render", "summary_id", summaryID, "error", err)
		http.Error(w, "Failed to render page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(page)
}
