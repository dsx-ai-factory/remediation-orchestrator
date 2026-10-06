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
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/pgxstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func TestActivateBundleReleaseCommitsCompleteSnapshot(t *testing.T) {
	db := newTestStore(t)
	tenantUUID := uuid.New()
	insertTestTenant(t, db, tenantUUID)
	configID := setActiveTestConfig(t, db, tenantUUID, "")
	staleArgs := pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"script_name": "retired.star",
		"workflow":    "retired",
	}
	for _, query := range []string{
		`INSERT INTO workflows (tenant_uuid, script_name, workflow_name)
		 VALUES (@tenant_uuid, @script_name, @workflow)`,
		`INSERT INTO circuit_breakers (tenant_uuid, script_name, workflow_name, state)
		 VALUES (@tenant_uuid, @script_name, @workflow, 'TRIPPED')`,
		`INSERT INTO circuit_breaker_events (tenant_uuid, script_name, workflow_name)
		 VALUES (@tenant_uuid, @script_name, @workflow)`,
	} {
		if _, err := db.Pool().Exec(t.Context(), query, staleArgs); err != nil {
			t.Fatal(err)
		}
	}

	libraryID := uuid.New()
	workflowID := uuid.New()
	deployment, err := db.ActivateBundleRelease(t.Context(), releaseWrite(
		tenantUUID,
		0,
		configID,
		[]scriptbundlerelease.ScriptWrite{
			{ID: libraryID, Name: "library.star", Contents: "value = 1\n"},
			{
				ID:           workflowID,
				Name:         "workflow.star",
				Contents:     "load(\"library.star\", \"value\")\n",
				Dependencies: []string{"library.star"},
			},
		},
		[]scriptbundlerelease.EntrypointWrite{{
			ScriptID: workflowID,
			Type:     scriptrt.EntrypointTypeHTTP,
		}},
		[]scriptbundlerelease.WorkflowWrite{{
			ScriptName: "workflow.star", WorkflowName: "repair", MaxConcurrency: 2,
		}},
	))
	if err != nil {
		t.Fatal(err)
	}
	if deployment.Outcome != scriptbundlerelease.OutcomeActivated || deployment.Generation != 1 {
		t.Fatalf("deployment = %+v", deployment)
	}
	var releaseID uuid.UUID
	if err = db.Pool().QueryRow(t.Context(), `
		SELECT active_script_release_id FROM tenants WHERE uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	).Scan(&releaseID); err != nil {
		t.Fatal(err)
	}

	assertRowCount(t, db, `
		SELECT count(*)
		FROM tenants
		WHERE uuid = @tenant_uuid
		  AND active_script_release_id = @release_id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "release_id": releaseID}, 1)
	assertRowCount(t, db, `SELECT count(*) FROM scripts WHERE script_release_id = @release_id`, pgx.NamedArgs{"release_id": releaseID}, 2)
	assertRowCount(t, db, `SELECT count(*) FROM script_releases WHERE id = @release_id AND origin = '{}'::jsonb`, pgx.NamedArgs{"release_id": releaseID}, 1)
	assertRowCount(t, db, `SELECT count(*) FROM script_dependencies WHERE dependent_script_id = @script_id AND dependency_script_id = @dependency_id`, pgx.NamedArgs{"script_id": workflowID, "dependency_id": libraryID}, 1)
	assertRowCount(t, db, `SELECT count(*) FROM entrypoints_table WHERE script_id = @script_id AND entrypoint_type = 'http'`, pgx.NamedArgs{"script_id": workflowID}, 1)
	assertRowCount(t, db, `SELECT count(*) FROM workflows WHERE tenant_uuid = @tenant_uuid AND script_name = 'workflow.star' AND workflow_name = 'repair' AND max_concurrency = 2`, pgx.NamedArgs{"tenant_uuid": tenantUUID}, 1)
	assertRowCount(t, db, `SELECT count(*) FROM workflows WHERE tenant_uuid = @tenant_uuid AND script_name = 'retired.star'`, pgx.NamedArgs{"tenant_uuid": tenantUUID}, 0)
	assertRowCount(t, db, `SELECT count(*) FROM circuit_breakers WHERE tenant_uuid = @tenant_uuid AND script_name = 'retired.star'`, pgx.NamedArgs{"tenant_uuid": tenantUUID}, 0)
	assertRowCount(t, db, `SELECT count(*) FROM circuit_breaker_events WHERE tenant_uuid = @tenant_uuid AND script_name = 'retired.star'`, pgx.NamedArgs{"tenant_uuid": tenantUUID}, 0)
	assertRowCount(t, db, `SELECT count(*) FROM tenant_visible_scripts WHERE tenant_uuid = @tenant_uuid AND id IN (@library_id, @workflow_id)`, pgx.NamedArgs{"tenant_uuid": tenantUUID, "library_id": libraryID, "workflow_id": workflowID}, 2)
}

