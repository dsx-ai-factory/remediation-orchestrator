// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func TestGetFailureDetailsActivity(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)
	store := NewFailureClassificationStore(pool)
	build := func() *screentestActivities {
		return &screentestActivities{module: &Module{
			pool:                pool,
			logger:              logger,
			config:              &ModuleConfig{},
			classificationStore: store,
		}}
	}

	runActivity := func(t *testing.T, sta *screentestActivities, args getFailureDetailsArgs) (*getFailureDetailsResult, error) {
		t.Helper()
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestActivityEnvironment()
		env.RegisterActivity(sta.getFailureDetails)
		val, err := env.ExecuteActivity(sta.getFailureDetails, args)
		if err != nil {
			return nil, err
		}
		var res getFailureDetailsResult
		if err := val.Get(&res); err != nil {
			t.Fatalf("decode result: %v", err)
		}
		return &res, nil
	}

	t.Run("returns full row for existing failure", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
			{state: "", testName: "nvssvt_memtest", testStep: "dgemm", errMsg: "GPU memory error", hostname: "node-1"},
		})
		got, err := runActivity(t, build(), getFailureDetailsArgs{FailureID: ids[0]})
		if err != nil {
			t.Fatalf("activity: %v", err)
		}
		if got.TestName != "nvssvt_memtest" || got.Hostname != "node-1" {
			t.Errorf("got %+v, want nvssvt_memtest/node-1", got)
		}
	})

	t.Run("invalid failureID returns InvalidArgument NonRetryable", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, err := runActivity(t, build(), getFailureDetailsArgs{FailureID: 0})
		if err == nil {
			t.Fatal("expected error for failureID=0")
		}
		var appErr *temporal.ApplicationError
		if !errors.As(err, &appErr) {
			t.Fatalf("expected *temporal.ApplicationError, got %T: %v", err, err)
		}
		if !appErr.NonRetryable() {
			t.Errorf("expected NonRetryable, got retryable: %v", appErr)
		}
		if appErr.Type() != "InvalidArgument" {
			t.Errorf("Type: got %q, want %q", appErr.Type(), "InvalidArgument")
		}
		if !strings.Contains(err.Error(), "invalid failure_id") {
			t.Errorf("error message should describe invalid input: got %q", err.Error())
		}
	})

	t.Run("missing failureID returns NotFound NonRetryable", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, err := runActivity(t, build(), getFailureDetailsArgs{FailureID: 99999})
		if err == nil {
			t.Fatal("expected error for missing failureID")
		}
		var appErr *temporal.ApplicationError
		if !errors.As(err, &appErr) {
			t.Fatalf("expected *temporal.ApplicationError, got %T: %v", err, err)
		}
		if appErr.Type() != "NotFound" {
			t.Errorf("Type: got %q, want %q", appErr.Type(), "NotFound")
		}
	})
}

func TestGetSimilarPastFailuresActivity(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)
	store := NewFailureClassificationStore(pool)
	build := func() *screentestActivities {
		return &screentestActivities{module: &Module{
			pool:                pool,
			logger:              logger,
			config:              &ModuleConfig{},
			classificationStore: store,
		}}
	}

	runSimilar := func(t *testing.T, sta *screentestActivities, args getSimilarPastFailuresArgs) (*getSimilarPastFailuresResult, error) {
		t.Helper()
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestActivityEnvironment()
		env.RegisterActivity(sta.getSimilarPastFailures)
		val, err := env.ExecuteActivity(sta.getSimilarPastFailures, args)
		if err != nil {
			return nil, err
		}
		var res getSimilarPastFailuresResult
		if err := val.Get(&res); err != nil {
			t.Fatalf("decode result: %v", err)
		}
		return &res, nil
	}

	t.Run("returns most-recent-first when 3 corrections seeded", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_ = seedFailuresWithCorrections(t, t.Context(), pool, "multinccl_run", 3,
			[]string{"NETWORK", "NETWORK", "GPU"})
		got, err := runSimilar(t, build(), getSimilarPastFailuresArgs{TestName: "multinccl_run"})
		if err != nil {
			t.Fatalf("activity: %v", err)
		}
		if len(got.Failures) != 3 {
			t.Fatalf("len: got %d, want 3", len(got.Failures))
		}
		// Store-level test (TestGetSimilarPastFailures) covers strict-DESC
		// pairwise + sentinel pin. The activity test asserts the activity
		// preserves the most-recent-first contract end-to-end through the
		// Temporal serialization boundary.
		if got.Failures[0].OperatorCategory != "GPU" {
			t.Errorf("Failures[0] category: got %q, want %q (most recent)", got.Failures[0].OperatorCategory, "GPU")
		}
	})

	t.Run("empty test_name returns empty slice (no error)", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		got, err := runSimilar(t, build(), getSimilarPastFailuresArgs{TestName: ""})
		if err != nil {
			t.Fatalf("activity: %v", err)
		}
		if len(got.Failures) != 0 {
			t.Errorf("expected empty slice, got %d", len(got.Failures))
		}
	})

	t.Run("unknown test_name returns empty slice (no error)", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		got, err := runSimilar(t, build(), getSimilarPastFailuresArgs{TestName: "no_such_test"})
		if err != nil {
			t.Fatalf("activity: %v", err)
		}
		if len(got.Failures) != 0 {
			t.Errorf("expected empty slice for unknown test_name, got %d", len(got.Failures))
		}
	})
}

