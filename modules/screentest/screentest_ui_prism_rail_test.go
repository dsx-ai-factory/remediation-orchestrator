// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"html/template"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
)

func railCounts(f, r, a, e, b, u int32) *PrismTraceDetail {
	d := &PrismTraceDetail{}
	d.FailureCount = f
	d.RegexCount = r
	d.AgentCount = a
	d.AgentErrorCount = e
	d.BudgetExhaustedCount = b
	d.UnclassifiableCount = u
	return d
}

func railStatus(d *PrismTraceDetail, status string) *PrismTraceDetail {
	d.AnalysisStatus = &status
	return d
}

func TestPrismRailStages(t *testing.T) {
	completed := func(d *PrismTraceDetail) *PrismTraceDetail {
		return railStatus(d, runAnalysisStatusCompleted)
	}
	cases := []struct {
		name   string
		detail *PrismTraceDetail
		stage  int
		want   prismRailStage
	}{
		{
			"parse no failures", railCounts(0, 0, 0, 0, 0, 0), 0,
			prismRailStage{Name: "PARSE", Dot: "ignored", Meta: "no failures"},
		},
		{
			"parse one failure", railCounts(1, 0, 0, 0, 0, 0), 0,
			prismRailStage{Name: "PARSE", Dot: "finished", Meta: "1 failure"},
		},
		{
			"parse many failures", railCounts(3, 0, 0, 0, 0, 0), 0,
			prismRailStage{Name: "PARSE", Dot: "finished", Meta: "3 failures"},
		},

		{
			"regex nothing to match", railCounts(0, 0, 0, 0, 0, 0), 1,
			prismRailStage{Name: "REGEX", Dot: "ignored", Meta: "nothing to match"},
		},
		{
			"regex matched none", railCounts(2, 0, 0, 0, 0, 0), 1,
			prismRailStage{
				Name: "REGEX", Dot: "finished", Meta: "0 of 2 matched",
				Note: "matching nothing is an outcome, not a skip; the pre-classifier still ran",
			},
		},
		{
			"regex matched some", railCounts(3, 2, 0, 0, 0, 0), 1,
			prismRailStage{Name: "REGEX", Dot: "finished", Meta: "2 of 3 matched"},
		},

		{
			"agent errored", railCounts(3, 0, 0, 2, 0, 0), 2,
			prismRailStage{Name: "AGENT FAN-OUT", Dot: "failed", Meta: "2 errored", MetaTone: "danger"},
		},
		{
			"agent errored beside classified", railCounts(3, 0, 1, 2, 0, 0), 2,
			prismRailStage{Name: "AGENT FAN-OUT", Dot: "failed", Meta: "1 classified,\n2 errored", MetaTone: "danger"},
		},
		{
			"budget skips beside unsettled rows", func() *PrismTraceDetail {
				d := railCounts(2, 0, 0, 0, 1, 0)
				d.UnsettledCount = 1
				return d
			}(), 2,
			prismRailStage{
				Name: "AGENT FAN-OUT", Dot: "warning",
				Meta: "1 skipped on budget,\n1 without a category", MetaTone: "warning",
			},
		},
		{
			"agent classified plus unclassifiable", railCounts(3, 0, 2, 0, 0, 1), 2,
			prismRailStage{Name: "AGENT FAN-OUT", Dot: "warning", Meta: "2 classified,\n1 unclassifiable", MetaTone: "warning"},
		},
		{
			"agent unclassifiable only", railCounts(2, 0, 0, 0, 0, 2), 2,
			prismRailStage{Name: "AGENT FAN-OUT", Dot: "warning", Meta: "2 unclassifiable", MetaTone: "warning"},
		},
		{
			"agent classified plus budget skips", railCounts(4, 0, 3, 0, 1, 0), 2,
			prismRailStage{Name: "AGENT FAN-OUT", Dot: "warning", Meta: "3 classified,\n1 skipped on budget", MetaTone: "warning"},
		},
		{
			"agent classified", railCounts(4, 0, 4, 0, 0, 0), 2,
			prismRailStage{Name: "AGENT FAN-OUT", Dot: "finished", Meta: "4 classified"},
		},
		{
			"agent budget exhausted", railCounts(2, 0, 0, 0, 2, 0), 2,
			prismRailStage{Name: "AGENT FAN-OUT", Dot: "ignored", Meta: "2 skipped on budget"},
		},
		{
			"agent nothing to classify", railCounts(0, 0, 0, 0, 0, 0), 2,
			prismRailStage{Name: "AGENT FAN-OUT", Dot: "ignored", Meta: "nothing to classify"},
		},
		{
			"agent not needed", railCounts(2, 2, 0, 0, 0, 0), 2,
			prismRailStage{
				Name: "AGENT FAN-OUT", Dot: "ignored", Meta: "not needed",
				Note: "not needed — regex matched every failure",
			},
		},
		{
			"agent not classified", railCounts(2, 1, 0, 0, 0, 0), 2,
			prismRailStage{
				Name: "AGENT FAN-OUT", Dot: "ignored", Meta: "not classified",
				Note: "failures not classified — no classification row; if the classifier flags are off for this cluster, nothing further is coming",
			},
		},
		{
			"agent classified beside unsettled rows", func() *PrismTraceDetail {
				d := railCounts(3, 0, 2, 0, 0, 0)
				d.UnsettledCount = 1
				return d
			}(), 2,
			prismRailStage{
				Name: "AGENT FAN-OUT", Dot: "warning",
				Meta: "2 classified,\n1 without a category", MetaTone: "warning",
			},
		},
		{
			"agent unsettled rows", func() *PrismTraceDetail {
				d := railCounts(2, 1, 0, 0, 0, 0)
				d.UnsettledCount = 1
				return d
			}(), 2,
			prismRailStage{
				Name: "AGENT FAN-OUT", Dot: "ignored", Meta: "not classified",
				Note: "no category recorded — the classifier stopped before choosing, is disabled, or still running",
			},
		},

		{
			"deliberation no analysis", railCounts(1, 0, 0, 0, 0, 0), 3,
			prismRailStage{
				Name: "DELIBERATION", Dot: "ignored", Meta: "no analysis",
				Note: "no analysis — no row in screentest_run_analyses",
			},
		},
		{
			"deliberation failed", railStatus(railCounts(1, 0, 0, 0, 0, 0), runAnalysisStatusFailed), 3,
			prismRailStage{Name: "DELIBERATION", Dot: "failed", Meta: "analysis failed", MetaTone: "danger"},
		},
		{
			"deliberation running", railStatus(railCounts(1, 0, 0, 0, 0, 0), runAnalysisStatusRunning), 3,
			prismRailStage{Name: "DELIBERATION", Dot: "running", Meta: "in progress"},
		},
		{
			"deliberation queued", railStatus(railCounts(1, 0, 0, 0, 0, 0), runAnalysisStatusPending), 3,
			prismRailStage{Name: "DELIBERATION", Dot: "running", Meta: "queued"},
		},
		{
			"deliberation skipped no failures", completed(railCounts(0, 0, 0, 0, 0, 0)), 3,
			prismRailStage{
				Name: "DELIBERATION", Dot: "ignored", Meta: "skipped, no failures",
				Note: "skipped, no failures — no agent run was dispatched",
			},
		},
		{
			"deliberation clean", completed(railCounts(1, 1, 0, 0, 0, 0)), 3,
			prismRailStage{Name: "DELIBERATION", Dot: "finished"},
		},

		{
			"verdict none recorded", railCounts(1, 0, 0, 0, 0, 0), 4,
			prismRailStage{Name: "VERDICT", Dot: "ignored"},
		},
		{
			"verdict written", func() *PrismTraceDetail {
				d := completed(railCounts(1, 1, 0, 0, 0, 0))
				d.Recommendation = ptr(RunRecommendationRetest)
				d.AgentDecided = true
				return d
			}(), 4,
			prismRailStage{Name: "VERDICT", Dot: "finished"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := prismRailStages(tc.detail)[tc.stage]
			if got != tc.want {
				t.Errorf("prismRailStages()[%d] = %+v, want %+v", tc.stage, got, tc.want)
			}
		})
	}
}

