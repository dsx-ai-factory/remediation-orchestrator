// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurmseed

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

type fakeStubWorkflowClient struct {
	listResponses []*workflowservice.ListWorkflowExecutionsResponse
	listErr       error
	terminateErr  error
	executeErr    error
	runID         string

	listRequests []listWorkflowRequest
	terminations []terminatedWorkflow
	executions   []startedWorkflow
}

type listWorkflowRequest struct {
	query         string
	pageSize      int32
	nextPageToken []byte
}

type terminatedWorkflow struct {
	workflowID string
	runID      string
	reason     string
}

type startedWorkflow struct {
	options  client.StartWorkflowOptions
	workflow interface{}
	args     []interface{}
}

type fakeWorkflowRun struct {
	client.WorkflowRun
	id    string
	runID string
}

func (f *fakeWorkflowRun) GetID() string {
	return f.id
}

func (f *fakeWorkflowRun) GetFirstExecutionRunID() string { return f.GetRunID() }

func (f *fakeWorkflowRun) GetRunID() string {
	return f.runID
}

func (f *fakeStubWorkflowClient) ListWorkflow(_ context.Context, request *workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error) {
	f.listRequests = append(f.listRequests, listWorkflowRequest{
		query:         request.Query,
		pageSize:      request.PageSize,
		nextPageToken: request.NextPageToken,
	})
	if f.listErr != nil {
		return nil, f.listErr
	}
	if len(f.listResponses) == 0 {
		return &workflowservice.ListWorkflowExecutionsResponse{}, nil
	}
	response := f.listResponses[0]
	f.listResponses = f.listResponses[1:]
	return response, nil
}

func (f *fakeStubWorkflowClient) TerminateWorkflow(_ context.Context, workflowID string, runID string, reason string, _ ...interface{}) error {
	f.terminations = append(f.terminations, terminatedWorkflow{
		workflowID: workflowID,
		runID:      runID,
		reason:     reason,
	})
	if f.terminateErr != nil {
		return f.terminateErr
	}
	return nil
}

func (f *fakeStubWorkflowClient) ExecuteWorkflow(_ context.Context, options client.StartWorkflowOptions, workflow interface{}, args ...interface{}) (client.WorkflowRun, error) {
	f.executions = append(f.executions, startedWorkflow{
		options:  options,
		workflow: workflow,
		args:     args,
	})
	if f.executeErr != nil {
		return nil, f.executeErr
	}
	runID := f.runID
	if runID == "" {
		runID = "run-live"
	}
	return &fakeWorkflowRun{id: options.ID, runID: runID}, nil
}

