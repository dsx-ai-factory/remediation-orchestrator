// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"fmt"
	"html/template"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
)

// Copy for grouped multi-row results, verbatim from the debug detail copy spec.
const (
	prismGroupTagTemplate         = "%d sub-steps failed"
	prismGroupEvidenceTemplate    = "%d failure rows from one test run (result %d)"
	prismGroupExplainerTemplate   = "grouped by result — these %d failure rows come from one %s run. Display-only: each row was classified by its own agent run, and deliberation sees all %d individually"
	prismGroupSiblingNoteTemplate = "separate test run (result %d) — cards only group failure rows from the same result"
)

// prismGroupedFailureCards folds rows sharing a result_id into one
// "N sub-steps failed" card. Keyed on result_id — the query orders by
// failure id, so adjacency proves nothing. Disagreement falls back to
// flat cards.
func prismGroupedFailureCards(failures []*results.FailureWithClassification) []prismFailureCardVM {
	memberIdxs := make(map[int64][]int, len(failures))
	for i, fc := range failures {
		memberIdxs[fc.Failure.ResultID] = append(memberIdxs[fc.Failure.ResultID], i)
	}

	cards := make([]prismFailureCardVM, 0, len(failures))
	resultIDs := make([]int64, 0, len(failures))
	emitted := make(map[int64]bool, len(memberIdxs))
	for _, fc := range failures {
		resultID := fc.Failure.ResultID
		idxs := memberIdxs[resultID]
		if len(idxs) < 2 || !prismGroupAgrees(failures, idxs) {
			cards = append(cards, prismFailureCard(fc))
			resultIDs = append(resultIDs, resultID)
			continue
		}
		if emitted[resultID] {
			continue
		}
		emitted[resultID] = true
		cards = append(cards, prismGroupCard(failures, idxs))
		resultIDs = append(resultIDs, resultID)
	}

	// A flat card with a grouped card's test name reads like a stray
	// member; the note says why it stands apart.
	groupNames := make(map[int]map[string]bool)
	for _, card := range cards {
		if len(card.SubCards) == 0 {
			continue
		}
		if groupNames[card.Stage] == nil {
			groupNames[card.Stage] = make(map[string]bool)
		}
		groupNames[card.Stage][card.TestName] = true
	}
	for i := range cards {
		card := &cards[i]
		if len(card.SubCards) == 0 && groupNames[card.Stage][card.TestName] {
			card.Note = fmt.Sprintf(prismGroupSiblingNoteTemplate, resultIDs[i])
		}
	}
	return cards
}

// prismGroupAgrees reports whether every row renders the same chip: equal
// category, equal source, one stage, and equal rendered chip (the chip also
// branches on state). An absent (nil or empty) category or source disqualifies.
func prismGroupAgrees(failures []*results.FailureWithClassification, idxs []int) bool {
	first := failures[idxs[0]]
	category := first.Failure.FailureCategory
	if category == nil || *category == "" || first.Classification == nil {
		return false
	}
	source := first.Classification.Source
	if source == nil || *source == "" {
		return false
	}
	stage := prismCardStage(first)
	chip := prismCardChip(first, first.Classification.State)
	for _, i := range idxs[1:] {
		fc := failures[i]
		if fc.Failure.FailureCategory == nil || *fc.Failure.FailureCategory != *category {
			return false
		}
		if fc.Classification == nil || fc.Classification.Source == nil || *fc.Classification.Source != *source {
			return false
		}
		if prismCardStage(fc) != stage {
			return false
		}
		if prismCardChip(fc, fc.Classification.State) != chip {
			return false
		}
	}
	return true
}

func prismGroupCard(failures []*results.FailureWithClassification, idxs []int) prismFailureCardVM {
	first := failures[idxs[0]]
	n := len(idxs)
	subCards := make([]prismFailureCardVM, 0, n)
	hasCorrection := false
	// Starts at agreed and only ever weakens: one overrule makes the whole group
	// a correction, one unpaired member stops it claiming agreement, and a group
	// whose corrections all agree must not badge louder than its sub-cards.
	groupVerdict := correctionAgreed
	for _, i := range idxs {
		fc := failures[i]
		card := prismFailureCard(fc)
		if step := fc.Failure.TestStep; step != nil && *step != "" {
			card.TestName = *step
		}
		if c := card.Correction; c != nil {
			hasCorrection = true
			switch {
			case c.Verdict == correctionOverruled:
				groupVerdict = correctionOverruled
			case c.Verdict == correctionUnpaired && groupVerdict == correctionAgreed:
				groupVerdict = correctionUnpaired
			}
		}
		subCards = append(subCards, card)
	}
	var groupBadge template.HTML
	if hasCorrection {
		groupBadge = correctionBadge(groupVerdict)
	}
	return prismFailureCardVM{
		AnchorID:   fmt.Sprintf("result-%d", first.Failure.ResultID),
		TestName:   first.Failure.TestName,
		Chip:       prismCardChip(first, first.Classification.State),
		Evidence:   fmt.Sprintf(prismGroupEvidenceTemplate, n, first.Failure.ResultID),
		Stage:      prismCardStage(first),
		GroupTag:   fmt.Sprintf(prismGroupTagTemplate, n),
		Note:       fmt.Sprintf(prismGroupExplainerTemplate, n, first.Failure.TestName, n),
		GroupBadge: groupBadge,
		SubCards:   subCards,
	}
}
