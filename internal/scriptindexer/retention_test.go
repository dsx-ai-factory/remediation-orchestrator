// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptindexer

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptworkflow"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/pgxstore"
)

// TestSkippedWorkflowEventsNotDeletedByEventCleanup verifies that DeleteOldEventsBatch
// only targets events from non-skipped workflows. Skipped workflow events should be
// deleted via CASCADE when the workflow run itself is deleted, not by event cleanup.
func TestSkippedWorkflowEventsNotDeletedByEventCleanup(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	mainStore, _, err := pgxstore.NewPGXStore(ctx, pool.Config().ConnString(), nil, slogt.New(t))
	if err != nil {
		t.Fatalf("Failed to create main store: %v", err)
	}
	indexerStore := NewScriptStore(mainStore, pool)

	now := time.Now()
	cutoff := now.Add(-90 * 24 * time.Hour)

	// Create a recent skipped workflow using the production path (InsertWorkflowRun with skipIndexing=true)
	workflowID := "skipped-with-old-events"
	runID := "run-skipped-events"
	workflowRunID, err := mainStore.InsertWorkflowRun(ctx, workflowID, runID, "test.star",
		json.RawMessage(`{}`), now.Add(-1*24*time.Hour), nil, true)
	if err != nil {
		t.Fatalf("Failed to insert workflow: %v", err)
	}

	// Add event
	events := []scriptworkflow.Event{scriptworkflow.NewFunctionCallEvent("func", []any{}, nil, "test.star:1")}
	events[0].SetSequenceID(1)
	err = indexerStore.BulkInsertNewEvents(ctx, workflowRunID, analysisLogForEvents(t, events))
	if err != nil {
		t.Fatalf("Failed to insert events: %v", err)
	}

	// Backdate the event beyond the retention cutoff
	_, execErr := pool.Exec(ctx,
		"UPDATE script_workflow_events SET created_at = $1 WHERE workflow_run_id = $2",
		now.Add(-100*24*time.Hour), workflowRunID)
	if execErr != nil {
		t.Fatalf("Failed to backdate events: %v", execErr)
	}

	// Try to delete old events - should not touch skipped workflow's events
	deleted, _, err := indexerStore.DeleteOldEventsBatch(ctx, cutoff, 100)
	if err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	if deleted != 0 {
		t.Errorf("Should not delete events from skipped workflows, deleted %d", deleted)
	}

	// Event should still exist
	maxSeq, _ := indexerStore.GetMaxSequenceID(ctx, workflowRunID)
	if maxSeq != 1 {
		t.Errorf("Event should still exist, got max seq %d", maxSeq)
	}
}