func TestPrismParseFacts(t *testing.T) {
	failureOn := func(hostnames ...string) []*results.FailureWithClassification {
		return []*results.FailureWithClassification{{Hostnames: hostnames}}
	}
	detail := func(failed, total int32, testType string, hostnames ...string) *PrismTraceDetail {
		d := &PrismTraceDetail{}
		d.FailedTests = failed
		d.TotalTests = total
		d.TestType = testType
		d.Hostnames = hostnames
		return d
	}
	cases := []struct {
		name            string
		detail          *PrismTraceDetail
		failures        []*results.FailureWithClassification
		wantFailedTests string
		wantAffects     string
		wantMuted       bool
	}{
		{
			"no failures", detail(0, 5, "MNST", "node-01", "node-02"), nil,
			"0 of 5", "— no failures", true,
		},
		{
			"group test", detail(1, 4, "MNST", "node-01", "node-02"), failureOn("node-01", "node-02"),
			"1 of 4", "every node in the group (multi-node test)", false,
		},
		{
			"group test unmapped type", detail(1, 4, "XNST", "node-01", "node-02"), failureOn("node-01", "node-02"),
			"1 of 4", "every node in the group (XNST test)", false,
		},
		{
			// Two single-node failures on different nodes must union into the
			// group branch — the first failure's node set alone would misreport
			// this run as single-node.
			"single-node failures on different nodes", detail(2, 4, "MNST", "node-01", "node-02"),
			append(failureOn("node-01"), failureOn("node-02")...),
			"2 of 4", "every node in the group (multi-node test)", false,
		},
		{
			"single node in a wider run", detail(2, 8, "SNST", "node-01", "node-02", "node-01"), failureOn("node-01"),
			"2 of 8", "only the node that ran the test: node-01 — the verdict covers the whole run", false,
		},
		{
			"two failures on the same node", detail(2, 8, "SNST", "node-01", "node-01"),
			append(failureOn("node-01"), failureOn("node-01")...),
			"2 of 8", "only the node that ran the test: node-01", false,
		},
		{
			"single node run", detail(1, 8, "SNST", "node-01", "node-01"), failureOn("node-01"),
			"1 of 8", "only the node that ran the test: node-01", false,
		},
		{
			"no node rows single summary host", detail(1, 8, "SNST", "node-01"), nil,
			"1 of 8", "only the node that ran the test: node-01", false,
		},
		{
			"no node rows group summary", detail(1, 4, "MRST", "node-01", "node-02", "node-01"), failureOn(),
			"1 of 4", "every node in the group (multi-rack test)", false,
		},
		{
			"no node rows no summary hosts", detail(1, 4, "WLST"), nil,
			"1 of 4", "—", true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			failedTests, affects, muted := prismParseFacts(tc.detail, tc.failures)
			if failedTests != tc.wantFailedTests || affects != tc.wantAffects || muted != tc.wantMuted {
				t.Errorf("prismParseFacts() = (%q, %q, %v), want (%q, %q, %v)",
					failedTests, affects, muted, tc.wantFailedTests, tc.wantAffects, tc.wantMuted)
			}
		})
	}
}

