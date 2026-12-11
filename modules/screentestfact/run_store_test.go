// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/orchestration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

func TestRunStorePinsTargetAndPreservesLogicalRunState(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := tenantcontext.WithTenantIDInContext(tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String()), "test-tenant")
	otherTenantUUID := uuid.New()
	otherTenant := tenantcontext.WithTenantUUIDInContext(t.Context(), otherTenantUUID.String())
	first := scriptrt.Script{Name: "validation.star", TenantUUID: tenantUUID, ID: uuid.New()}
	m := &Module{
		pool:                   pool,
		kg:                     knowledge.New(pool),
		logger:                 slogt.New(t),
		store:                  mockstore.NewMockStore(mockstore.MockStoreData{Scripts: []scriptrt.Script{first}}),
		tenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti),
	}
	const runID = "wrapper-run"
	requestID := uuid.New()
	nodes := make([]any, 1024)
	for i := range nodes {
		nodes[i] = fmt.Sprintf("node-%04d", i)
	}
	options := screenTestLaunchOptions{
		ScriptName: first.Name, WorkflowName: "validate", Args: map[string]any{"nodes": nodes, "mode": "full"},
	}
	snapshot := screenTestRequestOptions{Options: options, CustomWorkflowIDPrefix: "operator"}
	if recordErr := m.saveRequestAndPublishFact(ctx, requestID, options, "operator"); recordErr != nil {
		t.Fatal(recordErr)
	}
	_, err := pool.Exec(otherTenant, `INSERT INTO screentestfact_runs (tenant_uuid, id, request_id, callback_workflow_id, workflow_id, options)
		VALUES ($1, $2, $3, $4, $5, $6)`, otherTenantUUID, uuid.New(), requestID, "foreign-callback", "foreign-wrapper", snapshot)
	var foreignKeyErr *pgconn.PgError
	if !errors.As(err, &foreignKeyErr) || foreignKeyErr.Code != "23503" {
		t.Fatalf("cross-tenant request link error = %v, want foreign key violation", err)
	}
	callback := callbackExecution{WorkflowID: "callback-workflow", RunID: "callback-run"}
	store := orchestration.NewRunStore(pool)
	insertRunStoreCallback(t, ctx, store, callback)
	setRunStoreCallbackDecision(t, ctx, store, callback, orchestration.Accepted)
	launch, err := m.createScreenTestRun(ctx, callback, snapshot, &requestID)
	if err != nil || launch.ID == uuid.Nil || launch.ID == requestID {
		t.Fatalf("create run = %+v, %v, want a distinct run UUID", launch, err)
	}
	id, workflowID := launch.ID, launch.WorkflowID
	startedAt := time.Now().UTC().Truncate(time.Microsecond)
	loadArgs := loadScreenTestRunArgs{ID: id.String(), WorkflowID: workflowID, RunID: runID, StartedAt: startedAt}
	wrongID := loadArgs
	wrongID.ID = uuid.NewString()
	_, wrongErr := m.loadScreenTestRunActivity(ctx, wrongID)
	requireInvalidScreenTestRun(t, wrongErr)
	wrongWorkflow := loadArgs
	wrongWorkflow.WorkflowID = "other-wrapper"
	_, wrongErr = m.loadScreenTestRunActivity(ctx, wrongWorkflow)
	requireInvalidScreenTestRun(t, wrongErr)
	_, foreignErr := m.loadScreenTestRunActivity(otherTenant, loadArgs)
	requireInvalidScreenTestRun(t, foreignErr)

	verifyPin := func() {
		t.Helper()
		loaded, loadErr := m.loadScreenTestRunActivity(ctx, loadArgs)
		if loadErr != nil || loaded == nil || loaded.Options.ScriptID == nil || *loaded.Options.ScriptID != first.ID {
			t.Fatalf("load pinned script = %+v, %v, want revision %s", loaded, loadErr, first.ID)
		}
		if loaded.RequestID != requestID.String() || loaded.Options.ScriptName != options.ScriptName ||
			loaded.Options.WorkflowName != options.WorkflowName || !reflect.DeepEqual(loaded.Options.Args, options.Args) {
			t.Fatal("runner load changed the request link, target, or arguments")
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
	_, wrongErr = m.loadScreenTestRunActivity(ctx, wrongRun)
	requireInvalidScreenTestRun(t, wrongErr)

	state := RunState{
		ID: id.String(), RequestID: requestID.String(), WorkflowID: workflowID, RunID: runID,
		TestWorkflowID: "test-workflow", TestRunID: "test-run", ScriptID: &first.ID,
		Status: RunStatusRunning, StartedAt: startedAt,
	}
	_, foreignErr = m.updateScreenTestRunActivity(otherTenant, state)
	requireInvalidScreenTestRun(t, foreignErr)
	wrongState := state
	wrongState.ID = wrongID.ID
	_, wrongErr = m.updateScreenTestRunActivity(ctx, wrongState)
	requireInvalidScreenTestRun(t, wrongErr)
	wrongState = state
	wrongState.RunID = wrongRun.RunID
	_, wrongErr = m.updateScreenTestRunActivity(ctx, wrongState)
	requireInvalidScreenTestRun(t, wrongErr)
	if _, updateErr := m.updateScreenTestRunActivity(ctx, state); updateErr != nil {
		t.Fatal(updateErr)
	}

	readState := func(id uuid.UUID, callbackID string) (RunState, *time.Time) {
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
	if saved, completed := readState(id, callback.WorkflowID); !reflect.DeepEqual(saved, state) || completed != nil {
		t.Fatalf("running state = %+v, completed_at = %v, want %+v and no completion", saved, completed, state)
	}

	state.Status = RunStatusCompleted
	state.Outcome = map[string]any{"result": false, "details": []any{"test returned a failing verdict"}}
	finish := state
	finish.RequestID = ""
	if _, updateErr := m.updateScreenTestRunActivity(ctx, finish); updateErr != nil {
		t.Fatal(updateErr)
	}
	finished, completed := readState(id, callback.WorkflowID)
	if !reflect.DeepEqual(finished, state) || completed == nil || completed.IsZero() {
		t.Fatalf("completed state = %+v, completed_at = %v, want %+v and a completion time", finished, completed, state)
	}

	late := state
	late.Status = RunStatusFailed
	late.Outcome = nil
	late.Error = "late failure"
	if _, updateErr := m.updateScreenTestRunActivity(ctx, late); updateErr != nil {
		requireInvalidScreenTestRun(t, updateErr)
	}
	late.Status = RunStatusRunning
	late.TestWorkflowID = "different-test-workflow"
	late.Error = ""
	if _, updateErr := m.updateScreenTestRunActivity(ctx, late); updateErr != nil {
		requireInvalidScreenTestRun(t, updateErr)
	}
	_, loadErr := m.loadScreenTestRunActivity(ctx, loadArgs)
	requireInvalidScreenTestRun(t, loadErr)
	retry, err := m.createScreenTestRun(ctx, callback, snapshot, &requestID)
	if err != nil || *retry != *launch {
		t.Fatalf("retry completed run = %+v, %v, want %+v", retry, err, launch)
	}
	changed := snapshot
	changed.Options.WorkflowName = "validate_again"
	_, settingsErr := m.createScreenTestRun(ctx, callback, changed, &requestID)
	requireInvalidScreenTestRun(t, settingsErr)
	_, linkErr := m.createScreenTestRun(ctx, callback, snapshot, nil)
	requireInvalidScreenTestRun(t, linkErr)
	if saved, savedCompletion := readState(id, callback.WorkflowID); !reflect.DeepEqual(saved, state) || savedCompletion == nil || !savedCompletion.Equal(*completed) {
		t.Fatalf("late updates changed completed state to %+v, completed_at = %v", saved, savedCompletion)
	}

	secondCallback := callback
	secondCallback.WorkflowID = "second-callback-workflow"
	secondCallback.RunID = "second-callback-run"
	insertRunStoreCallback(t, ctx, store, secondCallback)
	setRunStoreCallbackDecision(t, ctx, store, secondCallback, orchestration.Accepted)
	secondLaunch, err := m.createScreenTestRun(ctx, secondCallback, snapshot, &requestID)
	if err != nil || secondLaunch.ID == uuid.Nil || secondLaunch.ID == id || secondLaunch.WorkflowID == workflowID {
		t.Fatalf("create second run = %+v, %v, want distinct run and workflow IDs", secondLaunch, err)
	}
	secondID := secondLaunch.ID
	secondState := RunState{
		ID: secondID.String(), RequestID: requestID.String(), WorkflowID: secondLaunch.WorkflowID, RunID: "second-wrapper-run",
		Status: RunStatusFailed, StartedAt: startedAt.Add(time.Minute), Error: "second run failed",
	}
	loaded, err := m.loadScreenTestRunActivity(ctx, loadScreenTestRunArgs{
		ID: secondState.ID, WorkflowID: secondState.WorkflowID,
		RunID: secondState.RunID, StartedAt: secondState.StartedAt,
	})
	if err != nil || loaded == nil || loaded.Options.ScriptID == nil || *loaded.Options.ScriptID != second.ID {
		t.Fatalf("load second run = %+v, %v, want independently pinned revision %s", loaded, err, second.ID)
	}
	secondState.ScriptID = &second.ID
	if _, err := m.updateScreenTestRunActivity(ctx, secondState); err != nil {
		t.Fatal(err)
	}
	if saved, secondCompletion := readState(secondID, secondCallback.WorkflowID); !reflect.DeepEqual(saved, secondState) || secondCompletion == nil {
		t.Fatalf("second run = %+v, completed_at = %v, want %+v and a completion time", saved, secondCompletion, secondState)
	}
	if saved, savedCompletion := readState(id, callback.WorkflowID); !reflect.DeepEqual(saved, state) || savedCompletion == nil || !savedCompletion.Equal(*completed) {
		t.Fatalf("second run changed the first to %+v, completed_at = %v", saved, savedCompletion)
	}
}

func TestRunFromExternalFactPreservesStringOutcome(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := tenantcontext.WithTenantIDInContext(tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String()), "test-tenant")
	script := scriptrt.Script{Name: "validation.star", TenantUUID: tenantUUID, ID: uuid.New()}
	m := &Module{
		pool:                   pool,
		store:                  mockstore.NewMockStore(mockstore.MockStoreData{Scripts: []scriptrt.Script{script}}),
		tenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti),
	}
	options := screenTestRequestOptions{Options: screenTestLaunchOptions{ScriptName: script.Name, WorkflowName: "validate"}}
	callback := callbackExecution{WorkflowID: "slurm-callback", RunID: "slurm-callback-run"}
	store := orchestration.NewRunStore(pool)
	insertRunStoreCallback(t, ctx, store, callback)
	_, unacceptedErr := m.createScreenTestRun(ctx, callback, options, nil)
	requireNonRetryableRunStoreError(t, unacceptedErr, "InvalidScreenTestFact")
	skipped := callback
	skipped.WorkflowID = "skipped-slurm-callback"
	skipped.RunID = "skipped-slurm-callback-run"
	insertRunStoreCallback(t, ctx, store, skipped)
	setRunStoreCallbackDecision(t, ctx, store, skipped, orchestration.Skipped)
	_, skippedErr := m.createScreenTestRun(ctx, skipped, options, nil)
	requireNonRetryableRunStoreError(t, skippedErr, "InvalidScreenTestFact")
	var count int
	if scanErr := pool.QueryRow(ctx, `SELECT count(*) FROM screentestfact_runs WHERE tenant_uuid = $1`, tenantUUID).Scan(&count); scanErr != nil || count != 0 {
		t.Fatalf("runs before acceptance = %d, %v, want zero", count, scanErr)
	}
	setRunStoreCallbackDecision(t, ctx, store, callback, orchestration.Accepted)
	wrongExecution := callback
	wrongExecution.RunID = "another-callback-run"
	_, executionErr := m.createScreenTestRun(ctx, wrongExecution, options, nil)
	requireNonRetryableRunStoreError(t, executionErr, "InvalidScreenTestFact")
	launch, err := m.createScreenTestRun(ctx, callback, options, nil)
	if err != nil {
		t.Fatal(err)
	}
	loadArgs := loadScreenTestRunArgs{ID: launch.ID.String(), WorkflowID: launch.WorkflowID, RunID: "wrapper-run", StartedAt: time.Now().UTC()}
	loaded, loadErr := m.loadScreenTestRunActivity(ctx, loadArgs)
	if loadErr != nil || loaded.RequestID != "" || loaded.Options.ScriptID == nil || *loaded.Options.ScriptID != script.ID {
		t.Fatalf("load from external fact = %+v, %v, want a pinned script without a request", loaded, loadErr)
	}
	if _, updateErr := m.updateScreenTestRunActivity(ctx, RunState{
		ID: loadArgs.ID, WorkflowID: loadArgs.WorkflowID, RunID: loadArgs.RunID,
		Status: RunStatusCompleted, Outcome: "false", StartedAt: loadArgs.StartedAt,
	}); updateErr != nil {
		t.Fatal(updateErr)
	}
	var saved string
	var noRequest bool
	if scanErr := pool.QueryRow(ctx, `SELECT request_id IS NULL, outcome::text FROM screentestfact_runs
		WHERE tenant_uuid = $1 AND id = $2`, tenantUUID, launch.ID).Scan(&noRequest, &saved); scanErr != nil {
		t.Fatal(scanErr)
	}
	if !noRequest || saved != `"false"` {
		t.Fatalf("saved request is null = %v, outcome = %s, want a null request and the JSON string %q", noRequest, saved, "false")
	}
}

