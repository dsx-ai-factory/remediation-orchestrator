// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package pgxstore_test

import (
	"context"
	"errors"
	"math"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/pgxstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func newTestStore(t *testing.T) *pgxstore.PGXStore {
	t.Helper()
	logger := slogt.New(t)
	rt := scriptrt.NewRuntime(logger)
	pg := dbtest.NewTestPostgres(t)

	s, cleanup, err := pgxstore.NewPGXStore(t.Context(), pg.ConnectionURL, rt, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	insertTestTenant(t, s, tenant.DefaultTenantUUID)
	return s
}

func TestNewPGXStoreMaxConnections(t *testing.T) {
	logger := slogt.New(t)
	rt := scriptrt.NewRuntime(logger)
	pg := dbtest.NewTestPostgres(t)

	connectionURL, err := url.Parse(pg.ConnectionURL)
	if err != nil {
		t.Fatalf("parse connection URL: %v", err)
	}
	query := connectionURL.Query()
	query.Set("pool_max_conns", "7")
	connectionURL.RawQuery = query.Encode()

	tests := []struct {
		name             string
		maxConnections   int
		wantMaxConns     int32
		wantErrorContain string
	}{
		{
			name:         "zero preserves parsed configuration",
			wantMaxConns: 7,
		},
		{
			name:           "positive value overrides parsed configuration",
			maxConnections: 11,
			wantMaxConns:   11,
		},
		{
			name:             "negative value is rejected",
			maxConnections:   -1,
			wantErrorContain: "must not be negative",
		},
		{
			name:             "value above pgx range is rejected",
			maxConnections:   math.MaxInt32 + 1,
			wantErrorContain: "must not exceed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, cleanup, err := pgxstore.NewPGXStore(
				t.Context(),
				connectionURL.String(),
				rt,
				logger,
				pgxstore.WithMaxConnections(tt.maxConnections),
			)
			if tt.wantErrorContain != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrorContain) {
					t.Fatalf("NewPGXStore() error = %v, want containing %q", err, tt.wantErrorContain)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewPGXStore(): %v", err)
			}
			t.Cleanup(cleanup)

			if got := s.Pool().Config().MaxConns; got != tt.wantMaxConns {
				t.Fatalf("MaxConns = %d, want %d", got, tt.wantMaxConns)
			}
		})
	}
}

func insertTestTenant(t *testing.T, s *pgxstore.PGXStore, tenantUUID uuid.UUID) {
	t.Helper()
	if _, err := s.Pool().Exec(t.Context(), `
		INSERT INTO tenants (uuid, id, status)
		VALUES (@tenant_uuid, @tenant_id, 'active')
		ON CONFLICT (uuid) DO NOTHING`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"tenant_id":   "test-" + tenantUUID.String(),
		},
	); err != nil {
		t.Fatalf("insert test tenant: %v", err)
	}
}

func newTestTenantContext(t *testing.T, s *pgxstore.PGXStore) context.Context {
	t.Helper()
	tenantUUID := uuid.New()
	insertTestTenant(t, s, tenantUUID)
	return tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
}

