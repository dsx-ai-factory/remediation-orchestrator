// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalindexer

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/indexer"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/pgxstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func newTestTemporalStore(t *testing.T, workflowType string) *TemporalStore {
	t.Helper()
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	mainStore, _, err := pgxstore.NewPGXStore(ctx, pool.Config().ConnString(), nil, slog.Default())
	if err != nil {
		t.Fatalf("failed to create main store: %v", err)
	}
	return NewTemporalStore(mainStore, pool, workflowType)
}

func TestTemporalStore_InsertAndGet(t *testing.T) {
	ctx := context.Background()
	ts := newTestTemporalStore(t, "test_workflow_type")

	run := &indexer.IndexerRun{
		WorkflowID:   "wf-1",
		RunID:        "run-1",
		WorkflowType: "test_workflow_type",
		StartedAt:    time.Now().Add(-time.Hour),
		Status:       "RUNNING",
	}

	if err := insertTestTemporalRun(ctx, ts, run); err != nil {
		t.Fatalf("insertTestTemporalRun: %v", err)
	}

	got, err := ts.GetIndexerRun(ctx, run.WorkflowID, run.RunID)
	if err != nil {
		t.Fatalf("GetIndexerRun: %v", err)
	}

	if got.WorkflowID != run.WorkflowID {
		t.Errorf("WorkflowID: got %s, want %s", got.WorkflowID, run.WorkflowID)
	}
	if got.WorkflowType != run.WorkflowType {
		t.Errorf("WorkflowType: got %s, want %s", got.WorkflowType, run.WorkflowType)
	}
	if got.Status != "RUNNING" {
		t.Errorf("Status: got %s, want RUNNING", got.Status)
	}
}

func TestTemporalStore_CountPendingIndexing(t *testing.T) {
	ctx := context.Background()
	ts := newTestTemporalStore(t, "test_workflow_type")

	count, err := ts.CountPendingIndexing(ctx, time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatalf("CountPendingIndexing on empty DB: %v", err)
	}
	if count != 0 {
		t.Errorf("expected 0, got %d", count)
	}

	run := &indexer.IndexerRun{
		WorkflowID:   "wf-pending",
		RunID:        "run-1",
		WorkflowType: "test_workflow_type",
		StartedAt:    time.Now().Add(-time.Hour),
		Status:       "RUNNING",
	}
	if insertErr := insertTestTemporalRun(ctx, ts, run); insertErr != nil {
		t.Fatalf("insertTestTemporalRun: %v", insertErr)
	}

	count, err = ts.CountPendingIndexing(ctx, time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatalf("CountPendingIndexing: %v", err)
	}
	if count != 1 {
		t.Errorf("expected 1, got %d", count)
	}
}

func TestTemporalStore_ConflictDoNothing(t *testing.T) {
	ctx := context.Background()
	ts := newTestTemporalStore(t, "test_workflow_type")

	run := &indexer.IndexerRun{
		WorkflowID:   "wf-conflict",
		RunID:        "run-conflict",
		WorkflowType: "test_workflow_type",
		StartedAt:    time.Now().Add(-time.Hour),
		Status:       "RUNNING",
	}
	if err := insertTestTemporalRun(ctx, ts, run); err != nil {
		t.Fatalf("insertTestTemporalRun: %v", err)
	}

	completedAt := time.Now().Add(-30 * time.Minute)
	analysisTime := time.Now().Add(-5 * time.Minute)
	if err := ts.UpdateRun(ctx, run.WorkflowID, run.RunID, &indexer.IndexerRunUpdate{
		Status:           "COMPLETED",
		CompletedAt:      &completedAt,
		LastAnalyzedAt:   &analysisTime,
		IndexedByVersion: indexer.IndexerVersion,
		IndexingRetries:  1,
	}); err != nil {
		t.Fatalf("UpdateRun: %v", err)
	}

	// Second insert with the same workflow_id/run_id — ON CONFLICT DO NOTHING.
	if err := ts.mainStore.InsertTemporalWorkflowRun(ctx, run.WorkflowID, run.RunID, run.WorkflowType, run.StartedAt, nil, nil); err != nil {
		t.Fatalf("second InsertTemporalWorkflowRun: %v", err)
	}

	got, err := ts.GetIndexerRun(ctx, run.WorkflowID, run.RunID)
	if err != nil {
		t.Fatalf("GetIndexerRun: %v", err)
	}

	if got.Status != "COMPLETED" {
		t.Errorf("Status: got %s, want COMPLETED", got.Status)
	}
	if got.IndexedByVersion != indexer.IndexerVersion {
		t.Errorf("IndexedByVersion: got %d, want %d", got.IndexedByVersion, indexer.IndexerVersion)
	}
	if got.LastAnalyzedAt == nil {
		t.Error("LastAnalyzedAt was overwritten with NULL by second insert")
	}
	if got.CompletedAt == nil {
		t.Error("CompletedAt was overwritten with NULL by second insert")
	}
}

