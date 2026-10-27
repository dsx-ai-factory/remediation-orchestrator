// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/staticurl"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantmanager"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantstore"
)

// TestScreenTestAuthzBoundary_APIRequestPath is the authz-boundary check for
// the tenant API request path: a request scoped to one tenant cannot read or
// write another tenant's rows. The store-level predicate scoping is already
// covered by TestScreenTestData_TenantIsolation; this test adds the missing
// layer by driving a real HTTP request through router.WithRequestContext (which
// resolves the tenant from ?tenant=/header) into a handler that threads
// r.Context() to the store. It fails if the middleware mis-resolves the tenant
// or a handler forgets to pass the request context down to the query.
func TestScreenTestAuthzBoundary_APIRequestPath(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	defer db.Close()

	const (
		tenantAID = "tenant-a"
		tenantBID = "tenant-b"
		ownerA    = "owner-a"
		ownerB    = "owner-b"
	)
	tenantAUUID := uuid.New()
	tenantBUUID := uuid.New()

	manager := newAuthzTenantManager(t, map[string]uuid.UUID{
		tenantAID: tenantAUUID,
		tenantBID: tenantBUUID,
	})

	handler := router.WithRequestContext(
		manager,
		nil,
		authzTestMux(db),
		staticurl.NoopProvider(),
	)

	t.Run("shared run_id: each tenant reads only its own row", func(t *testing.T) {
		const runID = "authz-shared"
		seedScreenTestRun(t, db, tenantAUUID, runID, ownerA)
		seedScreenTestRun(t, db, tenantBUUID, runID, ownerB)

		gotB := getRun(t, handler, tenantBID, runID)
		if gotB.status != http.StatusOK || gotB.body.RequestedBy != ownerB {
			t.Fatalf("tenant B read = (%d, %q), want (200, %q)", gotB.status, gotB.body.RequestedBy, ownerB)
		}
		gotA := getRun(t, handler, tenantAID, runID)
		if gotA.status != http.StatusOK || gotA.body.RequestedBy != ownerA {
			t.Fatalf("tenant A read = (%d, %q), want (200, %q); a cross-tenant leak would show %q", gotA.status, gotA.body.RequestedBy, ownerA, ownerB)
		}
	})

	t.Run("tenant A cannot read a run that only tenant B owns", func(t *testing.T) {
		const runID = "authz-b-only"
		seedScreenTestRun(t, db, tenantBUUID, runID, ownerB)

		gotA := getRun(t, handler, tenantAID, runID)
		if gotA.status != http.StatusNotFound {
			t.Fatalf("tenant A read of B-only run = %d, want 404", gotA.status)
		}
		gotB := getRun(t, handler, tenantBID, runID)
		if gotB.status != http.StatusOK || gotB.body.RequestedBy != ownerB {
			t.Fatalf("tenant B read of its own run = (%d, %q), want (200, %q)", gotB.status, gotB.body.RequestedBy, ownerB)
		}
	})

	t.Run("tenant A's write does not mutate tenant B's rows", func(t *testing.T) {
		const runID = "authz-write"
		seedScreenTestRun(t, db, tenantAUUID, runID, ownerA)
		seedScreenTestRun(t, db, tenantBUUID, runID, ownerB)
		seedRunNode(t, db, tenantBUUID, runID, "host-b")

		if code := addNode(t, handler, tenantAID, runID, "host-a"); code != http.StatusNoContent {
			t.Fatalf("tenant A write = %d, want 204", code)
		}

		// Tenant A added host-a under its own tenant. Tenant B's row must be
		// untouched: its node set stays [host-b] with no host-a leaking in.
		gotB := getRun(t, handler, tenantBID, runID)
		if gotB.status != http.StatusOK {
			t.Fatalf("tenant B read after A write = %d, want 200", gotB.status)
		}
		if !slices.Equal(gotB.body.Nodes, []string{"host-b"}) {
			t.Errorf("tenant B nodes = %v, want [host-b] only (tenant A's write of host-a must not leak into tenant B)", gotB.body.Nodes)
		}

		// The write landed where it should: under tenant A.
		gotA := getRun(t, handler, tenantAID, runID)
		if !slices.Equal(gotA.body.Nodes, []string{"host-a"}) {
			t.Errorf("tenant A nodes = %v, want [host-a] (tenant A's own write must land in its scope)", gotA.body.Nodes)
		}
	})
}

