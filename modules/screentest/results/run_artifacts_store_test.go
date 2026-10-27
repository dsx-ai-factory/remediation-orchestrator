// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// seedOrchestrationHistory links child runs to a parent workflow through the
// screentest_history bridge the per-workflow read paths resolve them with. Two
// per-node rows are written for the first child, as
// createFinalHistoryEventsForNodeGroup does, so a query that forgets DISTINCT
// doubles that run's rows.
func seedOrchestrationHistory(t *testing.T, pool *pgxpool.Pool, parentWorkflowID string, childRunIDs ...string) {
	t.Helper()
	ctx := context.Background()
	parentRunID := parentWorkflowID + "-parent-run"
	orchestrationID := time.Now().UnixNano()

	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'test_workflow', '{}'::jsonb, 1)`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "workflow_id": parentWorkflowID, "run_id": parentRunID}); err != nil {
		t.Fatalf("insert parent run: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_history (tenant_uuid, orchestration_id, entity_type, test_kind, event_type, workflow_id, run_id)
		VALUES (@tenant_uuid, @orchestration_id, 'orchestration', 'test', 'PASSED', @workflow_id, @run_id)`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "orchestration_id": orchestrationID, "workflow_id": parentWorkflowID, "run_id": parentRunID}); err != nil {
		t.Fatalf("insert orchestration history: %v", err)
	}
	for i, childRunID := range childRunIDs {
		hostnames := []string{"node-001"}
		if i == 0 {
			hostnames = append(hostnames, "node-002")
		}
		for _, hostname := range hostnames {
			if _, err := pool.Exec(ctx, `
				INSERT INTO screentest_history (tenant_uuid, orchestration_id, entity_type, phase_number, group_id, test_kind, event_type, workflow_id, run_id, hostname)
				VALUES (@tenant_uuid, @orchestration_id, 'group', 1, 'group-1', 'test', 'PASSED', 'child-workflow', @run_id, @hostname)`,
				pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "orchestration_id": orchestrationID, "run_id": childRunID, "hostname": hostname}); err != nil {
				t.Fatalf("insert group history: %v", err)
			}
		}
	}
}

// TestStore_GetArtifactsForWorkflow_PagesOverArtifacts covers what the endpoint
// depends on: PageSize bounds artifacts and TotalCount counts artifacts, the
// owning test resolves only for artifacts a test referenced, and rows come
// back in declaration order, stable across pages.
func TestStore_GetArtifactsForWorkflow_PagesOverArtifacts(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	store := NewStore(pool, nil)

	const parentWorkflowID = "wf-artifacts-paging"
	const childRunID, laterChildRunID = "child-run-001", "child-run-002"
	seedOrchestrationHistory(t, pool, parentWorkflowID, childRunID, laterChildRunID)

	earlier := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Millisecond)

	first := newTestParsedResult(childRunID, withTestResults([]*parser.ParsedTest{{
		TestName:    "nccl_allreduce",
		Status:      StatusPassed,
		Nodes:       []parser.ParsedNode{{Hostname: "node-001"}},
		ArtifactIDs: []string{"a-1"},
	}}))
	first.Summary.TestTimestamp = earlier
	first.Artifacts = []*parser.ParsedArtifact{
		{ArtifactID: "a-1", Name: "nccl.log", Location: "s3://bucket/run1/nccl.log", Type: "log"},
		{ArtifactID: "a-2", Name: "env.json", Location: "/shared/example/run1/env.json", Type: "json"},
	}
	firstSummaryID, err := store.StoreResult(ctx, first)
	if err != nil {
		t.Fatalf("store first result: %v", err)
	}

	second := newTestParsedResult(laterChildRunID)
	second.Summary.TestTimestamp = earlier.Add(time.Hour)
	second.Artifacts = []*parser.ParsedArtifact{
		{ArtifactID: "b-1", Name: "summary.txt", Location: "s3://bucket/run2/summary.txt", Type: "text"},
	}
	if _, storeErr := store.StoreResult(ctx, second); storeErr != nil {
		t.Fatalf("store second result: %v", storeErr)
	}

	all, err := store.GetArtifactsForWorkflow(ctx, parentWorkflowID, 1, 100)
	if err != nil {
		t.Fatalf("GetArtifactsForWorkflow: %v", err)
	}
	if len(all.Rows) != 3 || all.TotalCount != 3 {
		t.Fatalf("len(Rows)/TotalCount = %d/%d, want 3/3", len(all.Rows), all.TotalCount)
	}

	// Earlier run first, then the order the producer declared them within a run.
	gotNames := make([]string, 0, len(all.Rows))
	gotRuns := make([]string, 0, len(all.Rows))
	for _, row := range all.Rows {
		gotNames = append(gotNames, row.Name)
		gotRuns = append(gotRuns, row.ChildRunID)
	}
	if want := []string{"nccl.log", "env.json", "summary.txt"}; !slices.Equal(gotNames, want) {
		t.Errorf("names = %v, want %v", gotNames, want)
	}
	if want := []string{childRunID, childRunID, laterChildRunID}; !slices.Equal(gotRuns, want) {
		t.Errorf("child runs = %v, want %v", gotRuns, want)
	}

	linked, runLevel := all.Rows[0], all.Rows[1]
	if runLevel.ResultID != nil || runLevel.TestName != nil {
		t.Errorf("artifact no test referenced resolved an owner: result_id=%v test_name=%v", runLevel.ResultID, runLevel.TestName)
	}
	if linked.ResultID == nil || *linked.ResultID == 0 {
		t.Errorf("referenced artifact has no owning result_id: %+v", linked)
	}
	if linked.TestName == nil || *linked.TestName != "nccl_allreduce" {
		t.Errorf("referenced artifact test_name = %v, want nccl_allreduce", linked.TestName)
	}
	if linked.ArtifactID == 0 || linked.SummaryID != firstSummaryID || linked.ProducerArtifactID != "a-1" ||
		linked.Location != "s3://bucket/run1/nccl.log" || linked.Type != "log" || linked.CreatedAt.IsZero() {
		t.Errorf("referenced artifact columns not mapped: %+v", linked)
	}

	firstPage, err := store.GetArtifactsForWorkflow(ctx, parentWorkflowID, 1, 2)
	if err != nil {
		t.Fatalf("page 1: %v", err)
	}
	secondPage, err := store.GetArtifactsForWorkflow(ctx, parentWorkflowID, 2, 2)
	if err != nil {
		t.Fatalf("page 2: %v", err)
	}
	if len(firstPage.Rows) != 2 || firstPage.TotalCount != 3 {
		t.Errorf("page 1 len/total = %d/%d, want 2/3", len(firstPage.Rows), firstPage.TotalCount)
	}
	if len(secondPage.Rows) != 1 || secondPage.TotalCount != 3 || secondPage.Rows[0].Name != "summary.txt" {
		t.Errorf("page 2 = %+v (total %d), want only summary.txt with total 3", secondPage.Rows, secondPage.TotalCount)
	}
}

