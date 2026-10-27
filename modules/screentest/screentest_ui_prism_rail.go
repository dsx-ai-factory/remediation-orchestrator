// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// View-model builders for the PRISM detail page's pipeline rail.
package screentest

import (
	"fmt"
	"html/template"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
)

// prismRailStage is one stage of the detail page's pipeline rail.
type prismRailStage struct {
	Name     string // "PARSE", "REGEX", "AGENT FAN-OUT", "DELIBERATION", "VERDICT"
	Dot      string // nve-dot status: finished | warning | failed | running | ignored
	Meta     string // short caption under the stage name; "" = none
	MetaTone string // "" | "danger" | "warning" — colors the meta text
	Note     string // long muted stage-note in the body; "" = none
}

// The branch order in every stage switch below must stay in lockstep with
// prismTimelineDots: the dot colours come from there, so a reorder on either
// side pairs a dot with the wrong caption.
func prismRailStages(d *PrismTraceDetail) [5]prismRailStage {
	dots := prismTimelineDots(&d.PrismTraceRow)
	f, r := d.FailureCount, d.RegexCount
	a, e := d.AgentCount, d.AgentErrorCount
	b, u := d.BudgetExhaustedCount, d.UnclassifiableCount

	stages := [5]prismRailStage{
		{Name: "PARSE"}, {Name: "REGEX"}, {Name: "AGENT FAN-OUT"}, {Name: "DELIBERATION"}, {Name: "VERDICT"},
	}
	for i := range stages {
		stages[i].Dot = dots[i].Status
	}

	switch f {
	case 0:
		stages[0].Meta = "no failures"
	case 1:
		stages[0].Meta = "1 failure"
	default:
		stages[0].Meta = fmt.Sprintf("%d failures", f)
	}

	switch {
	case f == 0:
		stages[1].Meta = "nothing to match"
	case r == 0:
		stages[1].Meta = fmt.Sprintf("0 of %d matched", f)
		stages[1].Note = "matching nothing is an outcome, not a skip; the pre-classifier still ran"
	default:
		stages[1].Meta = fmt.Sprintf("%d of %d matched", r, f)
	}

	fanOut := prismFanOutParts(a, e, u, b, d.UnsettledCount)
	switch {
	case len(fanOut) > 1:
		stages[2].Meta = strings.Join(fanOut, ",\n")
		stages[2].MetaTone = "warning"
		if e > 0 {
			stages[2].MetaTone = "danger"
		}
	case e > 0:
		stages[2].Meta = fmt.Sprintf("%d errored", e)
		stages[2].MetaTone = "danger"
	case u > 0:
		stages[2].Meta = fmt.Sprintf("%d unclassifiable", u)
		stages[2].MetaTone = "warning"
	case a > 0:
		stages[2].Meta = fmt.Sprintf("%d classified", a)
	case b > 0:
		stages[2].Meta = fmt.Sprintf("%d skipped on budget", b)
	case f == 0:
		stages[2].Meta = "nothing to classify"
	case r == f:
		stages[2].Meta = "not needed"
		stages[2].Note = "not needed — regex matched every failure"
	case d.UnsettledCount > 0:
		stages[2].Meta = "not classified"
		stages[2].Note = "no category recorded — the classifier stopped before choosing, is disabled, or still running"
	default:
		stages[2].Meta = "not classified"
		stages[2].Note = "failures not classified — no classification row; if the classifier flags are off for this cluster, nothing further is coming"
	}

	switch {
	case d.AnalysisStatus == nil:
		stages[3].Meta = "no analysis"
		stages[3].Note = "no analysis — no row in screentest_run_analyses"
	case *d.AnalysisStatus == runAnalysisStatusFailed:
		stages[3].Meta = "analysis failed"
		stages[3].MetaTone = "danger"
	case *d.AnalysisStatus == runAnalysisStatusRunning:
		stages[3].Meta = "in progress"
	case *d.AnalysisStatus == runAnalysisStatusPending:
		stages[3].Meta = "queued"
	case f == 0:
		stages[3].Meta = "skipped, no failures"
		stages[3].Note = "skipped, no failures — no agent run was dispatched"
	}

	// VERDICT: the body renders the pill and note; no meta.
	return stages
}