func TestPrismCardStage(t *testing.T) {
	classified := func(state string) *results.FailureWithClassification {
		return &results.FailureWithClassification{Classification: &results.FailureClassification{State: state}}
	}
	cases := []struct {
		name string
		fc   *results.FailureWithClassification
		want int
	}{
		{"no classification row", &results.FailureWithClassification{}, 0},
		{"regex matched", classified(results.ClassificationStateRegexMatched), 1},
		{"agent classified", classified(results.ClassificationStateAgentClassified), 2},
		{"agent errored", classified(results.ClassificationStateAgentErrored), 2},
		{"agent capped", classified(results.ClassificationStateAgentCapped), 2},
		{"unclassifiable", classified(results.ClassificationStateUnclassifiable), 2},
		{"budget exhausted", classified(results.ClassificationStateBudgetExhausted), 2},
		{"regex unmatched", classified(results.ClassificationStateRegexUnmatched), 2},
		{"agent running", classified(results.ClassificationStateAgentRunning), 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := prismCardStage(tc.fc); got != tc.want {
				t.Errorf("prismCardStage() = %d, want %d", got, tc.want)
			}
		})
	}
}

// prismCardDump renders a card, or a slice of them, for a failure message.
// %+v prints Correction and each SubCard's Correction as an address, which is
// where a mismatch usually is. Every field on the card graph is exported, so
// JSON reaches all of them and follows the pointers.
func prismCardDump(t *testing.T, v any) string {
	t.Helper()
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetIndent("", "  ")
	// These fields hold HTML, and the default escaping renders every tag as
	// \u003c, which is the opposite of what this message is for.
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatalf("render the card for this failure message: %v", err)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// Spelled out rather than taken from correctionBadge: an expectation derived from
// the renderer under test compares it to itself.
const (
	badgeAgreed    = `<nve-badge status="success" size="sm" container="flat">AGREED</nve-badge>`
	badgeCorrected = `<nve-badge status="warning" size="sm" container="flat">CORRECTED</nve-badge>`
	badgeRecorded  = `<nve-badge size="sm" container="outline">RECORDED</nve-badge>`
)

// TestCorrectionBadge is the one place the badge markup is pinned. Everything
// else pins the verdict it derives from, so a card expectation says what the
// operator did rather than what it renders as.
func TestCorrectionBadge(t *testing.T) {
	cases := []struct {
		verdict correctionVerdict
		want    template.HTML
	}{
		{correctionAgreed, badgeAgreed},
		{correctionOverruled, badgeCorrected},
		// An unpaired correction claims nothing about the classifier, so it gets
		// neither tone. Asserting CORRECTED here would state a disagreement that
		// no recorded row supports.
		{correctionUnpaired, badgeRecorded},
	}
	for _, tc := range cases {
		t.Run(string(tc.verdict), func(t *testing.T) {
			if got := correctionBadge(tc.verdict); got != tc.want {
				t.Errorf("correctionBadge(%q) = %s, want %s", tc.verdict, got, tc.want)
			}
		})
	}
}

func TestPrismFailureCards(t *testing.T) {
	const (
		chipErrored       = template.HTML(`<nve-badge status="danger" size="sm" container="flat">ERRORED</nve-badge>`)
		chipNotClassified = template.HTML(`<nve-badge size="sm" container="outline" class="prism-chip-none">NOT CLASSIFIED</nve-badge>`)
		chipInfra         = template.HTML(` <nve-badge status="accent" size="sm" container="flat">INFRA</nve-badge>`)
		chipSW            = template.HTML(` <nve-badge status="accent" size="sm" container="flat">SW</nve-badge>`)
	)
	correctedAt := time.Date(2026, 8, 12, 10, 0, 0, 0, time.UTC)
	failure := func(category *string) *results.ScreentestTestFailure {
		f := &results.ScreentestTestFailure{ID: 42, ResultID: 7}
		f.TestName = "nccl_loopback"
		f.ErrorMessage = "watchdog timeout"
		f.FailureCategory = category
		return f
	}
	idFacts := []prismCardFact{
		{Label: "error_message", Value: "watchdog timeout", Mono: true, Clamp: true},
		{Label: "failure id", Value: "42", Mono: true},
		{Label: "result id", Value: "7", Mono: true},
	}
	withNode := func(facts ...prismCardFact) []prismCardFact {
		return append([]prismCardFact{{Label: "node", Value: "node-01", Mono: true}}, facts...)
	}

	cases := []struct {
		name string
		fc   *results.FailureWithClassification
		want prismFailureCardVM
	}{
		{
			"regex matched with severity and root cause",
			&results.FailureWithClassification{
				Failure: func() *results.ScreentestTestFailure {
					f := failure(ptr("INFRASTRUCTURE"))
					f.NormalizedReason = ptr("GPU fell off the bus")
					f.FailureSeverity = ptr("critical")
					f.LikelyRootCause = ptr("XID 79 on the failing GPU")
					return f
				}(),
				Classification: &results.FailureClassification{
					State:      results.ClassificationStateRegexMatched,
					Confidence: ptr(0.75),
				},
				Hostnames: []string{"node-01"},
			},
			prismFailureCardVM{
				AnchorID: "failure-42", FailureID: 42, TestName: "nccl_loopback", Chip: chipInfra,
				Evidence: "GPU fell off the bus", Stage: 1,
				Facts: withNode(append(append([]prismCardFact{}, idFacts...),
					prismCardFact{Label: "severity", Value: "critical"},
					prismCardFact{Label: "likely root cause", Value: "XID 79 on the failing GPU"},
				)...),
			},
		},
		{
			"empty category renders not classified",
			&results.FailureWithClassification{
				Failure: failure(ptr("")),
				Classification: &results.FailureClassification{
					State: results.ClassificationStateRegexMatched,
				},
				Hostnames: []string{"node-01"},
			},
			prismFailureCardVM{
				AnchorID: "failure-42", FailureID: 42, TestName: "nccl_loopback", Chip: chipNotClassified,
				Evidence: "—", Stage: 1,
				Facts: withNode(idFacts...),
			},
		},
		{
			"regex matched without extras",
			&results.FailureWithClassification{
				Failure: failure(ptr("INFRASTRUCTURE")),
				Classification: &results.FailureClassification{
					State: results.ClassificationStateRegexMatched,
				},
				Hostnames: []string{"node-01"},
			},
			prismFailureCardVM{
				AnchorID: "failure-42", FailureID: 42, TestName: "nccl_loopback", Chip: chipInfra,
				Evidence: "—", Stage: 1,
				Facts: withNode(idFacts...),
			},
		},
		{
			"agent classified group nodes",
			&results.FailureWithClassification{
				Failure: failure(ptr("SOFTWARE")),
				Classification: &results.FailureClassification{
					State:       results.ClassificationStateAgentClassified,
					Description: ptr("The driver crashed during initialization."),
				},
				Hostnames: []string{"node-01", "node-02", "node-03"},
			},
			prismFailureCardVM{
				AnchorID: "failure-42", FailureID: 42, TestName: "nccl_loopback", Chip: chipSW,
				Evidence: "The driver crashed during initialization.", EvidenceQuoted: true, Stage: 2,
				Facts: append([]prismCardFact{{Label: "nodes", Value: "group · 3 nodes", Mono: true}}, idFacts...),
			},
		},
		{
			"agent errored no nodes",
			&results.FailureWithClassification{
				Failure: failure(nil),
				Classification: &results.FailureClassification{
					State: results.ClassificationStateAgentErrored,
				},
				Hostnames: []string{},
			},
			prismFailureCardVM{
				AnchorID: "failure-42", FailureID: 42, TestName: "nccl_loopback", Chip: chipErrored,
				Evidence: "classification errored — no category written", Stage: 2,
				Facts: append(append([]prismCardFact{}, idFacts...),
					prismCardFact{Label: "state", Value: "agent_errored"}),
			},
		},
		{
			"unclassifiable",
			&results.FailureWithClassification{
				Failure: failure(nil),
				Classification: &results.FailureClassification{
					State:       results.ClassificationStateUnclassifiable,
					Description: ptr("The log ends before any test output."),
				},
				Hostnames: []string{"node-01"},
			},
			prismFailureCardVM{
				AnchorID: "failure-42", FailureID: 42, TestName: "nccl_loopback", Chip: chipNotClassified,
				Evidence: "The log ends before any test output.", EvidenceQuoted: true, Stage: 2,
				Facts: withNode(append(append([]prismCardFact{}, idFacts...),
					prismCardFact{Label: "state", Value: "unclassifiable"},
				)...),
			},
		},
		{
			"nil classification",
			&results.FailureWithClassification{
				Failure:   failure(nil),
				Hostnames: []string{"node-01"},
			},
			prismFailureCardVM{
				AnchorID: "failure-42", FailureID: 42, TestName: "nccl_loopback", Chip: chipNotClassified,
				Evidence: "no row in screentest_failure_classifications", Stage: 0,
				Facts: withNode(append(append([]prismCardFact{}, idFacts...),
					prismCardFact{Label: "state", Value: "— not classified", Muted: true},
				)...),
			},
		},
		{
			"transient agent running",
			&results.FailureWithClassification{
				Failure: failure(nil),
				Classification: &results.FailureClassification{
					State: results.ClassificationStateAgentRunning,
				},
				Hostnames: []string{"node-01"},
			},
			prismFailureCardVM{
				AnchorID: "failure-42", FailureID: 42, TestName: "nccl_loopback", Chip: chipNotClassified,
				Evidence: "classifying…", Stage: 2,
				Facts: withNode(append(append([]prismCardFact{}, idFacts...),
					prismCardFact{Label: "state", Value: "agent_running"},
				)...),
			},
		},
		{
			"corrected",
			&results.FailureWithClassification{
				Failure: failure(ptr("SOFTWARE")),
				Classification: &results.FailureClassification{
					State: results.ClassificationStateRegexMatched,
				},
				Correction: &results.ClassificationCorrection{
					OperatorCategory:           ptr("INFRASTRUCTURE"),
					OriginalCategory:           ptr("SOFTWARE"),
					MappedFromOverrideCategory: ptr("network_fabric"),
					CorrectedBy:                "op-1",
					CorrectedAt:                correctedAt,
				},
				Hostnames: []string{"node-01"},
			},
			prismFailureCardVM{
				AnchorID: "failure-42", FailureID: 42, TestName: "nccl_loopback", Chip: chipSW,
				Evidence: "—", Stage: 1,
				Facts: withNode(idFacts...),
				Correction: &prismCardCorrection{
					Verdict:  correctionOverruled,
					Movement: "now INFRASTRUCTURE — was SOFTWARE",
					By:       "op-1", CorrectedAt: correctedAt, MappedFrom: "network_fabric",
				},
			},
		},
		{
			"corrected regex card keeps its machine reason unquoted",
			&results.FailureWithClassification{
				Failure: func() *results.ScreentestTestFailure {
					f := failure(ptr("SOFTWARE"))
					f.NormalizedReason = ptr("segfault in test harness")
					return f
				}(),
				Classification: &results.FailureClassification{
					State: results.ClassificationStateRegexMatched,
				},
				Correction: &results.ClassificationCorrection{
					OperatorCategory: ptr("INFRASTRUCTURE"),
					OriginalCategory: ptr("SOFTWARE"),
					CorrectedBy:      "op-1",
					CorrectedAt:      correctedAt,
				},
				Hostnames: []string{"node-01"},
			},
			prismFailureCardVM{
				AnchorID: "failure-42", FailureID: 42, TestName: "nccl_loopback", Chip: chipSW,
				Stage: 1,
				Facts: withNode(idFacts...),
				Correction: &prismCardCorrection{
					Verdict:       correctionOverruled,
					Movement:      "now INFRASTRUCTURE — was SOFTWARE",
					Evidence:      "regex matched SOFTWARE",
					EvidenceQuote: "segfault in test harness",
					By:            "op-1", CorrectedAt: correctedAt,
				},
			},
		},
		{
			"corrected agent card moves its evidence into the fork",
			&results.FailureWithClassification{
				Failure: failure(ptr("NETWORK")),
				Classification: &results.FailureClassification{
					State:       results.ClassificationStateAgentClassified,
					Source:      ptr("agent"),
					Description: ptr("retries exhausted on collective ops"),
				},
				Correction: &results.ClassificationCorrection{
					OperatorCategory: ptr("NETWORK"),
					OriginalCategory: ptr("SOFTWARE"),
					CorrectedBy:      "op-1",
					CorrectedAt:      correctedAt,
				},
				Hostnames: []string{"node-01"},
			},
			prismFailureCardVM{
				AnchorID: "failure-42", FailureID: 42, TestName: "nccl_loopback",
				Chip:  template.HTML(` <nve-badge status="accent" size="sm" container="flat">NETWORK</nve-badge>`),
				Stage: 2,
				Facts: withNode(append([]prismCardFact{}, idFacts...)...),
				Correction: &prismCardCorrection{
					Verdict:        correctionOverruled,
					Movement:       "now NETWORK — was SOFTWARE",
					Evidence:       "agent argued SOFTWARE",
					EvidenceQuote:  "retries exhausted on collective ops",
					EvidenceQuoted: true,
					By:             "op-1", CorrectedAt: correctedAt,
				},
			},
		},
		{
			"corrected with nil original category",
			&results.FailureWithClassification{
				Failure: failure(nil),
				Correction: &results.ClassificationCorrection{
					OperatorCategory: ptr("INFRASTRUCTURE"),
					CorrectedBy:      "op-1",
					CorrectedAt:      correctedAt,
				},
				Hostnames: []string{"node-01"},
			},
			prismFailureCardVM{
				AnchorID: "failure-42", FailureID: 42, TestName: "nccl_loopback", Chip: chipNotClassified,
				Evidence: "no row in screentest_failure_classifications",
				Stage:    0,
				Facts: withNode(append(append([]prismCardFact{}, idFacts...),
					prismCardFact{Label: "state", Value: "— not classified", Muted: true},
				)...),
				Correction: &prismCardCorrection{
					Movement: "now INFRASTRUCTURE",
					By:       "op-1", CorrectedAt: correctedAt,
				},
			},
		},
		{
			"correction without operator category is not a correction",
			&results.FailureWithClassification{
				Failure: failure(ptr("INFRASTRUCTURE")),
				Classification: &results.FailureClassification{
					State: results.ClassificationStateRegexMatched,
				},
				Correction: &results.ClassificationCorrection{},
				Hostnames:  []string{"node-01"},
			},
			prismFailureCardVM{
				AnchorID: "failure-42", FailureID: 42, TestName: "nccl_loopback", Chip: chipInfra,
				Evidence: "—", Stage: 1,
				Facts: withNode(idFacts...),
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Every card carries the shared fallback copy; cases pin only
			// the varying fields.
			tc.want.NoRunFallback = prismCardNoRunFallback
			got := prismFailureCard(tc.fc)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("prismFailureCard() =\n%s\nwant\n%s", prismCardDump(t, got), prismCardDump(t, tc.want))
			}
		})
	}
}