func TestSeedStubWorkflowsForActiveHistory(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)
	baseTime := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)

	insertHistoryRows(t, ctx, pool,
		activeHistoryRow(baseTime, "node-active", "wf-active-entered", "run-recorded-1", 101),
		diagnosedHistoryRow(baseTime.Add(time.Minute), "node-active", "wf-active-current", "run-recorded-2", 101),
		activeHistoryRow(baseTime, "node-exited", "wf-exited", "run-exited", 102),
		exitedHistoryRow(baseTime.Add(time.Minute), "node-exited", "wf-exited", "run-exited", 102),
		missingWorkflowHistoryRow(baseTime, "node-missing-workflow", 103),
	)

	fakeClient := &fakeStubWorkflowClient{
		runID: "run-live",
		listResponses: []*workflowservice.ListWorkflowExecutionsResponse{
			{
				Executions: []*workflowpb.WorkflowExecutionInfo{
					stubWorkflowExecution("old-wf-1", "old-run-1"),
				},
				NextPageToken: []byte("next"),
			},
			{
				Executions: []*workflowpb.WorkflowExecutionInfo{
					stubWorkflowExecution("old-wf-2", "old-run-2"),
				},
			},
		},
	}

	startedCount, err := SeedStubWorkflowsForActiveHistory(ctx, pool, fakeClient, "task-q", workflowexec.NewTenantExecutor(workflowexec.ModeSingle))
	if err != nil {
		t.Fatalf("SeedStubWorkflowsForActiveHistory returned error: %v", err)
	}
	if startedCount != 1 {
		t.Fatalf("startedCount = %d, want 1", startedCount)
	}

	if len(fakeClient.listRequests) != 2 {
		t.Fatalf("ListWorkflow calls = %d, want 2", len(fakeClient.listRequests))
	}
	firstListRequest := fakeClient.listRequests[0]
	if firstListRequest.pageSize != visibilityQueryPageSize {
		t.Fatalf("PageSize = %d, want %d", firstListRequest.pageSize, visibilityQueryPageSize)
	}
	for _, want := range []string{
		"WorkflowType = " + strconv.Quote(StubBreakfixWorkflowName),
		"ScriptWorkflowName = " + strconv.Quote(SeedScriptWorkflowName),
		"CreatedBy = " + strconv.Quote(SeedCreatedBy),
		"ExecutionStatus = " + strconv.Quote("Running"),
	} {
		if !strings.Contains(firstListRequest.query, want) {
			t.Fatalf("cleanup query %q does not include %q", firstListRequest.query, want)
		}
	}
	if string(fakeClient.listRequests[1].nextPageToken) != "next" {
		t.Fatalf("second NextPageToken = %q, want next", fakeClient.listRequests[1].nextPageToken)
	}

	if len(fakeClient.terminations) != 2 {
		t.Fatalf("TerminateWorkflow calls = %d, want 2", len(fakeClient.terminations))
	}
	if fakeClient.terminations[0] != (terminatedWorkflow{workflowID: "old-wf-1", runID: "old-run-1", reason: stubWorkflowTerminateNote}) {
		t.Fatalf("first termination = %+v", fakeClient.terminations[0])
	}

	if len(fakeClient.executions) != 1 {
		t.Fatalf("ExecuteWorkflow calls = %d, want 1", len(fakeClient.executions))
	}
	execution := fakeClient.executions[0]
	if execution.workflow != StubBreakfixWorkflowName {
		t.Fatalf("workflow = %v, want %s", execution.workflow, StubBreakfixWorkflowName)
	}
	if execution.options.ID != "wf-active-current" {
		t.Fatalf("StartWorkflowOptions.ID = %q, want wf-active-current", execution.options.ID)
	}
	if execution.options.TaskQueue != "task-q" {
		t.Fatalf("TaskQueue = %q, want task-q", execution.options.TaskQueue)
	}
	if execution.options.WorkflowIDReusePolicy != enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE {
		t.Fatalf("WorkflowIDReusePolicy = %s, want ALLOW_DUPLICATE", execution.options.WorkflowIDReusePolicy)
	}
	if execution.options.WorkflowIDConflictPolicy != enumspb.WORKFLOW_ID_CONFLICT_POLICY_TERMINATE_EXISTING {
		t.Fatalf("WorkflowIDConflictPolicy = %s, want TERMINATE_EXISTING", execution.options.WorkflowIDConflictPolicy)
	}
	requireSearchAttribute(t, execution.options.TypedSearchAttributes, "Hostname", "node-active")
	requireSearchAttribute(t, execution.options.TypedSearchAttributes, "ClusterID", "cluster-a")
	requireSearchAttribute(t, execution.options.TypedSearchAttributes, "ScriptWorkflowName", SeedScriptWorkflowName)
	requireSearchAttribute(t, execution.options.TypedSearchAttributes, "CreatedBy", SeedCreatedBy)
	requireSearchAttribute(t, execution.options.TypedSearchAttributes, "TenantUUID", tenant.DefaultTenantUUID.String())

	runIDs := runIDsForBreakfix(t, ctx, pool, 101)
	if len(runIDs) != 2 {
		t.Fatalf("runIDs for active breakfix = %v, want 2 rows", runIDs)
	}
	for _, runID := range runIDs {
		if runID != "run-live" {
			t.Fatalf("runID = %q, want run-live; all run IDs: %v", runID, runIDs)
		}
	}
}

