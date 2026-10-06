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
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

// Regression test: GetStableAndLatestVersions used to call
// GetActiveWorkflowCountForScript inside a rows.Next() loop, issuing a second
// query on the same pgx connection while the first query's rows were still
// open. When executed within a transaction (single connection), pgx returns
// "conn busy". See https://github.com/jackc/pgx/issues/635.
func TestGetStableAndLatestVersions_NoConnBusyInTransaction(t *testing.T) {
	s := newTestStore(t)
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenant.DefaultTenantUUID.String())

	scriptName := "conn_busy_test.star"

	// Create two versions so blue-green config has both stable and latest.
	v1, err := s.AddNewScript(ctx, scriptName, "def wf(): pass\nregister_workflow(wf)", "test-user")
	if err != nil {
		t.Fatalf("add v1: %v", err)
	}
	v2, err := s.AddNewScript(ctx, scriptName, "def wf(): pass\nregister_workflow(wf)\n# v2", "test-user")
	if err != nil {
		t.Fatalf("add v2: %v", err)
	}
	_ = v2 // used implicitly as the latest version

	// Configure blue-green: v1=stable@80, v2=latest@20
	err = s.UpdateVersionTrafficPercentage(ctx, v1.ID, store.ScriptVersionDesignationStable, 80, "test-user")
	if err != nil {
		t.Fatalf("set stable: %v", err)
	}

	// Insert a RUNNING workflow run and stamp it with v1's script_id so that
	// GetActiveWorkflowCountForScript returns a non-zero count.
	_, err = s.InsertWorkflowRun(ctx, "wf-conn-busy", "run-1", scriptName, json.RawMessage(`{}`), time.Now(), nil, false)
	if err != nil {
		t.Fatalf("insert workflow run: %v", err)
	}
	err = s.UpdateWorkflowRunScriptID(ctx, "wf-conn-busy", "run-1", v1.ID)
	if err != nil {
		t.Fatalf("update workflow run script_id: %v", err)
	}

	// Call GetStableAndLatestVersions inside a transaction. With the old code
	// this triggers "conn busy" because the nested GetActiveWorkflowCountForScript
	// query runs on the same pgx.Tx while the outer rows are still open.
	var stable, latest *store.ScriptVersionInfo
	err = s.RunInTransaction(ctx, func(txCtx context.Context) error {
		stable, latest, err = s.GetStableAndLatestVersions(txCtx, scriptName)
		return err
	})

	if err != nil && strings.Contains(err.Error(), "conn busy") {
		t.Fatalf("conn busy error -- GetStableAndLatestVersions must not issue nested queries within a transaction: %v", err)
	}
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if stable == nil {
		t.Fatal("expected stable version, got nil")
	}
	if latest == nil {
		t.Fatal("expected latest version, got nil")
	}
	if stable.ActiveWorkflowCount != 1 {
		t.Errorf("expected stable active workflow count = 1, got %d", stable.ActiveWorkflowCount)
	}
}

func TestTrafficWritersWaitForTenantLock(t *testing.T) {
	s := newTestStore(t)
	tenantUUID := uuid.New()
	insertTestTenant(t, s, tenantUUID)
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	script, err := s.AddNewScript(ctx, "locked.star", "value = 1\n", "test-user")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateVersionTrafficPercentage(
		ctx,
		script.ID,
		store.ScriptVersionDesignationLatest,
		100,
		"test-user",
	); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name string
		run  func(context.Context) error
	}{
		{
			name: "update",
			run: func(timeoutCtx context.Context) error {
				return s.UpdateVersionTrafficPercentage(
					timeoutCtx,
					script.ID,
					store.ScriptVersionDesignationLatest,
					100,
					"test-user",
				)
			},
		},
		{
			name: "clear",
			run: func(timeoutCtx context.Context) error {
				return s.ClearStableDesignation(timeoutCtx, script.Name, "test-user")
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			tx, beginErr := s.Pool().Begin(ctx)
			if beginErr != nil {
				t.Fatal(beginErr)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if _, execErr := tx.Exec(ctx, `
				SELECT 1
				FROM tenants
				WHERE uuid = @tenant_uuid
				FOR UPDATE`,
				pgx.NamedArgs{"tenant_uuid": tenantUUID},
			); execErr != nil {
				t.Fatal(execErr)
			}
			timeoutCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
			defer cancel()
			writerErr := test.run(timeoutCtx)
			if !errors.Is(writerErr, context.DeadlineExceeded) {
				t.Fatalf("writer error = %v, want deadline while tenant is locked", writerErr)
			}
		})
	}

	_, latest, err := s.GetStableAndLatestVersions(ctx, script.Name)
	if err != nil {
		t.Fatal(err)
	}
	if latest == nil || latest.Script.ID != script.ID || latest.Config.TrafficPercentage != 100 {
		t.Fatalf("latest policy after blocked writers = %+v", latest)
	}
}
