// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"fmt"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

func singleTenantWorkflowExecutor() *workflowexec.TenantExecutor {
	return workflowexec.NewTenantExecutor(workflowexec.ModeSingle)
}

func TestResolveFanOutConcurrency(t *testing.T) {
	tests := []struct {
		name        string
		maxParallel int
		n           int
		want        int
	}{
		{"empty set yields zero", 0, 0, 0},
		{"explicit under cap honored", 10, 100, 10},
		{"explicit over cap clamped", 50, 100, fanOutHardConcurrencyCap},
		{"auto small floors at min", 0, 3, fanOutMinConcurrency},
		{"auto single floors at min", 0, 1, fanOutMinConcurrency},
		{"auto mid uses ceil(n/4)", 0, 40, 10},
		{"auto large clamps to cap", 0, 200, fanOutHardConcurrencyCap},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveFanOutConcurrency(tt.maxParallel, tt.n); got != tt.want {
				t.Errorf("resolveFanOutConcurrency(%d, %d) = %d, want %d", tt.maxParallel, tt.n, got, tt.want)
			}
		})
	}
}

func TestChildWorkflowID(t *testing.T) {
	if got := childWorkflowID(AgentClassificationModeProduction, 42); got != "agent-classification-42" {
		t.Errorf("production: got %q, want agent-classification-42", got)
	}
	if got := childWorkflowID(AgentClassificationModeShadow, 42); got != "agent-classification-shadow-42" {
		t.Errorf("shadow: got %q, want agent-classification-shadow-42", got)
	}
}

// setupFanOutTestEnv builds a TestWorkflowEnvironment wiring the fan-out workflow,
// the real per-failure child workflow, and stub activities + wfOps. The child
// runs for real against the stubs, so the fan-out's dispatch/aggregation paths
// are exercised end-to-end. agentEnabled / shadowEnabled set the gating flags.
func setupFanOutTestEnv(t *testing.T, agentEnabled, shadowEnabled bool) (*testsuite.TestWorkflowEnvironment, *stubAgentClassificationActivities) {
	t.Helper()
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	mockW := worker.NewMockWorker()

	stubActs := &stubAgentClassificationActivities{
		lockAcquired:   true,
		failureDetails: &getFailureDetailsResult{FailureID: 42, TestName: "multinccl", Hostname: "node-A", SummaryID: 7, CreatedAt: time.Now()},
	}
	stubOps := &stubScreentestWorkflowOps{
		queryResult: map[string]any{
			"choice":                 "GPU",
			"iterations_to_choice":   int64(2),
			"max_iterations_reached": false,
			"tokens_input":           int64(1000),
			"tokens_output":          int64(100),
		},
	}

	metrics, err := InitScreenTestMetrics("test-datacenter")
	if err != nil {
		t.Fatalf("InitScreenTestMetrics: %v", err)
	}

	m := &Module{
		tenantWorkflowExecutor: singleTenantWorkflowExecutor(),
		Worker:                 mockW,
		wfOps:                  stubOps,
		metrics:                metrics,
		config: &ModuleConfig{
			FailureClassificationAgentEnabled:      agentEnabled,
			FailureClassificationShadowModeEnabled: shadowEnabled,
		},
	}

	m.acquireAgentLockFn = temporalutil.RegisterActivity(mockW, "screentest", "acquire_agent_lock", stubActs.acquireAgentLock, temporalutil.DefaultFastTimeout)
	m.getFailureDetailsFn = temporalutil.RegisterActivity(mockW, "screentest", "get_failure_details", stubActs.getFailureDetails, temporalutil.DefaultFastTimeout)
	m.writeAgentClassificationFn = temporalutil.RegisterActivity(mockW, "screentest", "write_agent_classification", stubActs.writeAgentClassification, temporalutil.DefaultFastTimeout)
	m.writeAgentClassificationMetricsFn = temporalutil.RegisterActivity(mockW, "screentest", "write_agent_classification_metrics", stubActs.writeAgentClassificationMetrics, temporalutil.DefaultFastTimeout)
	m.writeShadowClassificationFn = temporalutil.RegisterActivity(mockW, "screentest", "write_shadow_classification", stubActs.writeShadowClassification, temporalutil.DefaultFastTimeout)
	m.getFailuresByStateFn = temporalutil.RegisterActivity(mockW, "screentest", "get_failures_by_state", stubActs.getFailuresByState, temporalutil.DefaultFastTimeout)
	m.markUnprocessedFailureTerminalFn = temporalutil.RegisterActivity(mockW, "screentest", "mark_unprocessed_failure_terminal", stubActs.markUnprocessedFailureTerminal, temporalutil.DefaultFastTimeout)
	m.sumAgentClassificationTokensFn = temporalutil.RegisterActivity(mockW, "screentest", "sum_agent_classification_tokens", stubActs.sumAgentClassificationTokens, temporalutil.DefaultFastTimeout)
	m.getCanonicalCategoryFn = temporalutil.RegisterActivity(mockW, "screentest", "get_canonical_category", stubActs.getCanonicalCategory, temporalutil.DefaultFastTimeout)

	for name, fn := range map[string]any{
		"screentest/acquire_agent_lock":                 stubActs.acquireAgentLock,
		"screentest/get_failure_details":                stubActs.getFailureDetails,
		"screentest/write_agent_classification":         stubActs.writeAgentClassification,
		"screentest/write_agent_classification_metrics": stubActs.writeAgentClassificationMetrics,
		"screentest/write_shadow_classification":        stubActs.writeShadowClassification,
		"screentest/get_failures_by_state":              stubActs.getFailuresByState,
		"screentest/mark_unprocessed_failure_terminal":  stubActs.markUnprocessedFailureTerminal,
		"screentest/sum_agent_classification_tokens":    stubActs.sumAgentClassificationTokens,
		"screentest/get_canonical_category":             stubActs.getCanonicalCategory,
	} {
		env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}

	env.RegisterWorkflowWithOptions(m.RunAgentClassificationWorkflow, workflow.RegisterOptions{Name: AgentClassificationWorkflowName})
	parent := func(ctx workflow.Context, input AgentClassificationFanOutInput) (*AgentClassificationSummaryResult, error) {
		return m.AgentClassificationFanOutWorkflow(ctx, input)
	}
	env.RegisterWorkflowWithOptions(parent, workflow.RegisterOptions{Name: AgentClassificationFanOutWorkflowName})

	return env, stubActs
}

