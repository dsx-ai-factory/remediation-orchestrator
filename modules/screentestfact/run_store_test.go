// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/neilotoole/slogt"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/mocks"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/orchestration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

func TestRunStorePinsTargetAndPreservesLogicalRunState(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	otherTenantUUID := uuid.New()
	otherTenant := tenantcontext.WithTenantUUIDInContext(t.Context(), otherTenantUUID.String())
	first := scriptrt.Script{Name: "validation.star", TenantUUID: tenantUUID, ID: uuid.New()}
	m := &Module{
		pool:   pool,
		kg:     knowledge.New(pool),
		logger: slogt.New(t),
		store:  mockstore.NewMockStore(mockstore.MockStoreData{Scripts: []scriptrt.Script{first}}),
	}
	const callbackID = "callback-workflow"
	const workflowID = "wrapper-workflow"
	const runID = "wrapper-run"
	requestID := uuid.New()
	nodes := make([]any, 1024)
	for i := range nodes {
		nodes[i] = fmt.Sprintf("node-%04d", i)
	}
	options := screenTestLaunchOptions{
		ScriptName: first.Name, WorkflowName: "validate", Args: map[string]any{"nodes": nodes, "mode": "full"},
	}
	if recordErr := m.recordScreenTestRequest(ctx, requestID, options, "operator"); recordErr != nil {
		t.Fatal(recordErr)
	}
	_, err := pool.Exec(otherTenant, `INSERT INTO screentestfact_runs (tenant_uuid, id, request_id, callback_workflow_id, workflow_id)
		VALUES ($1, $2, $3, $4, $5)`, otherTenantUUID, uuid.New(), requestID, callbackID, workflowID)
	var foreignKeyErr *pgconn.PgError
	if !errors.As(err, &foreignKeyErr) || foreignKeyErr.Code != "23503" {
		t.Fatalf("cross-tenant request link error = %v, want foreign key violation", err)
	}
	insertRunStoreCallback(t, ctx, orchestration.NewRunStore(pool), callbackID, requestID)
	id, err := m.admitScreenTestRequest(ctx, callbackID, requestID, workflowID)
	if err != nil || id == uuid.Nil || id == requestID {
		t.Fatalf("admit request = %s, %v, want a distinct run UUID", id, err)
	}
	startedAt := time.Now().UTC().Truncate(time.Microsecond)
	loadArgs := loadScreenTestRunArgs{ID: id.String(), RequestID: requestID.String(), WorkflowID: workflowID, RunID: runID, StartedAt: startedAt}
	wrongID := loadArgs
	wrongID.ID = uuid.NewString()
	_, wrongErr := m.loadScreenTestRun(ctx, wrongID)
	requireInvalidScreenTestRequest(t, wrongErr)
	wrongWorkflow := loadArgs
	wrongWorkflow.WorkflowID = "other-wrapper"
	_, wrongErr = m.loadScreenTestRun(ctx, wrongWorkflow)
	requireInvalidScreenTestRequest(t, wrongErr)
	_, foreignErr := m.loadScreenTestRun(otherTenant, loadArgs)
	requireInvalidScreenTestRequest(t, foreignErr)

	verifyPin := func() {
		t.Helper()
		loaded, loadErr := m.loadScreenTestRun(ctx, loadArgs)
		if loadErr != nil || loaded == nil || loaded.Options.ScriptID == nil || *loaded.Options.ScriptID != first.ID {
			t.Fatalf("load pinned script = %+v, %v, want revision %s", loaded, loadErr, first.ID)
		}
		if loaded.Options.ScriptName != options.ScriptName || loaded.Options.WorkflowName != options.WorkflowName || !reflect.DeepEqual(loaded.Options.Args, options.Args) {
			t.Fatal("runner load changed the requested target or arguments")
		}
	}
	verifyPin()
	second := scriptrt.Script{Name: first.Name, TenantUUID: tenantUUID, ID: uuid.New()}
	m.store = mockstore.NewMockStore(mockstore.MockStoreData{Scripts: []scriptrt.Script{first, second}})
	loadArgs.StartedAt = startedAt.Add(time.Minute)
	verifyPin()
	original, getErr := m.loadScreenTestRequest(ctx, tenantUUID, requestID)
	if getErr != nil || original == nil || !reflect.DeepEqual(original.Options, options) || original.CustomWorkflowIDPrefix != "operator" {
		t.Fatalf("original request changed while pinning the target: %v", getErr)
	}
	wrongRun := loadArgs
	wrongRun.RunID = "other-wrapper-run"
	_, wrongErr = m.loadScreenTestRun(ctx, wrongRun)
	requireInvalidScreenTestRequest(t, wrongErr)

	state := RunState{
		ID: id.String(), RequestID: requestID.String(), WorkflowID: workflowID, RunID: runID,
		TestWorkflowID: "test-workflow", TestRunID: "test-run", ScriptID: &first.ID,
		Status: RunStatusRunning, StartedAt: startedAt,
	}
	_, foreignErr = m.updateScreenTestRun(otherTenant, state)
	requireInvalidScreenTestRequest(t, foreignErr)
	wrongState := state
	wrongState.ID = wrongID.ID
	_, wrongErr = m.updateScreenTestRun(ctx, wrongState)
	requireInvalidScreenTestRequest(t, wrongErr)
	wrongState = state
	wrongState.RunID = wrongRun.RunID
	_, wrongErr = m.updateScreenTestRun(ctx, wrongState)
	requireInvalidScreenTestRequest(t, wrongErr)
	if _, updateErr := m.updateScreenTestRun(ctx, state); updateErr != nil {
		t.Fatal(updateErr)
	}

	readState := func(id uuid.UUID) (RunState, *time.Time) {
		t.Helper()
		var saved RunState
		var callback, status string
		var outcome map[string]any
		var completedAt *time.Time
		if scanErr := pool.QueryRow(ctx, `SELECT id::text, request_id::text, callback_workflow_id, workflow_id, run_id,
			script_id, COALESCE(test_workflow_id, ''), COALESCE(test_run_id, ''), status, outcome, error, started_at, completed_at
			FROM screentestfact_runs WHERE tenant_uuid = $1 AND id = $2`, tenantUUID, id).Scan(
			&saved.ID, &saved.RequestID, &callback, &saved.WorkflowID, &saved.RunID, &saved.ScriptID, &saved.TestWorkflowID, &saved.TestRunID,
			&status, &outcome, &saved.Error, &saved.StartedAt, &completedAt); scanErr != nil {
			t.Fatal(scanErr)
		}
		if callback != callbackID {
			t.Fatalf("saved callback ID = %q, want %q", callback, callbackID)
		}
		saved.Status = RunStatus(status)
		saved.StartedAt = saved.StartedAt.UTC()
		if outcome != nil {
			saved.Outcome = outcome
		}
		return saved, completedAt
	}
	if saved, completed := readState(id); !reflect.DeepEqual(saved, state) || completed != nil {
		t.Fatalf("running state = %+v, completed_at = %v, want %+v and no completion", saved, completed, state)
	}

	state.Status = RunStatusCompleted
	state.Outcome = map[string]any{"result": false, "details": []any{"test returned a failing verdict"}}
	if _, updateErr := m.updateScreenTestRun(ctx, state); updateErr != nil {
		t.Fatal(updateErr)
	}
	finished, completed := readState(id)
	if !reflect.DeepEqual(finished, state) || completed == nil || completed.IsZero() {
		t.Fatalf("completed state = %+v, completed_at = %v, want %+v and a completion time", finished, completed, state)
	}

	late := state
	late.Status = RunStatusFailed
	late.Outcome = nil
	late.Error = "late failure"
	if _, updateErr := m.updateScreenTestRun(ctx, late); updateErr != nil {
		requireInvalidScreenTestRequest(t, updateErr)
	}
	late.Status = RunStatusRunning
	late.TestWorkflowID = "different-test-workflow"
	late.Error = ""
	if _, updateErr := m.updateScreenTestRun(ctx, late); updateErr != nil {
		requireInvalidScreenTestRequest(t, updateErr)
	}
	_, loadErr := m.loadScreenTestRun(ctx, loadArgs)
	requireInvalidScreenTestRequest(t, loadErr)
	retryID, err := m.admitScreenTestRequest(ctx, callbackID, requestID, workflowID)
	if err != nil || retryID != id {
		t.Fatalf("retry completed run = %s, %v, want original ID %s", retryID, err, id)
	}
	if saved, savedCompletion := readState(id); !reflect.DeepEqual(saved, state) || savedCompletion == nil || !savedCompletion.Equal(*completed) {
		t.Fatalf("late updates changed completed state to %+v, completed_at = %v", saved, savedCompletion)
	}

	const secondWorkflowID = "second-wrapper-workflow"
	secondID, err := m.admitScreenTestRequest(ctx, callbackID, requestID, secondWorkflowID)
	if err != nil || secondID == uuid.Nil || secondID == id {
		t.Fatalf("admit second run = %s, %v, want a new ID", secondID, err)
	}
	secondState := RunState{
		ID: secondID.String(), RequestID: requestID.String(), WorkflowID: secondWorkflowID, RunID: "second-wrapper-run",
		Status: RunStatusFailed, StartedAt: startedAt.Add(time.Minute), Error: "second run failed",
	}
	loaded, err := m.loadScreenTestRun(ctx, loadScreenTestRunArgs{
		ID: secondState.ID, RequestID: secondState.RequestID, WorkflowID: secondState.WorkflowID,
		RunID: secondState.RunID, StartedAt: secondState.StartedAt,
	})
	if err != nil || loaded == nil || loaded.Options.ScriptID == nil || *loaded.Options.ScriptID != second.ID {
		t.Fatalf("load second run = %+v, %v, want independently pinned revision %s", loaded, err, second.ID)
	}
	secondState.ScriptID = &second.ID
	if _, err := m.updateScreenTestRun(ctx, secondState); err != nil {
		t.Fatal(err)
	}
	if saved, secondCompletion := readState(secondID); !reflect.DeepEqual(saved, secondState) || secondCompletion == nil {
		t.Fatalf("second run = %+v, completed_at = %v, want %+v and a completion time", saved, secondCompletion, secondState)
	}
	if saved, savedCompletion := readState(id); !reflect.DeepEqual(saved, state) || savedCompletion == nil || !savedCompletion.Equal(*completed) {
		t.Fatalf("second run changed the first to %+v, completed_at = %v", saved, savedCompletion)
	}
}

