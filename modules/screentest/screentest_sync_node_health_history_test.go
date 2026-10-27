// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// sourceTenantUUID is a deliberately non-default UUID used in sync tests to
// verify the configured source tenant value flows through unchanged.
const sourceTenantUUID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"

func setupSyncTestEnv(t *testing.T, store nodeHealthStore, baseURL string) *testsuite.TestWorkflowEnvironment {
	t.Helper()
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	mockW := worker.NewMockWorker()

	m := &Module{
		config: &ModuleConfig{
			SyncNodeHealthHistoryEnabled:          true,
			SyncNodeHealthHistoryBaseURL:          baseURL,
			SyncNodeHealthHistorySourceTenantUUID: sourceTenantUUID,
		},
	}

	syncActs := &syncNodeHealthHistoryActivities{store: store, config: m.config, syncHTTPClient: http.DefaultClient}

	m.getMaxNodeHealthHistoryIDFn = temporalutil.RegisterActivity(
		mockW, "screentest", "get_max_node_health_history_id",
		syncActs.getMaxNodeHealthHistoryID, temporalutil.DefaultFastTimeout,
	)
	m.fetchRemoteNodeHealthHistoryFn = temporalutil.RegisterActivity(
		mockW, "screentest", "fetch_remote_node_health_history",
		syncActs.fetchRemoteNodeHealthHistory, temporalutil.DefaultFastTimeout,
	)
	m.upsertNodeHealthFn = temporalutil.RegisterActivity(
		mockW, "screentest", "upsert_node_health",
		syncActs.upsertNodeHealth, temporalutil.DefaultFastTimeout,
	)

	env.RegisterActivityWithOptions(syncActs.getMaxNodeHealthHistoryID, activity.RegisterOptions{Name: "screentest/get_max_node_health_history_id"})
	env.RegisterActivityWithOptions(syncActs.fetchRemoteNodeHealthHistory, activity.RegisterOptions{Name: "screentest/fetch_remote_node_health_history"})
	env.RegisterActivityWithOptions(syncActs.upsertNodeHealth, activity.RegisterOptions{Name: "screentest/upsert_node_health"})
	env.RegisterWorkflowWithOptions(m.SyncNodeHealthHistoryWorkflow, workflow.RegisterOptions{Name: SyncNodeHealthHistoryWorkflowName})

	return env
}

type mockNodeHealthStore struct {
	maxID     int64
	maxIDErr  error
	upsertErr error
	upserted  []*results.NodeHealthHistory
}

func (s *mockNodeHealthStore) GetMaxNodeHealthHistoryID(_ context.Context) (int64, error) {
	return s.maxID, s.maxIDErr
}

func (s *mockNodeHealthStore) UpsertNodeHealth(_ context.Context, records []*results.NodeHealthHistory) error {
	s.upserted = append(s.upserted, records...)
	return s.upsertErr
}

func TestSyncNodeHealthHistoryWorkflow_NoNewRecords(t *testing.T) {
	store := &mockNodeHealthStore{maxID: 100}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(results.NodeHealthHistoryResponse{Data: nil, NextOffsetID: 0})
	}))
	defer srv.Close()

	env := setupSyncTestEnv(t, store, srv.URL)
	env.ExecuteWorkflow(SyncNodeHealthHistoryWorkflowName)

	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}
	if len(store.upserted) != 0 {
		t.Errorf("expected no upserts, got %d", len(store.upserted))
	}
}

