// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalindexer

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/indexer"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/pgxstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
)

func TestTemporalStore_GetRunsToIndex(t *testing.T) {
	ctx := context.Background()
	ts := newTestTemporalStore(t, "test_workflow_type")

	now := time.Now()
	oneHourAgo := now.Add(-time.Hour)
	analyzedAt := now.Add(-10 * time.Minute)

	runs := []*indexer.IndexerRun{
		// RUNNING, never analyzed — should be included
		{
			WorkflowID:   "wf-running",
			RunID:        "run-1",
			WorkflowType: "test_workflow_type",
			StartedAt:    oneHourAgo,
			Status:       "RUNNING",
		},
		// COMPLETED, completed_at after last_analyzed_at — should be included
		{
			WorkflowID:     "wf-completed-stale",
			RunID:          "run-2",
			WorkflowType:   "test_workflow_type",
			StartedAt:      oneHourAgo,
			Status:         "COMPLETED",
			CompletedAt:    timePtr(now.Add(-5 * time.Minute)),
			LastAnalyzedAt: &analyzedAt,
		},
		// COMPLETED, last_analyzed_at after completed_at — should NOT be included
		{
			WorkflowID:     "wf-completed-fresh",
			RunID:          "run-3",
			WorkflowType:   "test_workflow_type",
			StartedAt:      oneHourAgo,
			Status:         "COMPLETED",
			CompletedAt:    timePtr(now.Add(-30 * time.Minute)),
			LastAnalyzedAt: timePtr(now.Add(-5 * time.Minute)),
		},
	}

	for _, r := range runs {
		if err := insertTestTemporalRun(ctx, ts, r); err != nil {
			t.Fatalf("insertTestTemporalRun %s: %v", r.WorkflowID, err)
		}
	}

	got, err := ts.GetRunsToIndex(ctx, 100, time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatalf("GetRunsToIndex: %v", err)
	}

	selected := make(map[string]bool)
	for _, r := range got {
		selected[r.WorkflowID] = true
	}

	cases := []struct {
		id     string
		want   bool
		reason string
	}{
		{"wf-running", true, "RUNNING never analyzed should be selected"},
		{"wf-completed-stale", true, "COMPLETED with stale analysis should be selected"},
		{"wf-completed-fresh", false, "COMPLETED already analyzed should not be selected"},
	}
	for _, c := range cases {
		if selected[c.id] != c.want {
			if c.want {
				t.Errorf("%s was not selected: %s", c.id, c.reason)
			} else {
				t.Errorf("%s was selected: %s", c.id, c.reason)
			}
		}
	}
}

func TestTemporalWorkflowIndexerReusesRunningCooldownCutoffAcrossWorkflowTypes(t *testing.T) {
	const batchSize = 7
	cutoff := time.Date(2026, time.July, 14, 12, 0, 0, 0, time.UTC)
	var firstReceived []indexer.IndexBatchActivityArgs
	firstIndexBatch := func(_ context.Context, args indexer.IndexBatchActivityArgs) (*indexer.IndexBatchActivityResult, error) {
		firstReceived = append(firstReceived, args)
		return &indexer.IndexBatchActivityResult{RunningCooldownCutoff: &cutoff}, nil
	}
	var secondReceived []indexer.IndexBatchActivityArgs
	secondIndexBatch := func(_ context.Context, args indexer.IndexBatchActivityArgs) (*indexer.IndexBatchActivityResult, error) {
		secondReceived = append(secondReceived, args)
		if len(secondReceived) == 1 {
			return &indexer.IndexBatchActivityResult{ProcessedCount: 1}, nil
		}
		return &indexer.IndexBatchActivityResult{}, nil
	}

	twi := &TemporalWorkflowIndexer{
		batchFns: []temporalutil.ExecuteActivityFunc[indexer.IndexBatchActivityArgs, indexer.IndexBatchActivityResult]{
			temporalutil.NewExecuteActivityFunc(
				"temporal-indexer-test", "first", firstIndexBatch, temporalutil.DefaultFastTimeout,
			),
			temporalutil.NewExecuteActivityFunc(
				"temporal-indexer-test", "second", secondIndexBatch, temporalutil.DefaultFastTimeout,
			),
		},
	}
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(firstIndexBatch, activity.RegisterOptions{Name: "temporal-indexer-test/first"})
	env.RegisterActivityWithOptions(secondIndexBatch, activity.RegisterOptions{Name: "temporal-indexer-test/second"})
	env.RegisterWorkflow(twi.IndexerWorkflow)
	env.ExecuteWorkflow(twi.IndexerWorkflow, indexer.IndexBatchArgs{BatchSize: batchSize, MaxBatches: 2})

	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("IndexerWorkflow failed: %v", err)
	}
	if len(firstReceived) != 1 {
		t.Fatalf("first workflow type activity calls = %d, want 1", len(firstReceived))
	}
	if firstReceived[0].BatchSize != batchSize {
		t.Fatalf("first workflow type BatchSize = %d, want %d", firstReceived[0].BatchSize, batchSize)
	}
	if firstReceived[0].RunningCooldownCutoff != nil {
		t.Fatalf("first workflow type first cutoff = %v, want nil", firstReceived[0].RunningCooldownCutoff)
	}
	if len(secondReceived) != 2 {
		t.Fatalf("second workflow type activity calls = %d, want 2", len(secondReceived))
	}
	for i, args := range secondReceived {
		if args.RunningCooldownCutoff == nil || !args.RunningCooldownCutoff.Equal(cutoff) {
			t.Fatalf("second workflow type call %d cutoff = %v, want %v", i+1, args.RunningCooldownCutoff, cutoff)
		}
	}

	var result indexer.IndexBatchResult
	if err := env.GetWorkflowResult(&result); err != nil {
		t.Fatalf("GetWorkflowResult: %v", err)
	}
	if result.ProcessedCount != 1 {
		t.Errorf("ProcessedCount = %d, want 1", result.ProcessedCount)
	}
}

