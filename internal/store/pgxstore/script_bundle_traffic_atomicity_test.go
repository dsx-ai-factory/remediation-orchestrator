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
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func TestActivateBundleReleaseRollsBackCarriedTraffic(t *testing.T) {
	db := newTestStore(t)
	tenantUUID := uuid.New()
	insertTestTenant(t, db, tenantUUID)
	configID := setActiveTestConfig(t, db, tenantUUID, "")
	tenantCtx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	legacy, err := db.AddNewScript(tenantCtx, "traffic.star", "legacy\n", "legacy")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.UpdateVersionTrafficPercentage(
		tenantCtx,
		legacy.ID,
		store.ScriptVersionDesignationLatest,
		100,
		"legacy",
	); err != nil {
		t.Fatal(err)
	}

	snapshot, err := db.ReadBundleSnapshot(t.Context(), tenantUUID)
	if err != nil {
		t.Fatal(err)
	}
	write := releaseWrite(
		tenantUUID,
		snapshot.Generation,
		configID,
		[]scriptbundlerelease.ScriptWrite{{
			ID: uuid.New(), Name: "traffic.star", Contents: "managed\n",
		}},
		// This foreign-key failure occurs after traffic is carried forward.
		[]scriptbundlerelease.EntrypointWrite{{
			ScriptID: uuid.New(),
			Type:     scriptrt.EntrypointTypeHTTP,
		}},
		nil,
	)

	if _, err = db.ActivateBundleRelease(t.Context(), write); err == nil {
		t.Fatal("activation with an invalid entrypoint succeeded")
	}

	assertTrafficPolicy(t, db, tenantUUID, "traffic.star", uuid.Nil, 0, legacy.ID, 100)
	var generation int64
	var activeReleaseID *uuid.UUID
	if err = db.Pool().QueryRow(t.Context(), `
		SELECT script_generation, active_script_release_id
		FROM tenants
		WHERE uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	).Scan(&generation, &activeReleaseID); err != nil {
		t.Fatal(err)
	}
	if generation != snapshot.Generation || activeReleaseID != nil {
		t.Fatalf(
			"tenant state after rollback = generation %d, active release %v",
			generation,
			activeReleaseID,
		)
	}
	assertRowCount(
		t,
		db,
		`SELECT COUNT(*) FROM script_releases WHERE tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
		0,
	)
}
