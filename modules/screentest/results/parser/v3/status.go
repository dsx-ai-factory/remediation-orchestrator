// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v3

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	schemav3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

// resultStatus maps a result's verdict onto the stored row status. A result
// that is still in flight or has no verdict has not been judged, so it is
// UNKNOWN rather than a guess in either direction.
func resultStatus(r *schemav3.Result) string {
	if r.Verdict == nil || !r.IsComplete {
		return parser.StatusUnknown
	}
	switch r.Verdict.ExecutionState {
	case schemav3.ExecutionStateCompleted:
		switch r.Verdict.Status {
		case schemav3.StatusPass:
			return parser.StatusPassed
		case schemav3.StatusFail:
			return parser.StatusFailed
		}
		return parser.StatusUnknown
	case schemav3.ExecutionStateErrored:
		return parser.StatusErrored
	case schemav3.ExecutionStateSkipped:
		return parser.StatusSkipped
	case schemav3.ExecutionStateCancelled:
		return parser.StatusCancelled
	}
	return parser.StatusUnknown
}

// resultTestType returns the result's own test category when it is one the
// store knows, and UNKNOWN otherwise. test_type is an open vocabulary in the
// schema, and the shape of a result is never used to guess a category.
func resultTestType(r *schemav3.Result) string {
	if r.TestEntryPoint == nil {
		return parser.TestTypeUnknown
	}
	switch t := r.TestEntryPoint.TestType; t {
	case parser.TestTypeSNST, parser.TestTypeMNST, parser.TestTypeMRST, parser.TestTypeWLST:
		return t
	}
	return parser.TestTypeUnknown
}

// summaryTestType is the type every top-level result shares, or UNKNOWN when
// they disagree or there are none. Nested results never influence it.
func summaryTestType(top []*schemav3.Result) string {
	if len(top) == 0 {
		return parser.TestTypeUnknown
	}
	shared := resultTestType(top[0])
	for _, r := range top[1:] {
		if resultTestType(r) != shared {
			return parser.TestTypeUnknown
		}
	}
	return shared
}