func TestTemporalStore_GetRunsToIndex_WorkflowTypeIsolation(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	mainStore, _, err := pgxstore.NewPGXStore(ctx, pool.Config().ConnString(), nil, slog.Default())
	if err != nil {
		t.Fatalf("failed to create main store: %v", err)
	}

	tsA := NewTemporalStore(mainStore, pool, "type_a")
	tsB := NewTemporalStore(mainStore, pool, "type_b")

	runA := &indexer.IndexerRun{
		WorkflowID:   "wf-type-a",
		RunID:        "run-1",
		WorkflowType: "type_a",
		StartedAt:    time.Now().Add(-time.Hour),
		Status:       "RUNNING",
	}
	runB := &indexer.IndexerRun{
		WorkflowID:   "wf-type-b",
		RunID:        "run-1",
		WorkflowType: "type_b",
		StartedAt:    time.Now().Add(-time.Hour),
		Status:       "RUNNING",
	}

	if insertErr := insertTestTemporalRun(ctx, tsA, runA); insertErr != nil {
		t.Fatalf("insertTestTemporalRun (A): %v", insertErr)
	}
	if insertErr := insertTestTemporalRun(ctx, tsB, runB); insertErr != nil {
		t.Fatalf("insertTestTemporalRun (B): %v", insertErr)
	}

	gotsA, errA := tsA.GetRunsToIndex(ctx, 100, time.Now().Add(-time.Minute))
	if errA != nil {
		t.Fatalf("GetRunsToIndex (A): %v", errA)
	}
	for _, r := range gotsA {
		if r.WorkflowID == runB.WorkflowID {
			t.Error("store for type_a returned the type_b run")
		}
	}

	gotsB, errB := tsB.GetRunsToIndex(ctx, 100, time.Now().Add(-time.Minute))
	if errB != nil {
		t.Fatalf("GetRunsToIndex (B): %v", errB)
	}
	for _, r := range gotsB {
		if r.WorkflowID == runA.WorkflowID {
			t.Error("store for type_b returned the type_a run")
		}
	}
}