// prismParseFacts builds the PARSE body facts: the failed-test tally and which
// nodes the run's failures affect.
func prismParseFacts(d *PrismTraceDetail, failures []*results.FailureWithClassification) (failedTests, affects string, affectsMuted bool) {
	failedTests = fmt.Sprintf("%d of %d", d.FailedTests, d.TotalTests)
	if d.FailedTests == 0 {
		return failedTests, "— no failures", true
	}

	// Union across failures: nothing guarantees one summary's failures
	// share a node set.
	failureNodes := prismFailureNodeUnion(failures)
	summaryNodes := prismDedupedHostnames(d.Hostnames)

	switch {
	case len(failureNodes) > 1:
		return failedTests, prismGroupAffects(d.TestType), false
	case len(failureNodes) == 1 && len(summaryNodes) > 1:
		return failedTests, fmt.Sprintf("only the node that ran the test: %s — the verdict covers the whole run", failureNodes[0]), false
	case len(failureNodes) == 1:
		return failedTests, fmt.Sprintf("only the node that ran the test: %s", failureNodes[0]), false
	}

	// No failure node rows: the summary's node set is the only scope signal left.
	switch len(summaryNodes) {
	case 0:
		return failedTests, "—", true
	case 1:
		return failedTests, fmt.Sprintf("only the node that ran the test: %s", summaryNodes[0]), false
	default:
		return failedTests, prismGroupAffects(d.TestType), false
	}
}

// prismFailureNodeUnion merges every failure's hostname set (each already
// deduped and sorted) into one sorted, deduped list.
func prismFailureNodeUnion(failures []*results.FailureWithClassification) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, fc := range failures {
		for _, h := range fc.Hostnames {
			if _, ok := seen[h]; ok {
				continue
			}
			seen[h] = struct{}{}
			out = append(out, h)
		}
	}
	sort.Strings(out)
	return out
}

func prismGroupAffects(testType string) string {
	label := testType
	if mapped, ok := prismTestTypeLabels[testType]; ok {
		if open := strings.Index(mapped, "("); open >= 0 {
			if closing := strings.Index(mapped[open:], ")"); closing > 0 {
				label = mapped[open+1 : open+closing]
			}
		}
	}
	return fmt.Sprintf("every node in the group (%s test)", label)
}

// The summary's hostname list fans out per result row, so it can repeat nodes.
func prismDedupedHostnames(hostnames []string) []string {
	seen := make(map[string]struct{}, len(hostnames))
	var out []string
	for _, h := range hostnames {
		if _, ok := seen[h]; ok {
			continue
		}
		seen[h] = struct{}{}
		out = append(out, h)
	}
	return out
}

// Rail body indexes for prismFailureCardVM.Stage.
const (
	prismStageParse       = 0
	prismStageRegex       = 1
	prismStageAgentFanOut = 2
)

// prismCardStage picks the rail body hosting the failure's card: PARSE means
// no classification row — nothing ever picked the failure up; REGEX means
// regex_matched; everything else lands on AGENT FAN-OUT.
func prismCardStage(fc *results.FailureWithClassification) int {
	switch {
	case fc.Classification == nil:
		return prismStageParse
	case fc.Classification.State == results.ClassificationStateRegexMatched:
		return prismStageRegex
	default:
		return prismStageAgentFanOut
	}
}

// prismCardFact is one dt/dd row in a failure card's fact list.
type prismCardFact struct {
	Label string
	Value string
	Mono  bool // dd renders monospace
	Muted bool // dd renders muted italic
	Clamp bool // error_message only: wrap in maestro-clamp
}

// correctionVerdict is what an operator's correction says about the classifier's
// pick. Three values rather than a bool: a correction recorded while the failure
// carried no category has nothing to agree or disagree with, and rendering that
// as an overrule asserts a disagreement no row supports.
type correctionVerdict string

const (
	// correctionUnpaired is a correction with no original_category, so what the
	// operator was shown is unknown. It is the zero value, which keeps a fork
	// built without one from claiming either of the others.
	correctionUnpaired  correctionVerdict = ""
	correctionAgreed    correctionVerdict = "agreed"
	correctionOverruled correctionVerdict = "overruled"
)