func runFanOut(t *testing.T, env *testsuite.TestWorkflowEnvironment, input AgentClassificationFanOutInput) (*AgentClassificationSummaryResult, error) {
	t.Helper()
	env.ExecuteWorkflow(AgentClassificationFanOutWorkflowName, input)
	if !env.IsWorkflowCompleted() {
		return nil, fmt.Errorf("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		return nil, err
	}
	var res AgentClassificationSummaryResult
	if gerr := env.GetWorkflowResult(&res); gerr != nil {
		return nil, gerr
	}
	return &res, nil
}

func TestAgentClassificationFanOutWorkflow(t *testing.T) {
	t.Run("agent disabled: returns zeroed result without fetching", func(t *testing.T) {
		env, stubActs := setupFanOutTestEnv(t, false, false)
		stubActs.unmatchedIDs = []int64{1, 2, 3}
		res, err := runFanOut(t, env, AgentClassificationFanOutInput{SummaryID: 7})
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.Classified != 0 || res.Errored != 0 || res.Capped != 0 || res.BudgetExhausted != 0 {
			t.Errorf("disabled gate: got %+v, want all zero", res)
		}
	})

	t.Run("happy path: all regex_unmatched classified", func(t *testing.T) {
		env, stubActs := setupFanOutTestEnv(t, true, false)
		stubActs.unmatchedIDs = []int64{1, 2, 3}
		res, err := runFanOut(t, env, AgentClassificationFanOutInput{SummaryID: 7, MaxParallel: 2})
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.Classified != 3 {
			t.Errorf("classified: got %d, want 3", res.Classified)
		}
		if res.CategoryCounts["GPU"] != 3 {
			t.Errorf("category GPU: got %d, want 3", res.CategoryCounts["GPU"])
		}
		if len(stubActs.markCalls) != 0 {
			t.Errorf("mark calls: got %d, want 0 (nothing capped/budgeted)", len(stubActs.markCalls))
		}
	})

	t.Run("circuit breaker: failures beyond MaxFailures capped", func(t *testing.T) {
		env, stubActs := setupFanOutTestEnv(t, true, false)
		stubActs.unmatchedIDs = []int64{1, 2, 3}
		res, err := runFanOut(t, env, AgentClassificationFanOutInput{SummaryID: 7, MaxParallel: 2, MaxFailures: 2})
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.Capped != 1 {
			t.Errorf("capped: got %d, want 1", res.Capped)
		}
		if res.Classified != 2 {
			t.Errorf("classified: got %d, want 2", res.Classified)
		}
		if len(stubActs.markCalls) != 1 || stubActs.markCalls[0].State != "agent_capped" {
			t.Errorf("mark calls: got %+v, want one agent_capped", stubActs.markCalls)
		}
	})

	t.Run("circuit breaker at MaxFailures=1 caps all but one", func(t *testing.T) {
		// Matches the techspec test plan: "circuit breaker tested with max_failures = 1".
		env, stubActs := setupFanOutTestEnv(t, true, false)
		stubActs.unmatchedIDs = []int64{1, 2, 3}
		res, err := runFanOut(t, env, AgentClassificationFanOutInput{SummaryID: 7, MaxParallel: 2, MaxFailures: 1})
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.Classified != 1 {
			t.Errorf("classified: got %d, want 1", res.Classified)
		}
		if res.Capped != 2 {
			t.Errorf("capped: got %d, want 2", res.Capped)
		}
	})

	t.Run("budget exhausted: remaining marked budget_exhausted", func(t *testing.T) {
		env, stubActs := setupFanOutTestEnv(t, true, false)
		stubActs.unmatchedIDs = []int64{1, 2, 3}
		stubActs.summaryTokens = agentClassificationPerRunTokenBudget // already at budget
		res, err := runFanOut(t, env, AgentClassificationFanOutInput{SummaryID: 7, MaxParallel: 2})
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.BudgetExhausted != 3 {
			t.Errorf("budget_exhausted: got %d, want 3", res.BudgetExhausted)
		}
		if res.Classified != 0 {
			t.Errorf("classified: got %d, want 0 (budget exhausted before dispatch)", res.Classified)
		}
		for _, mc := range stubActs.markCalls {
			if mc.State != "budget_exhausted" {
				t.Errorf("budget mark state: got %q, want budget_exhausted", mc.State)
			}
		}
	})

	t.Run("shadow mode: regex_matched classified into shadow buckets", func(t *testing.T) {
		env, stubActs := setupFanOutTestEnv(t, true, true)
		stubActs.unmatchedIDs = []int64{1, 2}
		stubActs.matchedIDs = []int64{10, 11}
		res, err := runFanOut(t, env, AgentClassificationFanOutInput{SummaryID: 7, MaxParallel: 2})
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.Classified != 2 {
			t.Errorf("classified: got %d, want 2", res.Classified)
		}
		if res.ShadowClassified != 2 {
			t.Errorf("shadow_classified: got %d, want 2", res.ShadowClassified)
		}
		if len(stubActs.shadowWriteCalls) != 2 {
			t.Errorf("shadow write calls: got %d, want 2", len(stubActs.shadowWriteCalls))
		}
	})

	t.Run("empty: no regex_unmatched failures returns immediately", func(t *testing.T) {
		env, stubActs := setupFanOutTestEnv(t, true, false)
		stubActs.unmatchedIDs = nil
		res, err := runFanOut(t, env, AgentClassificationFanOutInput{SummaryID: 7})
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.Classified != 0 || res.Errored != 0 || res.Capped != 0 {
			t.Errorf("empty set: got %+v, want all zero", res)
		}
	})

	t.Run("already_claimed resolves to canonical category", func(t *testing.T) {
		env, stubActs := setupFanOutTestEnv(t, true, false)
		stubActs.lockAcquired = false // every child short-circuits already_claimed
		stubActs.canonicalCategory = "network"
		stubActs.unmatchedIDs = []int64{1, 2}
		res, err := runFanOut(t, env, AgentClassificationFanOutInput{SummaryID: 7, MaxParallel: 2})
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.Classified != 2 {
			t.Errorf("classified (resolved from canonical): got %d, want 2", res.Classified)
		}
		// A lowercase activity result must land in the uppercase bucket.
		if res.CategoryCounts["NETWORK"] != 2 {
			t.Errorf("category NETWORK: got %d, want 2", res.CategoryCounts["NETWORK"])
		}
	})

	t.Run("already_claimed with empty canonical category buckets as errored", func(t *testing.T) {
		env, stubActs := setupFanOutTestEnv(t, true, false)
		stubActs.lockAcquired = false
		stubActs.canonicalCategory = "" // prior execution claimed but never wrote a category
		stubActs.unmatchedIDs = []int64{1, 2}
		res, err := runFanOut(t, env, AgentClassificationFanOutInput{SummaryID: 7, MaxParallel: 2})
		if err != nil {
			t.Fatalf("workflow error: %v", err)
		}
		if res.Classified != 0 {
			t.Errorf("classified: got %d, want 0 (empty canonical is not a classification)", res.Classified)
		}
		if res.Errored != 2 {
			t.Errorf("errored: got %d, want 2", res.Errored)
		}
	})

	t.Run("invalid summary_id rejected", func(t *testing.T) {
		env, _ := setupFanOutTestEnv(t, true, false)
		_, err := runFanOut(t, env, AgentClassificationFanOutInput{SummaryID: 0})
		if err == nil {
			t.Error("got nil error for summary_id=0, want rejection")
		}
	})
}