func TestTemporalStore_GetRunsToIndex_ExpiredRuns(t *testing.T) {
	ctx := context.Background()
	ts := newTestTemporalStore(t, "test_workflow_type")

	now := time.Now()
	analyzedRecently := now.Add(-5 * time.Minute)
	analyzedLongAgo := now.Add(-50 * time.Minute)

	runs := []*indexer.IndexerRun{
		// RUNNING + "not found" error + max retries → selected
		{
			WorkflowID:      "wf-running-notfound",
			RunID:           "run-1",
			WorkflowType:    "test_workflow_type",
			StartedAt:       now.Add(-30 * time.Minute),
			Status:          "RUNNING",
			IndexingError:   stringPtr("workflow execution not found"),
			IndexingRetries: indexer.MaxRetryAttempts,
			LastAnalyzedAt:  &analyzedRecently,
		},
		// TERMINATED + "not found" + completed_at > last_analyzed_at → selected
		{
			WorkflowID:      "wf-terminated-notfound",
			RunID:           "run-2",
			WorkflowType:    "test_workflow_type",
			StartedAt:       now.Add(-60 * time.Minute),
			Status:          "TERMINATED",
			CompletedAt:     timePtr(now.Add(-10 * time.Minute)),
			LastAnalyzedAt:  &analyzedLongAgo,
			IndexingError:   stringPtr("workflow execution not found"),
			IndexingRetries: indexer.MaxRetryAttempts,
		},
		// RUNNING + other error + max retries → not selected
		{
			WorkflowID:      "wf-running-othererr",
			RunID:           "run-3",
			WorkflowType:    "test_workflow_type",
			StartedAt:       now.Add(-25 * time.Minute),
			Status:          "RUNNING",
			IndexingError:   stringPtr("connection timeout"),
			IndexingRetries: indexer.MaxRetryAttempts,
			LastAnalyzedAt:  &analyzedRecently,
		},
		// TERMINATED + "not found" + already analyzed after completion → not selected
		{
			WorkflowID:      "wf-terminated-analyzed",
			RunID:           "run-4",
			WorkflowType:    "test_workflow_type",
			StartedAt:       now.Add(-60 * time.Minute),
			Status:          "TERMINATED",
			CompletedAt:     timePtr(now.Add(-50 * time.Minute)),
			LastAnalyzedAt:  &analyzedRecently,
			IndexingError:   stringPtr("workflow execution not found"),
			IndexingRetries: indexer.MaxRetryAttempts,
		},
	}

	for _, r := range runs {
		if err := insertTestTemporalRun(ctx, ts, r); err != nil {
			t.Fatalf("insertTestTemporalRun %s: %v", r.WorkflowID, err)
		}
	}

	got, err := ts.GetRunsToIndex(ctx, 100, time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatalf("GetRunsToIndex: %v", err)
	}

	selected := make(map[string]bool)
	for _, r := range got {
		selected[r.WorkflowID] = true
	}

	cases := []struct {
		id     string
		want   bool
		reason string
	}{
		{"wf-running-notfound", true, "RUNNING + not found + max retries should be selected"},
		{"wf-terminated-notfound", true, "TERMINATED + not found + stale analysis should be selected"},
		{"wf-running-othererr", false, "RUNNING + other error + max retries should not be selected"},
		{"wf-terminated-analyzed", false, "TERMINATED + not found + analyzed after completion should not be selected"},
	}
	for _, c := range cases {
		if selected[c.id] != c.want {
			if c.want {
				t.Errorf("%s was not selected: %s", c.id, c.reason)
			} else {
				t.Errorf("%s was selected: %s", c.id, c.reason)
			}
		}
	}
}

func TestTemporalGetRunsToIndexTerminalStatuses(t *testing.T) {
	ctx := context.Background()
	ts := newTestTemporalStore(t, "test_workflow_type")

	now := time.Now()
	oneHourAgo := now.Add(-time.Hour)
	twoHoursAgo := now.Add(-2 * time.Hour)

	type tc struct {
		workflowID   string
		status       string
		completedAt  *time.Time
		lastAnalyzed *time.Time
		wantSelected bool
	}

	var cases []tc
	for _, status := range []string{"FAILED", "TERMINATED", "TIMED_OUT", "CANCELED", "CONTINUED_AS_NEW"} {
		cases = append(cases,
			tc{
				workflowID:   "wf-" + status + "-stale",
				status:       status,
				completedAt:  timePtr(oneHourAgo),
				lastAnalyzed: &twoHoursAgo,
				wantSelected: true,
			},
			tc{
				workflowID:   "wf-" + status + "-fresh",
				status:       status,
				completedAt:  timePtr(twoHoursAgo),
				lastAnalyzed: &oneHourAgo,
				wantSelected: false,
			},
		)
	}

	for _, c := range cases {
		run := &indexer.IndexerRun{
			WorkflowID:     c.workflowID,
			RunID:          "run-1",
			WorkflowType:   "test_workflow_type",
			StartedAt:      twoHoursAgo,
			Status:         c.status,
			CompletedAt:    c.completedAt,
			LastAnalyzedAt: c.lastAnalyzed,
		}
		if err := insertTestTemporalRun(ctx, ts, run); err != nil {
			t.Fatalf("insertTestTemporalRun %s: %v", c.workflowID, err)
		}
	}

	got, err := ts.GetRunsToIndex(ctx, 100, time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatalf("GetRunsToIndex: %v", err)
	}

	selected := make(map[string]bool)
	for _, r := range got {
		selected[r.WorkflowID] = true
	}

	for _, c := range cases {
		if selected[c.workflowID] != c.wantSelected {
			if c.wantSelected {
				t.Errorf("%s (%s, completed_at > last_analyzed_at) was not selected", c.workflowID, c.status)
			} else {
				t.Errorf("%s (%s, last_analyzed_at > completed_at) was selected", c.workflowID, c.status)
			}
		}
	}
}

