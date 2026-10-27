// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package classifiertest

import (
	"fmt"
)

// Classification is the comparable subset of a classifier's output, with
// the same shape as regex_classifier.RegexRuleMatch.
type Classification struct {
	FailureCategory  string
	FailureSeverity  string
	NormalizedReason string
	LikelyRootCause  string
	Confidence       float64
}

// CategoryMetrics holds per-category TP/FP/FN counts and derived precision
// and recall for one expected category.
type CategoryMetrics struct {
	Precision     float64
	Recall        float64
	TruePositive  int
	FalsePositive int
	FalseNegative int
}

// AccuracyReport is the result of MeasureAccuracy. The ConfusionMatrix
// maps expected -> actual -> count; its synthetic actual key
// "<unclassified>" covers both (a) golden entries the classifier did
// not categorize at all and (b) entries where the named category was
// right but the reported confidence fell below PassCriteria.ConfidenceMin.
type AccuracyReport struct {
	Overall         float64
	PerCategory     map[string]CategoryMetrics
	ConfusionMatrix map[string]map[string]int
	Total           int
}

// MeasureAccuracy compares classifier output against the labeled golden
// dataset and returns per-category precision/recall, overall accuracy,
// and a confusion matrix.
//
// Pairing is positional: actual[i] pairs with expected[i]. Mismatched
// lengths return a non-nil error so caller bugs surface loudly instead
// of silently under-measuring the regression-gate report.
//
// Confidence floor: when the entry has a non-nil PassCriteria and the
// right-category prediction's confidence falls below
// PassCriteria.ConfidenceMin, the entry folds into the synthetic
// "<unclassified>" bucket. Recall-only penalty by design. A nil
// PassCriteria means no policy gate (any confidence accepted). An empty
// act.FailureCategory also records as "<unclassified>".
func MeasureAccuracy(actual []Classification, expected []GoldenFailure) (AccuracyReport, error) {
	if len(actual) != len(expected) {
		return AccuracyReport{}, fmt.Errorf(
			"MeasureAccuracy length mismatch: len(actual)=%d, len(expected)=%d",
			len(actual), len(expected))
	}

	report := AccuracyReport{
		PerCategory:     map[string]CategoryMetrics{},
		ConfusionMatrix: map[string]map[string]int{},
		Total:           len(expected),
	}

	correct := 0
	for i, exp := range expected {
		act := actual[i]
		actualKey := act.FailureCategory
		if actualKey == "" {
			actualKey = "<unclassified>"
		}
		if actualKey == exp.ExpectedCategory && exp.PassCriteria != nil && act.Confidence < exp.PassCriteria.ConfidenceMin {
			actualKey = "<unclassified>"
		}

		row, ok := report.ConfusionMatrix[exp.ExpectedCategory]
		if !ok {
			row = map[string]int{}
			report.ConfusionMatrix[exp.ExpectedCategory] = row
		}
		row[actualKey]++

		if actualKey == exp.ExpectedCategory {
			correct++
			updateMetrics(report.PerCategory, exp.ExpectedCategory, +1, 0, 0)
		} else {
			updateMetrics(report.PerCategory, exp.ExpectedCategory, 0, 0, +1)
			if actualKey != "<unclassified>" {
				updateMetrics(report.PerCategory, actualKey, 0, +1, 0)
			}
		}
	}

	if report.Total > 0 {
		report.Overall = float64(correct) / float64(report.Total)
	}
	for cat, m := range report.PerCategory {
		if m.TruePositive+m.FalsePositive > 0 {
			m.Precision = float64(m.TruePositive) / float64(m.TruePositive+m.FalsePositive)
		}
		if m.TruePositive+m.FalseNegative > 0 {
			m.Recall = float64(m.TruePositive) / float64(m.TruePositive+m.FalseNegative)
		}
		report.PerCategory[cat] = m
	}
	return report, nil
}

func updateMetrics(m map[string]CategoryMetrics, cat string, dTP, dFP, dFN int) {
	v := m[cat]
	v.TruePositive += dTP
	v.FalsePositive += dFP
	v.FalseNegative += dFN
	m[cat] = v
}