// prismCardCorrection is the fork under a corrected card's facts: the
// category movement plus the audit trail (no operator reasoning is stored).
type prismCardCorrection struct {
	// Verdict is not stored: original_category is the snapshot of what the
	// operator was shown, so agreement is definitionally operator == original.
	Verdict  correctionVerdict
	Movement string // "now NETWORK — was SOFTWARE", or just "now NETWORK" when agreed
	// The classifier's rationale argues its original pick, not the operator's, so
	// a card that overrules it moves the rationale off the title line into the
	// fork. On an agreement it argues the operator's pick too, so it stays put.
	Evidence       string // "agent argued SOFTWARE" / "regex matched SOFTWARE"
	EvidenceQuote  string // the classifier rationale; "" when only a placeholder existed
	EvidenceQuoted bool   // agent prose renders in quotes; machine text must not
	By             string
	CorrectedAt    time.Time
	MappedFrom     string // report-page override this was mapped from; "" when absent
}

// prismFailureCardVM is one failure card in a rail stage body. A non-nil
// Correction also badges the collapsed line — AGREED or CORRECTED.
type prismFailureCardVM struct {
	AnchorID       string // "failure-{failure id}"
	FailureID      int64
	TestName       string
	Chip           template.HTML
	Evidence       string
	EvidenceQuoted bool // agent prose renders in quotes; machine text must not
	Stage          int  // prismCardStage value
	Facts          []prismCardFact
	Correction     *prismCardCorrection
	AgentRuns      []prismAgentRunLine // populated on agent fan-out cards only
	NoRunFallback  string
	// SubCards makes the card render as a group wrapper. Note carries the
	// group explainer, or the sibling line on flat cards.
	SubCards []prismFailureCardVM
	GroupTag string
	Note     string
	// GroupBadge is the header's AGREED/CORRECTED badge. Corrected members still
	// group, so the header has to show the override; it is empty when the group
	// holds no correction.
	GroupBadge template.HTML
}

func prismFailureCard(fc *results.FailureWithClassification) prismFailureCardVM {
	state := ""
	if fc.Classification != nil {
		state = fc.Classification.State
	}
	vm := prismFailureCardVM{
		AnchorID:      fmt.Sprintf("failure-%d", fc.Failure.ID),
		FailureID:     fc.Failure.ID,
		TestName:      fc.Failure.TestName,
		Chip:          prismCardChip(fc, state),
		Stage:         prismCardStage(fc),
		NoRunFallback: prismCardNoRunFallback,
	}
	vm.Evidence, vm.EvidenceQuoted, _ = prismCardEvidence(fc, state)
	vm.Facts = prismCardFacts(fc, state)
	vm.Correction = prismCardCorrectionFork(fc, state)
	if vm.Correction != nil && vm.Correction.EvidenceQuote != "" {
		vm.Evidence = ""
		vm.EvidenceQuoted = false
	}
	return vm
}

func prismCardCorrectionFork(fc *results.FailureWithClassification, state string) *prismCardCorrection {
	if fc.Correction == nil || fc.Correction.OperatorCategory == nil {
		return nil
	}
	operator := *fc.Correction.OperatorCategory
	movement := "now " + operator
	// A NULL author reads as "unknown" rather than a blank span.
	by := fc.Correction.CorrectedBy
	if by == "" {
		by = "unknown"
	}
	fork := &prismCardCorrection{
		By:          by,
		CorrectedAt: fc.Correction.CorrectedAt,
	}
	// Empty reads as nothing recorded, matching the store's conflict semantics.
	if fc.Correction.OriginalCategory != nil && *fc.Correction.OriginalCategory != "" {
		original := *fc.Correction.OriginalCategory
		fork.Verdict = correctionAgreed
		if original != operator {
			fork.Verdict = correctionOverruled
			movement += " — was " + original
			// Placeholder evidence argues nothing and stays on the title line.
			switch state {
			case results.ClassificationStateAgentClassified, results.ClassificationStateUnclassifiable:
				fork.Evidence = "agent argued " + original
			case results.ClassificationStateRegexMatched:
				fork.Evidence = "regex matched " + original
			}
			if fork.Evidence != "" {
				if quote, quoted, muted := prismCardEvidence(fc, state); !muted {
					fork.EvidenceQuote = quote
					fork.EvidenceQuoted = quoted
				} else {
					fork.Evidence = ""
				}
			}
		}
	}
	fork.Movement = movement
	if fc.Correction.MappedFromOverrideCategory != nil {
		fork.MappedFrom = *fc.Correction.MappedFromOverrideCategory
	}
	return fork
}