func TestLoadScreenTestRunRejectsMismatchedPinnedScript(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := tenantcontext.WithTenantIDInContext(tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String()), "test-tenant")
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
				pool:                   pool,
				store:                  mockstore.NewMockStore(mockstore.MockStoreData{Scripts: []scriptrt.Script{tc.script}}),
				tenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti),
			}
			options := screenTestRequestOptions{Options: screenTestLaunchOptions{
				ScriptName: requestedScript, ScriptID: &tc.script.ID, WorkflowName: "validate",
			}}
			callback := callbackExecution{WorkflowID: "callback-" + tc.script.ID.String(), RunID: "callback-run"}
			store := orchestration.NewRunStore(pool)
			insertRunStoreCallback(t, ctx, store, callback)
			setRunStoreCallbackDecision(t, ctx, store, callback, orchestration.Accepted)
			launch, createErr := m.createScreenTestRun(ctx, callback, options, nil)
			if createErr != nil {
				t.Fatal(createErr)
			}
			loaded, loadErr := m.loadScreenTestRunActivity(ctx, loadScreenTestRunArgs{
				ID: launch.ID.String(), WorkflowID: launch.WorkflowID, RunID: "wrapper-run", StartedAt: time.Now(),
			})
			requireInvalidScreenTestRun(t, loadErr)
			if loaded != nil {
				t.Fatalf("loaded mismatched run %+v", loaded)
			}
			var status string
			var started bool
			if scanErr := pool.QueryRow(ctx, `SELECT status, started_at IS NOT NULL FROM screentestfact_runs
				WHERE tenant_uuid = $1 AND id = $2`, tenantUUID, launch.ID).Scan(&status, &started); scanErr != nil {
				t.Fatal(scanErr)
			}
			if status != string(RunStatusNotStarted) || started {
				t.Fatalf("saved status = %q, started = %v, want NOT_STARTED without a start timestamp", status, started)
			}
		})
	}
}

