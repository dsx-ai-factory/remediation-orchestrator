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
	"runtime"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/pgxstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

type trafficRaceOperation string

const (
	trafficRaceUpdate trafficRaceOperation = "update"
	trafficRaceClear  trafficRaceOperation = "clear"
)

func TestFirstReleaseSerializesTrafficWriters(t *testing.T) {
	for _, operation := range []trafficRaceOperation{trafficRaceUpdate, trafficRaceClear} {
		for _, first := range []string{"traffic", "activation"} {
			t.Run(string(operation)+"_"+first+"_wins", func(t *testing.T) {
				runFirstReleaseTrafficRace(t, operation, first)
			})
		}
	}
}

func runFirstReleaseTrafficRace(t *testing.T, operation trafficRaceOperation, first string) {
	t.Helper()
	db := newTestStore(t)
	tenantUUID := uuid.New()
	insertTestTenant(t, db, tenantUUID)
	configID := setActiveTestConfig(t, db, tenantUUID, "")

	runCtx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tenantCtx := tenantcontext.WithTenantUUIDInContext(runCtx, tenantUUID.String())
	stable, stableErr := db.AddNewScript(tenantCtx, "traffic.star", "version = 'stable'\n", "test")
	if stableErr != nil {
		t.Fatal(stableErr)
	}
	legacyLatest, latestErr := db.AddNewScript(tenantCtx, "traffic.star", "version = 'latest'\n", "test")
	if latestErr != nil {
		t.Fatal(latestErr)
	}
	policyErr := db.UpdateVersionTrafficPercentage(
		tenantCtx,
		stable.ID,
		store.ScriptVersionDesignationStable,
		80,
		"test",
	)
	if policyErr != nil {
		t.Fatal(policyErr)
	}
	snapshot, snapshotErr := db.ReadBundleSnapshot(runCtx, tenantUUID)
	if snapshotErr != nil {
		t.Fatal(snapshotErr)
	}

	managedID := uuid.New()
	write := releaseWrite(
		tenantUUID,
		snapshot.Generation,
		configID,
		[]scriptbundlerelease.ScriptWrite{{
			ID: managedID, Name: "traffic.star", Contents: "version = 'managed'\n",
		}},
		[]scriptbundlerelease.EntrypointWrite{{
			ScriptID: managedID,
			Type:     scriptrt.EntrypointTypeHTTP,
		}},
		nil,
	)

	gateTx, beginErr := db.Pool().Begin(runCtx)
	if beginErr != nil {
		t.Fatal(beginErr)
	}
	defer func() { _ = gateTx.Rollback(context.WithoutCancel(runCtx)) }()
	if first == "traffic" {
		_, gateErr := gateTx.Exec(runCtx,
			`SELECT pg_advisory_xact_lock(hashtext(@script_name))`,
			pgx.NamedArgs{"script_name": "traffic.star"},
		)
		if gateErr != nil {
			t.Fatal(gateErr)
		}
	} else {
		_, gateErr := gateTx.Exec(runCtx, `LOCK TABLE entrypoints_table IN ACCESS EXCLUSIVE MODE`)
		if gateErr != nil {
			t.Fatal(gateErr)
		}
	}

	trafficResult := make(chan error, 1)
	activationResult := make(chan error, 1)
	startTraffic := func() {
		go func() {
			trafficResult <- runTrafficRaceOperation(
				tenantCtx,
				db,
				operation,
				stable.ID,
			)
		}()
	}
	startActivation := func() {
		go func() {
			_, activationErr := db.ActivateBundleRelease(runCtx, write)
			activationResult <- activationErr
		}()
	}

	if first == "traffic" {
		startTraffic()
	} else {
		startActivation()
	}
	waitForTenantRowLock(t, runCtx, db, tenantUUID)
	if first == "traffic" {
		startActivation()
	} else {
		startTraffic()
	}
	if rollbackErr := gateTx.Rollback(runCtx); rollbackErr != nil {
		t.Fatal(rollbackErr)
	}

	if trafficErr := waitForRaceResult(t, runCtx, trafficResult, "traffic writer"); trafficErr != nil {
		t.Fatal(trafficErr)
	}
	if activationErr := waitForRaceResult(t, runCtx, activationResult, "activation"); activationErr != nil {
		t.Fatal(activationErr)
	}

	assertRaceReleaseActive(t, db, tenantUUID, managedID, snapshot.Generation+1)
	if operation == trafficRaceUpdate {
		assertTrafficPolicy(t, db, tenantUUID, "traffic.star", stable.ID, 60, managedID, 40)
	} else {
		assertRowCount(t, db, `
			SELECT count(*)
			FROM script_versions_config
			WHERE tenant_uuid = @tenant_uuid
			  AND script_name = 'traffic.star'`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID}, 0)
	}
	assertRowCount(t, db, `
		SELECT count(*)
		FROM script_versions_config
		WHERE script_id = @script_id`,
		pgx.NamedArgs{"script_id": legacyLatest.ID}, 0)
}