func TestSyncNodeHealthHistoryWorkflow_SinglePage(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store := &mockNodeHealthStore{maxID: 0}

	records := []*results.NodeHealthHistory{
		{ID: 1, DatacenterNodeID: "node-a", Health: "passed", OccurredAt: now},
		{ID: 2, DatacenterNodeID: "node-b", Health: "failed", OccurredAt: now},
		{ID: 3, DatacenterNodeID: "node-a", Health: "failed", OccurredAt: now.Add(time.Hour)},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get(router.TenantHeader); got != sourceTenantUUID {
			t.Errorf("%s header = %q, want %q", router.TenantHeader, got, sourceTenantUUID)
		}
		json.NewEncoder(w).Encode(results.NodeHealthHistoryResponse{Data: records, NextOffsetID: 3})
	}))
	defer srv.Close()

	env := setupSyncTestEnv(t, store, srv.URL)
	env.ExecuteWorkflow(SyncNodeHealthHistoryWorkflowName)

	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}

	// node-a appears twice (id 1 and 3); normalization keeps id 3.
	if len(store.upserted) != 2 {
		t.Fatalf("expected 2 upserted records, got %d", len(store.upserted))
	}
	byNode := make(map[string]*results.NodeHealthHistory)
	for _, r := range store.upserted {
		byNode[r.DatacenterNodeID] = r
	}
	if byNode["node-a"].ID != 3 {
		t.Errorf("expected node-a to have id 3 (latest), got %d", byNode["node-a"].ID)
	}
	if byNode["node-b"].ID != 2 {
		t.Errorf("expected node-b to have id 2, got %d", byNode["node-b"].ID)
	}
}

func TestSyncNodeHealthHistoryWorkflow_Pagination(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store := &mockNodeHealthStore{maxID: 0}

	// Build exactly syncNodeHealthHistoryPageLimit records for page 1.
	page1 := make([]*results.NodeHealthHistory, syncNodeHealthHistoryPageLimit)
	for i := range page1 {
		page1[i] = &results.NodeHealthHistory{
			ID:               int64(i + 1),
			DatacenterNodeID: "node-bulk",
			Health:           "passed",
			OccurredAt:       now,
		}
	}
	page2 := []*results.NodeHealthHistory{
		{ID: int64(syncNodeHealthHistoryPageLimit + 1), DatacenterNodeID: "node-bulk", Health: "failed", OccurredAt: now.Add(time.Hour)},
	}

	callCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var resp results.NodeHealthHistoryResponse
		if callCount == 1 {
			resp = results.NodeHealthHistoryResponse{Data: page1, NextOffsetID: int64(syncNodeHealthHistoryPageLimit)}
		} else {
			resp = results.NodeHealthHistoryResponse{Data: page2, NextOffsetID: int64(syncNodeHealthHistoryPageLimit + 1)}
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	env := setupSyncTestEnv(t, store, srv.URL)
	env.ExecuteWorkflow(SyncNodeHealthHistoryWorkflowName)

	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}

	// Two pages fetched, all records share datacenter_node_id "node-bulk",
	// so normalization keeps only the last one (page2).
	if len(store.upserted) != 1 {
		t.Fatalf("expected 1 upserted record after normalization, got %d", len(store.upserted))
	}
	if store.upserted[0].ID != int64(syncNodeHealthHistoryPageLimit+1) {
		t.Errorf("expected latest record id %d, got %d", syncNodeHealthHistoryPageLimit+1, store.upserted[0].ID)
	}
	if callCount != 2 {
		t.Errorf("expected 2 HTTP calls (pagination), got %d", callCount)
	}
}

func TestSyncNodeHealthHistoryWorkflow_ResetRecordsIncluded(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store := &mockNodeHealthStore{maxID: 0}

	records := []*results.NodeHealthHistory{
		{ID: 1, DatacenterNodeID: "node-a", Health: "passed", OccurredAt: now},
		{ID: 2, DatacenterNodeID: "node-b", Health: "reset", OccurredAt: now},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(results.NodeHealthHistoryResponse{Data: records, NextOffsetID: 2})
	}))
	defer srv.Close()

	env := setupSyncTestEnv(t, store, srv.URL)
	env.ExecuteWorkflow(SyncNodeHealthHistoryWorkflowName)

	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}

	// Both records should be passed to UpsertNodeHealth; the store is responsible
	// for interpreting "reset" as a delete.
	if len(store.upserted) != 2 {
		t.Fatalf("expected 2 upserted records, got %d", len(store.upserted))
	}
	byNode := make(map[string]*results.NodeHealthHistory)
	for _, r := range store.upserted {
		byNode[r.DatacenterNodeID] = r
	}
	if byNode["node-b"].Health != "reset" {
		t.Errorf("expected node-b health to be 'reset', got %q", byNode["node-b"].Health)
	}
}