// Badge derives from Verdict rather than sitting beside it, so the two cannot
// disagree and no construction site has to remember it. html/template resolves
// {{.Badge}} to this method.
func (c prismCardCorrection) Badge() template.HTML {
	return correctionBadge(c.Verdict)
}

// correctionBadge renders an operator's verdict. Agreement is the success case
// because the operator confirmed the classifier, and an overrule is a warning
// because the label the run acted on was wrong. An unpaired correction gets
// neither tone: it carries no claim about the classifier, and the outline
// treatment is what prismChipNotClassified already uses for "not known".
func correctionBadge(v correctionVerdict) template.HTML {
	switch v {
	case correctionAgreed:
		return `<nve-badge status="success" size="sm" container="flat">AGREED</nve-badge>`
	case correctionOverruled:
		return `<nve-badge status="warning" size="sm" container="flat">CORRECTED</nve-badge>`
	}
	return `<nve-badge size="sm" container="outline">RECORDED</nve-badge>`
}

const prismChipNotClassified = template.HTML(`<nve-badge size="sm" container="outline" class="prism-chip-none">NOT CLASSIFIED</nve-badge>`)

func prismCardChip(fc *results.FailureWithClassification, state string) template.HTML {
	switch state {
	case results.ClassificationStateAgentErrored:
		return `<nve-badge status="danger" size="sm" container="flat">ERRORED</nve-badge>`
	case "", // nil Classification
		results.ClassificationStateRegexUnmatched,
		results.ClassificationStateAgentRunning,
		results.ClassificationStateAgentCapped,
		results.ClassificationStateBudgetExhausted:
		return prismChipNotClassified
	}
	// "" is no value, matching the grouping guard.
	if fc.Failure.FailureCategory == nil || *fc.Failure.FailureCategory == "" {
		return prismChipNotClassified
	}
	return template.HTML(categoryChip(*fc.Failure.FailureCategory, ""))
}

func prismCardEvidence(fc *results.FailureWithClassification, state string) (evidence string, quoted, muted bool) {
	switch state {
	case results.ClassificationStateAgentErrored:
		return "classification errored — no category written", false, true
	case "":
		return "no row in screentest_failure_classifications", false, true
	case results.ClassificationStateRegexMatched:
		if fc.Failure.NormalizedReason == nil {
			return "—", false, true
		}
		return *fc.Failure.NormalizedReason, false, false
	case results.ClassificationStateAgentClassified, results.ClassificationStateUnclassifiable:
		if fc.Classification.Description == nil {
			return "—", false, true
		}
		return *fc.Classification.Description, true, false
	default:
		return pendingLabel(&state), false, true
	}
}

func prismCardFacts(fc *results.FailureWithClassification, state string) (facts []prismCardFact) {
	switch n := len(fc.Hostnames); {
	case n == 1:
		facts = append(facts, prismCardFact{Label: "node", Value: fc.Hostnames[0], Mono: true})
	case n > 1:
		facts = append(facts, prismCardFact{Label: "nodes", Value: fmt.Sprintf("group · %d nodes", n), Mono: true})
	}
	facts = append(facts,
		prismCardFact{Label: "error_message", Value: fc.Failure.ErrorMessage, Mono: true, Clamp: true},
		prismCardFact{Label: "failure id", Value: strconv.FormatInt(fc.Failure.ID, 10), Mono: true},
		prismCardFact{Label: "result id", Value: strconv.FormatInt(fc.Failure.ResultID, 10), Mono: true},
	)
	if state == results.ClassificationStateRegexMatched {
		if s := fc.Failure.FailureSeverity; s != nil && *s != "" {
			facts = append(facts, prismCardFact{Label: "severity", Value: *s})
		}
		if rc := fc.Failure.LikelyRootCause; rc != nil && *rc != "" {
			facts = append(facts, prismCardFact{Label: "likely root cause", Value: *rc})
		}
	}
	switch {
	case state == "":
		facts = append(facts, prismCardFact{Label: "state", Value: "— not classified", Muted: true})
	case state != results.ClassificationStateRegexMatched && state != results.ClassificationStateAgentClassified:
		facts = append(facts, prismCardFact{Label: "state", Value: state})
	}
	return facts
}