func requireInvalidScreenTestRun(t *testing.T, err error) {
	t.Helper()
	requireNonRetryableRunStoreError(t, err, "InvalidScreenTestRun")
}

func requireNonRetryableRunStoreError(t *testing.T, err error, errorType string) {
	t.Helper()
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || appErr.Type() != errorType || !appErr.NonRetryable() {
		t.Fatalf("error = %v, want nonretryable %s", err, errorType)
	}
}

func insertRunStoreCallback(t *testing.T, ctx context.Context, store *orchestration.RunStore, callback callbackExecution) {
	t.Helper()
	if _, _, err := store.Insert(ctx, orchestration.Run{
		OrchestrationType: ModuleName,
		ScriptID:          uuid.New(),
		ScriptName:        "request_callback.star",
		CallbackName:      "start_request",
		WorkflowName:      "start_request",
		Source:            "slurm",
		Fact:              "node_state",
		SystemKey:         "test-node-001",
		FactObservedAt:    time.Now().UTC(),
		WorkflowID:        callback.WorkflowID,
		IngestionDeadline: time.Now().Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
}

func setRunStoreCallbackDecision(t *testing.T, ctx context.Context, store *orchestration.RunStore, callback callbackExecution, state orchestration.IngestionState) {
	t.Helper()
	if _, err := store.SetTemporalRunID(ctx, ModuleName, callback.WorkflowID, callback.RunID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.TransitionIngestion(ctx, ModuleName, callback.WorkflowID, state, "test decision"); err != nil {
		t.Fatal(err)
	}
}
