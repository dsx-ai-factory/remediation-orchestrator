// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package providerrecidivism

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router/routertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/staticurl"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func TestProviderRecidivismUI_RendersAggregatedRows(t *testing.T) {
	logger := slogt.New(t)
	pool := dbtest.NewMaestroTestDB(t)
	mux := http.NewServeMux()

	// History module not strictly required for this UI, but keep for parity
	_, err := history.NewModule(&history.ModuleConfig{}, "http://localhost:4444/", pool, worker.NewMockWorker(), logger)
	if err != nil {
		t.Fatalf("failed to create history module: %v", err)
	}

	// Seed a few ASSIGNED_TO_PROVIDER events within the last 7 days using script_workflow_events
	base := time.Now().Add(-1 * time.Hour).UTC()
	ctx := context.Background()

	// Create workflow run
	var runID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO script_workflow_runs (workflow_id, run_id, script_name, script_sha256, started_at, status, indexed_by_version)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id
	`, "wf", "run", "test-script", "deadbeef", base, "COMPLETED", 1).Scan(&runID); err != nil {
		t.Fatalf("failed to insert workflow run: %v", err)
	}

	type ev struct {
		seq int
		fn  string
		at  time.Time
		js  string
	}
	// add_history_record: args = [hostname, "ASSIGNED_TO_PROVIDER", tags]
	// history.record_v2: args = ["ASSIGNED_TO_PROVIDER", hostname, null, tags]
	events := []ev{
		{1, "add_history_record", base, fmt.Sprintf(`{"details":{"args":["%s","%s", {}]}}`, "node-a", history.ASSIGNED_TO_PROVIDER)},
		{2, "history.record_v2", base.Add(2 * time.Hour), fmt.Sprintf(`{"details":{"args":["%s","%s", null, {}]}}`, history.ASSIGNED_TO_PROVIDER, "node-a")},
		{3, "add_history_record", base.Add(3 * time.Hour), fmt.Sprintf(`{"details":{"args":["%s","%s", {}]}}`, "node-b", history.ASSIGNED_TO_PROVIDER)},
	}
	for _, e := range events {
		if _, err := pool.Exec(ctx, `
			INSERT INTO script_workflow_events (workflow_run_id, sequence_id, event_type, event_data, function_name, event_timestamp)
			VALUES ($1, $2, 'FunctionCall', $3::jsonb, $4, $5)
		`, runID, e.seq, e.js, e.fn, e.at); err != nil {
			t.Fatalf("failed to insert script_workflow_event: %v", err)
		}
	}

	// Provider recidivism module using same pool
	m := &Module{pool: pool, logger: logger}
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(mux, authz.NewAllowAllAuthorizer()))

	// Wrap with test context so templates have datacenter/csp funcs
	h := routertest.WithContext("test-dc", "#000", staticurl.NoopProvider(), mux)

	req := httptest.NewRequest(http.MethodGet, "/provider_recidivism?days=7", nil)
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d, body=%s", rec.Code, rec.Body.String())
	}

	body := rec.Body.String()
	if !strings.Contains(body, "node-a") || !strings.Contains(body, "node-b") {
		t.Fatalf("expected response to contain aggregated hostnames, got: %s", body)
	}
}

func TestProviderRecidivismUI_CSVExport(t *testing.T) {
	logger := slogt.New(t)
	pool := dbtest.NewMaestroTestDB(t)
	mux := http.NewServeMux()

	// History module not strictly required for this UI, but keep for parity
	_, err := history.NewModule(&history.ModuleConfig{}, "http://localhost:4444/", pool, worker.NewMockWorker(), logger)
	if err != nil {
		t.Fatalf("failed to create history module: %v", err)
	}

	// Seed test data
	base := time.Now().Add(-1 * time.Hour).UTC()
	ctx := context.Background()

	// Create workflow run
	var runID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO script_workflow_runs (workflow_id, run_id, script_name, script_sha256, started_at, status, indexed_by_version)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id
	`, "wf", "run", "test-script", "deadbeef", base, "COMPLETED", 1).Scan(&runID); err != nil {
		t.Fatalf("failed to insert workflow run: %v", err)
	}

	// Insert an event
	if _, err := pool.Exec(ctx, `
		INSERT INTO script_workflow_events (workflow_run_id, sequence_id, event_type, event_data, function_name, event_timestamp)
		VALUES ($1, $2, 'FunctionCall', $3::jsonb, $4, $5)
	`, runID, 1, fmt.Sprintf(`{"details":{"args":["%s","%s", {}]}}`, "node-a", history.ASSIGNED_TO_PROVIDER), "add_history_record", base); err != nil {
		t.Fatalf("failed to insert script_workflow_event: %v", err)
	}

	// Provider recidivism module using same pool
	m := &Module{pool: pool, logger: logger}
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(mux, authz.NewAllowAllAuthorizer()))

	// Wrap with test context
	h := routertest.WithContext("test-dc", "#000", staticurl.NoopProvider(), mux)

	// Test CSV export endpoint
	req := httptest.NewRequest(http.MethodGet, "/provider_recidivism?format=csv", nil)
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected status %d, got %d", http.StatusOK, rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/csv") {
		t.Errorf("expected CSV Content-Type, got %s", rec.Header().Get("Content-Type"))
	}
}