func TestActivateBundleReleaseRollsBackPartialWrite(t *testing.T) {
	db := newTestStore(t)
	tenantUUID := uuid.New()
	insertTestTenant(t, db, tenantUUID)
	configID := setActiveTestConfig(t, db, tenantUUID, "")
	generation := testScriptGeneration(t, db, tenantUUID)

	_, err := db.ActivateBundleRelease(t.Context(), releaseWrite(
		tenantUUID,
		generation,
		configID,
		[]scriptbundlerelease.ScriptWrite{{
			ID: uuid.New(), Name: "broken.star", Contents: "x = 1\n", Dependencies: []string{"missing.star"},
		}},
		nil,
		nil,
	))
	if err == nil {
		t.Fatalf("activation error = %v", err)
	}
	assertRowCount(t, db, `SELECT count(*) FROM script_releases WHERE tenant_uuid = @tenant_uuid`, pgx.NamedArgs{"tenant_uuid": tenantUUID}, 0)
	if got := testScriptGeneration(t, db, tenantUUID); got != generation {
		t.Fatalf("generation = %d, want %d", got, generation)
	}
}

func TestActivateBundleReleasePreconditions(t *testing.T) {
	t.Run("identity wins before stale generation", func(t *testing.T) {
		db := newTestStore(t)
		tenantUUID := uuid.New()
		insertTestTenant(t, db, tenantUUID)
		configID := setActiveTestConfig(t, db, tenantUUID, "")
		write := releaseWrite(tenantUUID, 0, configID, []scriptbundlerelease.ScriptWrite{{
			ID: uuid.New(), Name: "script.star", Contents: "x = 1\n",
		}}, nil, nil)
		originalIdentity := write.Identity

		first, err := db.ActivateBundleRelease(t.Context(), write)
		if err != nil {
			t.Fatal(err)
		}
		retry, err := db.ActivateBundleRelease(t.Context(), write)
		if err != nil {
			t.Fatal(err)
		}
		if retry.Outcome != scriptbundlerelease.OutcomeAlreadyActive || retry.Generation != first.Generation {
			t.Fatalf("retry = %+v, first = %+v", retry, first)
		}

		write.Identity.BundleDigest = scriptbundle.Digest(strings.Repeat("c", 64))
		if _, err = db.ActivateBundleRelease(t.Context(), write); !errors.Is(err, scriptbundlerelease.ErrStaleGeneration) {
			t.Fatalf("stale deployment error = %v", err)
		}

		write.BaseGeneration = first.Generation
		write.PreparedGeneration = write.BaseGeneration
		setActiveTestConfig(t, db, tenantUUID, "changed")
		if _, err = db.ActivateBundleRelease(t.Context(), write); !errors.Is(err, scriptbundlerelease.ErrStaleGeneration) {
			t.Fatalf("changed runtime error = %v", err)
		}
		write.Identity = originalIdentity
		if _, err = db.ActivateBundleRelease(t.Context(), write); !errors.Is(err, scriptbundlerelease.ErrStaleGeneration) {
			t.Fatalf("identical bundle with changed runtime error = %v", err)
		}
	})

	t.Run("managed updates activate", func(t *testing.T) {
		db := newTestStore(t)
		tenantUUID := uuid.New()
		insertTestTenant(t, db, tenantUUID)
		configID := setActiveTestConfig(t, db, tenantUUID, "")
		write := releaseWrite(tenantUUID, 0, configID, []scriptbundlerelease.ScriptWrite{{
			ID: uuid.New(), Name: "script.star", Contents: "first\n",
		}}, nil, nil)
		first, err := db.ActivateBundleRelease(t.Context(), write)
		if err != nil {
			t.Fatal(err)
		}

		retry, err := db.ActivateBundleRelease(t.Context(), write)
		if err != nil || retry.Outcome != scriptbundlerelease.OutcomeAlreadyActive {
			t.Fatalf("retry deployment = %+v, error = %v", retry, err)
		}
		write.BaseGeneration = first.Generation
		write.PreparedGeneration = write.BaseGeneration
		write.Identity.BundleDigest = scriptbundle.Digest(strings.Repeat("c", 64))
		write.Scripts[0] = scriptbundlerelease.ScriptWrite{
			ID: uuid.New(), Name: "script.star", Contents: "second\n",
		}
		updated, err := db.ActivateBundleRelease(t.Context(), write)
		if err != nil || updated.Outcome != scriptbundlerelease.OutcomeActivated || updated.Generation != first.Generation+1 {
			t.Fatalf("managed update = %+v, error = %v", updated, err)
		}
	})
}

