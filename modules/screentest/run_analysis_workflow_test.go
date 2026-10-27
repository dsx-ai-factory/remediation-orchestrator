// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func TestClassifyRunRecommendation(t *testing.T) {
	tests := []struct {
		name       string
		scriptErr  error
		res        scriptResult
		wantStatus string
		wantRec    string
		wantReason bool // expect non-empty status_reason
	}{
		{"script error wins over choice", errors.New("boom"), scriptResult{Choice: "RETEST"}, runAnalysisStatusFailed, "", true},
		{"ERROR sentinel", nil, scriptResult{Choice: "ERROR"}, runAnalysisStatusFailed, "", true},
		{"max iterations -> completed HOLD", nil, scriptResult{Choice: "RETEST", MaxIterationsReached: true}, runAnalysisStatusCompleted, RunRecommendationHold, true},
		{"off-set choice -> failed", nil, scriptResult{Choice: "MAYBE"}, runAnalysisStatusFailed, "", true},
		{"valid RETEST", nil, scriptResult{Choice: "RETEST"}, runAnalysisStatusCompleted, RunRecommendationRetest, false},
		{"valid ESCALATE", nil, scriptResult{Choice: "ESCALATE_HARDWARE"}, runAnalysisStatusCompleted, RunRecommendationEscalateHardware, false},
		{"valid HOLD", nil, scriptResult{Choice: "HOLD_FOR_INVESTIGATION"}, runAnalysisStatusCompleted, RunRecommendationHold, false},
		// A script-side override stores the agent's verdict, so the stored
		// recommendation never silently stops being the agent's.
		{"exempted hold records what it replaced", nil, scriptResult{Choice: "HOLD_FOR_INVESTIGATION", ExemptedFrom: "ESCALATE_HARDWARE", ExemptionReason: "the only hardware signal was a test name"}, runAnalysisStatusCompleted, RunRecommendationHold, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, rec, reason := classifyRunRecommendation(tt.scriptErr, tt.res)
			if status != tt.wantStatus || rec != tt.wantRec {
				t.Errorf("got (status=%q rec=%q), want (%q %q)", status, rec, tt.wantStatus, tt.wantRec)
			}
			if (reason != "") != tt.wantReason {
				t.Errorf("status_reason=%q, wantNonEmpty=%v", reason, tt.wantReason)
			}
		})
	}
}

// stubRunAnalysisActivities captures the run-analysis workflow's activity calls
// and returns canned results so the chain + gating + write paths run without a
// DB. upsertCalls is inspected after the run to assert the terminal write.
type stubRunAnalysisActivities struct {
	regexResult     *runRegexClassificationResult
	regexErr        error
	priorFailures   []classifiedFailureItem
	priorPending    int
	priorErr        error
	upsertCalls     []UpsertRunAnalysisArgs
	upsertErr       error
	recMetricsCalls []WriteAgentClassificationMetricsArgs
}

func (s *stubRunAnalysisActivities) writeRunRecommendationMetrics(_ context.Context, args WriteAgentClassificationMetricsArgs) (*writeRunRecommendationMetricsResult, error) {
	s.recMetricsCalls = append(s.recMetricsCalls, args)
	return &writeRunRecommendationMetricsResult{}, nil
}

func (s *stubRunAnalysisActivities) runRegexClassification(_ context.Context, _ runRegexClassificationArgs) (*runRegexClassificationResult, error) {
	if s.regexErr != nil {
		return nil, s.regexErr
	}
	if s.regexResult != nil {
		return s.regexResult, nil
	}
	return &runRegexClassificationResult{}, nil
}

func (s *stubRunAnalysisActivities) getClassifiedFailures(_ context.Context, _ getClassifiedFailuresArgs) (*getClassifiedFailuresResult, error) {
	if s.priorErr != nil {
		return nil, s.priorErr
	}
	return &getClassifiedFailuresResult{Failures: s.priorFailures, Pending: s.priorPending}, nil
}

func (s *stubRunAnalysisActivities) upsertRunAnalysis(_ context.Context, args UpsertRunAnalysisArgs) (*upsertRunAnalysisResult, error) {
	s.upsertCalls = append(s.upsertCalls, args)
	if s.upsertErr != nil {
		return nil, s.upsertErr
	}
	return &upsertRunAnalysisResult{}, nil
}