// The page reads script_workflow_events, which carries no tenant; the filter
// goes through the run. Each tenant sees its own assignments and no other
// tenant's, and a request without a tenant resolves to the default one.
func TestProviderRecidivismUI_FiltersByTenant(t *testing.T) {
	logger := slogt.New(t)
	pool := dbtest.NewMaestroTestDB(t)
	ctx := context.Background()
	base := time.Now().Add(-1 * time.Hour).UTC()
	otherTenant := uuid.New()

	seedRun := func(workflowID string, tenantUUID uuid.UUID, hostname string) {
		t.Helper()
		var runID int64
		if err := pool.QueryRow(ctx, `
			INSERT INTO script_workflow_runs (workflow_id, run_id, script_name, script_sha256, started_at, status, indexed_by_version, tenant_uuid)
			VALUES ($1, 'run', 'test-script', 'deadbeef', $2, 'COMPLETED', 1, $3)
			RETURNING id
		`, workflowID, base, tenantUUID).Scan(&runID); err != nil {
			t.Fatalf("insert run for %s: %v", hostname, err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO script_workflow_events (workflow_run_id, sequence_id, event_type, event_data, function_name, event_timestamp)
			VALUES ($1, 1, 'FunctionCall', $2::jsonb, 'add_history_record', $3)
		`, runID, fmt.Sprintf(`{"details":{"args":["%s","%s", {}]}}`, hostname, history.ASSIGNED_TO_PROVIDER), base); err != nil {
			t.Fatalf("insert event for %s: %v", hostname, err)
		}
		// The second UNION branch reads record_v2 events, where the hostname
		// is the second argument and the tags the fourth; it carries the same
		// tenant filter and needs its own row to prove it.
		if _, err := pool.Exec(ctx, `
			INSERT INTO script_workflow_events (workflow_run_id, sequence_id, event_type, event_data, function_name, event_timestamp)
			VALUES ($1, 2, 'FunctionCall', $2::jsonb, 'history.record_v2', $3)
		`, runID, fmt.Sprintf(`{"details":{"args":["cluster-1","%s-v2","%s", {}]}}`, hostname, history.ASSIGNED_TO_PROVIDER), base); err != nil {
			t.Fatalf("insert record_v2 event for %s: %v", hostname, err)
		}
	}
	seedRun("wf-default", tenant.DefaultTenantUUID, "node-default")
	seedRun("wf-other", otherTenant, "node-other")

	m := &Module{pool: pool, logger: logger}
	from := base.Add(-time.Hour)
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want string
	}{
		{name: "no tenant on the context resolves to the default tenant", ctx: ctx, want: "node-default"},
		{name: "a tenant on the context sees only its own events", ctx: tenantcontext.WithTenantUUIDInContext(ctx, otherTenant.String()), want: "node-other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := m.fetchLocalHistory(tc.ctx, from, 100)
			if err != nil {
				t.Fatalf("fetchLocalHistory: %v", err)
			}
			var got []string
			for _, row := range rows {
				got = append(got, row.Hostname)
			}
			slices.Sort(got)
			if want := []string{tc.want, tc.want + "-v2"}; !slices.Equal(got, want) {
				t.Fatalf("hostnames = %v, want %v (one row per UNION branch, both tenant-scoped)", got, want)
			}
		})
	}
}