func TestActivateBundleReleaseInitializesExistingTenant(t *testing.T) {
	db := newTestStore(t)
	tenantUUID := uuid.New()
	insertTestTenant(t, db, tenantUUID)
	configID := setActiveTestConfig(t, db, tenantUUID, "")
	tenantCtx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	for _, name := range []string{"desired.star", "server-only.star"} {
		if _, err := db.AddNewScript(tenantCtx, name, name+"\n", "legacy"); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := db.ReadBundleSnapshot(t.Context(), tenantUUID)
	if err != nil {
		t.Fatal(err)
	}
	write := releaseWrite(tenantUUID, snapshot.Generation, configID, []scriptbundlerelease.ScriptWrite{{
		ID: uuid.New(), Name: "desired.star", Contents: "desired.star\n",
	}}, nil, nil)
	var releaseCount int
	if err = db.Pool().QueryRow(t.Context(), `
		SELECT COUNT(*) FROM script_releases WHERE tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	).Scan(&releaseCount); err != nil || releaseCount != 0 {
		t.Fatalf("release count before activation = %d, error = %v", releaseCount, err)
	}
	if _, err = db.AddNewScript(tenantCtx, "desired.star", "desired.star\n", "legacy"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ActivateBundleRelease(t.Context(), write); !errors.Is(err, scriptbundlerelease.ErrStaleGeneration) {
		t.Fatalf("legacy write race error = %v", err)
	}
	snapshot, err = db.ReadBundleSnapshot(t.Context(), tenantUUID)
	if err != nil {
		t.Fatal(err)
	}
	write.BaseGeneration = snapshot.Generation
	write.PreparedGeneration = write.BaseGeneration

	deployment, err := db.ActivateBundleRelease(t.Context(), write)
	if err != nil {
		t.Fatal(err)
	}
	if deployment.Outcome != scriptbundlerelease.OutcomeActivated {
		t.Fatalf("deployment = %+v", deployment)
	}
	names, err := db.GetAllScriptNames(tenantCtx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names, []string{"desired.star"}) {
		t.Fatalf("visible names = %v", names)
	}
	var legacyCount int
	if err = db.Pool().QueryRow(t.Context(), `
		SELECT COUNT(*)
		FROM scripts
		WHERE tenant_uuid = @tenant_uuid
		  AND script_release_id IS NULL`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	).Scan(&legacyCount); err != nil || legacyCount != 3 {
		t.Fatalf("legacy history count = %d, error = %v", legacyCount, err)
	}

	// A retry after a lost response is a no-op before stale preconditions are checked.
	write.BaseGeneration = 0
	write.PreparedGeneration = write.BaseGeneration
	deployment, err = db.ActivateBundleRelease(t.Context(), write)
	if err != nil || deployment.Outcome != scriptbundlerelease.OutcomeAlreadyActive {
		t.Fatalf("retry deployment = %+v, error = %v", deployment, err)
	}
}

func TestActivateBundleReleaseCarriesTrafficPolicy(t *testing.T) {
	db := newTestStore(t)
	tenantUUID := uuid.New()
	insertTestTenant(t, db, tenantUUID)
	configID := setActiveTestConfig(t, db, tenantUUID, "")
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	add := func(name, contents string) uuid.UUID {
		script, err := db.AddNewScript(ctx, name, contents, "legacy")
		if err != nil {
			t.Fatal(err)
		}
		return script.ID
	}
	splitStable := add("split.star", "stable\n")
	splitLatest := add("split.star", "latest\n")
	stableOnly := add("stable-only.star", "stable\n")
	stableAll := add("stable-all.star", "stable\n")
	latestOnly := add("latest-only.star", "latest\n")
	for _, row := range []struct {
		id          uuid.UUID
		name        string
		designation string
		percentage  int
	}{
		{id: splitStable, name: "split.star", designation: "stable", percentage: 80},
		{id: splitLatest, name: "split.star", designation: "latest", percentage: 20},
		{id: stableOnly, name: "stable-only.star", designation: "stable", percentage: 70},
		{id: stableAll, name: "stable-all.star", designation: "stable", percentage: 100},
		{id: latestOnly, name: "latest-only.star", designation: "latest", percentage: 100},
	} {
		if _, err := db.Pool().Exec(t.Context(), `
			INSERT INTO script_versions_config (
				script_id, script_name, designation, traffic_percentage, updated_by, tenant_uuid
			) VALUES (
				@script_id, @script_name, @designation, @percentage, 'legacy', @tenant_uuid
			)`,
			pgx.NamedArgs{
				"script_id":   row.id,
				"script_name": row.name,
				"designation": row.designation,
				"percentage":  row.percentage,
				"tenant_uuid": tenantUUID,
			},
		); err != nil {
			t.Fatal(err)
		}
	}

	snapshot, err := db.ReadBundleSnapshot(t.Context(), tenantUUID)
	if err != nil {
		t.Fatal(err)
	}
	newIDs := map[string]uuid.UUID{
		"latest-only.star": uuid.New(),
		"split.star":       uuid.New(),
		"stable-all.star":  uuid.New(),
		"stable-only.star": uuid.New(),
	}
	write := releaseWrite(tenantUUID, snapshot.Generation, configID, []scriptbundlerelease.ScriptWrite{
		{ID: newIDs["latest-only.star"], Name: "latest-only.star", Contents: "new\n"},
		{ID: newIDs["split.star"], Name: "split.star", Contents: "new\n"},
		{ID: newIDs["stable-only.star"], Name: "stable-only.star", Contents: "new\n"},
		{ID: newIDs["stable-all.star"], Name: "stable-all.star", Contents: "new\n"},
	}, nil, nil)
	if _, err = db.ActivateBundleRelease(t.Context(), write); err != nil {
		t.Fatal(err)
	}

	assertTrafficPolicy(t, db, tenantUUID, "split.star", splitStable, 80, newIDs["split.star"], 20)
	assertTrafficPolicy(t, db, tenantUUID, "stable-only.star", stableOnly, 70, newIDs["stable-only.star"], 30)
	assertTrafficPolicy(t, db, tenantUUID, "stable-all.star", stableAll, 100, newIDs["stable-all.star"], 0)
	assertTrafficPolicy(t, db, tenantUUID, "latest-only.star", uuid.Nil, 0, newIDs["latest-only.star"], 100)
	if err = db.UpdateVersionTrafficPercentage(
		ctx,
		splitLatest,
		store.ScriptVersionDesignationLatest,
		20,
		"operator",
	); !errors.Is(err, store.ErrTrafficPolicyConflict) {
		t.Fatalf("obsolete latest update error = %v", err)
	}
	if err = db.UpdateVersionTrafficPercentage(
		ctx,
		splitStable,
		store.ScriptVersionDesignationStable,
		75,
		"operator",
	); err != nil {
		t.Fatal(err)
	}
	assertTrafficPolicy(t, db, tenantUUID, "split.star", splitStable, 75, newIDs["split.star"], 25)
	if err = db.ClearStableDesignation(ctx, "stable-only.star", "operator"); err != nil {
		t.Fatal(err)
	}

	write.BaseGeneration = snapshot.Generation + 1
	write.PreparedGeneration = write.BaseGeneration
	write.Identity.BundleDigest = scriptbundle.Digest(strings.Repeat("c", 64))
	for i := range write.Scripts {
		write.Scripts[i].ID = uuid.New()
		newIDs[write.Scripts[i].Name] = write.Scripts[i].ID
	}
	if _, err = db.ActivateBundleRelease(t.Context(), write); err != nil {
		t.Fatal(err)
	}
	assertTrafficPolicy(t, db, tenantUUID, "split.star", splitStable, 75, newIDs["split.star"], 25)
	assertTrafficPolicy(t, db, tenantUUID, "latest-only.star", uuid.Nil, 0, newIDs["latest-only.star"], 100)

	write.BaseGeneration++
	write.PreparedGeneration = write.BaseGeneration
	write.Identity.BundleDigest = scriptbundle.Digest(strings.Repeat("d", 64))
	write.Scripts = []scriptbundlerelease.ScriptWrite{write.Scripts[0], write.Scripts[2]}
	if _, err = db.ActivateBundleRelease(t.Context(), write); !errors.Is(err, store.ErrTrafficPolicyConflict) {
		t.Fatalf("managed omission error = %v", err)
	}
	assertTrafficPolicy(t, db, tenantUUID, "split.star", splitStable, 75, newIDs["split.star"], 25)
}

func TestActivateBundleReleaseRejectsPolicyForOmittedScript(t *testing.T) {
	db := newTestStore(t)
	tenantUUID := uuid.New()
	insertTestTenant(t, db, tenantUUID)
	configID := setActiveTestConfig(t, db, tenantUUID, "")
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	for _, name := range []string{"kept.star", "omitted.star"} {
		script, err := db.AddNewScript(ctx, name, name+"\n", "legacy")
		if err != nil {
			t.Fatal(err)
		}
		if name == "omitted.star" {
			if _, err = db.Pool().Exec(t.Context(), `
				INSERT INTO script_versions_config (
					script_id, script_name, designation, traffic_percentage, updated_by, tenant_uuid
				) VALUES (
					@script_id, @script_name, 'latest', 100, 'legacy', @tenant_uuid
				)`,
				pgx.NamedArgs{"script_id": script.ID, "script_name": name, "tenant_uuid": tenantUUID},
			); err != nil {
				t.Fatal(err)
			}
		}
	}
	snapshot, err := db.ReadBundleSnapshot(t.Context(), tenantUUID)
	if err != nil {
		t.Fatal(err)
	}
	write := releaseWrite(tenantUUID, snapshot.Generation, configID, []scriptbundlerelease.ScriptWrite{{
		ID: uuid.New(), Name: "kept.star", Contents: "kept.star\n",
	}}, nil, nil)
	if _, err = db.ActivateBundleRelease(t.Context(), write); !errors.Is(err, store.ErrTrafficPolicyConflict) {
		t.Fatalf("deployment error = %v", err)
	}
	var releaseCount int
	if err = db.Pool().QueryRow(t.Context(), `
		SELECT COUNT(*) FROM script_releases WHERE tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	).Scan(&releaseCount); err != nil || releaseCount != 0 {
		t.Fatalf("release count = %d, error = %v", releaseCount, err)
	}
}

func assertTrafficPolicy(
	t *testing.T,
	db *pgxstore.PGXStore,
	tenantUUID uuid.UUID,
	scriptName string,
	wantStableID uuid.UUID,
	wantStablePercentage int,
	wantLatestID uuid.UUID,
	wantLatestPercentage int,
) {
	t.Helper()
	rows, err := db.Pool().Query(t.Context(), `
		SELECT script_id, designation::text, traffic_percentage
		FROM script_versions_config
		WHERE tenant_uuid = @tenant_uuid
		  AND script_name = @script_name`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "script_name": scriptName},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := make(map[string]struct {
		ID         uuid.UUID
		Percentage int
	})
	for rows.Next() {
		var id uuid.UUID
		var designation string
		var percentage int
		if err = rows.Scan(&id, &designation, &percentage); err != nil {
			t.Fatal(err)
		}
		got[designation] = struct {
			ID         uuid.UUID
			Percentage int
		}{ID: id, Percentage: percentage}
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	if wantStableID == uuid.Nil {
		if _, exists := got["stable"]; exists {
			t.Fatalf("%s has unexpected stable policy %+v", scriptName, got["stable"])
		}
	} else if got["stable"].ID != wantStableID || got["stable"].Percentage != wantStablePercentage {
		t.Fatalf("%s stable policy = %+v", scriptName, got["stable"])
	}
	if got["latest"].ID != wantLatestID || got["latest"].Percentage != wantLatestPercentage {
		t.Fatalf("%s latest policy = %+v", scriptName, got["latest"])
	}
}

func TestActivateBundleReleaseConcurrentSameIdentity(t *testing.T) {
	db := newTestStore(t)
	tenantUUID := uuid.New()
	insertTestTenant(t, db, tenantUUID)
	configID := setActiveTestConfig(t, db, tenantUUID, "")
	write := releaseWrite(tenantUUID, 0, configID, []scriptbundlerelease.ScriptWrite{{
		ID: uuid.New(), Name: "script.star", Contents: "x = 1\n",
	}}, nil, nil)

	lock, err := db.Pool().Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback(t.Context()) }()
	var lockedTenantUUID uuid.UUID
	if err = lock.QueryRow(t.Context(), `
		SELECT uuid
		FROM tenants
		WHERE uuid = @tenant_uuid
		FOR UPDATE`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	).Scan(&lockedTenantUUID); err != nil {
		t.Fatal(err)
	}

	type result struct {
		deployment scriptbundlerelease.Deployment
		err        error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			deployment, deployErr := db.ActivateBundleRelease(t.Context(), write)
			results <- result{deployment: deployment, err: deployErr}
		}()
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		err = db.Pool().QueryRow(t.Context(), `
			SELECT count(DISTINCT locks.pid)
			FROM pg_locks locks
			JOIN pg_stat_activity activity ON activity.pid = locks.pid
			WHERE NOT locks.granted
			  AND activity.datname = current_database()`,
		).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for 2 blocked activations; got %d", waiting)
		}
	}
	if err = lock.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}

	outcomes := make(map[scriptbundlerelease.Outcome]int, 2)
	for range 2 {
		got := <-results
		if got.err != nil {
			t.Errorf("ActivateBundleRelease() error = %v", got.err)
			continue
		}
		outcomes[got.deployment.Outcome]++
		if got.deployment.Generation != 1 {
			t.Errorf("generation = %d, want 1", got.deployment.Generation)
		}
	}
	if outcomes[scriptbundlerelease.OutcomeActivated] != 1 ||
		outcomes[scriptbundlerelease.OutcomeAlreadyActive] != 1 {
		t.Fatalf("outcomes = %v, want one activated and one already active", outcomes)
	}
	assertRowCount(t, db, `SELECT count(*) FROM script_releases WHERE tenant_uuid = @tenant_uuid`, pgx.NamedArgs{"tenant_uuid": tenantUUID}, 1)
}