func TestTenantIsolation(t *testing.T) {
	s := newTestStore(t)

	tenantA := uuid.New()
	tenantB := uuid.New()
	insertTestTenant(t, s, tenantA)
	insertTestTenant(t, s, tenantB)

	ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA.String())
	ctxB := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantB.String())
	// A tenant-less context scopes reads to the default tenant, except for
	// GetScript/GetLatestVersionOfScript which keep the nil-widening needed by
	// the dependency loader's Background-context script sources.
	ctxNone := t.Context()

	// Seed: each tenant adds a script with the same name, plus one unique script each.
	sharedName := "shared.star"
	_, err := s.AddNewScript(ctxA, sharedName, "tenant-a-shared", "user-a")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.AddNewScript(ctxB, sharedName, "tenant-b-shared", "user-b")
	if err != nil {
		t.Fatal(err)
	}

	uniqueA := "only-a.star"
	scriptA, err := s.AddNewScript(ctxA, uniqueA, "a-only-contents", "user-a")
	if err != nil {
		t.Fatal(err)
	}

	uniqueB := "only-b.star"
	scriptB, err := s.AddNewScript(ctxB, uniqueB, "b-only-contents", "user-b")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("GetScript", func(t *testing.T) {
		// Tenant A can read its own script
		got, err := s.GetScript(ctxA, scriptA.ID)
		if err != nil {
			t.Fatalf("tenant A reading own script: %v", err)
		}
		if got.ID != scriptA.ID {
			t.Fatalf("expected script ID %s, got %s", scriptA.ID, got.ID)
		}

		// Tenant A cannot read tenant B's script
		_, err = s.GetScript(ctxA, scriptB.ID)
		if !errors.Is(err, store.ErrRowNotFound) {
			t.Fatalf("tenant A reading tenant B's script: expected ErrRowNotFound, got %v", err)
		}

		// No-tenant context can read both
		_, err = s.GetScript(ctxNone, scriptA.ID)
		if err != nil {
			t.Fatalf("no-tenant reading script A: %v", err)
		}
		_, err = s.GetScript(ctxNone, scriptB.ID)
		if err != nil {
			t.Fatalf("no-tenant reading script B: %v", err)
		}
	})

	t.Run("GetLatestVersionOfScript", func(t *testing.T) {
		// Tenant A sees only its version of shared.star
		got, err := s.GetLatestVersionOfScript(ctxA, sharedName)
		if err != nil {
			t.Fatal(err)
		}
		if got.Contents != "tenant-a-shared" {
			t.Fatalf("expected tenant A's contents, got %q", got.Contents)
		}

		// Tenant B sees only its version
		got, err = s.GetLatestVersionOfScript(ctxB, sharedName)
		if err != nil {
			t.Fatal(err)
		}
		if got.Contents != "tenant-b-shared" {
			t.Fatalf("expected tenant B's contents, got %q", got.Contents)
		}

		// Tenant A cannot see tenant B's unique script
		_, err = s.GetLatestVersionOfScript(ctxA, uniqueB)
		if !errors.Is(err, store.ErrRowNotFound) {
			t.Fatalf("expected ErrRowNotFound, got %v", err)
		}
	})

	t.Run("GetAllScripts", func(t *testing.T) {
		scripts, err := s.GetAllScripts(ctxA, sharedName)
		if err != nil {
			t.Fatal(err)
		}
		if len(scripts) != 1 {
			t.Fatalf("tenant A should see 1 version of shared.star, got %d", len(scripts))
		}

		// No-tenant scopes to the default tenant, which owns no version
		scripts, err = s.GetAllScripts(ctxNone, sharedName)
		if err != nil {
			t.Fatal(err)
		}
		if len(scripts) != 0 {
			t.Fatalf("no-tenant should see 0 versions of shared.star, got %d", len(scripts))
		}
	})

	t.Run("GetAllScriptNames", func(t *testing.T) {
		names, err := s.GetAllScriptNames(ctxA)
		if err != nil {
			t.Fatal(err)
		}
		// Tenant A should see shared.star and only-a.star
		want := map[string]bool{sharedName: true, uniqueA: true}
		if len(names) != len(want) {
			t.Fatalf("tenant A: expected %d script names, got %d: %v", len(want), len(names), names)
		}
		for _, n := range names {
			if !want[n] {
				t.Fatalf("tenant A: unexpected script name %q", n)
			}
		}

		// No-tenant scopes to the default tenant, which owns no scripts here
		names, err = s.GetAllScriptNames(ctxNone)
		if err != nil {
			t.Fatal(err)
		}
		if len(names) != 0 {
			t.Fatalf("no-tenant: expected 0 script names, got %d: %v", len(names), names)
		}
	})

	t.Run("ArchiveScriptsByName isolates by tenant", func(t *testing.T) {
		// Create fresh scripts for this subtest so we don't break other subtests.
		archiveName := "archive-test.star"
		stable, err := s.AddNewScript(ctxA, archiveName, "a-stable", "user-a")
		if err != nil {
			t.Fatal(err)
		}
		latest, err := s.AddNewScript(ctxA, archiveName, "a-latest", "user-a")
		if err != nil {
			t.Fatal(err)
		}
		otherTenant, err := s.AddNewScript(ctxB, archiveName, "b-archive", "user-b")
		if err != nil {
			t.Fatal(err)
		}
		otherName, err := s.AddNewScript(ctxA, "keep-policy.star", "a-keep", "user-a")
		if err != nil {
			t.Fatal(err)
		}
		if err = s.UpdateVersionTrafficPercentage(ctxA, stable.ID, store.ScriptVersionDesignationStable, 40, "user-a"); err != nil {
			t.Fatal(err)
		}
		for _, policy := range []struct {
			ctx context.Context
			id  uuid.UUID
		}{{ctxB, otherTenant.ID}, {ctxA, otherName.ID}} {
			if err = s.UpdateVersionTrafficPercentage(policy.ctx, policy.id, store.ScriptVersionDesignationLatest, 100, "test"); err != nil {
				t.Fatal(err)
			}
		}

		var generation int64
		if err = s.Pool().QueryRow(t.Context(), "SELECT script_generation FROM tenants WHERE uuid = @tenant_uuid", pgx.NamedArgs{"tenant_uuid": tenantA}).Scan(&generation); err != nil {
			t.Fatal(err)
		}
		abort := errors.New("abort archive transaction")
		err = s.RunInTransaction(ctxA, func(txCtx context.Context) error {
			if archiveErr := s.ArchiveScriptsByName(txCtx, archiveName, "user-a"); archiveErr != nil {
				return archiveErr
			}
			return abort
		})
		if !errors.Is(err, abort) {
			t.Fatalf("archive rollback error = %v, want %v", err, abort)
		}
		args := pgx.NamedArgs{"scriptName": archiveName, "tenant_uuid": tenantA}
		assertRowCount(t, s, "SELECT COUNT(*) FROM scripts WHERE name = @scriptName AND tenant_uuid = @tenant_uuid AND archived_at IS NULL", args, 2)
		assertRowCount(t, s, "SELECT COUNT(*) FROM script_versions_config WHERE script_name = @scriptName AND tenant_uuid = @tenant_uuid", args, 2)
		assertRowCount(t, s, "SELECT COUNT(*) FROM tenants WHERE uuid = @tenant_uuid AND script_generation = @generation", pgx.NamedArgs{"tenant_uuid": tenantA, "generation": generation}, 1)

		// Tenant A archives -- should only affect tenant A's copy
		err = s.ArchiveScriptsByName(ctxA, archiveName, "user-a")
		if err != nil {
			t.Fatal(err)
		}
		// The public policy getter hides archived scripts, so inspect persisted rows.
		assertRowCount(t, s, "SELECT COUNT(*) FROM script_versions_config WHERE script_name = @scriptName AND tenant_uuid = @tenant_uuid", args, 0)
		for _, id := range []uuid.UUID{otherTenant.ID, otherName.ID} {
			assertRowCount(t, s, "SELECT COUNT(*) FROM script_versions_config WHERE script_id = @id AND traffic_percentage = 100", pgx.NamedArgs{"id": id}, 1)
		}

		// Reproduce a leftover row written by the old archive implementation.
		if _, err = s.Pool().Exec(t.Context(), `
			INSERT INTO script_versions_config (script_id, script_name, designation, traffic_percentage, updated_by, tenant_uuid)
			VALUES (@id, @scriptName, 'latest', 100, 'test', @tenant_uuid)`,
			pgx.NamedArgs{"id": latest.ID, "scriptName": archiveName, "tenant_uuid": tenantA}); err != nil {
			t.Fatal(err)
		}
		if err = s.ArchiveScriptsByName(ctxA, archiveName, "user-a"); err != nil {
			t.Fatalf("repeat archive: %v", err)
		}
		assertRowCount(t, s, "SELECT COUNT(*) FROM script_versions_config WHERE script_name = @scriptName AND tenant_uuid = @tenant_uuid", args, 0)

		// Tenant A can no longer see it
		_, err = s.GetLatestVersionOfScript(ctxA, archiveName)
		if !errors.Is(err, store.ErrRowNotFound) {
			t.Fatalf("tenant A should not see archived script, got %v", err)
		}

		// Tenant B still sees its copy
		got, err := s.GetLatestVersionOfScript(ctxB, archiveName)
		if err != nil {
			t.Fatalf("tenant B should still see its script: %v", err)
		}
		if got.Contents != "b-archive" {
			t.Fatalf("expected tenant B's contents, got %q", got.Contents)
		}
	})

	t.Run("GetScriptDependencies isolates by tenant", func(t *testing.T) {
		depName := "dep-test.star"
		depScript := "dep-script.star"

		scriptADep, err := s.AddNewScript(ctxA, depScript, "a-dep-contents", "user-a")
		if err != nil {
			t.Fatal(err)
		}
		scriptBDep, err := s.AddNewScript(ctxB, depScript, "b-dep-contents", "user-b")
		if err != nil {
			t.Fatal(err)
		}

		// Each tenant has its own pinned dep target.
		depTargetA, err := s.AddNewScript(ctxA, depName, "a-target", "user-a")
		if err != nil {
			t.Fatal(err)
		}
		depTargetB, err := s.AddNewScript(ctxB, depName, "b-target", "user-b")
		if err != nil {
			t.Fatal(err)
		}

		err = s.InsertScriptDependencies(ctxA, scriptADep.ID,
			[]scriptrt.DependencyEdge{{Name: depName, DependencyScriptID: depTargetA.ID}}, "user-a")
		if err != nil {
			t.Fatal(err)
		}
		err = s.InsertScriptDependencies(ctxB, scriptBDep.ID,
			[]scriptrt.DependencyEdge{{Name: depName, DependencyScriptID: depTargetB.ID}}, "user-b")
		if err != nil {
			t.Fatal(err)
		}

		deps, err := s.GetScriptDependencies(ctxA, scriptADep.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(deps) != 1 || deps[0].Name != depName || deps[0].DependencyScriptID != depTargetA.ID {
			t.Fatalf("expected [{%s %s}], got %v", depName, depTargetA.ID, deps)
		}

		deps, err = s.GetScriptDependencies(ctxB, scriptBDep.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(deps) != 1 || deps[0].Name != depName || deps[0].DependencyScriptID != depTargetB.ID {
			t.Fatalf("expected [{%s %s}], got %v", depName, depTargetB.ID, deps)
		}

		err = s.InsertScriptDependencies(ctxA, scriptADep.ID,
			[]scriptrt.DependencyEdge{{Name: depName, DependencyScriptID: depTargetB.ID}}, "user-a")
		if err == nil {
			t.Fatalf("expected cross-tenant dependency pin to fail")
		}
	})

	t.Run("AddOrUpdateEntrypoint isolates by tenant", func(t *testing.T) {
		epScript := "ep-test.star"
		scriptAEp, err := s.AddNewScript(ctxA, epScript, "a-ep-contents", "user-a")
		if err != nil {
			t.Fatal(err)
		}

		// Tenant A can register entrypoint on own script
		ep := scriptrt.NewTestEntrypoint("test-ep", scriptrt.EntrypointTypeHTTP, scriptAEp.ID, epScript)
		err = s.AddOrUpdateEntrypoint(ctxA, ep)
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("UpdateScriptTags isolates by tenant", func(t *testing.T) {
		// Tenant A can update tags on its own script
		err := s.UpdateScriptTags(ctxA, scriptA.ID, []string{"a-tag"})
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.GetScript(ctxA, scriptA.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Tags) != 1 || got.Tags[0] != "a-tag" {
			t.Fatalf("expected tags [a-tag], got %v", got.Tags)
		}

		// Tenant A updating tenant B's script tags is a silent no-op (UPDATE affects 0 rows)
		err = s.UpdateScriptTags(ctxA, scriptB.ID, []string{"wrong-tag"})
		if err != nil {
			t.Fatal(err)
		}
		// Verify B's tags unchanged
		gotB, err := s.GetScript(ctxB, scriptB.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(gotB.Tags) != 0 {
			t.Fatalf("tenant B's tags should be empty, got %v", gotB.Tags)
		}
	})
}

func TestTenantIsolation_Workflows(t *testing.T) {
	s := newTestStore(t)

	tenantA := uuid.New()
	tenantB := uuid.New()
	insertTestTenant(t, s, tenantA)
	insertTestTenant(t, s, tenantB)

	ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA.String())
	ctxB := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantB.String())
	ctxNone := t.Context()

	// Seed scripts (needed for workflow JOIN queries)
	scriptName := "wf-test.star"
	scriptA, err := s.AddNewScript(ctxA, scriptName, "a-contents", "user-a")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.AddNewScript(ctxB, scriptName, "b-contents", "user-b")
	if err != nil {
		t.Fatal(err)
	}

	wfName := "my_workflow"

	t.Run("UpsertWorkflow isolates by tenant", func(t *testing.T) {
		err := s.UpsertWorkflow(ctxA, scriptName, wfName, nil)
		if err != nil {
			t.Fatal(err)
		}
		err = s.UpsertWorkflow(ctxB, scriptName, wfName, nil)
		if err != nil {
			t.Fatal(err)
		}

		// Each tenant sees only their own workflow through GetWorkflow (which JOINs scripts)
		wfA, err := s.GetWorkflow(ctxA, scriptName, wfName)
		if err != nil {
			t.Fatal(err)
		}
		if wfA.ScriptName != scriptName {
			t.Fatalf("expected script_name %q, got %q", scriptName, wfA.ScriptName)
		}

		wfB, err := s.GetWorkflow(ctxB, scriptName, wfName)
		if err != nil {
			t.Fatal(err)
		}
		if wfB.ScriptName != scriptName {
			t.Fatalf("expected script_name %q, got %q", scriptName, wfB.ScriptName)
		}

		// No-tenant scopes to the default tenant, which owns neither workflow
		allWfs, err := s.GetWorkflows(ctxNone)
		if err != nil {
			t.Fatal(err)
		}
		wfCount := 0
		for _, wf := range allWfs {
			if wf.ScriptName == scriptName && wf.WorkflowName == wfName {
				wfCount++
			}
		}
		if wfCount != 0 {
			t.Fatalf("no-tenant should see 0 workflows, got %d", wfCount)
		}
	})

	t.Run("GetScriptDeletionSummary isolates by tenant", func(t *testing.T) {
		const emptyScriptName = "empty_deletion_summary.star"
		if _, err := s.AddNewScript(ctxA, emptyScriptName, "contents", store.DefaultUser); err != nil {
			t.Fatal(err)
		}
		emptySummary, err := s.GetScriptDeletionSummary(ctxA, emptyScriptName)
		if err != nil {
			t.Fatal(err)
		}
		if len(emptySummary.Workflows) != 0 {
			t.Fatalf("empty script has %d workflows, want 0", len(emptySummary.Workflows))
		}
		if _, err = s.GetScriptDeletionSummary(ctxB, emptyScriptName); !errors.Is(err, store.ErrRowNotFound) {
			t.Fatalf("other tenant error = %v, want ErrRowNotFound", err)
		}

		if err = s.UpsertWorkflow(ctxA, scriptName, "tenant_a_workflow", nil); err != nil {
			t.Fatal(err)
		}
		if err = s.UpsertWorkflow(ctxB, scriptName, "tenant_b_workflow", nil); err != nil {
			t.Fatal(err)
		}

		summaryA, err := s.GetScriptDeletionSummary(ctxA, scriptName)
		if err != nil {
			t.Fatal(err)
		}
		foundTenantA := false
		for _, workflow := range summaryA.Workflows {
			if workflow.WorkflowName == "tenant_a_workflow" {
				foundTenantA = true
			}
			if workflow.WorkflowName == "tenant_b_workflow" {
				t.Fatal("tenant A deletion summary contains tenant B workflow")
			}
		}
		if !foundTenantA {
			t.Fatal("tenant A deletion summary does not contain tenant A workflow")
		}

		summaryB, err := s.GetScriptDeletionSummary(ctxB, scriptName)
		if err != nil {
			t.Fatal(err)
		}
		foundTenantB := false
		for _, workflow := range summaryB.Workflows {
			if workflow.WorkflowName == "tenant_b_workflow" {
				foundTenantB = true
			}
			if workflow.WorkflowName == "tenant_a_workflow" {
				t.Fatal("tenant B deletion summary contains tenant A workflow")
			}
		}
		if !foundTenantB {
			t.Fatal("tenant B deletion summary does not contain tenant B workflow")
		}
	})

	t.Run("SyncWorkflowsForScript isolates by tenant", func(t *testing.T) {
		const removeName = "remove"
		threshold := 2
		interval := time.Minute
		for _, ctx := range []context.Context{ctxA, ctxB} {
			if err := s.UpsertWorkflow(ctx, scriptName, removeName, nil); err != nil {
				t.Fatal(err)
			}
			if err := s.UpdateCircuitBreakerConfig(ctx, scriptName, removeName, &threshold, &interval, true); err != nil {
				t.Fatal(err)
			}
			if _, err := s.CheckIncrementAndTripCircuitBreaker(ctx, scriptName, removeName); err != nil {
				t.Fatal(err)
			}
		}

		if err := s.SyncWorkflowsForScript(ctxA, scriptA.ID, []store.WorkflowRegistration{{WorkflowName: wfName}}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.GetWorkflow(ctxA, scriptName, removeName); !errors.Is(err, store.ErrRowNotFound) {
			t.Fatalf("tenant A removed workflow error = %v, want ErrRowNotFound", err)
		}
		if _, err := s.GetWorkflow(ctxB, scriptName, removeName); err != nil {
			t.Fatalf("tenant B workflow was removed: %v", err)
		}
		if _, err := s.GetCircuitBreakerInfo(ctxB, scriptName, removeName); err != nil {
			t.Fatalf("tenant B circuit breaker was removed: %v", err)
		}

		var tenantABreakers, tenantBBreakers, tenantAEvents, tenantBEvents int
		if err := s.Pool().QueryRow(ctxNone, `
			SELECT
				(SELECT COUNT(*) FROM circuit_breakers WHERE tenant_uuid = @tenantA AND script_name = @scriptName AND workflow_name = @workflowName),
				(SELECT COUNT(*) FROM circuit_breakers WHERE tenant_uuid = @tenantB AND script_name = @scriptName AND workflow_name = @workflowName),
				(SELECT COUNT(*) FROM circuit_breaker_events WHERE tenant_uuid = @tenantA AND script_name = @scriptName AND workflow_name = @workflowName),
				(SELECT COUNT(*) FROM circuit_breaker_events WHERE tenant_uuid = @tenantB AND script_name = @scriptName AND workflow_name = @workflowName)`,
			pgx.NamedArgs{
				"tenantA":      tenantA,
				"tenantB":      tenantB,
				"scriptName":   scriptName,
				"workflowName": removeName,
			},
		).Scan(&tenantABreakers, &tenantBBreakers, &tenantAEvents, &tenantBEvents); err != nil {
			t.Fatal(err)
		}
		if tenantABreakers != 0 || tenantBBreakers != 1 || tenantAEvents != 0 || tenantBEvents != 1 {
			t.Fatalf(
				"circuit breaker rows = breakers %d/%d, events %d/%d; want 0/1 and 0/1",
				tenantABreakers,
				tenantBBreakers,
				tenantAEvents,
				tenantBEvents,
			)
		}
	})

	t.Run("EnableWorkflow isolates by tenant", func(t *testing.T) {
		// Disable workflow for tenant A
		err := s.DisableWorkflow(ctxA, scriptName, wfName)
		if err != nil {
			t.Fatal(err)
		}

		// Re-enable for tenant A
		err = s.EnableWorkflow(ctxA, scriptName, wfName)
		if err != nil {
			t.Fatal(err)
		}

		// Tenant B's workflow should still be enabled (not affected)
		wfB, err := s.GetWorkflow(ctxB, scriptName, wfName)
		if err != nil {
			t.Fatal(err)
		}
		if wfB.DisabledAt != nil {
			t.Fatal("tenant B's workflow should still be enabled")
		}
	})

	t.Run("DisableWorkflow isolates by tenant", func(t *testing.T) {
		// Disable tenant A's workflow
		err := s.DisableWorkflow(ctxA, scriptName, wfName)
		if err != nil {
			t.Fatal(err)
		}

		// Tenant A's workflow is disabled
		wfA, err := s.GetWorkflow(ctxA, scriptName, wfName)
		if err != nil {
			t.Fatal(err)
		}
		if wfA.DisabledAt == nil {
			t.Fatal("tenant A's workflow should be disabled")
		}

		// Tenant B's workflow is unaffected
		wfB, err := s.GetWorkflow(ctxB, scriptName, wfName)
		if err != nil {
			t.Fatal(err)
		}
		if wfB.DisabledAt != nil {
			t.Fatal("tenant B's workflow should still be enabled")
		}

		// Re-enable for subsequent tests
		err = s.EnableWorkflow(ctxA, scriptName, wfName)
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("UpdateCircuitBreakerConfig isolates by tenant", func(t *testing.T) {
		threshold := 5
		interval := 10 * time.Minute
		err := s.UpdateCircuitBreakerConfig(ctxA, scriptName, wfName, &threshold, &interval, true)
		if err != nil {
			t.Fatal(err)
		}

		// Tenant B's workflow should have no circuit breaker config
		wfB, err := s.GetWorkflow(ctxB, scriptName, wfName)
		if err != nil {
			t.Fatal(err)
		}
		if wfB.CircuitBreakerThreshold != nil {
			t.Fatal("tenant B's workflow should have no circuit breaker threshold")
		}
	})

	t.Run("RemoveCircuitBreakerConfig isolates by tenant", func(t *testing.T) {
		// First add config to tenant B
		threshold := 3
		interval := 5 * time.Minute
		err := s.UpdateCircuitBreakerConfig(ctxB, scriptName, wfName, &threshold, &interval, false)
		if err != nil {
			t.Fatal(err)
		}

		// Remove from tenant A
		err = s.RemoveCircuitBreakerConfig(ctxA, scriptName, wfName)
		if err != nil {
			t.Fatal(err)
		}

		// Tenant B's config should still be there
		wfB, err := s.GetWorkflow(ctxB, scriptName, wfName)
		if err != nil {
			t.Fatal(err)
		}
		if wfB.CircuitBreakerThreshold == nil || *wfB.CircuitBreakerThreshold != 3 {
			t.Fatalf("tenant B's circuit breaker threshold should be 3, got %v", wfB.CircuitBreakerThreshold)
		}
	})

	t.Run("CheckIncrementAndTripCircuitBreaker isolates by tenant", func(t *testing.T) {
		cbScript := "cb-test.star"
		cbWf := "cb_workflow"

		_, err := s.AddNewScript(ctxA, cbScript, "a-cb-contents", "user-a")
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.AddNewScript(ctxB, cbScript, "b-cb-contents", "user-b")
		if err != nil {
			t.Fatal(err)
		}

		// Create workflows with circuit breaker config (threshold=2)
		err = s.UpsertWorkflow(ctxA, cbScript, cbWf, nil)
		if err != nil {
			t.Fatal(err)
		}
		err = s.UpsertWorkflow(ctxB, cbScript, cbWf, nil)
		if err != nil {
			t.Fatal(err)
		}

		threshold := 2
		interval := time.Hour
		err = s.UpdateCircuitBreakerConfig(ctxA, cbScript, cbWf, &threshold, &interval, true)
		if err != nil {
			t.Fatal(err)
		}
		err = s.UpdateCircuitBreakerConfig(ctxB, cbScript, cbWf, &threshold, &interval, true)
		if err != nil {
			t.Fatal(err)
		}

		// Trip tenant A's circuit breaker (3 events: 2 allowed + 1 trips)
		for i := 0; i < 3; i++ {
			_, err = s.CheckIncrementAndTripCircuitBreaker(ctxA, cbScript, cbWf)
			if err != nil {
				t.Fatal(err)
			}
		}

		// Tenant A's breaker should be tripped
		rejected, err := s.CheckIncrementAndTripCircuitBreaker(ctxA, cbScript, cbWf)
		if err != nil {
			t.Fatal(err)
		}
		if !rejected {
			t.Fatal("tenant A's circuit breaker should reject")
		}

		// Tenant B's breaker should still be closed
		rejected, err = s.CheckIncrementAndTripCircuitBreaker(ctxB, cbScript, cbWf)
		if err != nil {
			t.Fatal(err)
		}
		if rejected {
			t.Fatal("tenant B's circuit breaker should not reject")
		}
	})

	t.Run("ResetCircuitBreaker isolates by tenant", func(t *testing.T) {
		cbScript := "reset-cb-test.star"
		cbWf := "reset_cb_workflow"

		_, err := s.AddNewScript(ctxA, cbScript, "a-reset-contents", "user-a")
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.AddNewScript(ctxB, cbScript, "b-reset-contents", "user-b")
		if err != nil {
			t.Fatal(err)
		}

		err = s.UpsertWorkflow(ctxA, cbScript, cbWf, nil)
		if err != nil {
			t.Fatal(err)
		}
		err = s.UpsertWorkflow(ctxB, cbScript, cbWf, nil)
		if err != nil {
			t.Fatal(err)
		}

		threshold := 1
		interval := time.Hour
		err = s.UpdateCircuitBreakerConfig(ctxA, cbScript, cbWf, &threshold, &interval, false)
		if err != nil {
			t.Fatal(err)
		}
		err = s.UpdateCircuitBreakerConfig(ctxB, cbScript, cbWf, &threshold, &interval, false)
		if err != nil {
			t.Fatal(err)
		}

		// Trip both tenants' breakers
		for i := 0; i < 2; i++ {
			s.CheckIncrementAndTripCircuitBreaker(ctxA, cbScript, cbWf)
			s.CheckIncrementAndTripCircuitBreaker(ctxB, cbScript, cbWf)
		}

		// Reset tenant A's breaker
		err = s.ResetCircuitBreaker(ctxA, cbScript, cbWf)
		if err != nil {
			t.Fatal(err)
		}

		// Tenant A is no longer rejected
		rejected, err := s.CheckIncrementAndTripCircuitBreaker(ctxA, cbScript, cbWf)
		if err != nil {
			t.Fatal(err)
		}
		if rejected {
			t.Fatal("tenant A should not be rejected after reset")
		}

		// Tenant B is still tripped
		rejected, err = s.CheckIncrementAndTripCircuitBreaker(ctxB, cbScript, cbWf)
		if err != nil {
			t.Fatal(err)
		}
		if !rejected {
			t.Fatal("tenant B should still be rejected")
		}
	})

	t.Run("GetCircuitBreakerInfo isolates by tenant", func(t *testing.T) {
		infoScript := "info-cb-test.star"
		infoWf := "info_cb_workflow"

		_, err := s.AddNewScript(ctxA, infoScript, "a-info-contents", "user-a")
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.AddNewScript(ctxB, infoScript, "b-info-contents", "user-b")
		if err != nil {
			t.Fatal(err)
		}

		err = s.UpsertWorkflow(ctxA, infoScript, infoWf, nil)
		if err != nil {
			t.Fatal(err)
		}
		err = s.UpsertWorkflow(ctxB, infoScript, infoWf, nil)
		if err != nil {
			t.Fatal(err)
		}

		threshold := 10
		interval := time.Hour
		err = s.UpdateCircuitBreakerConfig(ctxA, infoScript, infoWf, &threshold, &interval, true)
		if err != nil {
			t.Fatal(err)
		}

		// Fire some events for tenant A
		for i := 0; i < 3; i++ {
			_, err = s.CheckIncrementAndTripCircuitBreaker(ctxA, infoScript, infoWf)
			if err != nil {
				t.Fatal(err)
			}
		}

		info, err := s.GetCircuitBreakerInfo(ctxA, infoScript, infoWf)
		if err != nil {
			t.Fatal(err)
		}
		if info.Count != 3 {
			t.Fatalf("expected 3 events for tenant A, got %d", info.Count)
		}

		// Tenant B has the workflow but no CB config -- should see 0 events
		infoB, err := s.GetCircuitBreakerInfo(ctxB, infoScript, infoWf)
		if err != nil {
			t.Fatal(err)
		}
		if infoB.Count != 0 {
			t.Fatalf("expected 0 events for tenant B, got %d", infoB.Count)
		}
		if infoB.Threshold != 0 {
			t.Fatalf("expected threshold 0 (no config) for tenant B, got %d", infoB.Threshold)
		}
	})

	t.Run("GetAllCircuitBreakers isolates by tenant", func(t *testing.T) {
		allCBs, err := s.GetAllCircuitBreakers(ctxA)
		if err != nil {
			t.Fatal(err)
		}

		allCBsB, err := s.GetAllCircuitBreakers(ctxB)
		if err != nil {
			t.Fatal(err)
		}

		allCBsNone, err := s.GetAllCircuitBreakers(ctxNone)
		if err != nil {
			t.Fatal(err)
		}

		// no-tenant scopes to the default tenant and sees neither A's nor B's breakers
		for _, cb := range allCBsNone {
			for _, tenantCBs := range [][]store.CircuitBreakerInfo{allCBs, allCBsB} {
				for _, owned := range tenantCBs {
					if cb.ScriptName == owned.ScriptName && cb.WorkflowName == owned.WorkflowName {
						t.Fatalf("no-tenant sees %s/%s, which belongs to a seeded tenant", cb.ScriptName, cb.WorkflowName)
					}
				}
			}
		}
	})
}

func TestTenantIsolation_BlueGreen(t *testing.T) {
	s := newTestStore(t)

	tenantA := uuid.New()
	tenantB := uuid.New()
	insertTestTenant(t, s, tenantA)
	insertTestTenant(t, s, tenantB)

	ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA.String())
	ctxB := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantB.String())

	scriptName := "bg-test.star"

	// Each tenant uploads two versions of the same script name.
	// WriteScriptsAtomically with LatestTrafficPercentage creates version config entries.
	hundred := 100
	scriptsA1, err := s.WriteScriptsAtomically(ctxA, []store.ScriptWrite{
		{ScriptName: scriptName, ScriptContents: "a-v1", LatestTrafficPercentage: &hundred},
	}, "user-a")
	if err != nil {
		t.Fatal(err)
	}

	scriptsB1, err := s.WriteScriptsAtomically(ctxB, []store.ScriptWrite{
		{ScriptName: scriptName, ScriptContents: "b-v1", LatestTrafficPercentage: &hundred},
	}, "user-b")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("GetStableAndLatestVersions isolates by tenant", func(t *testing.T) {
		_, latestA, err := s.GetStableAndLatestVersions(ctxA, scriptName)
		if err != nil {
			t.Fatal(err)
		}
		if latestA == nil {
			t.Fatal("tenant A should have a latest version")
		}
		if latestA.Script.ID != scriptsA1[0].ID {
			t.Fatalf("tenant A latest should be %s, got %s", scriptsA1[0].ID, latestA.Script.ID)
		}

		_, latestB, err := s.GetStableAndLatestVersions(ctxB, scriptName)
		if err != nil {
			t.Fatal(err)
		}
		if latestB == nil {
			t.Fatal("tenant B should have a latest version")
		}
		if latestB.Script.ID != scriptsB1[0].ID {
			t.Fatalf("tenant B latest should be %s, got %s", scriptsB1[0].ID, latestB.Script.ID)
		}
	})

	t.Run("UpdateVersionTrafficPercentage isolates by tenant", func(t *testing.T) {
		// Upload a second version for tenant A (outside a wrapping transaction to
		// avoid the "conn busy" issue with nested queries on the same tx conn).
		scriptA2, err := s.AddNewScript(ctxA, scriptName, "a-v2", "user-a")
		if err != nil {
			t.Fatal(err)
		}
		// Register it as latest
		err = s.UpdateVersionTrafficPercentage(ctxA, scriptA2.ID, store.ScriptVersionDesignationLatest, 100, "user-a")
		if err != nil {
			t.Fatal(err)
		}

		// Set A's v1 as stable with 50% traffic
		err = s.UpdateVersionTrafficPercentage(ctxA, scriptsA1[0].ID, store.ScriptVersionDesignationStable, 50, "user-a")
		if err != nil {
			t.Fatal(err)
		}

		// Tenant A should see stable=v1 and latest=v2
		stableA, latestA, err := s.GetStableAndLatestVersions(ctxA, scriptName)
		if err != nil {
			t.Fatal(err)
		}
		if stableA == nil || stableA.Script.ID != scriptsA1[0].ID {
			t.Fatal("tenant A stable should be v1")
		}
		if latestA == nil || latestA.Script.ID != scriptA2.ID {
			t.Fatal("tenant A latest should be v2")
		}
		if stableA.Config.TrafficPercentage != 50 {
			t.Fatalf("tenant A stable traffic should be 50, got %d", stableA.Config.TrafficPercentage)
		}

		// Tenant B's config should be unaffected
		stableB, latestB, err := s.GetStableAndLatestVersions(ctxB, scriptName)
		if err != nil {
			t.Fatal(err)
		}
		if stableB != nil {
			t.Fatal("tenant B should have no stable version")
		}
		if latestB == nil || latestB.Script.ID != scriptsB1[0].ID {
			t.Fatal("tenant B latest should still be its v1")
		}
		if latestB.Config.TrafficPercentage != 100 {
			t.Fatalf("tenant B latest traffic should be 100, got %d", latestB.Config.TrafficPercentage)
		}
	})

	t.Run("ClearStableDesignation isolates by tenant", func(t *testing.T) {
		// Clear tenant A's designations
		err := s.ClearStableDesignation(ctxA, scriptName, "user-a")
		if err != nil {
			t.Fatal(err)
		}

		// Tenant A should see no versions
		stableA, latestA, err := s.GetStableAndLatestVersions(ctxA, scriptName)
		if err != nil {
			t.Fatal(err)
		}
		if stableA != nil || latestA != nil {
			t.Fatal("tenant A should have no version configs after clear")
		}

		// Tenant B's config must be unaffected
		_, latestB, err := s.GetStableAndLatestVersions(ctxB, scriptName)
		if err != nil {
			t.Fatal(err)
		}
		if latestB == nil {
			t.Fatal("tenant B should still have its latest version after tenant A cleared")
		}
		if latestB.Script.ID != scriptsB1[0].ID {
			t.Fatalf("tenant B latest should still be %s, got %s", scriptsB1[0].ID, latestB.Script.ID)
		}
	})
}