// setupRunAnalysisTestEnv wires the run-analysis workflow with stub activities,
// a stub fan-out child workflow returning fanRes, and stub wfOps returning the
// recommendation script result. The four PRISM flags gate the chain.
func setupRunAnalysisTestEnv(
	t *testing.T,
	master, regex, agent, recommendation bool,
	fanRes AgentClassificationSummaryResult,
	scriptResultMap map[string]any,
) (*testsuite.TestWorkflowEnvironment, *stubRunAnalysisActivities, *stubScreentestWorkflowOps) {
	t.Helper()
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	mockW := worker.NewMockWorker()

	stubActs := &stubRunAnalysisActivities{}
	stubOps := &stubScreentestWorkflowOps{queryResult: scriptResultMap}

	m := &Module{
		tenantWorkflowExecutor: singleTenantWorkflowExecutor(),
		Worker:                 mockW,
		wfOps:                  stubOps,
		config: &ModuleConfig{
			FailureClassificationEnabled:      master,
			FailureClassificationRegexEnabled: regex,
			FailureClassificationAgentEnabled: agent,
			RunRecommendationEnabled:          recommendation,
		},
	}
	m.runRegexClassificationFn = temporalutil.RegisterActivity(mockW, "screentest", "run_regex_classification", stubActs.runRegexClassification, temporalutil.DefaultFastTimeout)
	m.getClassifiedFailuresFn = temporalutil.RegisterActivity(mockW, "screentest", "get_classified_failures", stubActs.getClassifiedFailures, temporalutil.DefaultFastTimeout)
	m.upsertRunAnalysisFn = temporalutil.RegisterActivity(mockW, "screentest", "upsert_run_analysis", stubActs.upsertRunAnalysis, temporalutil.DefaultFastTimeout)
	m.writeRunRecommendationMetricsFn = temporalutil.RegisterActivity(mockW, "screentest", "write_run_recommendation_metrics", stubActs.writeRunRecommendationMetrics, temporalutil.DefaultFastTimeout)

	for name, fn := range map[string]any{
		"screentest/run_regex_classification":         stubActs.runRegexClassification,
		"screentest/get_classified_failures":          stubActs.getClassifiedFailures,
		"screentest/upsert_run_analysis":              stubActs.upsertRunAnalysis,
		"screentest/write_run_recommendation_metrics": stubActs.writeRunRecommendationMetrics,
	} {
		env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}

	// Stub the fan-out child workflow: return the canned summary result rather
	// than running the real fan-out (which needs its own activity stubs).
	stubFanOut := func(_ workflow.Context, _ AgentClassificationFanOutInput) (*AgentClassificationSummaryResult, error) {
		r := fanRes
		return &r, nil
	}
	env.RegisterWorkflowWithOptions(stubFanOut, workflow.RegisterOptions{Name: AgentClassificationFanOutWorkflowName})
	parent := func(ctx workflow.Context, args ScreenTestRunAnalysisArgs) (*ScreenTestRunAnalysisResult, error) {
		return m.ScreenTestRunAnalysisWorkflow(ctx, args)
	}
	env.RegisterWorkflowWithOptions(parent, workflow.RegisterOptions{Name: ScreenTestRunAnalysisWorkflowName})

	return env, stubActs, stubOps
}