func TestGetNodeFailureHistoryActivity(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)
	store := NewFailureClassificationStore(pool)
	build := func() *screentestActivities {
		return &screentestActivities{module: &Module{
			pool:                pool,
			logger:              logger,
			config:              &ModuleConfig{},
			classificationStore: store,
		}}
	}

	runHistory := func(t *testing.T, sta *screentestActivities, args getNodeFailureHistoryArgs) (*getNodeFailureHistoryResult, error) {
		t.Helper()
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestActivityEnvironment()
		env.RegisterActivity(sta.getNodeFailureHistory)
		val, err := env.ExecuteActivity(sta.getNodeFailureHistory, args)
		if err != nil {
			return nil, err
		}
		var res getNodeFailureHistoryResult
		if err := val.Get(&res); err != nil {
			t.Fatalf("decode result: %v", err)
		}
		return &res, nil
	}

	t.Run("returns counts and recent failures for hostname with both", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		truncateNodeHistory(t, t.Context(), pool)
		seedNodeHistoryEvents(t, t.Context(), pool, "node-X", "ENTERED_BREAKFIX",
			time.Now().Add(-3*24*time.Hour), 2)
		_, _ = seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
			{state: "", testName: "nccl_t1", errMsg: "boom1", hostname: "node-X"},
		})
		got, err := runHistory(t, build(), getNodeFailureHistoryArgs{Hostname: "node-X", LookbackDays: 30})
		if err != nil {
			t.Fatalf("activity: %v", err)
		}
		if got.BreakfixCount != 2 {
			t.Errorf("BreakfixCount: got %d, want 2", got.BreakfixCount)
		}
		if len(got.RecentFailures) != 1 {
			t.Errorf("RecentFailures: got %d, want 1", len(got.RecentFailures))
		}
	})

	t.Run("all-zero shape when hostname has no events", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		truncateNodeHistory(t, t.Context(), pool)
		got, err := runHistory(t, build(), getNodeFailureHistoryArgs{Hostname: "node-empty", LookbackDays: 30})
		if err != nil {
			t.Fatalf("activity: %v", err)
		}
		if got.BreakfixCount != 0 || got.LastBreakfixAt != nil || len(got.RecentFailures) != 0 {
			t.Errorf("expected all-zero shape, got %+v", got)
		}
	})

	t.Run("empty hostname returns InvalidArgument NonRetryable", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, err := runHistory(t, build(), getNodeFailureHistoryArgs{Hostname: "", LookbackDays: 30})
		if err == nil {
			t.Fatal("expected error for empty hostname")
		}
		var appErr *temporal.ApplicationError
		if !errors.As(err, &appErr) {
			t.Fatalf("expected *temporal.ApplicationError, got %T: %v", err, err)
		}
		if !appErr.NonRetryable() {
			t.Errorf("expected NonRetryable, got retryable: %v", appErr)
		}
		if appErr.Type() != "InvalidArgument" {
			t.Errorf("Type: got %q, want %q", appErr.Type(), "InvalidArgument")
		}
	})

	t.Run("non-positive lookback_days returns InvalidArgument NonRetryable", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		for _, bad := range []int{0, -1, -30} {
			_, err := runHistory(t, build(), getNodeFailureHistoryArgs{Hostname: "node-X", LookbackDays: bad})
			if err == nil {
				t.Fatalf("expected error for lookback_days=%d", bad)
			}
			var appErr *temporal.ApplicationError
			if !errors.As(err, &appErr) {
				t.Fatalf("lookback_days=%d: expected *temporal.ApplicationError, got %T: %v", bad, err, err)
			}
			if !appErr.NonRetryable() {
				t.Errorf("lookback_days=%d: expected NonRetryable, got retryable: %v", bad, appErr)
			}
			if appErr.Type() != "InvalidArgument" {
				t.Errorf("lookback_days=%d: Type got %q, want %q", bad, appErr.Type(), "InvalidArgument")
			}
		}
	})

	t.Run("lookback_days narrows the window", func(t *testing.T) {
		// With a 1-day lookback, an event 5 days old must be excluded; the
		// same event would be included by the 30-day default. This pins
		// the parameterization end-to-end through the Temporal serialization
		// boundary.
		truncateClassificationTables(t, t.Context(), pool)
		truncateNodeHistory(t, t.Context(), pool)
		seedNodeHistoryEvents(t, t.Context(), pool, "node-W", "ENTERED_BREAKFIX",
			time.Now().Add(-5*24*time.Hour), 2)
		gotNarrow, err := runHistory(t, build(), getNodeFailureHistoryArgs{Hostname: "node-W", LookbackDays: 1})
		if err != nil {
			t.Fatalf("activity (narrow): %v", err)
		}
		if gotNarrow.BreakfixCount != 0 {
			t.Errorf("BreakfixCount with lookback_days=1: got %d, want 0", gotNarrow.BreakfixCount)
		}
		gotWide, err := runHistory(t, build(), getNodeFailureHistoryArgs{Hostname: "node-W", LookbackDays: 30})
		if err != nil {
			t.Fatalf("activity (wide): %v", err)
		}
		if gotWide.BreakfixCount != 2 {
			t.Errorf("BreakfixCount with lookback_days=30: got %d, want 2", gotWide.BreakfixCount)
		}
	})
}
