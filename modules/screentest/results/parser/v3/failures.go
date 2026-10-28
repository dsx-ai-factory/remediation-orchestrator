// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v3

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	schemav3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

// resultFailure returns the failure row for a result that did not pass, or nil.
// It is one row per result because the schema records the cause once per
// verdict; a failed evaluation carries no cause of its own, and a producer
// with independent failures emits them as separate results. test_step lists
// every failed criterion, sorted so the same set always reads the same.
//
// The category and severity columns stay nil: v3's error.category is a harness
// fault list that the column's CHECK constraint rejects, and the failure
// classifiers fill those columns later. The v3 category stays readable in the
// message instead.
func resultFailure(r *schemav3.Result, status string) *parser.ParsedFailure {
	if status == parser.StatusPassed || status == parser.StatusSkipped {
		return nil
	}
	var failed []string
	if r.Verdict != nil {
		for _, e := range r.Verdict.Evaluations {
			if e.Outcome == schemav3.OutcomeFail {
				failed = append(failed, e.Criterion.CriterionID)
			}
		}
	}
	slices.Sort(failed)
	f := &parser.ParsedFailure{
		TestName:     r.TestName,
		ErrorMessage: failureMessage(r.Verdict, failed, status),
	}
	if len(failed) > 0 {
		step := strings.Join(failed, ", ")
		f.TestStep = &step
	}
	return f
}

func failureMessage(v *schemav3.Verdict, failed []string, status string) string {
	if v != nil {
		if e := v.Error; e != nil && (e.Category != "" || e.Message != "") {
			switch {
			case e.Category == "":
				return e.Message
			case e.Message == "":
				return e.Category
			}
			return e.Category + ": " + e.Message
		}
		var parts []string
		for _, p := range []string{v.ReasonCode, v.Note} {
			if p != "" {
				parts = append(parts, p)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, ": ")
		}
	}
	if len(failed) > 0 {
		return "criteria failed: " + strings.Join(failed, ", ")
	}
	return fmt.Sprintf("result status %s", status)
}
