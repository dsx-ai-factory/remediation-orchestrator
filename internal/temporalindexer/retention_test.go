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
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/indexer"
)

func TestDeleteOldRunsBatch(t *testing.T) {
	ctx := context.Background()
	ts := newTestTemporalStore(t, "test_workflow_type")

	now := time.Now()
	oldTime := now.Add(-3 * 365 * 24 * time.Hour) // 3 years ago
	recentTime := now.Add(-time.Hour)             // 1 hour ago
	cutoff := now.Add(-2 * 365 * 24 * time.Hour)  // 2 years ago

	runs := []*indexer.IndexerRun{
		// Old + COMPLETED -> should be deleted
		{
			WorkflowID:   "wf-old-completed",
			RunID:        "run-1",
			WorkflowType: "test_workflow_type",
			StartedAt:    oldTime,
			Status:       "COMPLETED",
			CompletedAt:  timePtr(oldTime.Add(time.Minute)),
		},
		// Old + FAILED -> should be deleted
		{
			WorkflowID:   "wf-old-failed",
			RunID:        "run-2",
			WorkflowType: "test_workflow_type",
			StartedAt:    oldTime,
			Status:       "FAILED",
			CompletedAt:  timePtr(oldTime.Add(time.Minute)),
		},
		// Old + TERMINATED -> should be deleted
		{
			WorkflowID:   "wf-old-terminated",
			RunID:        "run-3",
			WorkflowType: "test_workflow_type",
			StartedAt:    oldTime,
			Status:       "TERMINATED",
			CompletedAt:  timePtr(oldTime.Add(time.Minute)),
		},
		// Old + CANCELED -> should be deleted
		{
			WorkflowID:   "wf-old-canceled",
			RunID:        "run-4",
			WorkflowType: "test_workflow_type",
			StartedAt:    oldTime,
			Status:       "CANCELED",
			CompletedAt:  timePtr(oldTime.Add(time.Minute)),
		},
		// Old + TIMED_OUT -> should be deleted
		{
			WorkflowID:   "wf-old-timedout",
			RunID:        "run-5",
			WorkflowType: "test_workflow_type",
			StartedAt:    oldTime,
			Status:       "TIMED_OUT",
			CompletedAt:  timePtr(oldTime.Add(time.Minute)),
		},
		// Old + CONTINUED_AS_NEW -> should be deleted
		{
			WorkflowID:   "wf-old-continued",
			RunID:        "run-5b",
			WorkflowType: "test_workflow_type",
			StartedAt:    oldTime,
			Status:       "CONTINUED_AS_NEW",
			CompletedAt:  timePtr(oldTime.Add(time.Minute)),
		},
		// Old + RUNNING -> should NOT be deleted (not terminal)
		{
			WorkflowID:   "wf-old-running",
			RunID:        "run-6",
			WorkflowType: "test_workflow_type",
			StartedAt:    oldTime,
			Status:       "RUNNING",
		},
		// Recent + COMPLETED -> should NOT be deleted (too new)
		{
			WorkflowID:   "wf-recent-completed",
			RunID:        "run-7",
			WorkflowType: "test_workflow_type",
			StartedAt:    recentTime,
			Status:       "COMPLETED",
			CompletedAt:  timePtr(recentTime.Add(time.Minute)),
		},
	}

	for _, r := range runs {
		if err := insertTestTemporalRun(ctx, ts, r); err != nil {
			t.Fatalf("insertTestTemporalRun %s: %v", r.WorkflowID, err)
		}
	}

	deleted, hasMore, err := ts.DeleteOldRunsBatch(ctx, cutoff, 100)
	if err != nil {
		t.Fatalf("DeleteOldRunsBatch: %v", err)
	}

	if deleted != 6 {
		t.Errorf("expected 6 deleted, got %d", deleted)
	}
	if hasMore {
		t.Error("expected hasMore=false")
	}

	// Verify old terminal runs are gone
	for _, r := range runs[:6] {
		_, err := ts.GetIndexerRun(ctx, r.WorkflowID, r.RunID)
		if err == nil {
			t.Errorf("%s/%s should have been deleted", r.WorkflowID, r.RunID)
		}
	}

	// Verify old running run is still present
	if _, err := ts.GetIndexerRun(ctx, "wf-old-running", "run-6"); err != nil {
		t.Errorf("wf-old-running should still exist: %v", err)
	}

	// Verify recent completed run is still present
	if _, err := ts.GetIndexerRun(ctx, "wf-recent-completed", "run-7"); err != nil {
		t.Errorf("wf-recent-completed should still exist: %v", err)
	}
}