func runRunAnalysis(t *testing.T, env *testsuite.TestWorkflowEnvironment, summaryID int64) (*ScreenTestRunAnalysisResult, error) {
	t.Helper()
	env.ExecuteWorkflow(ScreenTestRunAnalysisWorkflowName, ScreenTestRunAnalysisArgs{SummaryID: summaryID})
	if !env.IsWorkflowCompleted() {
		return nil, fmt.Errorf("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		return nil, err
	}
	var res ScreenTestRunAnalysisResult
	if gerr := env.GetWorkflowResult(&res); gerr != nil {
		return nil, gerr
	}
	return &res, nil
}

func TestScreenTestRunAnalysisWorkflow(t *testing.T) {
	t.Run("master off with a sub-flag on: skips, no write", func(t *testing.T) {
		env, stubActs, _ := setupRunAnalysisTestEnv(t, false, true, true, true,
			AgentClassificationSummaryResult{}, nil)
		res, err := runRunAnalysis(t, env, 7)
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if !res.Skipped {
			t.Errorf("Skipped: got false, want true")
		}
		if len(stubActs.upsertCalls) != 0 {
			t.Errorf("upsert calls: got %d, want 0 (master off must not write)", len(stubActs.upsertCalls))
		}
	})

	t.Run("full chain: regex + fan-out classify everything, agent recommends RETEST", func(t *testing.T) {
		env, stubActs, stubOps := setupRunAnalysisTestEnv(t, true, true, true, true,
			AgentClassificationSummaryResult{Classified: 3, CategoryCounts: map[string]int{"software": 3}},
			map[string]any{
				"choice": "RETEST", "description": "all software-side, re-run",
				"iterations_to_choice": int64(3), "tokens_input": int64(1500), "tokens_output": int64(200),
			})
		stubActs.regexResult = &runRegexClassificationResult{Matched: 2, Unmatched: 3}
		res, err := runRunAnalysis(t, env, 7)
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.Status != runAnalysisStatusCompleted || res.Recommendation != RunRecommendationRetest {
			t.Fatalf("result: got status=%q rec=%q, want completed/RETEST", res.Status, res.Recommendation)
		}
		// First upsert stamps running; the last stamps the terminal outcome.
		if stubActs.upsertCalls[0].Status != runAnalysisStatusRunning {
			t.Errorf("first upsert: got status=%q, want running", stubActs.upsertCalls[0].Status)
		}
		last := stubActs.upsertCalls[len(stubActs.upsertCalls)-1]
		if last.Status != runAnalysisStatusCompleted || last.Recommendation != RunRecommendationRetest {
			t.Errorf("terminal upsert: got status=%q rec=%q, want completed/RETEST", last.Status, last.Recommendation)
		}
		if stubOps.queryCalls == 0 {
			t.Errorf("recommendation script was not queried")
		}
		// total=5, gotCategory=2+3=5 -> ratio 0.
		if r := stubOps.dispatchedReq.Args["unclassified_ratio"].(float64); r != 0 {
			t.Errorf("unclassified_ratio: got %v, want 0", r)
		}
		// The recommendation agent's cost is recorded as a run-level metric row.
		if len(stubActs.recMetricsCalls) != 1 {
			t.Fatalf("recMetricsCalls: got %d, want 1", len(stubActs.recMetricsCalls))
		}
		mc := stubActs.recMetricsCalls[0]
		if mc.SummaryID != 7 || mc.TokensInput != 1500 || mc.TokensOutput != 200 || mc.Iterations != 3 {
			t.Errorf("recommendation metrics: got summary=%d in=%d out=%d iters=%d, want 7/1500/200/3",
				mc.SummaryID, mc.TokensInput, mc.TokensOutput, mc.Iterations)
		}
	})

	t.Run("recommendation on with no classifier source: HOLD + flag", func(t *testing.T) {
		env, stubActs, stubOps := setupRunAnalysisTestEnv(t, true, false, false, true,
			AgentClassificationSummaryResult{}, nil)
		res, err := runRunAnalysis(t, env, 7)
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.Recommendation != RunRecommendationHold {
			t.Errorf("recommendation: got %q, want HOLD_FOR_INVESTIGATION", res.Recommendation)
		}
		if stubOps.queryCalls != 0 {
			t.Errorf("script should not run with no classifier source; queryCalls=%d", stubOps.queryCalls)
		}
		last := stubActs.upsertCalls[len(stubActs.upsertCalls)-1]
		if last.Recommendation != RunRecommendationHold || last.StatusReason == "" {
			t.Errorf("terminal upsert: got rec=%q reason=%q, want HOLD + non-empty reason", last.Recommendation, last.StatusReason)
		}
	})

	t.Run("budget_exhausted raises the unclassified ratio passed to the script", func(t *testing.T) {
		// regex: 1 matched + 9 unmatched = 10 total. Fan-out classified 2, the
		// other 7 hit the token budget. gotCategory = 1 + 2 = 3, so the
		// unclassified ratio is (10-3)/10 = 0.7 — budget_exhausted is counted in
		// the numerator even though it is not a category-bearing state.
		env, stubActs, stubOps := setupRunAnalysisTestEnv(t, true, true, true, true,
			AgentClassificationSummaryResult{Classified: 2, BudgetExhausted: 7},
			map[string]any{"choice": "HOLD_FOR_INVESTIGATION", "description": "too much unclassified"})
		stubActs.regexResult = &runRegexClassificationResult{Matched: 1, Unmatched: 9}
		res, err := runRunAnalysis(t, env, 7)
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.Recommendation != RunRecommendationHold {
			t.Errorf("recommendation: got %q, want HOLD", res.Recommendation)
		}
		want := float64(10-3) / float64(10)
		if r := stubOps.dispatchedReq.Args["unclassified_ratio"].(float64); r != want {
			t.Errorf("unclassified_ratio: got %v, want %v (budget_exhausted must count toward unclassified)", r, want)
		}
	})

	t.Run("regex disabled (agent on): HOLD without dispatch — regex is the only failure source", func(t *testing.T) {
		// The agent fan-out can only classify rows the regex step left as
		// regex_unmatched, so regex off means nothing is classified regardless of
		// the agent flag. The workflow must HOLD + flag it, not run the agent.
		env, stubActs, stubOps := setupRunAnalysisTestEnv(t, true, false, true, true,
			AgentClassificationSummaryResult{}, nil)
		res, err := runRunAnalysis(t, env, 7)
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.Recommendation != RunRecommendationHold {
			t.Errorf("recommendation: got %q, want HOLD (regex off)", res.Recommendation)
		}
		if stubOps.queryCalls != 0 {
			t.Errorf("recommendation script dispatched with regex off; queryCalls=%d", stubOps.queryCalls)
		}
		last := stubActs.upsertCalls[len(stubActs.upsertCalls)-1]
		if last.Recommendation != RunRecommendationHold || last.StatusReason == "" {
			t.Errorf("terminal upsert: got rec=%q reason=%q, want HOLD + non-empty reason", last.Recommendation, last.StatusReason)
		}
	})

	t.Run("zero-failure run with no failure rows completes without a recommendation", func(t *testing.T) {
		env, stubActs, stubOps := setupRunAnalysisTestEnv(t, true, true, true, true,
			AgentClassificationSummaryResult{}, nil)
		// regexResult defaults to {0,0}, fanRes is empty, and priorFailures is
		// empty -> the run genuinely has nothing to classify.
		res, err := runRunAnalysis(t, env, 7)
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.Recommendation != "" {
			t.Errorf("recommendation: got %q, want none (no failure rows)", res.Recommendation)
		}
		if stubOps.queryCalls != 0 {
			t.Errorf("script dispatched with nothing to classify; queryCalls=%d", stubOps.queryCalls)
		}
		last := stubActs.upsertCalls[len(stubActs.upsertCalls)-1]
		if last.Status != runAnalysisStatusCompleted || last.Recommendation != "" {
			t.Errorf("terminal upsert: got %q/%q, want completed with no recommendation", last.Status, last.Recommendation)
		}
		if last.StatusReason != "nothing to analyze — no failure details were recorded for the non-passing tests (e.g. they errored: harness crash, unreachable node)" {
			t.Errorf("status reason: got %q", last.StatusReason)
		}
	})

	t.Run("crash-retry with classified failures produces a verdict", func(t *testing.T) {
		env, stubActs, stubOps := setupRunAnalysisTestEnv(t, true, true, true, true,
			AgentClassificationSummaryResult{},
			map[string]any{
				"choice": "RETEST", "description": "all self-recovering, re-run",
				"iterations_to_choice": int64(2), "tokens_input": int64(100), "tokens_output": int64(50),
			})
		// This run's classifiers see zero (regexResult {0,0}), but the DB holds
		// three settled outcomes from the earlier attempt.
		cat := "infrastructure"
		stubActs.priorFailures = []classifiedFailureItem{
			{FailureID: 1, ClassificationCategory: &cat},
			{FailureID: 2, ClassificationCategory: &cat},
			{FailureID: 3, ClassificationCategory: &cat},
		}
		res, err := runRunAnalysis(t, env, 7)
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.Status != runAnalysisStatusCompleted || res.Recommendation != RunRecommendationRetest {
			t.Fatalf("result: got status=%q rec=%q, want completed/RETEST", res.Status, res.Recommendation)
		}
		if stubOps.queryCalls == 0 {
			t.Fatal("recommendation script was not dispatched for the retry")
		}
		if got := stubOps.dispatchedReq.Args["total_failures"].(int); got != 3 {
			t.Errorf("total_failures: got %d, want 3", got)
		}
		if got := stubOps.dispatchedReq.Args["classified_count"].(int); got != 3 {
			t.Errorf("classified_count: got %d, want 3", got)
		}
		if r := stubOps.dispatchedReq.Args["unclassified_ratio"].(float64); r != 0 {
			t.Errorf("unclassified_ratio: got %v, want 0", r)
		}
	})

	t.Run("crash-retry counts pending failures as unclassified", func(t *testing.T) {
		env, stubActs, stubOps := setupRunAnalysisTestEnv(t, true, true, true, true,
			AgentClassificationSummaryResult{},
			map[string]any{
				"choice": "HOLD_FOR_INVESTIGATION", "description": "large unclassified share",
				"iterations_to_choice": int64(2), "tokens_input": int64(100), "tokens_output": int64(50),
			})
		// A retry must see the same picture the first attempt did: 60 settled
		// and categorized failures plus 40 budget-exhausted ones — a 0.4
		// unclassified ratio over 100 failures, not 0 over 60.
		cat := "infrastructure"
		var settled []classifiedFailureItem
		for i := int64(1); i <= 60; i++ {
			settled = append(settled, classifiedFailureItem{FailureID: i, ClassificationCategory: &cat})
		}
		stubActs.priorFailures = settled
		stubActs.priorPending = 40
		if _, err := runRunAnalysis(t, env, 7); err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if got := stubOps.dispatchedReq.Args["total_failures"].(int); got != 100 {
			t.Errorf("total_failures: got %d, want 100", got)
		}
		if got := stubOps.dispatchedReq.Args["classified_count"].(int); got != 60 {
			t.Errorf("classified_count: got %d, want 60", got)
		}
		if r := stubOps.dispatchedReq.Args["unclassified_ratio"].(float64); r != 0.4 {
			t.Errorf("unclassified_ratio: got %v, want 0.4", r)
		}
	})

	t.Run("classified-failures read failure marks the analysis failed", func(t *testing.T) {
		env, stubActs, _ := setupRunAnalysisTestEnv(t, true, true, true, true,
			AgentClassificationSummaryResult{}, nil)
		stubActs.priorErr = temporal.NewNonRetryableApplicationError("db down", "TestFailure", nil)
		if _, err := runRunAnalysis(t, env, 7); err == nil {
			t.Fatal("want workflow error when the classified-failures read fails")
		}
		last := stubActs.upsertCalls[len(stubActs.upsertCalls)-1]
		if last.Status != runAnalysisStatusFailed {
			t.Errorf("terminal upsert: got status=%q, want failed", last.Status)
		}
	})

	t.Run("recommendation off, classifiers on: completes without a recommendation", func(t *testing.T) {
		env, stubActs, stubOps := setupRunAnalysisTestEnv(t, true, true, true, false,
			AgentClassificationSummaryResult{Classified: 3}, nil)
		stubActs.regexResult = &runRegexClassificationResult{Matched: 2, Unmatched: 3}
		res, err := runRunAnalysis(t, env, 7)
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.Recommendation != "" {
			t.Errorf("recommendation: got %q, want empty (recommendation disabled)", res.Recommendation)
		}
		if stubOps.queryCalls != 0 {
			t.Errorf("script dispatched with recommendation disabled; queryCalls=%d", stubOps.queryCalls)
		}
		last := stubActs.upsertCalls[len(stubActs.upsertCalls)-1]
		if last.Status != runAnalysisStatusCompleted || last.Recommendation != "" {
			t.Errorf("terminal upsert: got %q/%q, want completed/empty", last.Status, last.Recommendation)
		}
	})

	t.Run("script dispatch error aborts via failRunAnalysis (status=failed, error propagated)", func(t *testing.T) {
		env, stubActs, stubOps := setupRunAnalysisTestEnv(t, true, true, true, true,
			AgentClassificationSummaryResult{Classified: 3}, nil)
		stubActs.regexResult = &runRegexClassificationResult{Matched: 2, Unmatched: 3}
		stubOps.dispatchErr = errors.New("dispatch boom")
		_, err := runRunAnalysis(t, env, 7)
		if err == nil {
			t.Fatal("expected workflow error from dispatch failure, got nil")
		}
		last := stubActs.upsertCalls[len(stubActs.upsertCalls)-1]
		if last.Status != runAnalysisStatusFailed || last.StatusReason == "" {
			t.Errorf("terminal upsert: got %q/reason=%q, want failed + non-empty reason", last.Status, last.StatusReason)
		}
	})

	t.Run("script error records status=failed and skips the cost metrics", func(t *testing.T) {
		env, stubActs, stubOps := setupRunAnalysisTestEnv(t, true, true, true, true,
			AgentClassificationSummaryResult{Classified: 3}, nil)
		stubActs.regexResult = &runRegexClassificationResult{Matched: 2, Unmatched: 3}
		stubOps.scriptErr = errors.New("script crashed")
		res, err := runRunAnalysis(t, env, 7)
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.Status != runAnalysisStatusFailed {
			t.Errorf("status: got %q, want failed", res.Status)
		}
		if len(stubActs.recMetricsCalls) != 0 {
			t.Errorf("recMetricsCalls: got %d, want 0 (no cost row on script error)", len(stubActs.recMetricsCalls))
		}
	})
}