func TestTemporalGetRunsToIndexEdgeCases(t *testing.T) {
	ctx := context.Background()

	t.Run("empty_database", func(t *testing.T) {
		ts := newTestTemporalStore(t, "test_workflow_type")
		got, err := ts.GetRunsToIndex(ctx, 10, time.Now().Add(-time.Minute))
		if err != nil {
			t.Fatalf("GetRunsToIndex: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("expected 0 results, got %d", len(got))
		}
	})

	t.Run("zero_limit", func(t *testing.T) {
		ts := newTestTemporalStore(t, "test_workflow_type")
		run := &indexer.IndexerRun{
			WorkflowID:   "wf-zero",
			RunID:        "run-1",
			WorkflowType: "test_workflow_type",
			StartedAt:    time.Now().Add(-time.Hour),
			Status:       "RUNNING",
		}
		if err := insertTestTemporalRun(ctx, ts, run); err != nil {
			t.Fatalf("insertTestTemporalRun: %v", err)
		}
		got, err := ts.GetRunsToIndex(ctx, 0, time.Now().Add(-time.Minute))
		if err != nil {
			t.Fatalf("GetRunsToIndex: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("expected 0 results with zero limit, got %d", len(got))
		}
	})

	t.Run("retries_exhausted_excluded", func(t *testing.T) {
		ts := newTestTemporalStore(t, "test_workflow_type")
		run := &indexer.IndexerRun{
			WorkflowID:      "wf-exhausted",
			RunID:           "run-1",
			WorkflowType:    "test_workflow_type",
			StartedAt:       time.Now().Add(-time.Hour),
			Status:          "RUNNING",
			IndexingError:   stringPtr("connection timeout"),
			IndexingRetries: indexer.MaxRetryAttempts,
		}
		if err := insertTestTemporalRun(ctx, ts, run); err != nil {
			t.Fatalf("insertTestTemporalRun: %v", err)
		}
		got, err := ts.GetRunsToIndex(ctx, 10, time.Now().Add(-time.Minute))
		if err != nil {
			t.Fatalf("GetRunsToIndex: %v", err)
		}
		for _, r := range got {
			if r.WorkflowID == run.WorkflowID {
				t.Error("RUNNING run with non-not-found error at max retries should not be returned")
			}
		}
	})

	t.Run("limit_respected", func(t *testing.T) {
		ts := newTestTemporalStore(t, "test_workflow_type")
		for i := 0; i < 5; i++ {
			run := &indexer.IndexerRun{
				WorkflowID:   fmt.Sprintf("wf-limit-%d", i),
				RunID:        "run-1",
				WorkflowType: "test_workflow_type",
				StartedAt:    time.Now().Add(-time.Hour),
				Status:       "RUNNING",
			}
			if err := insertTestTemporalRun(ctx, ts, run); err != nil {
				t.Fatalf("insertTestTemporalRun %d: %v", i, err)
			}
		}
		got, err := ts.GetRunsToIndex(ctx, 3, time.Now().Add(-time.Minute))
		if err != nil {
			t.Fatalf("GetRunsToIndex: %v", err)
		}
		if len(got) != 3 {
			t.Errorf("expected exactly 3 results, got %d", len(got))
		}
	})
}