func TestRestartStubWorkflow(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)
	baseTime := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	insertHistoryRows(t, ctx, pool,
		activeHistoryRow(baseTime, "node-target", "wf-target", "run-cancelled", 301),
		activeHistoryRow(baseTime, "node-other", "wf-other", "run-other", 302),
	)
	fakeClient := &fakeStubWorkflowClient{runID: "run-restarted"}

	err := RestartStubWorkflow(ctx, pool, fakeClient, "task-q", workflowexec.NewTenantExecutor(workflowexec.ModeSingle), "wf-target")
	if err != nil {
		t.Fatalf("RestartStubWorkflow returned error: %v", err)
	}

	if len(fakeClient.listRequests) != 0 || len(fakeClient.terminations) != 0 {
		t.Fatalf("other stub workflows were touched: list=%d terminate=%d", len(fakeClient.listRequests), len(fakeClient.terminations))
	}
	if len(fakeClient.executions) != 1 {
		t.Fatalf("ExecuteWorkflow calls = %d, want 1", len(fakeClient.executions))
	}
	execution := fakeClient.executions[0]
	if execution.options.ID != "wf-target" {
		t.Fatalf("StartWorkflowOptions.ID = %q, want wf-target", execution.options.ID)
	}
	requireSearchAttribute(t, execution.options.TypedSearchAttributes, "TenantUUID", tenant.DefaultTenantUUID.String())
	if runIDs := runIDsForBreakfix(t, ctx, pool, 301); len(runIDs) != 1 || runIDs[0] != "run-restarted" {
		t.Fatalf("target run IDs = %v, want [run-restarted]", runIDs)
	}
	if runIDs := runIDsForBreakfix(t, ctx, pool, 302); len(runIDs) != 1 || runIDs[0] != "run-other" {
		t.Fatalf("other run IDs = %v, want [run-other]", runIDs)
	}

	err = RestartStubWorkflow(ctx, pool, fakeClient, "task-q", workflowexec.NewTenantExecutor(workflowexec.ModeSingle), "wf-missing")
	if err == nil || !strings.Contains(err.Error(), `no active seeded breakfix for workflow "wf-missing"`) {
		t.Fatalf("missing workflow error = %v", err)
	}
}

func TestTerminateExistingStubsSkipsOtherTenant(t *testing.T) {
	otherTenantWorkflow := stubWorkflowExecution("other-tenant-wf", "other-run")
	otherTenantWorkflow.SearchAttributes = &commonpb.SearchAttributes{
		IndexedFields: map[string]*commonpb.Payload{
			core.SearchAttributeTenantUUID: {Data: []byte(`"bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"`)},
		},
	}

	fakeClient := &fakeStubWorkflowClient{
		listResponses: []*workflowservice.ListWorkflowExecutionsResponse{
			{
				Executions: []*workflowpb.WorkflowExecutionInfo{
					stubWorkflowExecution("default-legacy-wf", "default-run"),
					otherTenantWorkflow,
				},
			},
		},
	}

	if err := terminateExistingStubs(t.Context(), fakeClient); err != nil {
		t.Fatalf("terminateExistingStubs returned error: %v", err)
	}
	if len(fakeClient.terminations) != 1 {
		t.Fatalf("TerminateWorkflow calls = %d, want 1", len(fakeClient.terminations))
	}
	if fakeClient.terminations[0].workflowID != "default-legacy-wf" {
		t.Fatalf("terminated workflow = %q, want default legacy workflow", fakeClient.terminations[0].workflowID)
	}
}

func TestSeedStubWorkflowsForActiveHistoryRequiresTaskQueue(t *testing.T) {
	fakeClient := &fakeStubWorkflowClient{}
	count, err := SeedStubWorkflowsForActiveHistory(t.Context(), nil, fakeClient, "", workflowexec.NewTenantExecutor(workflowexec.ModeSingle))
	if err == nil {
		t.Fatal("expected task queue error")
	}
	if count != 0 {
		t.Fatalf("count = %d, want 0", count)
	}
	if len(fakeClient.listRequests) != 0 {
		t.Fatalf("ListWorkflow calls = %d, want 0", len(fakeClient.listRequests))
	}
}

func TestSeedStubWorkflowsForActiveHistoryPropagatesTemporalErrors(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)
	insertHistoryRow(t, ctx, pool, activeHistoryRow(time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC), "node-active", "wf-active", "run-recorded", 201))

	for _, tc := range []struct {
		name       string
		client     *fakeStubWorkflowClient
		wantErr    string
		wantStarts int
	}{
		{
			name: "list error",
			client: &fakeStubWorkflowClient{
				listErr: errors.New("visibility unavailable"),
			},
			wantErr: "list stub workflows",
		},
		{
			name: "terminate error",
			client: &fakeStubWorkflowClient{
				listResponses: []*workflowservice.ListWorkflowExecutionsResponse{{
					Executions: []*workflowpb.WorkflowExecutionInfo{
						stubWorkflowExecution("old-wf", "old-run"),
					},
				}},
				terminateErr: errors.New("terminate unavailable"),
			},
			wantErr: "terminate stub workflow old-wf/old-run",
		},
		{
			name: "execute error",
			client: &fakeStubWorkflowClient{
				executeErr: errors.New("start unavailable"),
			},
			wantErr:    "start stub workflow \"wf-active\"",
			wantStarts: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := SeedStubWorkflowsForActiveHistory(ctx, pool, tc.client, "task-q", workflowexec.NewTenantExecutor(workflowexec.ModeSingle))
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %q, want to contain %q", err.Error(), tc.wantErr)
			}
			if len(tc.client.executions) != tc.wantStarts {
				t.Fatalf("ExecuteWorkflow calls = %d, want %d", len(tc.client.executions), tc.wantStarts)
			}
		})
	}
}

