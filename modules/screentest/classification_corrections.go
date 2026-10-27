// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
)

// captureCorrectionsTimeout bounds the secondary correction write loop so
// a detached context (see captureCorrectionsAfterOverride) cannot hold a
// goroutine indefinitely on a saturated pool or stuck DB.
const captureCorrectionsTimeout = 30 * time.Second

// PRISM classification categories. Canonical set written to either
// screentest_classification_corrections.operator_category (the
// operator-correction path) or screentest_test_failures.failure_category
// (regex + agent classifier paths). The Starlark CHOICES dict in
// failure_classification.star is the agent-side mirror of this set.
const (
	ClassificationCategoryGPU            = "GPU"
	ClassificationCategoryNetwork        = "NETWORK"
	ClassificationCategoryMemory         = "MEMORY"
	ClassificationCategoryHealth         = "HEALTH"
	ClassificationCategoryInfrastructure = "INFRASTRUCTURE"
	ClassificationCategorySoftware       = "SOFTWARE"
	ClassificationCategoryUnknown        = "UNKNOWN"
)

// hardwareCategories drive the run-level veto. The run-recommendation script
// mirrors this list and a test pins the two together, so the set has one owner.
var hardwareCategories = []string{
	ClassificationCategoryGPU,
	ClassificationCategoryNetwork,
	ClassificationCategoryMemory,
}

// ClassificationCategoryOption is one entry in the operator's picker: the value
// the endpoint validates against, and the label an operator reads.
type ClassificationCategoryOption struct {
	Value string
	Label string
}

// classificationCategoryOptions is the ordered picker source, and the only place
// the taxonomy is written down for the UI. validClassificationCategories derives
// from it, so a category added here reaches the picker and the validator
// together and the two cannot disagree.
var classificationCategoryOptions = []ClassificationCategoryOption{
	{Value: ClassificationCategoryGPU, Label: "GPU"},
	{Value: ClassificationCategoryNetwork, Label: "Network"},
	{Value: ClassificationCategoryMemory, Label: "Memory"},
	{Value: ClassificationCategoryHealth, Label: "Health"},
	{Value: ClassificationCategoryInfrastructure, Label: "Infrastructure"},
	{Value: ClassificationCategorySoftware, Label: "Software"},
	{Value: ClassificationCategoryUnknown, Label: "Unknown"},
}

// validClassificationCategories is the canonical PRISM category set, shared by
// the agent classifier (defense-in-depth validation against script drift) and
// downstream readers. Derived from the picker options so an operator can never
// be offered a category the validator rejects.
var validClassificationCategories = func() map[string]struct{} {
	m := make(map[string]struct{}, len(classificationCategoryOptions))
	for _, o := range classificationCategoryOptions {
		m[o.Value] = struct{}{}
	}
	return m
}()

// normalizeCategory uppercases values at write, workflow-history, and telemetry
// boundaries where lowercase input can still arrive. Database CHECK constraints
// keep stored taxonomy values uppercase, so readers compare them raw.
func normalizeCategory(category string) string {
	return strings.ToUpper(category)
}

// AllClassificationCategories returns the canonical category values in picker
// order. The schema migration test asserts every value against the SQL CHECK
// constraints, so a category added in Go without updating the CHECKs fails a
// test instead of a production write. (The reverse drift goes dormant; the
// CHECK is the wider net by design.)
func AllClassificationCategories() []string {
	out := make([]string, len(classificationCategoryOptions))
	for i, o := range classificationCategoryOptions {
		out[i] = o.Value
	}
	return out
}

// IsValidClassificationCategory returns true when c is one of the canonical
// PRISM classification categories. The agent.execute() runtime enforces the
// choices contract via its function-call schema; this helper provides
// defense-in-depth at the Go boundary against script-side drift.
func IsValidClassificationCategory(c string) bool {
	_, ok := validClassificationCategories[c]
	return ok
}

// captureCorrectionsAfterOverride writes one screentest_classification_corrections
// row per failure under each successfully-overridden test result. Called
// only after m.resultsStore.ClassifyTestResults has committed the
// override and validated every result was in FAILED status.
//
// The correction write is best-effort: errors are logged and never
// propagated, because the override response is the primary user action
// and a DB hiccup on this secondary analytics signal must not return 5xx.
// This is the documented narrow exception to the project rule "never use
// fallback logic" — the exception is scoped to this helper only and does
// NOT extend to any other code path.
//
// The helper detaches the request context's cancel signal so a client
// disconnect between the override commit and the helper's last upsert
// does not leave the corrections table in a partial-write state, and
// imposes its own timeout so a saturated pool or stuck DB can not hold a
// goroutine indefinitely.
//
// An advance that carries no PRISM judgment writes nothing: its disposition and
// author are already in screentest_overrides, and it would snapshot an
// original_category the operator never disagreed with.
func (m *Module) captureCorrectionsAfterOverride(
	ctx context.Context,
	overrides []*results.ScreentestOverride,
	overrideCategory string,
	operatorCategory string,
	performedBy string,
) {
	if !m.config.CorrectionCaptureEnabled {
		return
	}
	if overrideCategory == "" {
		m.metrics.recordCorrectionWriteError(correctionErrorEmptyOverrideCategory, correctionSourceOverride)
		m.logger.ErrorContext(ctx, "capture corrections: empty override category")
		return
	}
	// The placeholder is not an identity; record the label with an unknown
	// (NULL) author rather than inventing one or dropping the capture.
	if performedBy == store.DefaultUser {
		performedBy = ""
	}
	if operatorCategory == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), captureCorrectionsTimeout)
	defer cancel()
	var skippedNilResult, failuresWritten int
	for _, o := range overrides {
		if o == nil || o.ResultID == nil {
			skippedNilResult++
			continue
		}
		failures, err := m.resultsStore.GetFailuresByResultID(ctx, *o.ResultID)
		if err != nil {
			m.metrics.recordCorrectionWriteError(correctionErrorLookup, correctionSourceOverride)
			m.logger.ErrorContext(ctx, "capture corrections: failed to look up failures",
				"result_id", *o.ResultID, "error", err)
			continue
		}
		argsList := make([]UpsertCorrectionArgs, 0, len(failures))
		for _, f := range failures {
			argsList = append(argsList, UpsertCorrectionArgs{
				FailureID:                  f.ID,
				OperatorCategory:           operatorCategory,
				OriginalCategory:           f.FailureCategory,
				MappedFromOverrideCategory: overrideCategory,
				CorrectedBy:                performedBy,
				Source:                     correctionSourceOverride,
			})
		}
		start := time.Now()
		if err := m.classificationStore.UpsertCorrections(ctx, argsList); err != nil {
			m.metrics.recordCorrectionWriteError(correctionErrorUpsert, correctionSourceOverride)
			m.logger.ErrorContext(ctx, "capture corrections: upsert failed",
				"result_id", *o.ResultID, "failures", len(argsList), "error", err)
			continue
		}
		m.metrics.recordCorrectionWritten(operatorCategory, overrideCategory, len(argsList), time.Since(start).Seconds())
		failuresWritten += len(argsList)
	}
	m.logger.InfoContext(ctx, "capture corrections summary",
		"override_category", overrideCategory,
		"overrides_in", len(overrides),
		"failures_written", failuresWritten,
		"skipped_nil_result", skippedNilResult)
}