func TestTemporalStore_UpdateRun(t *testing.T) {
	ctx := context.Background()
	ts := newTestTemporalStore(t, "test_workflow_type")

	run := &indexer.IndexerRun{
		WorkflowID:   "wf-update",
		RunID:        "run-update",
		WorkflowType: "test_workflow_type",
		StartedAt:    time.Now().Add(-time.Hour),
		Status:       "RUNNING",
	}
	if err := insertTestTemporalRun(ctx, ts, run); err != nil {
		t.Fatalf("insertTestTemporalRun: %v", err)
	}

	completedAt := time.Now().Add(-30 * time.Minute)
	lastAnalyzedAt := time.Now().Add(-5 * time.Minute)
	errMsg := "some indexing error"
	update := &indexer.IndexerRunUpdate{
		Status:           "COMPLETED",
		CompletedAt:      &completedAt,
		LastAnalyzedAt:   &lastAnalyzedAt,
		IndexedByVersion: indexer.IndexerVersion,
		IndexingError:    &errMsg,
		IndexingRetries:  2,
	}
	if err := ts.UpdateRun(ctx, run.WorkflowID, run.RunID, update); err != nil {
		t.Fatalf("UpdateRun: %v", err)
	}

	got, err := ts.GetIndexerRun(ctx, run.WorkflowID, run.RunID)
	if err != nil {
		t.Fatalf("GetIndexerRun: %v", err)
	}

	if got.Status != "COMPLETED" {
		t.Errorf("Status: got %s, want COMPLETED", got.Status)
	}
	if got.CompletedAt == nil || !got.CompletedAt.Truncate(time.Millisecond).Equal(completedAt.Truncate(time.Millisecond)) {
		t.Errorf("CompletedAt: got %v, want %v", got.CompletedAt, completedAt)
	}
	if got.LastAnalyzedAt == nil || !got.LastAnalyzedAt.Truncate(time.Millisecond).Equal(lastAnalyzedAt.Truncate(time.Millisecond)) {
		t.Errorf("LastAnalyzedAt: got %v, want %v", got.LastAnalyzedAt, lastAnalyzedAt)
	}
	if got.IndexedByVersion != indexer.IndexerVersion {
		t.Errorf("IndexedByVersion: got %d, want %d", got.IndexedByVersion, indexer.IndexerVersion)
	}
	if got.IndexingError == nil || *got.IndexingError != errMsg {
		t.Errorf("IndexingError: got %v, want %q", got.IndexingError, errMsg)
	}
	if got.IndexingRetries != 2 {
		t.Errorf("IndexingRetries: got %d, want 2", got.IndexingRetries)
	}
}

// Inserts under tenant A, asserts tenant B cannot read the same row via
// GetIndexerRun, and confirms the returned IndexerRun carries TenantUUID.
func TestTemporalStore_GetIndexerRunTenantIsolation(t *testing.T) {
	ctx := context.Background()
	ts := newTestTemporalStore(t, "test_workflow_type")

	tenantA := uuid.New()
	tenantB := uuid.New()
	ctxA := tenantcontext.WithTenantUUIDInContext(ctx, tenantA.String())
	ctxB := tenantcontext.WithTenantUUIDInContext(ctx, tenantB.String())

	run := &indexer.IndexerRun{
		WorkflowID:   "wf-tenant-iso",
		RunID:        "run-1",
		WorkflowType: "test_workflow_type",
		StartedAt:    time.Now().Add(-time.Hour),
		Status:       "RUNNING",
	}
	if err := ts.mainStore.InsertTemporalWorkflowRun(ctxA, run.WorkflowID, run.RunID, run.WorkflowType, run.StartedAt, nil, nil); err != nil {
		t.Fatalf("InsertTemporalWorkflowRun: %v", err)
	}

	got, err := ts.GetIndexerRun(ctxA, run.WorkflowID, run.RunID)
	if err != nil {
		t.Fatalf("GetIndexerRun(tenantA): %v", err)
	}
	if got.TenantUUID == nil || *got.TenantUUID != tenantA {
		t.Errorf("TenantUUID: got %v, want %v", got.TenantUUID, tenantA)
	}

	if _, err := ts.GetIndexerRun(ctxB, run.WorkflowID, run.RunID); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("GetIndexerRun(tenantB): got err %v, want pgx.ErrNoRows", err)
	}
}