func TestSyncNodeHealthHistoryWorkflow_HTTPError(t *testing.T) {
	store := &mockNodeHealthStore{maxID: 0}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "internal error", http.StatusInternalServerError)
	}))
	defer srv.Close()

	env := setupSyncTestEnv(t, store, srv.URL)
	env.ExecuteWorkflow(SyncNodeHealthHistoryWorkflowName)

	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err == nil {
		t.Fatal("expected workflow to fail on HTTP 500, but it succeeded")
	}
}

// TestScheduleSpecs_OmitsSyncWhenDisabled pins the upstream half of the
// disabled-path mitigation. The downstream guard (the workflow short-circuit)
// covers stale firings; this test guarantees the schedule will not be created
// in the first place when the feature is off. Together they fence the flag at
// both ends — the reconciler at moduleloader/module_schedule_sync.go uses the
// output of ScheduleSpecs to decide which schedules should exist.
func TestScheduleSpecs_OmitsSyncWhenDisabled(t *testing.T) {
	m := &Module{config: &ModuleConfig{
		NodeLockCleanupInterval:      time.Minute,
		SyncNodeHealthHistoryEnabled: false,
	}}

	specs := m.ScheduleSpecs("test-task-queue")

	for _, s := range specs {
		if s.ID == SyncNodeHealthHistoryScheduleID {
			t.Fatalf("expected sync schedule %q to be omitted when disabled", SyncNodeHealthHistoryScheduleID)
		}
	}
}

// TestScheduleSpecs_IncludesSyncWhenEnabled is the companion to
// TestScheduleSpecs_OmitsSyncWhenDisabled — proves the schedule IS created
// when the feature is on, so a future refactor cannot accidentally invert the
// condition without failing both tests.
func TestScheduleSpecs_IncludesSyncWhenEnabled(t *testing.T) {
	m := &Module{config: &ModuleConfig{
		NodeLockCleanupInterval:       time.Minute,
		SyncNodeHealthHistoryEnabled:  true,
		SyncNodeHealthHistoryInterval: time.Minute,
	}}

	specs := m.ScheduleSpecs("test-task-queue")

	found := false
	for _, s := range specs {
		if s.ID == SyncNodeHealthHistoryScheduleID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected sync schedule %q to be present when enabled", SyncNodeHealthHistoryScheduleID)
	}
}

// TestSyncNodeHealthHistoryWorkflow_NilConfigShortCircuits pins the contract
// that the workflow tolerates a nil *ModuleConfig. Under the dynamic loader,
// a stale Module reference may outlive its config (e.g. a worker
// dispatches to a Module that has been torn down mid-firing). The guard must
// short-circuit cleanly rather than nil-deref.
func TestSyncNodeHealthHistoryWorkflow_NilConfigShortCircuits(t *testing.T) {
	store := &mockNodeHealthStore{}

	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	mockW := worker.NewMockWorker()

	m := &Module{config: nil}
	// The activities depend on m.config; with nil config they should never be
	// reached because the workflow returns before invoking them.
	syncActs := &syncNodeHealthHistoryActivities{store: store, config: nil, syncHTTPClient: http.DefaultClient}
	m.getMaxNodeHealthHistoryIDFn = temporalutil.RegisterActivity(
		mockW, "screentest", "get_max_node_health_history_id",
		syncActs.getMaxNodeHealthHistoryID, temporalutil.DefaultFastTimeout,
	)
	m.fetchRemoteNodeHealthHistoryFn = temporalutil.RegisterActivity(
		mockW, "screentest", "fetch_remote_node_health_history",
		syncActs.fetchRemoteNodeHealthHistory, temporalutil.DefaultFastTimeout,
	)
	m.upsertNodeHealthFn = temporalutil.RegisterActivity(
		mockW, "screentest", "upsert_node_health",
		syncActs.upsertNodeHealth, temporalutil.DefaultFastTimeout,
	)
	env.RegisterActivityWithOptions(syncActs.getMaxNodeHealthHistoryID, activity.RegisterOptions{Name: "screentest/get_max_node_health_history_id"})
	env.RegisterActivityWithOptions(syncActs.fetchRemoteNodeHealthHistory, activity.RegisterOptions{Name: "screentest/fetch_remote_node_health_history"})
	env.RegisterActivityWithOptions(syncActs.upsertNodeHealth, activity.RegisterOptions{Name: "screentest/upsert_node_health"})
	env.RegisterWorkflowWithOptions(m.SyncNodeHealthHistoryWorkflow, workflow.RegisterOptions{Name: SyncNodeHealthHistoryWorkflowName})

	env.ExecuteWorkflow(SyncNodeHealthHistoryWorkflowName)

	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("nil-config workflow should short-circuit cleanly, got: %v", err)
	}
	if len(store.upserted) != 0 {
		t.Errorf("expected zero upserts with nil config, got %d", len(store.upserted))
	}
}