func TestUpdateScreenTestRunPreservesStringOutcome(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID, requestID := uuid.New(), uuid.New()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	m := &Module{pool: pool, kg: knowledge.New(pool), logger: slogt.New(t)}
	options := screenTestLaunchOptions{ScriptName: "validation.star", WorkflowName: "validate"}
	if err := m.recordScreenTestRequest(ctx, requestID, options, ""); err != nil {
		t.Fatal(err)
	}
	const callbackID = "callback-workflow"
	const workflowID = "wrapper-workflow"
	insertRunStoreCallback(t, ctx, orchestration.NewRunStore(pool), callbackID, requestID)
	id, err := m.admitScreenTestRequest(ctx, callbackID, requestID, workflowID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.updateScreenTestRun(ctx, RunState{
		ID: id.String(), RequestID: requestID.String(), WorkflowID: workflowID, RunID: "wrapper-run",
		Status: RunStatusCompleted, Outcome: "false", StartedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	var saved string
	if err := pool.QueryRow(ctx, `SELECT outcome::text FROM screentestfact_runs
		WHERE tenant_uuid = $1 AND id = $2`, tenantUUID, id).Scan(&saved); err != nil {
		t.Fatal(err)
	}
	if saved != `"false"` {
		t.Fatalf("saved JSON outcome = %s, want the JSON string %q", saved, "false")
	}
}

func TestLoadScreenTestRunRejectsMismatchedPinnedScript(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	const requestedScript = "validation.star"
	for _, tc := range []struct {
		name   string
		script scriptrt.Script
	}{
		{name: "wrong script name", script: scriptrt.Script{ID: uuid.New(), Name: "other.star", TenantUUID: tenantUUID}},
		{name: "wrong tenant", script: scriptrt.Script{ID: uuid.New(), Name: requestedScript, TenantUUID: uuid.New()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &Module{
				pool:   pool,
				kg:     knowledge.New(pool),
				logger: slogt.New(t),
				store:  mockstore.NewMockStore(mockstore.MockStoreData{Scripts: []scriptrt.Script{tc.script}}),
			}
			requestID := uuid.New()
			options := screenTestLaunchOptions{ScriptName: requestedScript, ScriptID: &tc.script.ID, WorkflowName: "validate"}
			if recordErr := m.recordScreenTestRequest(ctx, requestID, options, ""); recordErr != nil {
				t.Fatal(recordErr)
			}
			callbackID := "callback-" + requestID.String()
			workflowID := "wrapper-" + requestID.String()
			insertRunStoreCallback(t, ctx, orchestration.NewRunStore(pool), callbackID, requestID)
			id, admitErr := m.admitScreenTestRequest(ctx, callbackID, requestID, workflowID)
			if admitErr != nil {
				t.Fatal(admitErr)
			}
			loaded, loadErr := m.loadScreenTestRun(ctx, loadScreenTestRunArgs{
				ID: id.String(), RequestID: requestID.String(), WorkflowID: workflowID, RunID: "wrapper-run", StartedAt: time.Now(),
			})
			requireInvalidScreenTestRequest(t, loadErr)
			if loaded != nil {
				t.Fatalf("loaded mismatched request %+v", loaded)
			}
			var status string
			var started bool
			if scanErr := pool.QueryRow(ctx, `SELECT status, started_at IS NOT NULL FROM screentestfact_runs
				WHERE tenant_uuid = $1 AND id = $2`, tenantUUID, id).Scan(&status, &started); scanErr != nil {
				t.Fatal(scanErr)
			}
			if status != string(RunStatusNotStarted) || started {
				t.Fatalf("saved status = %q, started = %v, want NOT_STARTED without a start timestamp", status, started)
			}
		})
	}
}

func requireInvalidScreenTestRequest(t *testing.T, err error) {
	t.Helper()
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || appErr.Type() != "InvalidScreenTestRequest" || !appErr.NonRetryable() {
		t.Fatalf("error = %v, want nonretryable InvalidScreenTestRequest", err)
	}
}

func TestStartScreenTestRequestStartsWrapper(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.NewString()
	const tenantID = "test-tenant"
	ctx := tenantcontext.WithTenantIDInContext(tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID), tenantID)
	m := &Module{
		pool:                   pool,
		kg:                     knowledge.New(pool),
		logger:                 slogt.New(t),
		tenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti),
	}
	requestID := uuid.New()
	options := screenTestLaunchOptions{ScriptName: "validation.star", WorkflowName: "validate"}
	if recordErr := m.recordScreenTestRequest(ctx, requestID, options, "operator"); recordErr != nil {
		t.Fatal(recordErr)
	}
	const callbackID = "request-callback"
	store := orchestration.NewRunStore(pool)
	insertRunStoreCallback(t, ctx, store, callbackID, requestID)

	wantWorkflowID := tenantID + ":" + tenantUUID + ":screentestfact-operator-validate-" + strings.ReplaceAll(requestID.String(), "-", "")
	const runID = "wrapper-run"
	run := mocks.NewWorkflowRun(t)
	run.On("GetID").Return(wantWorkflowID)
	run.On("GetRunID").Return(runID)
	temporalClient := mocks.NewClient(t)
	var wrapperArgs []runScreenTestArgs
	temporalClient.On("ExecuteWorkflow", mock.Anything, mock.MatchedBy(func(start client.StartWorkflowOptions) bool {
		return start.ID == wantWorkflowID && start.TaskQueue == core.ScriptWorkflowName &&
			start.WorkflowIDReusePolicy == enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE &&
			start.WorkflowIDConflictPolicy == enums.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING
	}), RunWorkflowName, mock.MatchedBy(func(args runScreenTestArgs) bool {
		id, err := uuid.Parse(args.ID)
		return err == nil && id != uuid.Nil && args.RequestID == requestID.String()
	})).Run(func(args mock.Arguments) {
		wrapperArgs = append(wrapperArgs, args.Get(3).(runScreenTestArgs))
	}).Return(run, nil).Twice()

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: callbackID})
	env.SetContextPropagators([]workflow.ContextPropagator{tenantcontext.NewPropagator()})
	env.SetWorkerOptions(worker.Options{Interceptors: []interceptor.WorkerInterceptor{temporaltest.ActivityClient(temporalClient)}})
	const activityName = "start_screen_test_request"
	env.RegisterActivityWithOptions(m.startScreenTestRequest, activity.RegisterOptions{Name: activityName})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = tenantcontext.WithTenantID(tenantcontext.WithTenantUUID(ctx, tenantUUID), tenantID)
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: time.Minute,
			RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 1},
		})
		args := startScreenTestRequestArgs{RequestID: requestID.String()}
		for range 2 {
			var result startScreenTestRequestResult
			if activityErr := workflow.ExecuteActivity(ctx, activityName, args).Get(ctx, &result); activityErr != nil {
				return activityErr
			}
			if result.WorkflowID != wantWorkflowID || result.RunID != runID {
				return fmt.Errorf("start result = %+v, want workflow %q and run %q", result, wantWorkflowID, runID)
			}
		}
		return nil
	})
	if workflowErr := env.GetWorkflowError(); workflowErr != nil {
		t.Fatal(workflowErr)
	}
	admitted, getErr := store.Get(ctx, ModuleName, callbackID)
	if getErr != nil || admitted == nil || admitted.IngestionState != orchestration.Accepted {
		t.Fatalf("callback run = %+v, %v, want accepted", admitted, getErr)
	}
	if len(wrapperArgs) != 2 || wrapperArgs[0] != wrapperArgs[1] {
		t.Fatalf("wrapper start arguments = %+v, want two calls with the same run and request IDs", wrapperArgs)
	}
	var status, savedCallbackID, savedWorkflowID string
	var startedAt, completedAt *time.Time
	var count int
	if scanErr := pool.QueryRow(ctx, `SELECT status, callback_workflow_id, workflow_id, started_at, completed_at,
		(SELECT count(*) FROM screentestfact_runs WHERE tenant_uuid = $1 AND request_id = $2)
		FROM screentestfact_runs WHERE tenant_uuid = $1 AND request_id = $2 AND id = $3`, tenantUUID, requestID, wrapperArgs[0].ID).Scan(
		&status, &savedCallbackID, &savedWorkflowID, &startedAt, &completedAt, &count); scanErr != nil {
		t.Fatal(scanErr)
	}
	if count != 1 {
		t.Fatalf("saved runs = %d, want one after launch retry", count)
	}
	if status != string(RunStatusNotStarted) || startedAt != nil || completedAt != nil {
		t.Fatalf("admitted run status = %q, started_at = %v, completed_at = %v, want NOT_STARTED with no timestamps", status, startedAt, completedAt)
	}
	if savedCallbackID != callbackID || savedWorkflowID != wantWorkflowID {
		t.Fatalf("saved callback ID = %q, workflow ID = %q, want %q and %q", savedCallbackID, savedWorkflowID, callbackID, wantWorkflowID)
	}
}

func insertRunStoreCallback(t *testing.T, ctx context.Context, store *orchestration.RunStore, callbackID string, requestID uuid.UUID) {
	t.Helper()
	if _, _, err := store.Insert(ctx, orchestration.Run{
		OrchestrationType: ModuleName,
		ScriptID:          uuid.New(),
		ScriptName:        "request_callback.star",
		CallbackName:      "start_request",
		WorkflowName:      "start_request",
		Source:            ModuleName,
		Fact:              requestedFactName,
		SystemKey:         requestID.String(),
		FactObservedAt:    time.Now(),
		WorkflowID:        callbackID,
		IngestionDeadline: time.Now().Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
}