func runTrafficRaceOperation(
	ctx context.Context,
	db *pgxstore.PGXStore,
	operation trafficRaceOperation,
	stableID uuid.UUID,
) error {
	if operation == trafficRaceClear {
		return db.ClearStableDesignation(ctx, "traffic.star", "test")
	}
	return db.UpdateVersionTrafficPercentage(
		ctx,
		stableID,
		store.ScriptVersionDesignationStable,
		60,
		"test",
	)
}

func waitForTenantRowLock(
	t *testing.T,
	ctx context.Context,
	db *pgxstore.PGXStore,
	tenantUUID uuid.UUID,
) {
	t.Helper()
	for {
		if contextErr := ctx.Err(); contextErr != nil {
			t.Fatalf("wait for tenant row lock: %v", contextErr)
		}
		probeTx, beginErr := db.Pool().Begin(ctx)
		if beginErr != nil {
			t.Fatal(beginErr)
		}
		var foundUUID uuid.UUID
		probeErr := probeTx.QueryRow(ctx, `
			SELECT uuid
			FROM tenants
			WHERE uuid = @tenant_uuid
			FOR UPDATE NOWAIT`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID},
		).Scan(&foundUUID)
		_ = probeTx.Rollback(ctx)
		if probeErr == nil {
			runtime.Gosched()
			continue
		}
		var postgresErr *pgconn.PgError
		if errors.As(probeErr, &postgresErr) && postgresErr.Code == "55P03" {
			return
		}
		t.Fatalf("probe tenant row lock: %v", probeErr)
	}
}

func waitForRaceResult(
	t *testing.T,
	ctx context.Context,
	result <-chan error,
	operation string,
) error {
	t.Helper()
	select {
	case operationErr := <-result:
		return operationErr
	case <-ctx.Done():
		t.Fatalf("%s did not finish: %v", operation, ctx.Err())
		return nil
	}
}

func assertRaceReleaseActive(
	t *testing.T,
	db *pgxstore.PGXStore,
	tenantUUID uuid.UUID,
	wantScriptID uuid.UUID,
	wantGeneration int64,
) {
	t.Helper()
	var generation int64
	var activeReleaseID uuid.UUID
	var visibleScriptID uuid.UUID
	var scriptReleaseID uuid.UUID
	queryErr := db.Pool().QueryRow(t.Context(), `
		SELECT tenant.script_generation,
		       tenant.active_script_release_id,
		       visible.id,
		       visible.script_release_id
		FROM tenants tenant
		JOIN tenant_visible_scripts visible
		  ON visible.tenant_uuid = tenant.uuid
		 AND visible.name = 'traffic.star'
		WHERE tenant.uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	).Scan(&generation, &activeReleaseID, &visibleScriptID, &scriptReleaseID)
	if queryErr != nil {
		t.Fatal(queryErr)
	}
	if generation != wantGeneration || visibleScriptID != wantScriptID || scriptReleaseID != activeReleaseID {
		t.Fatalf(
			"active state = generation %d, release %s, visible script %s from %s",
			generation,
			activeReleaseID,
			visibleScriptID,
			scriptReleaseID,
		)
	}
}
