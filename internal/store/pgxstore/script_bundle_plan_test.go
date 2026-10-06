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
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

func TestReadBundleSnapshotUsesSelectedTenantWithoutWrites(t *testing.T) {
	store := newTestStore(t)
	tenantUUID := uuid.New()
	otherTenantUUID := uuid.New()
	insertTestTenant(t, store, tenantUUID)
	insertTestTenant(t, store, otherTenantUUID)
	configID := setActiveTestConfig(t, store, tenantUUID, "")
	selectedContext := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	a, err := store.AddNewScript(selectedContext, "a.star", "a = 1\n", "test")
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.AddNewScript(selectedContext, "b.star", "b = 1\n", "test")
	if err != nil {
		t.Fatal(err)
	}
	if err = store.InsertScriptDependencies(selectedContext, b.ID, []scriptrt.DependencyEdge{{
		Name:               "a.star",
		DependencyScriptID: a.ID,
	}}, "test"); err != nil {
		t.Fatal(err)
	}
	otherContext := tenantcontext.WithTenantUUIDInContext(t.Context(), otherTenantUUID.String())
	if _, err = store.AddNewScript(otherContext, "other.star", "other = 1\n", "test"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Pool().Exec(t.Context(), `
		INSERT INTO script_versions_config (
			script_id, script_name, designation, traffic_percentage, updated_by, tenant_uuid
		) VALUES (
			@script_id, @script_name, 'latest', 100, 'test', @tenant_uuid
		)`,
		pgx.NamedArgs{
			"script_id":   a.ID,
			"script_name": a.Name,
			"tenant_uuid": tenantUUID,
		},
	); err != nil {
		t.Fatal(err)
	}

	generationBefore := testScriptGeneration(t, store, tenantUUID)
	snapshot, err := store.ReadBundleSnapshot(t.Context(), tenantUUID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Generation != generationBefore {
		t.Fatalf("snapshot generation = %d, want %d", snapshot.Generation, generationBefore)
	}
	if snapshot.ConfigID == nil || *snapshot.ConfigID != configID || snapshot.ConfigTOML == nil || *snapshot.ConfigTOML != "" {
		t.Fatalf("snapshot config = %v, want explicit empty config", snapshot.ConfigTOML)
	}
	if len(snapshot.Scripts) != 2 || snapshot.Scripts[0].Name != "a.star" || snapshot.Scripts[1].Name != "b.star" {
		t.Fatalf("scripts = %+v", snapshot.Scripts)
	}
	if snapshot.Scripts[0].Content != a.Contents || snapshot.Scripts[1].Content != b.Contents {
		t.Fatal("snapshot did not retain exact visible source")
	}
	if !snapshot.Scripts[0].HasTrafficPolicy || snapshot.Scripts[1].HasTrafficPolicy {
		t.Fatalf("script traffic policy flags = %+v", snapshot.Scripts)
	}
	if len(snapshot.Scripts[1].Dependencies) != 1 ||
		snapshot.Scripts[1].Dependencies["a.star"] != a.ContentsSHA256 {
		t.Fatalf("b dependencies = %+v", snapshot.Scripts[1].Dependencies)
	}

	generationAfter := testScriptGeneration(t, store, tenantUUID)
	if generationAfter != generationBefore {
		t.Fatalf("planning changed generation from %d to %d", generationBefore, generationAfter)
	}
}

func TestReadBundleSnapshotReportsStableScriptsWithUnpinnedDependencies(t *testing.T) {
	db := newTestStore(t)
	tenantUUID := uuid.New()
	insertTestTenant(t, db, tenantUUID)
	setActiveTestConfig(t, db, tenantUUID, "")
	tenantCtx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	add := func(name, contents string) *scriptrt.Script {
		t.Helper()
		script, err := db.AddNewScript(tenantCtx, name, contents, "legacy")
		if err != nil {
			t.Fatal(err)
		}
		return script
	}
	addPair := func(name string) (*scriptrt.Script, *scriptrt.Script) {
		t.Helper()
		stable := add(name, "stable\n")
		latest := add(name, "latest\n")
		if _, err := db.Pool().Exec(t.Context(), `
			UPDATE scripts
			SET created_at = (
				SELECT created_at + INTERVAL '1 second'
				FROM scripts
				WHERE id = @stable_id
			)
			WHERE id = @latest_id`,
			pgx.NamedArgs{"stable_id": stable.ID, "latest_id": latest.ID},
		); err != nil {
			t.Fatal(err)
		}
		return stable, latest
	}
	insertNullDependency := func(dependentID uuid.UUID, dependencyName string) {
		t.Helper()
		if _, err := db.Pool().Exec(t.Context(), `
			INSERT INTO script_dependencies (
				dependent_script_id, dependency_script_name, created_by
			) VALUES (
				@dependent_id, @dependency_name, 'legacy'
			)`,
			pgx.NamedArgs{
				"dependent_id":    dependentID,
				"dependency_name": dependencyName,
			},
		); err != nil {
			t.Fatal(err)
		}
	}
	insertPinnedDependency := func(dependentID uuid.UUID, dependency *scriptrt.Script) {
		t.Helper()
		if err := db.InsertScriptDependencies(tenantCtx, dependentID, []scriptrt.DependencyEdge{{
			Name:               dependency.Name,
			DependencyScriptID: dependency.ID,
		}}, "legacy"); err != nil {
			t.Fatal(err)
		}
	}
	setStable := func(scriptID uuid.UUID) {
		t.Helper()
		if err := db.UpdateVersionTrafficPercentage(
			tenantCtx,
			scriptID,
			store.ScriptVersionDesignationStable,
			80,
			"legacy",
		); err != nil {
			t.Fatal(err)
		}
	}

	directDependency := add("direct-dependency.star", "dependency\n")
	directStable, _ := addPair("direct.star")
	insertNullDependency(directStable.ID, directDependency.Name)
	setStable(directStable.ID)

	transitiveDependency := add("transitive-dependency.star", "dependency\n")
	transitiveHelper := add("transitive-helper.star", "helper\n")
	transitiveStable, _ := addPair("transitive.star")
	insertPinnedDependency(transitiveStable.ID, transitiveHelper)
	insertNullDependency(transitiveHelper.ID, transitiveDependency.Name)
	setStable(transitiveStable.ID)

	inverseStableDependency := add("inverse-stable-dependency.star", "stable dependency\n")
	inverseLatestDependency := add("inverse-latest-dependency.star", "latest dependency\n")
	inverseStable, inverseLatest := addPair("inverse.star")
	insertPinnedDependency(inverseStable.ID, inverseStableDependency)
	insertNullDependency(inverseLatest.ID, inverseLatestDependency.Name)
	setStable(inverseStable.ID)

	latestOnlyDependency := add("latest-only-dependency.star", "dependency\n")
	latestOnly := add("latest-only.star", "latest\n")
	insertNullDependency(latestOnly.ID, latestOnlyDependency.Name)
	if err := db.UpdateVersionTrafficPercentage(
		tenantCtx,
		latestOnly.ID,
		store.ScriptVersionDesignationLatest,
		100,
		"legacy",
	); err != nil {
		t.Fatal(err)
	}

	cycleA := add("cycle-a.star", "a\n")
	cycleB := add("cycle-b.star", "b\n")
	cycleStable, _ := addPair("cycle.star")
	insertPinnedDependency(cycleStable.ID, cycleA)
	insertPinnedDependency(cycleA.ID, cycleB)
	insertPinnedDependency(cycleB.ID, cycleA)
	setStable(cycleStable.ID)

	generationBefore := testScriptGeneration(t, db, tenantUUID)
	snapshot, err := db.ReadBundleSnapshot(t.Context(), tenantUUID)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"direct.star", "transitive.star"}
	if !slices.Equal(snapshot.StableScriptsWithUnpinnedDependencies, want) {
		t.Fatalf(
			"stable scripts with unpinned dependencies = %v, want %v",
			snapshot.StableScriptsWithUnpinnedDependencies,
			want,
		)
	}
	if generationAfter := testScriptGeneration(t, db, tenantUUID); generationAfter != generationBefore {
		t.Fatalf("planning changed generation from %d to %d", generationBefore, generationAfter)
	}
}

func TestReadBundleSnapshotRejectsDeletedTenant(t *testing.T) {
	store := newTestStore(t)
	tenantUUID := uuid.New()
	insertTestTenant(t, store, tenantUUID)
	if _, err := store.Pool().Exec(t.Context(), `
		UPDATE tenants
		SET deleted_at = NOW()
		WHERE uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	); err != nil {
		t.Fatal(err)
	}

	_, err := store.ReadBundleSnapshot(t.Context(), tenantUUID)
	if !errors.Is(err, tenantstore.ErrTenantNotFound) {
		t.Fatalf("error = %v, want ErrTenantNotFound", err)
	}
}

func TestReadBundleSnapshotKeepsMissingConfigDistinct(t *testing.T) {
	store := newTestStore(t)
	tenantUUID := uuid.New()
	insertTestTenant(t, store, tenantUUID)

	snapshot, err := store.ReadBundleSnapshot(t.Context(), tenantUUID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.ConfigID != nil || snapshot.ConfigTOML != nil {
		t.Fatalf("snapshot config = %+v, want missing", snapshot)
	}
}

func TestReadBundleSnapshotResourceLimits(t *testing.T) {
	db := newTestStore(t)
	for _, tc := range []struct {
		name           string
		count          int
		bytesPerScript int
		invalid        bool
	}{
		{name: "script count at limit", count: scriptbundle.MaxScriptCount, bytesPerScript: 1},
		{name: "script count over limit", count: scriptbundle.MaxScriptCount + 1, bytesPerScript: 1, invalid: true},
		{name: "script size at limit", count: 1, bytesPerScript: scriptbundle.MaxScriptBytes},
		{name: "script size over limit", count: 1, bytesPerScript: scriptbundle.MaxScriptBytes + 1, invalid: true},
		{name: "total size at limit", count: scriptbundle.MaxBundleScriptBytes / scriptbundle.MaxScriptBytes, bytesPerScript: scriptbundle.MaxScriptBytes},
		{name: "total size over limit", count: scriptbundle.MaxBundleScriptBytes/scriptbundle.MaxScriptBytes + 1, bytesPerScript: scriptbundle.MaxScriptBytes, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tenantUUID := uuid.New()
			insertTestTenant(t, db, tenantUUID)
			if _, err := db.Pool().Exec(t.Context(), `
				INSERT INTO scripts (name, contents, created_by, tenant_uuid)
				SELECT 'script-' || n || '.star', repeat('x', @bytes_per_script), 'test', @tenant_uuid
				FROM generate_series(1, @script_count) AS n`,
				pgx.NamedArgs{
					"tenant_uuid":      tenantUUID,
					"script_count":     tc.count,
					"bytes_per_script": tc.bytesPerScript,
				},
			); err != nil {
				t.Fatal(err)
			}

			snapshot, err := db.ReadBundleSnapshot(t.Context(), tenantUUID)
			if tc.invalid {
				if !errors.Is(err, scriptbundlerelease.ErrInvalidBundle) {
					t.Fatalf("error = %v, want ErrInvalidBundle", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(snapshot.Scripts) != tc.count {
				t.Fatalf("script count = %d, want %d", len(snapshot.Scripts), tc.count)
			}
			for _, script := range snapshot.Scripts {
				if len(script.Content) != tc.bytesPerScript {
					t.Fatalf("script size = %d, want %d", len(script.Content), tc.bytesPerScript)
				}
			}
		})
	}
}