func insertHistoryRow(t *testing.T, ctx context.Context, pool *pgxpool.Pool, row history.NodeHistory) {
	t.Helper()
	_, err := pool.Exec(ctx, `
		INSERT INTO node_history (hostname, cluster_id, workflow_id, run_id, event_type, occurred_at, created_at, breakfix_id, tenant_uuid)
		VALUES ($1, $2, $3, $4, $5, $6, $6, $7, $8)`,
		row.Hostname,
		row.ClusterID,
		row.WorkflowID,
		row.RunID,
		row.EventType,
		row.OccurredAt,
		row.BreakfixID,
		tenant.DefaultTenantUUID,
	)
	if err != nil {
		t.Fatalf("insert history row: %v", err)
	}
}

func insertHistoryRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool, rows ...history.NodeHistory) {
	t.Helper()
	for _, row := range rows {
		insertHistoryRow(t, ctx, pool, row)
	}
}

func activeHistoryRow(occurredAt time.Time, hostname, workflowID, runID string, breakfixID int) history.NodeHistory {
	return history.NodeHistory{
		OccurredAt: occurredAt,
		Hostname:   hostname,
		ClusterID:  "cluster-a",
		WorkflowID: workflowID,
		RunID:      runID,
		EventType:  history.ENTERED_BREAKFIX,
		BreakfixID: breakfixID,
	}
}

func exitedHistoryRow(occurredAt time.Time, hostname, workflowID, runID string, breakfixID int) history.NodeHistory {
	row := activeHistoryRow(occurredAt, hostname, workflowID, runID, breakfixID)
	row.EventType = history.EXITED_BREAKFIX
	return row
}

func diagnosedHistoryRow(occurredAt time.Time, hostname, workflowID, runID string, breakfixID int) history.NodeHistory {
	row := activeHistoryRow(occurredAt, hostname, workflowID, runID, breakfixID)
	row.EventType = history.DIAGNOSED
	return row
}

func missingWorkflowHistoryRow(occurredAt time.Time, hostname string, breakfixID int) history.NodeHistory {
	return history.NodeHistory{
		OccurredAt: occurredAt,
		Hostname:   hostname,
		ClusterID:  "cluster-a",
		EventType:  history.ENTERED_BREAKFIX,
		BreakfixID: breakfixID,
	}
}

func stubWorkflowExecution(workflowID, runID string) *workflowpb.WorkflowExecutionInfo {
	return &workflowpb.WorkflowExecutionInfo{
		Execution: &commonpb.WorkflowExecution{
			WorkflowId: workflowID,
			RunId:      runID,
		},
	}
}

func requireSearchAttribute(t *testing.T, attrs temporal.SearchAttributes, name string, want string) {
	t.Helper()
	got, ok := attrs.GetKeyword(temporal.NewSearchAttributeKeyKeyword(name))
	if !ok {
		t.Fatalf("missing search attribute %s", name)
	}
	if got != want {
		t.Fatalf("%s search attribute = %q, want %q", name, got, want)
	}
}

func runIDsForBreakfix(t *testing.T, ctx context.Context, pool *pgxpool.Pool, breakfixID int) []string {
	t.Helper()
	rows, err := pool.Query(ctx, `
		SELECT run_id
		FROM node_history
		WHERE tenant_uuid = $1 AND breakfix_id = $2
		ORDER BY occurred_at, id`, tenant.DefaultTenantUUID, breakfixID)
	if err != nil {
		t.Fatalf("query run IDs: %v", err)
	}
	defer rows.Close()

	runIDs := []string{}
	for rows.Next() {
		var runID string
		if err := rows.Scan(&runID); err != nil {
			t.Fatalf("scan run ID: %v", err)
		}
		runIDs = append(runIDs, runID)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate run IDs: %v", err)
	}
	return runIDs
}
