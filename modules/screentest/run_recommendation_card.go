// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

/*
 * The PRISM run-recommendation card on the SNST report: one row per node the
 * summary recorded as not passing, with the recommendation PRISM produced and
 * the reasoning behind it. A group naming no such node contributes no row, and
 * a section where no group does renders no card at all.
 *
 * Every row's chip, sort position and count-summary segment derive from one
 * runRecBuckets entry, so the three cannot disagree about a row.
 */

import (
	"fmt"
	"html/template"
	"sort"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

// runRecBucket is the one classification of a run-analysis row: the same bucket
// drives the row's chip, its sort position and its count-summary segment, so
// those three cannot drift out of agreement.
//
// Every analysed row is a failed run, so colour encodes urgency of the next
// human action rather than pass/fail: danger (red) is reserved for escalate (the
// hardware track), retest takes a severity-neutral categorical colour so it
// never reads as "passed", and an analysis error is demoted off the severity
// palette so a tooling fault doesn't masquerade as a node fault. Each bucket
// carries an icon so the distinction survives grayscale — retest and escalate
// are the red/green pair colour-blind readers cannot separate.
type runRecBucket struct {
	key string
	// badgeAttr is the raw nve-badge palette attribute: status= for the severity
	// channel, color= for a severity-neutral hue. It is interpolated unescaped, so
	// it must stay a package-level constant.
	badgeAttr  string
	icon       string
	chipLabel  string
	countLabel string
	reason     string
	emphasis   bool
}

var (
	bucketEscalate = runRecBucket{key: "escalate", badgeAttr: `status="danger"`, icon: "chip", chipLabel: "ESCALATE", countLabel: "escalate", reason: "No reasoning recorded", emphasis: true}
	bucketHold     = runRecBucket{key: "hold", badgeAttr: `status="warning"`, icon: "search", chipLabel: "HOLD", countLabel: "hold", reason: "No reasoning recorded", emphasis: true}
	bucketFailed   = runRecBucket{key: "failed", badgeAttr: `color="gray-slate"`, icon: "exclamation-circle-solid", chipLabel: "Analysis failed", countLabel: "analysis failed", reason: "No reasoning recorded"}
	bucketRetest   = runRecBucket{key: "retest", badgeAttr: `color="blue-cobalt"`, icon: "refresh", chipLabel: "RETEST", countLabel: "retest", reason: "No reasoning recorded"}
	bucketRunning  = runRecBucket{key: "running", badgeAttr: `status="running"`, icon: "arrow-cycle", chipLabel: "analyzing…", countLabel: "analyzing", reason: "Analysis in progress"}
	bucketPending  = runRecBucket{key: "pending", badgeAttr: `status="pending"`, icon: "clock", chipLabel: "pending", countLabel: "pending", reason: "Queued for analysis"}
	bucketUnknown  = runRecBucket{key: "unknown", badgeAttr: `color="gray-slate"`, icon: "question-mark-circle", chipLabel: "—", countLabel: "unknown", reason: "No recommendation recorded"}
)

// runRecBuckets is ordered by urgency of the next human action, so the rare
// high-consequence rows surface above the retest majority rather than sitting in
// DB order, which carries no triage meaning. Position in this slice is the sort
// rank, and the same order drives the count summary.
var runRecBuckets = []runRecBucket{
	bucketEscalate,
	bucketHold,
	bucketFailed,
	bucketRetest,
	bucketRunning,
	bucketPending,
	bucketUnknown,
}

// runRecRank derives each bucket's sort position from runRecBuckets so the order
// is declared exactly once.
var runRecRank = func() map[string]int {
	m := make(map[string]int, len(runRecBuckets))
	for i, b := range runRecBuckets {
		m[b.key] = i
	}
	return m
}()

func recRank(a *RunAnalysisRow) int { return runRecRank[recBucketFor(a).key] }

// outranks reports whether candidate should replace current as a node's row when
// the node was screened in more than one summary. A recorded recommendation beats
// a status-only row so a failed analysis never hides a real recommendation;
// otherwise the more urgent bucket wins.
func outranks(candidate, current *RunAnalysisRow) bool {
	candidateHasRec := hasRecordedRecommendation(candidate)
	currentHasRec := hasRecordedRecommendation(current)
	if candidateHasRec != currentHasRec {
		return candidateHasRec
	}
	return recRank(candidate) < recRank(current)
}

// hasRecordedRecommendation reports whether a row carries a recommendation the
// bucket table recognises. Testing the pointer alone would let a value that
// buckets as unknown outrank a genuine failed analysis, which is the opposite of
// the triage order runRecBuckets declares.
func hasRecordedRecommendation(a *RunAnalysisRow) bool {
	return a != nil && a.Recommendation != nil && IsValidRunRecommendation(*a.Recommendation)
}

// recBucketFor classifies a row. A recommendation wins when present; otherwise
// the lifecycle status stands in for it. A nil row is a summary with no analysis
// yet, which reads the same as one queued for analysis.
func recBucketFor(a *RunAnalysisRow) runRecBucket {
	if a == nil {
		return bucketPending
	}
	if a.Recommendation != nil {
		switch *a.Recommendation {
		case RunRecommendationEscalateHardware:
			return bucketEscalate
		case RunRecommendationHold:
			return bucketHold
		case RunRecommendationRetest:
			return bucketRetest
		}
		return bucketUnknown
	}
	switch a.Status {
	case runAnalysisStatusFailed:
		return bucketFailed
	case runAnalysisStatusRunning:
		return bucketRunning
	case runAnalysisStatusPending:
		return bucketPending
	}
	return bucketUnknown
}

// runRecommendationChip renders the action badge for a run-analysis row.
// container="flat" avoids double-container weight inside a grid cell.
func runRecommendationChip(a *RunAnalysisRow) template.HTML {
	b := recBucketFor(a)
	return template.HTML(fmt.Sprintf(
		`<nve-badge container="flat" %s><nve-icon slot="prefix-icon" name="%s"></nve-icon>%s</nve-badge>`,
		b.badgeAttr, b.icon, template.HTMLEscapeString(b.chipLabel)))
}

// runReasoningCell renders the reasoning for a run-analysis row: the agent's
// summary when present, else the short-circuit status reason. The placeholder
// for a row with neither comes from the row's own bucket, so it can never
// contradict the chip beside it — empty text alone is ambiguous across
// lifecycle states and would read a queued or errored row as a clean one.
func runReasoningCell(a *RunAnalysisRow) template.HTML {
	text := ""
	if a != nil {
		switch {
		case a.SummaryText != nil:
			text = *a.SummaryText
		case a.StatusReason != nil:
			text = *a.StatusReason
		}
	}
	if text == "" {
		// Muted styling carries the "no value here" signal on its own; <em> would
		// add stress emphasis, which assistive tech announces as the opposite.
		return template.HTML(`<span nve-text="body sm muted">` +
			template.HTMLEscapeString(recBucketFor(a).reason) + `</span>`)
	}
	return template.HTML(`<span nve-text="body sm">` + template.HTMLEscapeString(text) + `</span>`)
}

// runRecCountSummary renders per-outcome node counts as badges in the same
// urgency order as the table, emphasizing the actionable escalate/hold counts so
// the eye lands on the minority that needs a human rather than the retest
// majority.
func runRecCountSummary(total int, counts map[string]int) template.HTML {
	var sb strings.Builder
	sb.WriteString(`<div nve-layout="row gap:sm align:center align:wrap" style="margin-bottom: var(--nve-ref-space-md)">`)
	// "with failures" because the card excludes passing runs — a bare node count
	// sitting above the full-fleet matrix reads as the fleet total.
	fmt.Fprintf(&sb, `<nve-badge color="gray-slate">%d nodes with failures</nve-badge>`, total)
	for _, b := range runRecBuckets {
		n := counts[b.key]
		if n == 0 {
			continue
		}
		prom := ""
		if b.emphasis {
			prom = ` prominence="emphasis"`
		}
		fmt.Fprintf(&sb, `<nve-badge %s%s>%d %s</nve-badge>`, b.badgeAttr, prom, n, b.countLabel)
	}
	sb.WriteString(`</div>`)
	return template.HTML(sb.String())
}

// prismSummaryLink links a row into the PRISM debug page.
func prismSummaryLink(summaryID int64) template.HTML {
	id := strconv.FormatInt(summaryID, 10)
	return template.HTML(`<a href="` + prismRunsBasePath + `/` + id +
		`" nve-text="body sm link" style="white-space: nowrap">full trace #` + id + `</a>`)
}

// buildRunRecommendationCard renders the per-node run-recommendation card for
// an SNST section, ordered so the actionable rows sit on top. Nodes whose summary
// has no analysis row show "pending". Returns empty when no failed summary in
// blocks names a failed node carrying an analysis row — no card chrome is
// rendered in that case.
func buildRunRecommendationCard(blocks []ReportBlockEnriched, analyses map[int64]*RunAnalysisRow) template.HTML {
	// One row per host in the block's FailedNodes. A summary can cover a whole node
	// group, so fanning its analysis across every node would name hardware the run
	// never implicated. A node screened in more than one summary keeps its most
	// informative analysis, mirroring the way the matrix collapses repeat runs to the
	// worst status. Passing runs are skipped here as a final safety net — two earlier
	// guards (the dispatch filter and the store read) already keep their recommendations
	// out, but if one ever slipped through, showing it would tell an operator to act on
	// a healthy node.
	byHost := map[string]*RunAnalysisRow{}
	summaryByHost := map[string]int64{}
	var hosts []string
	anyAnalysis := false
	for _, b := range blocks {
		if b.Summary.OverallPassed {
			continue
		}
		a := analyses[b.Summary.ID]
		for _, host := range b.FailedNodes {
			if host == "" {
				continue
			}
			if a != nil {
				anyAnalysis = true
			}
			prev, seen := byHost[host]
			if !seen {
				hosts = append(hosts, host)
				byHost[host] = a
				summaryByHost[host] = b.Summary.ID
				continue
			}
			if outranks(a, prev) {
				byHost[host] = a
				summaryByHost[host] = b.Summary.ID
			}
		}
	}
	if !anyAnalysis {
		return ""
	}
	sort.SliceStable(hosts, func(i, j int) bool {
		ri, rj := recRank(byHost[hosts[i]]), recRank(byHost[hosts[j]])
		if ri != rj {
			return ri < rj
		}
		return hosts[i] < hosts[j]
	})
	gridRows := make([][]template.HTML, 0, len(hosts))
	counts := map[string]int{}
	for _, h := range hosts {
		a := byHost[h]
		gridRows = append(gridRows, []template.HTML{
			template.HTML(template.HTMLEscapeString(h)),
			runRecommendationChip(a),
			runReasoningCell(a),
			prismSummaryLink(summaryByHost[h]),
		})
		counts[recBucketFor(a).key]++
	}
	grid := htmlutil.StaticGrid{
		Headers: []string{"Node", "Recommendation", "Reasoning", "PRISM run analysis"},
		Rows:    gridRows,
	}
	var sb strings.Builder
	sb.WriteString(`<nve-card style="margin-bottom: var(--nve-ref-space-xl)">`)
	sb.WriteString(`<nve-card-header><h2 nve-text="heading sm medium"><nve-icon name="sparkles" size="sm"></nve-icon> PRISM run recommendations</h2></nve-card-header>`)
	sb.WriteString(`<nve-card-content>`)
	sb.WriteString(`<div nve-text="body sm muted" style="margin-bottom: var(--nve-ref-space-sm)">PRISM's suggested next action per node. You decide.</div>`)
	sb.WriteString(string(runRecCountSummary(len(hosts), counts)))
	sb.WriteString(string(grid.Render()))
	sb.WriteString(`</nve-card-content></nve-card>`)
	return template.HTML(sb.String())
}
