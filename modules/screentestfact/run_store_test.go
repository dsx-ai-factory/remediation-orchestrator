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
	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/orchestration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestRunStorePinsTargetAndPreservesLogicalRunState(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenantUUID := uuid.New()
	ctx := tenantcontext.WithTenantIDInContext(tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String()), "test-tenant")
	otherTenantUUID := uuid.New()
	otherTenant := tenantcontext.WithTenantUUIDInContext(t.Context(), otherTenantUUID.String())
	first := scriptrt.Script{Name: "validation.star", TenantUUID: tenantUUID, ID: uuid.New()}
	m := &Module{
		pool:  pool,
		store: mockstore.NewMockStore(mockstore.MockStoreData{Scripts: []scriptrt.Script{first}}),
	}
	const runID = "wrapper-run"
	nodes := make([]any, 1024)
	for i := range nodes {
		nodes[i] = fmt.Sprintf("node-%04d", i)
	}
	options := screenTestLaunchOptions{
		ScriptName: first.Name, WorkflowName: "validate", LaunchArgs: map[string]any{"nodes": nodes, "mode": "full"},
		CustomWorkflowIDPrefix: "operator",
	}
	snapshot := options
	callback := callbackExecution{WorkflowID: "callback-workflow", RunID: "callback-run"}
	store := orchestration.NewRunStore(pool)
	insertRunStoreCallback(t, ctx, store, callback)
	setRunStoreCallbackDecision(t, ctx, store, callback, orchestration.Accepted)
	id := uuid.New()
	workflowID := "wrapper-" + id.String()
	createArgs := createScreenTestRunArgs{
		ID: id.String(), Context: callback, WorkflowID: workflowID, RunID: runID, Options: snapshot,
	}
	if _, err := m.createScreenTestRunActivity(ctx, createArgs); err != nil {
		t.Fatal(err)
	}
	readUpdatedAt := func() time.Time {
		t.Helper()
		var updatedAt time.Time
		if scanErr := pool.QueryRow(ctx, `SELECT updated_at FROM screentestfact_runs
			WHERE tenant_uuid = @tenant_uuid AND id = @id`, pgx.NamedArgs{
			"tenant_uuid": tenantUUID, "id": id,
		}).Scan(&updatedAt); scanErr != nil {
			t.Fatal(scanErr)
		}
		return updatedAt
	}
	oldUpdatedAt := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
	backdateUpdatedAt := func() {
		t.Helper()
		if _, updateErr := pool.Exec(ctx, `UPDATE screentestfact_runs SET updated_at = @updated_at
			WHERE tenant_uuid = @tenant_uuid AND id = @id`, pgx.NamedArgs{
			"updated_at": oldUpdatedAt, "tenant_uuid": tenantUUID, "id": id,
		}); updateErr != nil {
			t.Fatal(updateErr)
		}
	}
	backdateUpdatedAt()
	if _, retryErr := m.createScreenTestRunActivity(ctx, createArgs); retryErr != nil || !readUpdatedAt().Equal(oldUpdatedAt) {
		t.Fatalf("creation retry changed updated_at or failed: %v", retryErr)
	}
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
		if loadErr != nil || loaded == nil || loaded.ScriptID == nil || *loaded.ScriptID != first.ID {
			t.Fatalf("load pinned script = %+v, %v, want revision %s", loaded, loadErr, first.ID)
		}
		if loaded.ScriptName != options.ScriptName ||
			loaded.WorkflowName != options.WorkflowName || !reflect.DeepEqual(loaded.LaunchArgs, options.LaunchArgs) {
			t.Fatal("runner load changed the target or arguments")
		}
	}
	verifyPin()
	pinnedAt := readUpdatedAt()
	if !pinnedAt.After(oldUpdatedAt) {
		t.Fatalf("pinning kept updated_at = %v", pinnedAt)
	}
	second := scriptrt.Script{Name: first.Name, TenantUUID: tenantUUID, ID: uuid.New()}
	m.store = mockstore.NewMockStore(mockstore.MockStoreData{Scripts: []scriptrt.Script{first, second}})
	loadArgs.StartedAt = startedAt.Add(time.Minute)
	verifyPin()
	if updatedAt := readUpdatedAt(); !updatedAt.Equal(pinnedAt) {
		t.Fatalf("pin retry changed updated_at from %v to %v", pinnedAt, updatedAt)
	}
	var savedOptions screenTestLaunchOptions
	if scanErr := pool.QueryRow(ctx, `SELECT options FROM screentestfact_runs
		WHERE tenant_uuid = @tenant_uuid AND id = @id`, pgx.NamedArgs{
		"tenant_uuid": tenantUUID, "id": id,
	}).Scan(&savedOptions); scanErr != nil || !reflect.DeepEqual(savedOptions, snapshot) {
		t.Fatalf("run snapshot changed while pinning the target: %+v, %v", savedOptions, scanErr)
	}
	wrongRun := loadArgs
	wrongRun.RunID = "other-wrapper-run"
	_, wrongErr = m.loadScreenTestRunActivity(ctx, wrongRun)
	requireInvalidScreenTestRun(t, wrongErr)
	wrongCreate := createArgs
	wrongCreate.RunID = wrongRun.RunID
	_, wrongErr = m.createScreenTestRunActivity(ctx, wrongCreate)
	requireInvalidScreenTestRun(t, wrongErr)

	state := RunState{
		ID: id.String(), WorkflowID: workflowID, RunID: runID,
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
	runningAt := readUpdatedAt()
	if _, retryErr := m.updateScreenTestRunActivity(ctx, state); retryErr != nil || !readUpdatedAt().Equal(runningAt) {
		t.Fatalf("running update retry changed updated_at or failed: %v", retryErr)
	}

	readState := func(id uuid.UUID, callbackID string) (RunState, *time.Time) {
		t.Helper()
		var saved RunState
		var callback, status string
		var outcome map[string]any
		var completedAt *time.Time
		if scanErr := pool.QueryRow(ctx, `SELECT id::text, callback_workflow_id, workflow_id, run_id,
			script_id, COALESCE(test_workflow_id, ''), COALESCE(test_run_id, ''), status, outcome, error, started_at, completed_at
			FROM screentestfact_runs WHERE tenant_uuid = @tenant_uuid AND id = @id`, pgx.NamedArgs{
			"tenant_uuid": tenantUUID, "id": id,
		}).Scan(
			&saved.ID, &callback, &saved.WorkflowID, &saved.RunID, &saved.ScriptID, &saved.TestWorkflowID, &saved.TestRunID,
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

	backdateUpdatedAt()
	state.Status = RunStatusCompleted
	state.Outcome = map[string]any{"result": false, "details": []any{"test returned a failing verdict"}}
	if _, updateErr := m.updateScreenTestRunActivity(ctx, state); updateErr != nil {
		t.Fatal(updateErr)
	}
	finished, completed := readState(id, callback.WorkflowID)
	if !reflect.DeepEqual(finished, state) || completed == nil || completed.IsZero() {
		t.Fatalf("completed state = %+v, completed_at = %v, want %+v and a completion time", finished, completed, state)
	}
	completedUpdateAt := readUpdatedAt()
	if !completedUpdateAt.After(oldUpdatedAt) {
		t.Fatalf("completion kept updated_at = %v", completedUpdateAt)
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
	if _, retryErr := m.createScreenTestRunActivity(ctx, createArgs); retryErr != nil {
		t.Fatalf("retry completed run: %v", retryErr)
	}
	changed := createArgs
	changed.Options.WorkflowName = "validate_again"
	_, settingsErr := m.createScreenTestRunActivity(ctx, changed)
	requireInvalidScreenTestRun(t, settingsErr)
	if saved, savedCompletion := readState(id, callback.WorkflowID); !reflect.DeepEqual(saved, state) || savedCompletion == nil || !savedCompletion.Equal(*completed) {
		t.Fatalf("late updates changed completed state to %+v, completed_at = %v", saved, savedCompletion)
	}
	if updatedAt := readUpdatedAt(); !updatedAt.Equal(completedUpdateAt) {
		t.Fatalf("late updates changed updated_at from %v to %v", completedUpdateAt, updatedAt)
	}

	secondID := uuid.New()
	secondCreate := createArgs
	secondCreate.ID = secondID.String()
	secondCreate.WorkflowID = "wrapper-" + secondID.String()
	secondCreate.RunID = "second-wrapper-run"
	if _, err := m.createScreenTestRunActivity(ctx, secondCreate); err != nil {
		t.Fatalf("create second run from the same callback: %v", err)
	}
	secondState := RunState{
		ID: secondID.String(), WorkflowID: secondCreate.WorkflowID, RunID: secondCreate.RunID,
		Status: RunStatusFailed, StartedAt: startedAt.Add(time.Minute), Error: "second run failed",
	}
	loaded, err := m.loadScreenTestRunActivity(ctx, loadScreenTestRunArgs{
		ID: secondState.ID, WorkflowID: secondState.WorkflowID,
		RunID: secondState.RunID, StartedAt: secondState.StartedAt,
	})
	if err != nil || loaded == nil || loaded.ScriptID == nil || *loaded.ScriptID != second.ID {
		t.Fatalf("load second run = %+v, %v, want independently pinned revision %s", loaded, err, second.ID)
	}
	secondState.ScriptID = &second.ID
	if _, err := m.updateScreenTestRunActivity(ctx, secondState); err != nil {
		t.Fatal(err)
	}
	if saved, secondCompletion := readState(secondID, callback.WorkflowID); !reflect.DeepEqual(saved, secondState) || secondCompletion == nil {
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
		pool:  pool,
		store: mockstore.NewMockStore(mockstore.MockStoreData{Scripts: []scriptrt.Script{script}}),
	}
	options := screenTestLaunchOptions{ScriptName: script.Name, WorkflowName: "validate"}
	callback := callbackExecution{WorkflowID: "slurm-callback", RunID: "slurm-callback-run"}
	store := orchestration.NewRunStore(pool)
	insertRunStoreCallback(t, ctx, store, callback)
	id := uuid.New()
	createArgs := createScreenTestRunArgs{
		ID: id.String(), Context: callback, WorkflowID: "wrapper-" + id.String(), RunID: "wrapper-run", Options: options,
	}
	_, unacceptedErr := m.createScreenTestRunActivity(ctx, createArgs)
	requireNonRetryableRunStoreError(t, unacceptedErr, "InvalidScreenTestFact")
	skipped := callback
	skipped.WorkflowID = "skipped-slurm-callback"
	skipped.RunID = "skipped-slurm-callback-run"
	insertRunStoreCallback(t, ctx, store, skipped)
	setRunStoreCallbackDecision(t, ctx, store, skipped, orchestration.Skipped)
	skippedArgs := createArgs
	skippedArgs.Context = skipped
	_, skippedErr := m.createScreenTestRunActivity(ctx, skippedArgs)
	requireNonRetryableRunStoreError(t, skippedErr, "InvalidScreenTestFact")
	var count int
	if scanErr := pool.QueryRow(ctx, `SELECT count(*) FROM screentestfact_runs WHERE tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID}).Scan(&count); scanErr != nil || count != 0 {
		t.Fatalf("runs before acceptance = %d, %v, want zero", count, scanErr)
	}
	setRunStoreCallbackDecision(t, ctx, store, callback, orchestration.Accepted)
	wrongExecution := createArgs
	wrongExecution.Context.RunID = "another-callback-run"
	_, executionErr := m.createScreenTestRunActivity(ctx, wrongExecution)
	requireNonRetryableRunStoreError(t, executionErr, "InvalidScreenTestFact")
	if _, err := m.createScreenTestRunActivity(ctx, createArgs); err != nil {
		t.Fatal(err)
	}
	loadArgs := loadScreenTestRunArgs{ID: createArgs.ID, WorkflowID: createArgs.WorkflowID, RunID: createArgs.RunID, StartedAt: time.Now().UTC()}
	loaded, loadErr := m.loadScreenTestRunActivity(ctx, loadArgs)
	if loadErr != nil || loaded.ScriptID == nil || *loaded.ScriptID != script.ID {
		t.Fatalf("load from external fact = %+v, %v, want a pinned script", loaded, loadErr)
	}
	if _, updateErr := m.updateScreenTestRunActivity(ctx, RunState{
		ID: loadArgs.ID, WorkflowID: loadArgs.WorkflowID, RunID: loadArgs.RunID,
		Status: RunStatusCompleted, Outcome: "false", StartedAt: loadArgs.StartedAt,
	}); updateErr != nil {
		t.Fatal(updateErr)
	}
	var saved string
	if scanErr := pool.QueryRow(ctx, `SELECT outcome::text FROM screentestfact_runs
		WHERE tenant_uuid = @tenant_uuid AND id = @id`, pgx.NamedArgs{
		"tenant_uuid": tenantUUID, "id": id,
	}).Scan(&saved); scanErr != nil {
		t.Fatal(scanErr)
	}
	if saved != `"false"` {
		t.Fatalf("outcome = %s, want the JSON string %q", saved, "false")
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
				pool:  pool,
				store: mockstore.NewMockStore(mockstore.MockStoreData{Scripts: []scriptrt.Script{tc.script}}),
			}
			options := screenTestLaunchOptions{
				ScriptName: requestedScript, WorkflowName: "validate",
			}
			callback := callbackExecution{WorkflowID: "callback-" + tc.script.ID.String(), RunID: "callback-run"}
			store := orchestration.NewRunStore(pool)
			insertRunStoreCallback(t, ctx, store, callback)
			setRunStoreCallbackDecision(t, ctx, store, callback, orchestration.Accepted)
			id := uuid.New()
			createArgs := createScreenTestRunArgs{
				ID: id.String(), Context: callback, WorkflowID: "wrapper-" + id.String(), RunID: "wrapper-run", Options: options,
			}
			if _, createErr := m.createScreenTestRunActivity(ctx, createArgs); createErr != nil {
				t.Fatal(createErr)
			}
			if _, pinErr := pool.Exec(ctx, `UPDATE screentestfact_runs SET script_id = @script_id
				WHERE tenant_uuid = @tenant_uuid AND id = @id`, pgx.NamedArgs{
				"script_id": tc.script.ID, "tenant_uuid": tenantUUID, "id": id,
			}); pinErr != nil {
				t.Fatal(pinErr)
			}
			loaded, loadErr := m.loadScreenTestRunActivity(ctx, loadScreenTestRunArgs{
				ID: createArgs.ID, WorkflowID: createArgs.WorkflowID, RunID: createArgs.RunID, StartedAt: time.Now(),
			})
			requireInvalidScreenTestRun(t, loadErr)
			if loaded != nil {
				t.Fatalf("loaded mismatched run %+v", loaded)
			}
			var status string
			var started bool
			if scanErr := pool.QueryRow(ctx, `SELECT status, started_at IS NOT NULL FROM screentestfact_runs
				WHERE tenant_uuid = @tenant_uuid AND id = @id`, pgx.NamedArgs{
				"tenant_uuid": tenantUUID, "id": id,
			}).Scan(&status, &started); scanErr != nil {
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
		ScriptName:        "fact_callback.star",
		CallbackName:      "consider_fact",
		WorkflowName:      "consider_fact",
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