// TestSyncNodeHealthHistoryWorkflow_DisabledShortCircuits guards the no-op path
// that absorbs schedule firings during the brief window between the config
// flipping to disabled and the loader's reconciler pruning the stale schedule.
// If the guard regresses, a disabled deployment would resume making HTTP calls.
func TestSyncNodeHealthHistoryWorkflow_DisabledShortCircuits(t *testing.T) {
	store := &mockNodeHealthStore{maxID: 0}

	// A handler that would explode if reached — the guard must short-circuit
	// before any HTTP call.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("HTTP server should not be called when feature is disabled")
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	defer srv.Close()

	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	mockW := worker.NewMockWorker()

	m := &Module{
		config: &ModuleConfig{
			SyncNodeHealthHistoryEnabled: false,
			SyncNodeHealthHistoryBaseURL: srv.URL,
		},
	}
	syncActs := &syncNodeHealthHistoryActivities{store: store, config: m.config, syncHTTPClient: http.DefaultClient}
	m.getMaxNodeHealthHistoryIDFn = temporalutil.RegisterActivity(
		mockW, "screentest", "get_max_node_health_history_id",
		syncActs.getMaxNodeHealthHistoryID, temporalutil.DefaultFastTimeout,
	)
	m.fetchRemoteNodeHealthHistoryFn = temporalutil.RegisterActivity(
		mockW, "screentest", "fetch_remote_node_health_history",
		syncActs.fetchRemoteNodeHealthHistory, temporalutil.DefaultFastTimeout,
	)
	m.upsertNodeHealthFn = temporalutil.RegisterActivity(
		mockW, "screentest", "upsert_node_health",
		syncActs.upsertNodeHealth, temporalutil.DefaultFastTimeout,
	)
	env.RegisterActivityWithOptions(syncActs.getMaxNodeHealthHistoryID, activity.RegisterOptions{Name: "screentest/get_max_node_health_history_id"})
	env.RegisterActivityWithOptions(syncActs.fetchRemoteNodeHealthHistory, activity.RegisterOptions{Name: "screentest/fetch_remote_node_health_history"})
	env.RegisterActivityWithOptions(syncActs.upsertNodeHealth, activity.RegisterOptions{Name: "screentest/upsert_node_health"})
	env.RegisterWorkflowWithOptions(m.SyncNodeHealthHistoryWorkflow, workflow.RegisterOptions{Name: SyncNodeHealthHistoryWorkflowName})

	env.ExecuteWorkflow(SyncNodeHealthHistoryWorkflowName)

	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("disabled workflow should succeed as a no-op, got: %v", err)
	}
	if len(store.upserted) != 0 {
		t.Errorf("expected zero upserts when disabled, got %d", len(store.upserted))
	}
}