// runView is the JSON the test handler emits for a scoped run read.
type runView struct {
	RequestedBy string   `json:"requested_by"`
	Nodes       []string `json:"nodes"`
}

// authzTestMux mirrors how real screentest handlers read the request-scoped
// tenant: it derives the tenant from r.Context() (set by WithRequestContext)
// and passes that context straight to the store.
func authzTestMux(db *pgxpool.Pool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /run", func(w http.ResponseWriter, r *http.Request) {
		run, err := screentest.GetScreenTestRun(r.Context(), db, r.URL.Query().Get("run_id"))
		if errors.Is(err, pgx.ErrNoRows) {
			http.Error(w, "run not found", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(runView{RequestedBy: run.RequestedBy, Nodes: run.NodeHostnames}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	mux.HandleFunc("POST /run/nodes", func(w http.ResponseWriter, r *http.Request) {
		if err := screentest.AddNodesToRun(r.Context(), db, r.URL.Query().Get("run_id"), []string{r.URL.Query().Get("node")}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

type readResult struct {
	status int
	body   runView
}

func getRun(t *testing.T, handler http.Handler, tenantID, runID string) readResult {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/run?run_id="+runID+"&tenant="+tenantID, nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	res := readResult{status: rr.Code}
	if rr.Code == http.StatusOK {
		if err := json.Unmarshal(rr.Body.Bytes(), &res.body); err != nil {
			t.Fatalf("decode run view for tenant %q: %v (body=%q)", tenantID, err, rr.Body.String())
		}
	}
	return res
}

func addNode(t *testing.T, handler http.Handler, tenantID, runID, node string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/run/nodes?run_id="+runID+"&node="+node+"&tenant="+tenantID, nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr.Code
}

func seedScreenTestRun(t *testing.T, db *pgxpool.Pool, tenantUUID uuid.UUID, runID, owner string) {
	t.Helper()
	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantUUID.String())
	run := &screentest.ScreenTestRun{
		WorkflowID:    "wf-" + owner,
		RunID:         runID,
		NodeSelection: &screentest.NodeSelectionConfig{ExplicitNodes: []string{"node-1"}},
		RequestedBy:   owner,
	}
	if err := screentest.Insert(ctx, db, run); err != nil {
		t.Fatalf("seed run %q under tenant %s: %v", runID, tenantUUID, err)
	}
}

func seedRunNode(t *testing.T, db *pgxpool.Pool, tenantUUID uuid.UUID, runID, host string) {
	t.Helper()
	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantUUID.String())
	if err := screentest.AddNodesToRun(ctx, db, runID, []string{host}); err != nil {
		t.Fatalf("seed node %q on run %q under tenant %s: %v", host, runID, tenantUUID, err)
	}
}

// newAuthzTenantManager builds a TenantManager backed by an in-memory store
// holding a default tenant plus the named tenants, each active with a minimal
// parseable config. Mirrors the harness in router/request_context_test.go.
func newAuthzTenantManager(t *testing.T, tenants map[string]uuid.UUID) *tenantmanager.TenantManager {
	t.Helper()
	store := tenantstore.NewMockTenantStore()
	if err := store.UpsertDefaultTenant(t.Context(), uuid.New(), tenant.DefaultTenantID, `datacenter = "default-dc"`); err != nil {
		t.Fatalf("UpsertDefaultTenant: %v", err)
	}
	var configID int64 = 100
	for id, u := range tenants {
		tenantID := id
		store.Tenants[u] = &tenantstore.Tenant{
			UUID:   u,
			ID:     &tenantID,
			Status: tenantstore.TenantStatusActive,
		}
		store.Configs[u] = &tenantstore.TenantConfig{
			ID:         configID,
			TenantUUID: u,
			ConfigTOML: `datacenter = "` + id + `-dc"`,
			Version:    1,
		}
		configID++
	}
	return tenantmanager.NewTenantManager(store)
}
