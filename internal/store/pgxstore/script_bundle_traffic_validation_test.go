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
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func TestActivateBundleReleaseRejectsInvalidTrafficTarget(t *testing.T) {
	for _, test := range []struct {
		name        string
		crossTenant bool
	}{
		{name: "archived"},
		{name: "wrong tenant", crossTenant: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := newTestStore(t)
			tenantUUID := uuid.New()
			insertTestTenant(t, db, tenantUUID)
			configID := setActiveTestConfig(t, db, tenantUUID, "")
			tenantCtx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
			kept, err := db.AddNewScript(tenantCtx, "kept.star", "kept\n", "legacy")
			if err != nil {
				t.Fatal(err)
			}

			policyTenantUUID := tenantUUID
			var trafficScriptID uuid.UUID
			if test.crossTenant {
				trafficScript, addErr := db.AddNewScript(
					tenantCtx,
					"traffic.star",
					"legacy\n",
					"legacy",
				)
				if addErr != nil {
					t.Fatal(addErr)
				}
				trafficScriptID = trafficScript.ID
				policyTenantUUID = uuid.New()
				insertTestTenant(t, db, policyTenantUUID)
			} else {
				if err = db.Pool().QueryRow(t.Context(), `
					INSERT INTO scripts (
						name, contents, archived_at, archived_by, tenant_uuid
					) VALUES (
						'traffic.star', 'legacy', NOW(), 'legacy', @tenant_uuid
					)
					RETURNING id`,
					pgx.NamedArgs{"tenant_uuid": tenantUUID},
				).Scan(&trafficScriptID); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = db.Pool().Exec(t.Context(), `
				INSERT INTO script_versions_config (
					script_id, script_name, designation, traffic_percentage,
					updated_by, tenant_uuid
				) VALUES (
					@script_id, 'traffic.star', 'latest', 100,
					'legacy', @tenant_uuid
				)`,
				pgx.NamedArgs{
					"script_id":   trafficScriptID,
					"tenant_uuid": policyTenantUUID,
				},
			); err != nil {
				t.Fatal(err)
			}
			desired := []scriptbundlerelease.ScriptWrite{
				{ID: uuid.New(), Name: "traffic.star", Contents: "managed\n"},
				{ID: uuid.New(), Name: kept.Name, Contents: kept.Contents},
			}

			snapshot, err := db.ReadBundleSnapshot(t.Context(), tenantUUID)
			if err != nil {
				t.Fatal(err)
			}
			write := releaseWrite(
				tenantUUID,
				snapshot.Generation,
				configID,
				desired,
				nil,
				nil,
			)

			if _, err = db.ActivateBundleRelease(t.Context(), write); !errors.Is(
				err,
				store.ErrTrafficPolicyConflict,
			) {
				t.Fatalf("activation error = %v", err)
			}

			assertRowCount(
				t,
				db,
				`SELECT COUNT(*)
				 FROM tenants
				 WHERE uuid = @tenant_uuid
				   AND script_generation = @generation
				   AND active_script_release_id IS NULL`,
				pgx.NamedArgs{
					"tenant_uuid": tenantUUID,
					"generation":  snapshot.Generation,
				},
				1,
			)
			assertRowCount(
				t,
				db,
				`SELECT COUNT(*)
				 FROM script_versions_config
				 WHERE script_id = @script_id
				   AND tenant_uuid = @tenant_uuid
				   AND designation = 'latest'
				   AND traffic_percentage = 100`,
				pgx.NamedArgs{
					"script_id":   trafficScriptID,
					"tenant_uuid": policyTenantUUID,
				},
				1,
			)
			assertRowCount(
				t,
				db,
				`SELECT COUNT(*) FROM script_releases WHERE tenant_uuid = @tenant_uuid`,
				pgx.NamedArgs{"tenant_uuid": tenantUUID},
				0,
			)
		})
	}
}

func TestActivateBundleReleaseRejectsUnpinnedStableDependencyAddedAfterPlanning(t *testing.T) {
	db := newTestStore(t)
	tenantUUID := uuid.New()
	insertTestTenant(t, db, tenantUUID)
	configID := setActiveTestConfig(t, db, tenantUUID, "")
	tenantCtx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	dependency, err := db.AddNewScript(
		tenantCtx,
		"dependency.star",
		"legacy dependency\n",
		"legacy",
	)
	if err != nil {
		t.Fatal(err)
	}
	stable, err := db.AddNewScript(tenantCtx, "root.star", "stable\n", "legacy")
	if err != nil {
		t.Fatal(err)
	}
	latest, err := db.AddNewScript(tenantCtx, "root.star", "latest\n", "legacy")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Pool().Exec(t.Context(), `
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
	if _, err = db.Pool().Exec(t.Context(), `
		INSERT INTO script_dependencies (
			dependent_script_id, dependency_script_name, created_by
		) VALUES (
			@dependent_id, @dependency_name, 'legacy'
		)`,
		pgx.NamedArgs{
			"dependent_id":    stable.ID,
			"dependency_name": dependency.Name,
		},
	); err != nil {
		t.Fatal(err)
	}

	snapshot, err := db.ReadBundleSnapshot(t.Context(), tenantUUID)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.StableScriptsWithUnpinnedDependencies) != 0 {
		t.Fatalf(
			"plan snapshot has unsafe stable scripts before traffic update: %v",
			snapshot.StableScriptsWithUnpinnedDependencies,
		)
	}
	write := releaseWrite(
		tenantUUID,
		snapshot.Generation,
		configID,
		[]scriptbundlerelease.ScriptWrite{
			{
				ID:           uuid.New(),
				Name:         "root.star",
				Contents:     "managed root\n",
				Dependencies: []string{dependency.Name},
			},
			{ID: uuid.New(), Name: dependency.Name, Contents: "managed dependency\n"},
		},
		nil,
		nil,
	)

	if err = db.UpdateVersionTrafficPercentage(
		tenantCtx,
		stable.ID,
		store.ScriptVersionDesignationStable,
		80,
		"operator",
	); err != nil {
		t.Fatal(err)
	}
	if generation := testScriptGeneration(t, db, tenantUUID); generation != snapshot.Generation {
		t.Fatalf("traffic update changed generation from %d to %d", snapshot.Generation, generation)
	}
	assertTrafficPolicy(t, db, tenantUUID, "root.star", stable.ID, 80, latest.ID, 20)

	_, err = db.ActivateBundleRelease(t.Context(), write)
	if !errors.Is(err, store.ErrTrafficPolicyConflict) {
		t.Fatalf("activation error = %v, want ErrTrafficPolicyConflict", err)
	}
	if !strings.Contains(err.Error(), `script "root.star" stable version has an unpinned dependency`) {
		t.Fatalf("activation error = %v", err)
	}
	assertRowCount(
		t,
		db,
		`SELECT COUNT(*)
		 FROM tenants
		 WHERE uuid = @tenant_uuid
		   AND script_generation = @generation
		   AND active_script_release_id IS NULL`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "generation": snapshot.Generation},
		1,
	)
	assertRowCount(
		t,
		db,
		`SELECT COUNT(*) FROM script_releases WHERE tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
		0,
	)
	assertTrafficPolicy(t, db, tenantUUID, "root.star", stable.ID, 80, latest.ID, 20)
}
