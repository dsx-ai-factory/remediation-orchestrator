// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v3

import (
	"context"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser/internal/fixtures"
	schemav3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

func TestResultFailure(t *testing.T) {
	t.Parallel()
	failEval := func(id string) schemav3.Evaluation {
		return schemav3.Evaluation{Criterion: schemav3.Criterion{CriterionID: id}, Outcome: schemav3.OutcomeFail}
	}
	passEval := schemav3.Evaluation{Criterion: schemav3.Criterion{CriterionID: "ok"}, Outcome: schemav3.OutcomePass}

	t.Run("passed and skipped yield none", func(t *testing.T) {
		r := &schemav3.Result{TestName: "t"}
		for _, s := range []string{parser.StatusPassed, parser.StatusSkipped} {
			if got := resultFailure(r, s); got != nil {
				t.Errorf("status %s: got %+v", s, got)
			}
		}
	})

	t.Run("errored from fixture", func(t *testing.T) {
		data := fixtures.LoadSchemaFixture(t, "3.0.0", "results/veracity_snst_errored.json")
		res, err := NewParser().Parse(context.Background(), data, "r")
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		fs := res.Results[0].Failures
		if len(fs) != 1 {
			t.Fatalf("failures = %d, want 1", len(fs))
		}
		want := "INFRASTRUCTURE_ERROR: Slurm did not start the job on n-04 within 300 seconds"
		if fs[0].ErrorMessage != want {
			t.Errorf("ErrorMessage = %q, want %q", fs[0].ErrorMessage, want)
		}
		if fs[0].FailureCategory != nil || fs[0].FailureSeverity != nil {
			t.Error("category and severity must be nil")
		}
	})

	t.Run("failed criterion without error", func(t *testing.T) {
		r := &schemav3.Result{TestName: "t", Verdict: &schemav3.Verdict{
			Evaluations: []schemav3.Evaluation{passEval, failEval("nccl.algbw.floor.mnst.v1"), failEval("b")},
		}}
		got := resultFailure(r, parser.StatusFailed)
		if got == nil {
			t.Fatal("got nil failure")
		}
		want := "b, nccl.algbw.floor.mnst.v1"
		if got.TestStep == nil || *got.TestStep != want {
			t.Errorf("TestStep = %v, want %q", got.TestStep, want)
		}
		if wantMsg := "criteria failed: " + want; got.ErrorMessage != wantMsg {
			t.Errorf("ErrorMessage = %q, want %q", got.ErrorMessage, wantMsg)
		}
		if got.TestName != "t" {
			t.Errorf("TestName = %q", got.TestName)
		}
	})

	t.Run("reason code keeps every failed criterion", func(t *testing.T) {
		r := &schemav3.Result{TestName: "t", Verdict: &schemav3.Verdict{
			ReasonCode:  "nccl_algbw_below_floor",
			Evaluations: []schemav3.Evaluation{failEval("nccl.busbw.floor.mnst.v1"), passEval, failEval("nccl.algbw.floor.mnst.v1")},
		}}
		got := resultFailure(r, parser.StatusFailed)
		if want := "nccl.algbw.floor.mnst.v1, nccl.busbw.floor.mnst.v1"; got.TestStep == nil || *got.TestStep != want {
			t.Errorf("TestStep = %v, want %q", got.TestStep, want)
		}
		if got.ErrorMessage != "nccl_algbw_below_floor" {
			t.Errorf("ErrorMessage = %q", got.ErrorMessage)
		}
	})

	t.Run("reason code and note", func(t *testing.T) {
		r := &schemav3.Result{TestName: "t", Verdict: &schemav3.Verdict{ReasonCode: "LOW_BW", Note: "below floor"}}
		got := resultFailure(r, parser.StatusFailed)
		if got.ErrorMessage != "LOW_BW: below floor" || got.TestStep != nil {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("reason code alone", func(t *testing.T) {
		r := &schemav3.Result{TestName: "t", Verdict: &schemav3.Verdict{ReasonCode: "LOW_BW"}}
		if got := resultFailure(r, parser.StatusFailed); got.ErrorMessage != "LOW_BW" {
			t.Errorf("ErrorMessage = %q", got.ErrorMessage)
		}
	})

	t.Run("unknown with nothing", func(t *testing.T) {
		got := resultFailure(&schemav3.Result{TestName: "t"}, parser.StatusUnknown)
		if got == nil || got.ErrorMessage != "result status UNKNOWN" || got.TestStep != nil {
			t.Errorf("got %+v", got)
		}
	})
}