// GetRunsToIndex is a system-level poll and must not filter by tenant. The
// returned IndexerRun must carry the row's TenantUUID so writeback ends up
// scoped correctly via contextForRun.
func TestTemporalStore_GetRunsToIndexCarriesTenant(t *testing.T) {
	ctx := context.Background()
	ts := newTestTemporalStore(t, "test_workflow_type")

	tenantA := uuid.New()
	tenantB := uuid.New()
	ctxA := tenantcontext.WithTenantUUIDInContext(ctx, tenantA.String())
	ctxB := tenantcontext.WithTenantUUIDInContext(ctx, tenantB.String())

	runs := []*indexer.IndexerRun{
		{WorkflowID: "wf-a", RunID: "r-a", WorkflowType: "test_workflow_type", StartedAt: time.Now().Add(-time.Hour), Status: "RUNNING"},
		{WorkflowID: "wf-b", RunID: "r-b", WorkflowType: "test_workflow_type", StartedAt: time.Now().Add(-time.Hour), Status: "RUNNING"},
	}
	if err := ts.mainStore.InsertTemporalWorkflowRun(ctxA, runs[0].WorkflowID, runs[0].RunID, runs[0].WorkflowType, runs[0].StartedAt, nil, nil); err != nil {
		t.Fatalf("insert A: %v", err)
	}
	if err := ts.mainStore.InsertTemporalWorkflowRun(ctxB, runs[1].WorkflowID, runs[1].RunID, runs[1].WorkflowType, runs[1].StartedAt, nil, nil); err != nil {
		t.Fatalf("insert B: %v", err)
	}

	// Caller is the scheduled indexer; no tenant on the context.
	got, err := ts.GetRunsToIndex(ctx, 10, time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatalf("GetRunsToIndex: %v", err)
	}
	byID := map[string]*indexer.IndexerRun{}
	for _, r := range got {
		byID[r.WorkflowID] = r
	}
	if rA, ok := byID["wf-a"]; !ok {
		t.Error("wf-a missing from GetRunsToIndex (tenant filtering leaked into system poll)")
	} else if rA.TenantUUID == nil || *rA.TenantUUID != tenantA {
		t.Errorf("wf-a TenantUUID: got %v, want %v", rA.TenantUUID, tenantA)
	}
	if rB, ok := byID["wf-b"]; !ok {
		t.Error("wf-b missing from GetRunsToIndex")
	} else if rB.TenantUUID == nil || *rB.TenantUUID != tenantB {
		t.Errorf("wf-b TenantUUID: got %v, want %v", rB.TenantUUID, tenantB)
	}
}

// Migration 151 defers SET NOT NULL on temporal_runs.tenant_uuid until a
// follow-up. Until that runs, the schema still allows NULL, so the scan
// target is *uuid.UUID and GetRunsToIndex must tolerate a NULL row rather
// than fail the entire batch.
func TestTemporalStore_GetRunsToIndexTolerantOfNullTenant(t *testing.T) {
	ctx := context.Background()
	ts := newTestTemporalStore(t, "test_workflow_type")

	if _, err := ts.pool.Exec(ctx, `
		INSERT INTO temporal_runs (tenant_uuid, workflow_id, run_id, workflow_type, started_at, status)
		VALUES (NULL, @workflow_id, @run_id, @workflow_type, @started_at, 'RUNNING')`,
		pgx.NamedArgs{
			"workflow_id":   "wf-null-tenant",
			"run_id":        "run-null-tenant",
			"workflow_type": "test_workflow_type",
			"started_at":    time.Now().Add(-time.Hour),
		}); err != nil {
		t.Fatalf("insert NULL-tenant row: %v", err)
	}

	got, err := ts.GetRunsToIndex(ctx, 10, time.Now().Add(-time.Minute))
	if err != nil {
		t.Fatalf("GetRunsToIndex: %v", err)
	}
	var found *indexer.IndexerRun
	for _, r := range got {
		if r.WorkflowID == "wf-null-tenant" {
			found = r
			break
		}
	}
	if found == nil {
		t.Fatal("wf-null-tenant missing from GetRunsToIndex")
	}
	if found.TenantUUID != nil {
		t.Errorf("TenantUUID: got %v, want nil", found.TenantUUID)
	}
}

