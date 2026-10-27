// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// serveNodeGroupRun goes through the module's own route table, so the pattern
// and the run ID extraction are the production ones.
func serveNodeGroupRun(m *Module, target string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

// seedNodeGroupRun seeds screentest_runs -> screentest_phase_runs ->
// screentest_node_group_runs using the SAME production insert functions the
// screentest orchestrator itself calls (Insert, InsertPhaseRun,
// InsertNodeGroupRunsBatch — see phase_runner_workflow_v1.go), rather than
// raw SQL, so the seeded rows shape-match what production actually writes.
// tenantUUID is injected into ctx explicitly (rather than relying on the
// default-tenant fallback) so the cross-tenant subtest proves the tenant
// predicate rather than id uniqueness.
func seedNodeGroupRun(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, runID, workflowID string) {
	t.Helper()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	// Fixed, not time.Now(): no assertion reads these fields, but the value
	// must still be reproducible.
	now := time.Date(2026, 8, 28, 12, 0, 0, 0, time.UTC)
	parentRunID := "parent-" + runID

	if err := Insert(ctx, pool, &ScreenTestRun{
		WorkflowID:       "parent-wf-" + runID,
		RunID:            parentRunID,
		ScriptName:       "test.star",
		EntrypointName:   "fn",
		NodeSelection:    &NodeSelectionConfig{},
		MaxParallelTests: 1,
		CreatedAt:        now,
		UpdatedAt:        now,
	}); err != nil {
		t.Fatalf("seed screentest_runs: %v", err)
	}

	phaseWorkflowID := "phase-wf-" + runID
	if _, err := InsertPhaseRun(ctx, pool, InsertPhaseRunArgs{
		ScreenTestRunID: parentRunID,
		WorkflowID:      phaseWorkflowID,
		RunID:           "phase-run-" + runID,
		PhaseNumber:     1,
		PhaseName:       "phase-1",
		StartedAt:       now,
		// input has a DB-level DEFAULT '{}', but InsertPhaseRun always binds it
		// explicitly, so an unset (nil) Input inserts SQL NULL rather than
		// falling back to the default — it must be set here.
		Input: []byte("{}"),
	}); err != nil {
		t.Fatalf("seed screentest_phase_runs: %v", err)
	}

	if _, err := InsertNodeGroupRunsBatch(ctx, pool, InsertNodeGroupRunsBatchArgs{
		PhaseRunID: phaseWorkflowID,
		Rows: []NodeGroupRunRow{{
			WorkflowID:    workflowID,
			RunID:         runID,
			NodeHostnames: []string{"node-01"},
			GroupID:       "group-" + runID,
			GroupType:     "fpt_random",
			Status:        ScreenTestRunStatusNotStarted,
			TestStatus:    HostStatusScheduled,
		}},
	}); err != nil {
		t.Fatalf("seed screentest_node_group_runs: %v", err)
	}
}

// truncateNodeGroupRunTables resets the three tables seedNodeGroupRun writes
// to, so each subtest starts from a clean slate on the shared pool.
func truncateNodeGroupRunTables(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(t.Context(),
		"TRUNCATE screentest_node_group_runs, screentest_phase_runs, screentest_runs RESTART IDENTITY CASCADE"); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
}

// TestAPINodeGroupRun covers the node-group-run lookup endpoint. One pool
// (dbtest.NewMaestroTestDB's cached, pre-migrated template) is shared across
// all subtests, per the dbtest-use-cached-template-and-shared-pool learning —
// each subtest truncates first rather than opening its own pool.
func TestAPINodeGroupRun(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	m := &Module{logger: slogt.New(t), pool: pool}

	t.Run("ReturnsWorkflowID pins the minimal {workflow_id, child_run_id} response shape", func(t *testing.T) {
		truncateNodeGroupRunTables(t, pool)
		seedNodeGroupRun(t, pool, tenant.DefaultTenantUUID, "run-lookup-found", "child-wf-lookup-found")

		rec := serveNodeGroupRun(m, "/api/v1/screen-test/node-group-runs/run-lookup-found")

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
		}

		var resp nodeGroupRunResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decoding response: %v (body %q)", err, rec.Body.String())
		}
		if resp.WorkflowID != "child-wf-lookup-found" || resp.ChildRunID != "run-lookup-found" {
			t.Errorf("workflow_id/child_run_id = %q/%q, want %q/%q",
				resp.WorkflowID, resp.ChildRunID, "child-wf-lookup-found", "run-lookup-found")
		}

		var raw map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
			t.Fatalf("decoding raw response: %v", err)
		}
		if len(raw) != 2 {
			t.Errorf("response has %d keys, want exactly 2 (workflow_id, child_run_id): %v", len(raw), raw)
		}
	})

	t.Run("UnknownRunIDIs404 keeps a mistyped run_id distinguishable from a lookup with no data", func(t *testing.T) {
		truncateNodeGroupRunTables(t, pool)

		rec := serveNodeGroupRun(m, "/api/v1/screen-test/node-group-runs/run-does-not-exist")

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (body %q)", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "no such node group run") {
			t.Errorf("body = %q, want it to say the node group run is unknown", rec.Body.String())
		}
	})

	t.Run("CrossTenantIs404 proves the lookup is tenant-scoped", func(t *testing.T) {
		truncateNodeGroupRunTables(t, pool)
		otherTenant := uuid.New()
		seedNodeGroupRun(t, pool, otherTenant, "run-cross-tenant", "child-wf-cross-tenant")

		rec := serveNodeGroupRun(m, "/api/v1/screen-test/node-group-runs/run-cross-tenant")

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (body %q)", rec.Code, rec.Body.String())
		}
	})

	t.Run("BlankRunIDIs400 rejects an empty runID path segment before hitting the database", func(t *testing.T) {
		truncateNodeGroupRunTables(t, pool)

		rec := serveNodeGroupRun(m, "/api/v1/screen-test/node-group-runs/%20")

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (body %q)", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "runID path segment is required") {
			t.Errorf("body = %q, want it to say the runID path segment is required", rec.Body.String())
		}
	})
}
