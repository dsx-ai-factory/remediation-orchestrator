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

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// TestStore_GetFailuresForWorkflow_PagesOverFailures covers what the endpoint
// depends on: PageSize bounds failures and TotalCount counts failures, not the
// summaries they hang off.
func TestStore_GetFailuresForWorkflow_PagesOverFailures(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	store := NewStore(pool, nil)

	parentWorkflowID := "parent-workflow-001"
	parentRunID := parentWorkflowID + "-parent-run"
	childRunID := "child-run-001"
	laterChildRunID := "child-run-002"
	orchestrationID := time.Now().UnixNano()

	_, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'test_workflow', '{}'::jsonb, 1)`,
		pgx.NamedArgs{
			"tenant_uuid": tenant.DefaultTenantUUID,
			"workflow_id": parentWorkflowID,
			"run_id":      parentRunID,
		})
	if err != nil {
		t.Fatalf("Failed to insert parent run: %v", err)
	}

	_, err = pool.Exec(ctx, `
		INSERT INTO screentest_history (tenant_uuid, orchestration_id, entity_type, test_kind, event_type, workflow_id, run_id)
		VALUES (@tenant_uuid, @orchestration_id, 'orchestration', 'test', 'FAILED', @workflow_id, @run_id)`,
		pgx.NamedArgs{
			"tenant_uuid":      tenant.DefaultTenantUUID,
			"orchestration_id": orchestrationID,
			"workflow_id":      parentWorkflowID,
			"run_id":           parentRunID,
		})
	if err != nil {
		t.Fatalf("Failed to insert orchestration history: %v", err)
	}

	// The earlier run gets two group history rows, as
	// createFinalHistoryEventsForNodeGroup writes per node. The DISTINCT in
	// child_runs must keep this from doubling every failure.
	for _, h := range []struct{ runID, hostname string }{
		{childRunID, "test-node-001"},
		{childRunID, "test-node-002"},
		{laterChildRunID, "test-node-003"},
	} {
		_, err = pool.Exec(ctx, `
			INSERT INTO screentest_history (tenant_uuid, orchestration_id, entity_type, phase_number, group_id, test_kind, event_type, workflow_id, run_id, hostname)
			VALUES (@tenant_uuid, @orchestration_id, 'group', 1, 'group-1', 'test', 'FAILED', 'child-workflow-001', @run_id, @hostname)`,
			pgx.NamedArgs{
				"tenant_uuid":      tenant.DefaultTenantUUID,
				"orchestration_id": orchestrationID,
				"run_id":           h.runID,
				"hostname":         h.hostname,
			})
		if err != nil {
			t.Fatalf("Failed to insert group history: %v", err)
		}
	}

	// Two failures on each of two runs. Splitting them across runs is what makes
	// the test_timestamp leg of the ORDER BY observable; keeping two per run keeps
	// the failure-id leg observable too.
	failedStatus := StatusFailed
	seed := func(runID string, testTimestamp time.Time, messages ...string) {
		t.Helper()
		failures := make([]parser.ParsedFailure, 0, len(messages))
		for _, msg := range messages {
			failures = append(failures, parser.ParsedFailure{TestName: "single_node_nccl", ErrorMessage: msg})
		}
		parsedResult := newTestParsedResult(runID,
			withOverallPassed(false),
			withTestResults([]*parser.ParsedTest{{
				TestName:     "single_node_nccl",
				Status:       StatusFailed,
				ArtifactPath: "s3://bucket/test/results.json",
				Nodes:        []parser.ParsedNode{{Hostname: "test-node-001", HostStatus: &failedStatus}},
				Failures:     failures,
			}}),
		)
		parsedResult.Summary.TestTimestamp = testTimestamp
		if _, storeErr := store.StoreResult(ctx, parsedResult); storeErr != nil {
			t.Fatalf("Failed to store result for %s: %v", runID, storeErr)
		}
	}
	earlier := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Millisecond)
	seed(childRunID, earlier, "timeout after 600s", "bandwidth below threshold")
	seed(laterChildRunID, earlier.Add(time.Hour), "exit status 1", "exit status 2")

	all, err := store.GetFailuresForWorkflow(ctx, parentWorkflowID, 1, 100)
	if err != nil {
		t.Fatalf("GetFailuresForWorkflow failed: %v", err)
	}
	if len(all.Rows) != 4 || all.TotalCount != 4 {
		t.Fatalf("len(Rows)/TotalCount = %d/%d, want 4/4", len(all.Rows), all.TotalCount)
	}
	if all.Rows[0].SummaryID == 0 || all.Rows[0].ResultID == 0 || all.Rows[0].FailureID == 0 {
		t.Errorf("row identifiers not populated: %+v", all.Rows[0])
	}

	// The earlier run's failures come first, and within a run they follow
	// failure id. Without this the sort could reverse, or lose a leg and let a
	// row appear on two pages, and only the row counts below would still pass.
	wantRuns := []string{childRunID, childRunID, laterChildRunID, laterChildRunID}
	gotRuns := make([]string, 0, len(all.Rows))
	for _, row := range all.Rows {
		gotRuns = append(gotRuns, row.ChildRunID)
	}
	if !slices.Equal(gotRuns, wantRuns) {
		t.Errorf("child run order = %v, want %v", gotRuns, wantRuns)
	}
	if !slices.IsSortedFunc(all.Rows[:2], func(a, b *RunFailureRow) int { return int(a.FailureID - b.FailureID) }) ||
		!slices.IsSortedFunc(all.Rows[2:], func(a, b *RunFailureRow) int { return int(a.FailureID - b.FailureID) }) {
		t.Errorf("failure ids not ascending within each run: %d", failureIDs(all.Rows))
	}

	firstPage, err := store.GetFailuresForWorkflow(ctx, parentWorkflowID, 1, 3)
	if err != nil {
		t.Fatalf("GetFailuresForWorkflow page 1 failed: %v", err)
	}
	if len(firstPage.Rows) != 3 || firstPage.TotalCount != 4 {
		t.Errorf("page 1 len(Rows)/TotalCount = %d/%d, want 3/4 (PageSize must bound failures)",
			len(firstPage.Rows), firstPage.TotalCount)
	}

	secondPage, err := store.GetFailuresForWorkflow(ctx, parentWorkflowID, 2, 3)
	if err != nil {
		t.Fatalf("GetFailuresForWorkflow page 2 failed: %v", err)
	}
	if len(secondPage.Rows) != 1 {
		t.Errorf("page 2 len(Rows) = %d, want 1", len(secondPage.Rows))
	}

	// Paging must partition the set: no row on both pages, none missing. An
	// incomplete sort breaks this while the counts above still pass.
	paged := append(failureIDs(firstPage.Rows), failureIDs(secondPage.Rows)...)
	if !slices.Equal(paged, failureIDs(all.Rows)) {
		t.Errorf("page 1 ++ page 2 = %d, want %d", paged, failureIDs(all.Rows))
	}

	// Counted separately from the page, so it survives running off the end.
	past, err := store.GetFailuresForWorkflow(ctx, parentWorkflowID, 9, 3)
	if err != nil {
		t.Fatalf("GetFailuresForWorkflow past the end failed: %v", err)
	}
	if len(past.Rows) != 0 || past.TotalCount != 4 {
		t.Errorf("past the last page: len(Rows)/TotalCount = %d/%d, want 0/4", len(past.Rows), past.TotalCount)
	}

	other, err := store.GetFailuresForWorkflow(ctx, "parent-workflow-999", 1, 100)
	if err != nil {
		t.Fatalf("GetFailuresForWorkflow for another orchestration failed: %v", err)
	}
	if len(other.Rows) != 0 || other.TotalCount != 0 {
		t.Errorf("another orchestration: len(Rows)/TotalCount = %d/%d, want 0/0", len(other.Rows), other.TotalCount)
	}
}

func TestStore_GetFailuresForWorkflow_MixedHierarchyAndClassifications(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	store := NewStore(pool, nil)

	const (
		parentWorkflowID = "structured-parent-workflow"
		parentRunID      = "structured-parent-run"
		childRunID       = "structured-child-run"
		legacyChildRunID = "history-only-child-run"
	)
	orchestrationID := time.Now().UnixNano()

	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs
			(tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES
			(@tenant_uuid, @workflow_id, @run_id, 'test.star', 'test_workflow', '{}'::jsonb, 1)`,
		pgx.NamedArgs{
			"tenant_uuid": tenant.DefaultTenantUUID,
			"workflow_id": parentWorkflowID,
			"run_id":      parentRunID,
		}); err != nil {
		t.Fatalf("insert parent run: %v", err)
	}

	var phaseID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_phase_runs
			(tenant_uuid, screentest_run_id, workflow_id, run_id, phase_number, status)
		VALUES
			(@tenant_uuid, @parent_run_id, 'phase-workflow', 'phase-run', 1, 'COMPLETED')
		RETURNING id`,
		pgx.NamedArgs{
			"tenant_uuid":   tenant.DefaultTenantUUID,
			"parent_run_id": parentRunID,
		}).Scan(&phaseID); err != nil {
		t.Fatalf("insert phase run: %v", err)
	}

	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_node_group_runs
			(tenant_uuid, phase_run_id, workflow_id, run_id, status, group_id)
		VALUES
			(@tenant_uuid, @phase_id, 'child-workflow', @child_run_id, 'COMPLETED', 'group-1')`,
		pgx.NamedArgs{
			"tenant_uuid":  tenant.DefaultTenantUUID,
			"phase_id":     phaseID,
			"child_run_id": childRunID,
		}); err != nil {
		t.Fatalf("insert node group run: %v", err)
	}

	// The structured child has no history. The legacy child has no structured
	// checkpoint. Both must remain visible when one orchestration contains a
	// partial mix of the two sources.
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_history
			(tenant_uuid, orchestration_id, entity_type, test_kind, event_type, workflow_id, run_id)
		VALUES
			(@tenant_uuid, @orchestration_id, 'orchestration', 'test', 'RUNNING', @workflow_id, @run_id),
			(@tenant_uuid, @orchestration_id, 'group', 'test', 'FAILED', 'legacy-child-workflow', @legacy_run_id)`,
		pgx.NamedArgs{
			"tenant_uuid":      tenant.DefaultTenantUUID,
			"orchestration_id": orchestrationID,
			"workflow_id":      parentWorkflowID,
			"run_id":           parentRunID,
			"legacy_run_id":    legacyChildRunID,
		}); err != nil {
		t.Fatalf("insert mixed-source history: %v", err)
	}

	category := "network"
	failedStatus := StatusFailed
	parsedResult := newTestParsedResult(childRunID,
		withOverallPassed(false),
		withTestResults([]*parser.ParsedTest{{
			TestName:     "single_node_nccl",
			Status:       StatusFailed,
			ArtifactPath: "s3://bucket/test/results.json",
			Nodes:        []parser.ParsedNode{{Hostname: "test-node-001", HostStatus: &failedStatus}},
			Failures: []parser.ParsedFailure{
				{TestName: "single_node_nccl", ErrorMessage: "bandwidth below threshold", FailureCategory: &category},
				{TestName: "single_node_nccl", ErrorMessage: "timeout after 600s"},
			},
		}}),
	)
	summaryID, err := store.StoreResult(ctx, parsedResult)
	if err != nil {
		t.Fatalf("store child result: %v", err)
	}
	legacyResult := newTestParsedResult(legacyChildRunID,
		withOverallPassed(false),
		withTestResults([]*parser.ParsedTest{{
			TestName:     "legacy_healthcheck",
			Status:       StatusFailed,
			ArtifactPath: "s3://bucket/test/legacy-results.json",
			Nodes:        []parser.ParsedNode{{Hostname: "test-node-002", HostStatus: &failedStatus}},
			Failures: []parser.ParsedFailure{{
				TestName:     "legacy_healthcheck",
				ErrorMessage: "legacy child failed",
			}},
		}}),
	)
	_, err = store.StoreResult(ctx, legacyResult)
	if err != nil {
		t.Fatalf("store history-only child result: %v", err)
	}

	rows, err := pool.Query(ctx, `
		SELECT f.id
		FROM screentest_test_failures f
		JOIN screentest_run_results r
			ON r.tenant_uuid = f.tenant_uuid AND r.id = f.result_id
		WHERE f.tenant_uuid = @tenant_uuid AND r.summary_id = @summary_id
		ORDER BY f.id`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "summary_id": summaryID})
	if err != nil {
		t.Fatalf("query failure IDs: %v", err)
	}
	storedFailureIDs, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		t.Fatalf("collect failure IDs: %v", err)
	}
	if len(storedFailureIDs) != 2 {
		t.Fatalf("stored failure count = %d, want 2", len(storedFailureIDs))
	}

	description := "collective traffic stalled between participating hosts"
	_, err = pool.Exec(ctx, `
		INSERT INTO screentest_failure_classifications
			(tenant_uuid, failure_id, state, source, description)
		VALUES
			(@tenant_uuid, @failure_id, @state, @source, @description)`,
		pgx.NamedArgs{
			"tenant_uuid": tenant.DefaultTenantUUID,
			"failure_id":  storedFailureIDs[0],
			"state":       ClassificationStateAgentClassified,
			"source":      ClassifierSourceAgent,
			"description": description,
		})
	if err != nil {
		t.Fatalf("insert classification: %v", err)
	}

	const operatorCategory = "GPU"
	_, err = pool.Exec(ctx, `
		INSERT INTO screentest_classification_corrections
			(tenant_uuid, failure_id, operator_category, corrected_by)
		VALUES
			(@tenant_uuid, @failure_id, @operator_category, 'operator@example.com')`,
		pgx.NamedArgs{
			"tenant_uuid":       tenant.DefaultTenantUUID,
			"failure_id":        storedFailureIDs[0],
			"operator_category": operatorCategory,
		})
	if err != nil {
		t.Fatalf("insert correction: %v", err)
	}

	_, err = pool.Exec(ctx, `
		UPDATE screentest_run_results SET overridden = true
		WHERE tenant_uuid = @tenant_uuid AND summary_id = @summary_id`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "summary_id": summaryID})
	if err != nil {
		t.Fatalf("mark result overridden: %v", err)
	}

	page, err := store.GetFailuresForWorkflow(ctx, parentWorkflowID, 1, 100)
	if err != nil {
		t.Fatalf("GetFailuresForWorkflow: %v", err)
	}
	if len(page.Rows) != 3 || page.TotalCount != 3 {
		t.Fatalf("len(Rows)/TotalCount = %d/%d, want 3/3", len(page.Rows), page.TotalCount)
	}

	rowsByFailureID := make(map[int64]*RunFailureRow, len(page.Rows))
	var legacyChild *RunFailureRow
	for _, row := range page.Rows {
		rowsByFailureID[row.FailureID] = row
		if row.ChildRunID == legacyChildRunID {
			legacyChild = row
		}
	}
	if legacyChild == nil {
		t.Fatalf("history-only child %q not returned alongside structured child", legacyChildRunID)
	}
	if legacyChild.Overridden {
		t.Error("history-only child Overridden = true, want false")
	}

	classified := rowsByFailureID[storedFailureIDs[0]]
	if classified == nil {
		t.Fatalf("classified failure %d not returned", storedFailureIDs[0])
	}
	if classified.ChildRunID != childRunID {
		t.Errorf("classified ChildRunID = %q, want %q", classified.ChildRunID, childRunID)
	}
	if classified.ClassificationState != ClassificationStateAgentClassified {
		t.Errorf("classified state = %q, want %q", classified.ClassificationState, ClassificationStateAgentClassified)
	}
	if classified.ClassifierSource == nil || *classified.ClassifierSource != ClassifierSourceAgent {
		t.Errorf("classified source = %v, want %q", classified.ClassifierSource, ClassifierSourceAgent)
	}
	if classified.ClassificationDescription == nil || *classified.ClassificationDescription != description {
		t.Errorf("classified description = %v, want %q", classified.ClassificationDescription, description)
	}
	if classified.FailureCategory == nil || *classified.FailureCategory != "NETWORK" {
		t.Errorf("classified category = %v, want %q (lowercase parser input stored uppercased)", classified.FailureCategory, "NETWORK")
	}
	if classified.OperatorCategory == nil || *classified.OperatorCategory != operatorCategory {
		t.Errorf("classified operator category = %v, want %q", classified.OperatorCategory, operatorCategory)
	}

	pending := rowsByFailureID[storedFailureIDs[1]]
	if pending == nil {
		t.Fatalf("pending failure %d not returned", storedFailureIDs[1])
	}
	if pending.ClassificationState != ClassificationStatePending {
		t.Errorf("pending state = %q, want %q", pending.ClassificationState, ClassificationStatePending)
	}
	if pending.ClassifierSource != nil || pending.ClassificationDescription != nil {
		t.Errorf("pending source/description = %v/%v, want nil/nil",
			pending.ClassifierSource, pending.ClassificationDescription)
	}
	if pending.OperatorCategory != nil {
		t.Errorf("pending operator category = %v, want nil", pending.OperatorCategory)
	}
	if !classified.Overridden || !pending.Overridden {
		t.Errorf("structured child Overridden = %v/%v, want true/true",
			classified.Overridden, pending.Overridden)
	}
}

func TestStore_GetFailuresForWorkflow_StructuredHierarchyTenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewStore(pool, nil)
	ctx := context.Background()

	tenantA, tenantB := uuid.New(), uuid.New()
	const (
		workflowID      = "shared-structured-workflow"
		parentRunID     = "shared-structured-parent-run"
		orchestrationID = 7301
		phaseID         = 7001
		groupID         = 7101
	)

	exec := func(query string, args pgx.NamedArgs) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args); err != nil {
			t.Fatalf("seed tenant-isolation fixture: %v", err)
		}
	}

	for _, fixture := range []struct {
		tenant         uuid.UUID
		phaseRunID     string
		childRunID     string
		historyChildID string
	}{
		{tenantA, "phase-run-a", "child-run-a", "history-child-a"},
		{tenantB, "phase-run-b", "child-run-b", "history-child-b"},
	} {
		exec(`
			INSERT INTO screentest_runs
				(tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
			VALUES
				(@tenant_uuid, @workflow_id, @run_id, 'test.star', 'test_workflow', '{}'::jsonb, 1)`,
			pgx.NamedArgs{"tenant_uuid": fixture.tenant, "workflow_id": workflowID, "run_id": parentRunID})
		exec(`
			INSERT INTO screentest_phase_runs
				(tenant_uuid, id, screentest_run_id, workflow_id, run_id, phase_number, status)
			VALUES
				(@tenant_uuid, @id, @parent_run_id, 'phase-workflow', @phase_run_id, 1, 'COMPLETED')`,
			pgx.NamedArgs{
				"tenant_uuid":   fixture.tenant,
				"id":            phaseID,
				"parent_run_id": parentRunID,
				"phase_run_id":  fixture.phaseRunID,
			})
		exec(`
			INSERT INTO screentest_node_group_runs
				(tenant_uuid, id, phase_run_id, workflow_id, run_id, status, group_id)
			VALUES
				(@tenant_uuid, @id, @phase_id, 'child-workflow', @child_run_id, 'COMPLETED', 'group-1')`,
			pgx.NamedArgs{
				"tenant_uuid":  fixture.tenant,
				"id":           groupID,
				"phase_id":     phaseID,
				"child_run_id": fixture.childRunID,
			})

		exec(`
			INSERT INTO screentest_history
				(tenant_uuid, orchestration_id, entity_type, test_kind, event_type, workflow_id, run_id)
			VALUES
				(@tenant_uuid, @orchestration_id, 'orchestration', 'test', 'FAILED', @workflow_id, @run_id)`,
			pgx.NamedArgs{
				"tenant_uuid":      fixture.tenant,
				"orchestration_id": orchestrationID,
				"workflow_id":      workflowID,
				"run_id":           parentRunID,
			})
		exec(`
			INSERT INTO screentest_history
				(tenant_uuid, orchestration_id, entity_type, phase_number, group_id, test_kind, event_type, workflow_id, run_id, hostname)
			VALUES
				(@tenant_uuid, @orchestration_id, 'group', 1, 'group-1', 'test', 'FAILED', 'child-workflow', @run_id, 'node-1')`,
			pgx.NamedArgs{
				"tenant_uuid":      fixture.tenant,
				"orchestration_id": orchestrationID,
				"run_id":           fixture.historyChildID,
			})
	}

	seedFailure := func(tenantUUID uuid.UUID, summaryID, resultID, failureID int64, runID, message string) {
		t.Helper()
		exec(`
			INSERT INTO screentest_run_summaries
				(tenant_uuid, id, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
			VALUES
				(@tenant_uuid, @summary_id, @run_id, NOW(), '1.0.1', 'SNST', 'result.json', false)`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID, "summary_id": summaryID, "run_id": runID})
		exec(`
			INSERT INTO screentest_run_results
				(tenant_uuid, id, summary_id, test_name, artifact_path, status)
			VALUES
				(@tenant_uuid, @result_id, @summary_id, 'single_node_nccl', 'artifact.json', 'FAILED')`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID, "result_id": resultID, "summary_id": summaryID})
		exec(`
			INSERT INTO screentest_test_failures
				(tenant_uuid, id, result_id, test_name, error_message)
			VALUES
				(@tenant_uuid, @failure_id, @result_id, 'single_node_nccl', @message)`,
			pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
				"failure_id":  failureID,
				"result_id":   resultID,
				"message":     message,
			})
	}

	// Tenant A owns child-run-a and history-child-a. The child-run-b and
	// history-child-b failures are traps, one per leg of the UNION: each appears
	// only if that leg leaks tenant B's child run into A.
	seedFailure(tenantA, 8001, 8501, 9001, "child-run-a", "tenant A visible failure")
	seedFailure(tenantA, 8002, 8502, 9002, "child-run-b", "tenant A structured orphan")
	seedFailure(tenantA, 8003, 8503, 9003, "history-child-a", "tenant A history failure")
	seedFailure(tenantA, 8004, 8504, 9004, "history-child-b", "tenant A history orphan")
	seedFailure(tenantB, 8001, 8501, 9001, "child-run-b", "tenant B failure")

	// The failure ID collides across tenants. Tenant A has no classification,
	// so an unscoped classification join would incorrectly mark it classified.
	exec(`
		INSERT INTO screentest_failure_classifications
			(tenant_uuid, failure_id, state, source, description)
		VALUES
			(@tenant_uuid, @failure_id, @state, @source, 'tenant B evidence')`,
		pgx.NamedArgs{
			"tenant_uuid": tenantB,
			"failure_id":  int64(9001),
			"state":       ClassificationStateAgentClassified,
			"source":      ClassifierSourceAgent,
		})
	exec(`
		INSERT INTO screentest_classification_corrections
			(tenant_uuid, failure_id, operator_category, corrected_by)
		VALUES
			(@tenant_uuid, @failure_id, 'GPU', 'operator@example.com')`,
		pgx.NamedArgs{"tenant_uuid": tenantB, "failure_id": int64(9001)})

	page, err := store.GetFailuresForWorkflow(ctxWithTenantUUID(tenantA), workflowID, 1, 100)
	if err != nil {
		t.Fatalf("GetFailuresForWorkflow tenant A: %v", err)
	}

	if len(page.Rows) != 2 || page.TotalCount != 2 {
		t.Fatalf("tenant A len(Rows)/TotalCount = %d/%d, want 2/2 (rows %d)",
			len(page.Rows), page.TotalCount, failureIDs(page.Rows))
	}
	gotChildRuns := make([]string, 0, len(page.Rows))
	for _, row := range page.Rows {
		gotChildRuns = append(gotChildRuns, row.ChildRunID)
	}
	slices.Sort(gotChildRuns)
	if !slices.Equal(gotChildRuns, []string{"child-run-a", "history-child-a"}) {
		t.Errorf("tenant A child runs = %v, want [child-run-a history-child-a]", gotChildRuns)
	}
	got := page.Rows[0]
	if got.ChildRunID != "child-run-a" || got.FailureID != 9001 {
		t.Errorf("tenant A row child/failure = %q/%d, want child-run-a/9001", got.ChildRunID, got.FailureID)
	}
	if got.OperatorCategory != nil {
		t.Errorf("tenant A operator category = %v, want nil (tenant B holds the correction)", got.OperatorCategory)
	}
	if got.ClassificationState != ClassificationStatePending || got.ClassifierSource != nil || got.ClassificationDescription != nil {
		t.Errorf("tenant A classification = %q/%v/%v, want pending/nil/nil",
			got.ClassificationState, got.ClassifierSource, got.ClassificationDescription)
	}
}

func failureIDs(rows []*RunFailureRow) []int64 {
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.FailureID)
	}
	return ids
}