// TestPrismCardCorrectionForkAgreement pins the three things an agreement changes
// on the fork: no "was X" restatement, the verdict the badge reads, and the
// rationale staying put. TestPrismFailureCards covers what a real correction
// renders.
func TestPrismCardCorrectionForkAgreement(t *testing.T) {
	reason := "watchdog timeout"
	cases := []struct {
		name         string
		operator     string
		original     string
		wantVerdict  correctionVerdict
		wantMovement string
		wantEvidence bool // the classifier's rationale moved into the fork
	}{
		{"an agreement names the category once", "NETWORK", "NETWORK", correctionAgreed, "now NETWORK", false},
		{"a real correction is an overrule", "NETWORK", "GPU", correctionOverruled, "now NETWORK — was GPU", true},
		// The CHECK forbids storing '', but the store's conflict target treats
		// '' as nothing recorded and so must this: an overrule here would
		// assert a disagreement against a classifier pick nobody recorded.
		{"an empty original is unpaired, neither an agreement nor an overrule", "NETWORK", "", correctionUnpaired, "now NETWORK", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &results.ScreentestTestFailure{ID: 1}
			f.NormalizedReason = &reason
			fc := &results.FailureWithClassification{
				Failure: f,
				Correction: &results.ClassificationCorrection{
					OperatorCategory: &tc.operator,
					OriginalCategory: &tc.original,
				},
			}
			fork := prismCardCorrectionFork(fc, results.ClassificationStateRegexMatched)
			if fork == nil {
				t.Fatal("prismCardCorrectionFork = nil, want a fork for a recorded correction")
			}
			if fork.Verdict != tc.wantVerdict {
				t.Errorf("Verdict = %q, want %q", fork.Verdict, tc.wantVerdict)
			}
			if fork.Movement != tc.wantMovement {
				t.Errorf("Movement = %q, want %q", fork.Movement, tc.wantMovement)
			}
			// The reason is set, so only a real movement pulls it into the fork.
			if tc.wantEvidence && fork.Evidence == "" {
				t.Error("Evidence is empty, so the rationale never moved into the fork")
			}
			if !tc.wantEvidence && fork.Evidence != "" {
				t.Errorf("Evidence = %q, want the rationale left on the title line", fork.Evidence)
			}
		})
	}
}