func releaseWrite(
	tenantUUID uuid.UUID,
	baseGeneration int64,
	runtimeConfigID int64,
	scripts []scriptbundlerelease.ScriptWrite,
	entrypoints []scriptbundlerelease.EntrypointWrite,
	workflows []scriptbundlerelease.WorkflowWrite,
) scriptbundlerelease.ReleaseWrite {
	return scriptbundlerelease.ReleaseWrite{
		TenantUUID:         tenantUUID,
		BaseGeneration:     baseGeneration,
		PreparedGeneration: baseGeneration,
		RuntimeConfigID:    runtimeConfigID,
		Identity: scriptbundle.ReleaseIdentity{
			BundleDigest:        scriptbundle.Digest(strings.Repeat("a", 64)),
			ScriptRuntimeDigest: scriptbundle.Digest(strings.Repeat("b", 64)),
		},
		Manifest:    json.RawMessage(`{"schema_version":1}`),
		Actor:       scriptbundlerelease.Actor{Issuer: "test", Subject: "operator"},
		Scripts:     scripts,
		Entrypoints: entrypoints,
		Workflows:   workflows,
	}
}

func setActiveTestConfig(
	t *testing.T,
	db *pgxstore.PGXStore,
	tenantUUID uuid.UUID,
	configTOML string,
) int64 {
	t.Helper()
	var configID int64
	err := db.Pool().QueryRow(t.Context(), `
		INSERT INTO tenant_configs (
			tenant_uuid, config_toml, config_sha, version, validation_status
		)
		SELECT @tenant_uuid,
		       @config_toml,
		       @config_sha,
		       COALESCE(MAX(version), 0) + 1,
		       'active'
		FROM tenant_configs
		WHERE tenant_uuid = @tenant_uuid
		RETURNING id`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"config_toml": configTOML,
			"config_sha":  "test-config",
		},
	).Scan(&configID)
	if err != nil {
		t.Fatalf("insert active test configuration: %v", err)
	}
	if _, err = db.Pool().Exec(t.Context(), `
		UPDATE tenants
		SET active_config_id = @config_id
		WHERE uuid = @tenant_uuid`,
		pgx.NamedArgs{"config_id": configID, "tenant_uuid": tenantUUID},
	); err != nil {
		t.Fatalf("select active test configuration: %v", err)
	}
	return configID
}

func assertRowCount(
	t *testing.T,
	db *pgxstore.PGXStore,
	query string,
	args pgx.NamedArgs,
	want int,
) {
	t.Helper()
	var got int
	if err := db.Pool().QueryRow(t.Context(), query, args).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("row count = %d, want %d for %s", got, want, query)
	}
}
