// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package classifiertest

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
)

// coveredAccuracyFloor is the regression gate threshold, locked at
// floor(coveredAccuracy - 0.01) measured at the current ratchet step. "Covered"
// rows are fixture entries where the regex classifier matches at least one rule
// AND meets the per-row PassCriteria.ConfidenceMin floor.
//
// The gate excludes uncovered rows because the fixtures carry deliberate
// coverage-gap entries that document upstream classifier gaps, including
// hyphenated test names, not classifier defects. Gating on Overall
// would lock at a misleading single-digit number; the covered-subset metric
// locks on the rules that exist today and catches regressions on any of them.
const coveredAccuracyFloor = 0.99

// clusterGate is one fixture's regression gate. minCovered locks the covered-
// subset population so a rule removal or tighter scoping that drops a
// previously-classified row to unclassified can't pass coveredAccuracyFloor on
// a shrunken subset.
type clusterGate struct {
	name       string
	minCovered int
}

// clusterGates is the set of golden fixtures under enforcement. A fixture in
// testdata/golden/ absent from this list ships unchecked.
//
// cluster-a ratchet history:
//   - 2026-05-22 (initial lock): minCovered=6 (1 nvidia_xid hc + 2
//     hw_drv_gpu hc + 3 single_node_nccl_loopback via the error-pattern
//     NCCL rule).
//   - 2026-05-27 ratchet: minCovered=12 (+3 Multi-Node_NCCL,
//     +3 multinccl via the NCCL test-name-only rule).
//   - minCovered=22: 10 Slurm scheduler rows via rule 12's new
//     slurmjobtimeouterror/slurmjobfinishedunexpectedly patterns (9 NODE_FAIL
//     and 1 SlurmJobTimeoutError).
//
// cluster-b ratchet history:
//   - minCovered=13 (initial lock): the directory-precondition case fails
//     before the NCCL portion, so its true category is infrastructure — but the
//     NCCL test-name fallback commits network 0.75 at runtime (the runtime
//     ignores confidence, so this is a known misclassification, not a
//     deferral). Its confidence_min excludes that low-confidence match from
//     the covered subset, so the gate measured only the 13 trustworthy matches.
//   - minCovered=14: the dcgmi lock-contention rule covers the contention case
//     (relabeled to infrastructure per the dataset's contention precedent).
var clusterGates = []clusterGate{
	{name: "cluster-a", minCovered: 22},
	{name: "cluster-b", minCovered: 14},
	{name: "cluster-c", minCovered: 11},
}

func TestRegexAccuracyGate(t *testing.T) {
	for _, gc := range clusterGates {
		gc := gc
		t.Run(gc.name, func(t *testing.T) {
			runAccuracyGate(t, gc)
		})
	}
}

func runAccuracyGate(t *testing.T, gc clusterGate) {
	t.Helper()
	failures := LoadGoldenFailures(t, gc.name)
	actuals := make([]Classification, len(failures))
	for i, gf := range failures {
		failure := &results.ScreentestTestFailure{
			ParsedFailure: parser.ParsedFailure{
				TestName:     gf.TestName,
				ErrorMessage: gf.ErrorMessage,
			},
		}
		if match := screentest.RegexClassifyFailure(failure); match != nil {
			actuals[i] = Classification{
				FailureCategory:  match.FailureCategory,
				FailureSeverity:  match.FailureSeverity,
				NormalizedReason: match.NormalizedReason,
				LikelyRootCause:  match.LikelyRootCause,
				Confidence:       match.Confidence,
			}
		}
	}

	report, err := MeasureAccuracy(actuals, failures)
	if err != nil {
		t.Fatalf("MeasureAccuracy: %v", err)
	}

	var covered, correctCovered int
	for i, gf := range failures {
		if actuals[i].FailureCategory == "" {
			continue
		}
		if gf.PassCriteria != nil && actuals[i].Confidence < gf.PassCriteria.ConfidenceMin {
			continue
		}
		covered++
		if actuals[i].FailureCategory == gf.ExpectedCategory {
			correctCovered++
		}
	}
	var coveredAccuracy float64
	if covered > 0 {
		coveredAccuracy = float64(correctCovered) / float64(covered)
	}

	t.Logf("%s regex accuracy: overall=%.4f total=%d covered=%d minCovered=%d correctCovered=%d coveredAccuracy=%.4f coveredAccuracyFloor=%.4f",
		gc.name, report.Overall, report.Total, covered, gc.minCovered, correctCovered, coveredAccuracy, coveredAccuracyFloor)
	t.Logf("%s confusion matrix: %+v", gc.name, report.ConfusionMatrix)
	t.Logf("%s per-category metrics: %+v", gc.name, report.PerCategory)

	if covered < gc.minCovered {
		t.Errorf("%s coverage regression: covered=%d shrank below minCovered=%d; a previously-matching rule may have been removed or scoped tighter. "+
			"Re-measure with: bazel test //modules/screentest/classifiertest:classifiertest_test --test_filter=TestRegexAccuracyGate --test_output=streamed --nocache_test_results",
			gc.name, covered, gc.minCovered)
	}
	if coveredAccuracy < coveredAccuracyFloor {
		t.Errorf("%s regression on covered subset: coveredAccuracy=%.4f below floor=%.4f (%d/%d correct of %d covered). "+
			"Re-measure with: bazel test //modules/screentest/classifiertest:classifiertest_test --test_filter=TestRegexAccuracyGate --test_output=streamed --nocache_test_results",
			gc.name, coveredAccuracy, coveredAccuracyFloor, correctCovered, covered, covered)
	}
}