func TestStore_GetArtifactsForWorkflow_TenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewStore(pool, nil)

	tenantA, tenantB := uuid.New(), uuid.New()
	bg := context.Background()
	const wfID = "wf-iso-artifacts"

	for _, tc := range []struct {
		tenant   uuid.UUID
		parentID string
		childID  string
		orchID   int64
		artifact string
	}{
		{tenantA, "parent-a", "child-a", 9001, "a.log"},
		{tenantB, "parent-b", "child-b", 9002, "b.log"},
	} {
		if _, err := pool.Exec(bg, `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
			VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'test_wf', '{}', 1)`,
			pgx.NamedArgs{"tenant_uuid": tc.tenant, "workflow_id": wfID, "run_id": tc.parentID}); err != nil {
			t.Fatalf("seed runs %s: %v", tc.parentID, err)
		}
		for _, ev := range []struct{ entityType, runID string }{
			{"orchestration", tc.parentID},
			{"group", tc.childID},
		} {
			if _, err := pool.Exec(bg, `
				INSERT INTO screentest_history (tenant_uuid, orchestration_id, entity_type, event_type, workflow_id, run_id, test_kind)
				VALUES (@tenant_uuid, @orchestration_id, @entity_type, 'PASSED', @workflow_id, @run_id, 'MRST')`,
				pgx.NamedArgs{"tenant_uuid": tc.tenant, "orchestration_id": tc.orchID, "entity_type": ev.entityType, "workflow_id": wfID, "run_id": ev.runID}); err != nil {
				t.Fatalf("seed history: %v", err)
			}
		}
		var summaryID int64
		if err := pool.QueryRow(bg, `
			INSERT INTO screentest_run_summaries (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed, total_tests, passed_tests, failed_tests, skipped_tests)
			VALUES (@tenant_uuid, @run_id, NOW(), '2.0.0', 'MRST', 'path', true, 1, 1, 0, 0)
			RETURNING id`, pgx.NamedArgs{"tenant_uuid": tc.tenant, "run_id": tc.childID}).Scan(&summaryID); err != nil {
			t.Fatalf("seed summary %s: %v", tc.childID, err)
		}
		if _, err := pool.Exec(bg, `
			INSERT INTO screentest_run_artifacts (tenant_uuid, summary_id, artifact_id, name, location, type)
			VALUES (@tenant_uuid, @summary_id, @name, @name, 's3://bucket/' || @name, 'log')`,
			pgx.NamedArgs{"tenant_uuid": tc.tenant, "summary_id": summaryID, "name": tc.artifact}); err != nil {
			t.Fatalf("seed artifact %s: %v", tc.artifact, err)
		}
	}

	got, err := store.GetArtifactsForWorkflow(ctxWithTenantUUID(tenantA), wfID, 1, 100)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got.Rows) != 1 || got.TotalCount != 1 || got.Rows[0].Name != "a.log" {
		t.Errorf("got %d rows (total %d), want only a.log for tenant A: %+v", len(got.Rows), got.TotalCount, got.Rows)
	}
}