func TestDeleteOldRunsBatch_HasMore(t *testing.T) {
	ctx := context.Background()
	ts := newTestTemporalStore(t, "test_workflow_type")

	now := time.Now()
	oldTime := now.Add(-3 * 365 * 24 * time.Hour)
	cutoff := now.Add(-2 * 365 * 24 * time.Hour)

	// Insert 5 old completed runs
	for i := 0; i < 5; i++ {
		run := &indexer.IndexerRun{
			WorkflowID:   fmt.Sprintf("wf-batch-%d", i),
			RunID:        "run-1",
			WorkflowType: "test_workflow_type",
			StartedAt:    oldTime,
			Status:       "COMPLETED",
			CompletedAt:  timePtr(oldTime.Add(time.Minute)),
		}
		if err := insertTestTemporalRun(ctx, ts, run); err != nil {
			t.Fatalf("insertTestTemporalRun %d: %v", i, err)
		}
	}

	// Delete with batch size 3 -> should report hasMore
	deleted, hasMore, err := ts.DeleteOldRunsBatch(ctx, cutoff, 3)
	if err != nil {
		t.Fatalf("DeleteOldRunsBatch: %v", err)
	}
	if deleted != 3 {
		t.Errorf("expected 3 deleted, got %d", deleted)
	}
	if !hasMore {
		t.Error("expected hasMore=true")
	}

	// Delete remaining -> should report !hasMore
	deleted, hasMore, err = ts.DeleteOldRunsBatch(ctx, cutoff, 3)
	if err != nil {
		t.Fatalf("DeleteOldRunsBatch (2nd): %v", err)
	}
	if deleted != 2 {
		t.Errorf("expected 2 deleted, got %d", deleted)
	}
	if hasMore {
		t.Error("expected hasMore=false")
	}
}

func TestDeleteOldRunsBatch_UsesCompletedAtOverCreatedAt(t *testing.T) {
	ctx := context.Background()
	ts := newTestTemporalStore(t, "test_workflow_type")

	now := time.Now()
	cutoff := now.Add(-2 * 365 * 24 * time.Hour)

	// Run with old created_at but recent completed_at -> should NOT be deleted
	run := &indexer.IndexerRun{
		WorkflowID:   "wf-recent-completion",
		RunID:        "run-1",
		WorkflowType: "test_workflow_type",
		StartedAt:    now.Add(-3 * 365 * 24 * time.Hour),
		Status:       "COMPLETED",
		CompletedAt:  timePtr(now.Add(-time.Hour)),
	}
	if err := insertTestTemporalRun(ctx, ts, run); err != nil {
		t.Fatalf("insertTestTemporalRun: %v", err)
	}

	deleted, _, err := ts.DeleteOldRunsBatch(ctx, cutoff, 100)
	if err != nil {
		t.Fatalf("DeleteOldRunsBatch: %v", err)
	}
	if deleted != 0 {
		t.Errorf("expected 0 deleted (completed_at is recent), got %d", deleted)
	}
}

func TestDeleteOldRunsBatch_EmptyTable(t *testing.T) {
	ctx := context.Background()
	ts := newTestTemporalStore(t, "test_workflow_type")

	cutoff := time.Now().Add(-2 * 365 * 24 * time.Hour)

	deleted, hasMore, err := ts.DeleteOldRunsBatch(ctx, cutoff, 100)
	if err != nil {
		t.Fatalf("DeleteOldRunsBatch: %v", err)
	}
	if deleted != 0 {
		t.Errorf("expected 0 deleted, got %d", deleted)
	}
	if hasMore {
		t.Error("expected hasMore=false")
	}
}