func TestTemporalRunsToIndexQuery_UsesCandidateIndex(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)

	// SET LOCAL keeps the planner knob inside this transaction so it
	// can't ride a pooled connection into another test.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	// The empty table is too small for the planner to prefer an index on
	// cost; this asserts eligibility, not choice.
	if _, err = tx.Exec(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.Query(ctx, "EXPLAIN "+temporalRunsToIndexQuery, pgx.NamedArgs{
		"workflow_type":           "test_workflow_type",
		"max_retries":             indexer.MaxRetryAttempts,
		"limit":                   10,
		"running_cooldown_cutoff": time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if joined := strings.Join(plan, "\n"); !strings.Contains(joined, "idx_temporal_runs_index_candidates") {
		t.Fatalf("plan does not use idx_temporal_runs_index_candidates:\n%s", joined)
	}
}

// UpdateRun must refuse to touch a row owned by a different tenant. Insert
// under tenant A, attempt UpdateRun under tenant B, and verify the row is
// unchanged.
func TestTemporalStore_UpdateRunTenantIsolation(t *testing.T) {
	ctx := context.Background()
	ts := newTestTemporalStore(t, "test_workflow_type")

	tenantA := uuid.New()
	tenantB := uuid.New()
	ctxA := tenantcontext.WithTenantUUIDInContext(ctx, tenantA.String())
	ctxB := tenantcontext.WithTenantUUIDInContext(ctx, tenantB.String())

	if err := ts.mainStore.InsertTemporalWorkflowRun(ctxA, "wf-cross", "run-cross", "test_workflow_type", time.Now().Add(-time.Hour), nil, nil); err != nil {
		t.Fatalf("InsertTemporalWorkflowRun: %v", err)
	}

	completedAt := time.Now().Add(-30 * time.Minute)
	wrongTenantErrMsg := "should-not-stick"
	if err := ts.UpdateRun(ctxB, "wf-cross", "run-cross", &indexer.IndexerRunUpdate{
		Status:           "COMPLETED",
		CompletedAt:      &completedAt,
		IndexedByVersion: indexer.IndexerVersion,
		IndexingError:    &wrongTenantErrMsg,
	}); err != nil {
		t.Fatalf("UpdateRun(tenantB) returned error: %v", err)
	}

	got, err := ts.GetIndexerRun(ctxA, "wf-cross", "run-cross")
	if err != nil {
		t.Fatalf("GetIndexerRun(tenantA): %v", err)
	}
	if got.Status != "RUNNING" {
		t.Errorf("Status: got %s, want RUNNING (cross-tenant update should be a no-op)", got.Status)
	}
	if got.IndexingError != nil {
		t.Errorf("IndexingError: got %v, want nil (cross-tenant update should be a no-op)", *got.IndexingError)
	}
}

// Default-tenant fallback: a row inserted without a tenant on context should
// be visible when reading with no tenant (which resolves to DefaultTenantUUID).
func TestTemporalStore_DefaultTenantFallback(t *testing.T) {
	ctx := context.Background()
	ts := newTestTemporalStore(t, "test_workflow_type")

	if err := ts.mainStore.InsertTemporalWorkflowRun(ctx, "wf-default", "run-default", "test_workflow_type", time.Now().Add(-time.Hour), nil, nil); err != nil {
		t.Fatalf("InsertTemporalWorkflowRun: %v", err)
	}

	got, err := ts.GetIndexerRun(ctx, "wf-default", "run-default")
	if err != nil {
		t.Fatalf("GetIndexerRun: %v", err)
	}
	if got.TenantUUID == nil || *got.TenantUUID != tenant.DefaultTenantUUID {
		t.Errorf("TenantUUID: got %v, want default %v", got.TenantUUID, tenant.DefaultTenantUUID)
	}
}
