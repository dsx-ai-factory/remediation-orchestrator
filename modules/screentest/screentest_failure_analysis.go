// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

/*
 * The stored analysis of one failed test: facts plus the values only the server
 * can decide. Display strings stay out of it, so the screentest report API does
 * not inherit the HTML screentest report's presentation.
 */

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
)

// failureAnalysisDTO is the screentest report API's analysis of one failed test.
//
// The classifier's confidence is deliberately absent. Its values are
// hand-authored per rule and documented as heuristic rather than calibrated, and
// they do not separate a rule that matched real error text from one that matched
// only a test name: 0.75 and 0.60 are each shared by evidence-based rules and a
// name-only fallback. No consumer can recover that distinction from the number.
type failureAnalysisDTO struct {
	FailureID int64  `json:"failure_id"`
	TestName  string `json:"test_name"`
	// Category applies operator precedence so every consumer shows the same
	// answer. "" means unclassified.
	Category      string `json:"category"`
	PrismCategory string `json:"prism_category"`
	// OperatorCategory is null when no operator has recorded a category.
	OperatorCategory    *string `json:"operator_category" extensions:"x-nullable"`
	ClassificationState *string `json:"classification_state" extensions:"x-nullable"`
	ClassifierSource    *string `json:"classifier_source" extensions:"x-nullable"`
	Description         *string `json:"description" extensions:"x-nullable"`
	NormalizedReason    *string `json:"normalized_reason" extensions:"x-nullable"`
	LikelyRootCause     *string `json:"likely_root_cause" extensions:"x-nullable"`
	// AnalysisPending marks an unclassified row that may still receive a verdict
	// under the current module config, which clients cannot see.
	AnalysisPending bool `json:"analysis_pending"`
	CanConfirm      bool `json:"can_confirm"`
	CanEdit         bool `json:"can_edit"`
}

// analysisFields is the flattened input behind a failureAnalysisDTO. The batch
// summary query returns it on one row, while a failure read splits it across the
// failure and its classification, so both adapt into this and share one builder.
type analysisFields struct {
	FailureID          int64
	TestName           string
	OperatorCategory   *string
	Category           *string
	State              *string
	Source             *string
	Description        *string
	NormalizedReason   *string
	LikelyRootCause    *string
	Flags              classifierFlags
	CorrectionsAllowed bool
}

// classifierFlags carries the module switches that decide whether a
// classification state is resting or in transit, rather than any property of the
// row. They are read live, so they can disagree with the snapshot the run started
// under.
type classifierFlags struct {
	classificationEnabled bool
	regexEnabled          bool // the only step that pulls failures in
	agentEnabled          bool
}

// classifierFlagsFromConfig reads the switches in one place so every consumer
// applies the same pending-state policy.
func (m *Module) classifierFlagsFromConfig() classifierFlags {
	return classifierFlags{
		classificationEnabled: m.config.FailureClassificationEnabled,
		regexEnabled:          m.config.FailureClassificationRegexEnabled,
		agentEnabled:          m.config.FailureClassificationAgentEnabled,
	}
}

// newFailureAnalysis applies operator precedence to the category, so a row
// matches its cell chip after a correction.
func newFailureAnalysis(in analysisFields) failureAnalysisDTO {
	a := failureAnalysisDTO{
		FailureID:           in.FailureID,
		TestName:            in.TestName,
		ClassificationState: in.State,
		ClassifierSource:    in.Source,
		Description:         in.Description,
		NormalizedReason:    in.NormalizedReason,
		LikelyRootCause:     in.LikelyRootCause,
	}
	if in.Category != nil {
		a.PrismCategory = *in.Category
	}
	a.Category = a.PrismCategory
	if in.OperatorCategory != nil && *in.OperatorCategory != "" {
		a.OperatorCategory = in.OperatorCategory
		a.Category = *in.OperatorCategory
	}
	if a.Category == "" {
		a.AnalysisPending = analysisPending(in.State, in.Flags)
	}
	// Confirm means "PRISM is right", so it needs a PRISM category, and the confirm
	// write refuses a failure that already has a correction. Confirm posts
	// PrismCategory as-is, so an off-taxonomy value would be rejected behind a
	// generic error.
	a.CanConfirm = in.CorrectionsAllowed && a.OperatorCategory == nil &&
		IsValidClassificationCategory(a.PrismCategory)
	// A corrected row keeps Edit, because a mislabel should not be permanent.
	a.CanEdit = in.CorrectionsAllowed && !a.AnalysisPending
	return a
}

func newSummaryFailureAnalysis(c *FailureSummaryClassification, flags classifierFlags, correctionsAllowed bool) failureAnalysisDTO {
	return newFailureAnalysis(analysisFields{
		FailureID:          c.FailureID,
		TestName:           c.TestName,
		OperatorCategory:   c.OperatorCategory,
		Category:           c.Category,
		State:              c.ClassificationState,
		Source:             c.ClassifierSource,
		Description:        c.Description,
		NormalizedReason:   c.NormalizedReason,
		LikelyRootCause:    c.LikelyRootCause,
		Flags:              flags,
		CorrectionsAllowed: correctionsAllowed,
	})
}

// An empty operatorCategory means no correction.
func newTestFailureAnalysis(f *results.ScreentestTestFailure, c *results.FailureClassification, operatorCategory string, flags classifierFlags, correctionsAllowed bool) failureAnalysisDTO {
	in := analysisFields{
		FailureID:          f.ID,
		TestName:           f.TestName,
		Category:           f.FailureCategory,
		NormalizedReason:   f.NormalizedReason,
		LikelyRootCause:    f.LikelyRootCause,
		Flags:              flags,
		CorrectionsAllowed: correctionsAllowed,
	}
	if operatorCategory != "" {
		in.OperatorCategory = &operatorCategory
	}
	if c != nil {
		in.State = &c.State
		in.Source = c.Source
		in.Description = c.Description
	}
	return newFailureAnalysis(in)
}

// analysisPending reports whether a verdict is still on its way, which is when
// Edit has to be withheld: a correction recorded mid-flight stores no
// classifier view, and only a later correction on the same failure supplies one.
//
// agent_running ignores the flags. The fan-out that claimed it replays under a
// workflow.SideEffect snapshot, so a live read cannot tell whether it will still
// write. The other two turn on whether a step runs at all, which config does
// answer: regex is the only step that pulls failures in, and the agent is the
// only thing that claims regex_unmatched.
//
// None of it separates "in flight" from "never coming". An orphaned lock or a
// pre-pipeline failure both read as pending. Only the run's analysis status does.
func analysisPending(state *string, flags classifierFlags) bool {
	if state == nil {
		return flags.classificationEnabled && flags.regexEnabled
	}
	switch *state {
	case results.ClassificationStateAgentRunning:
		return true
	case results.ClassificationStateRegexUnmatched:
		return flags.classificationEnabled && flags.agentEnabled
	}
	return false
}
