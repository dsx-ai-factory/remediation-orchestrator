// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pgxstore_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
)

func TestBulkDisableWorkflowsForMaintenance_SetsMaintenanceDisabledAt(t *testing.T) {
	s := newTestStore(t)
	ctx := newTestTenantContext(t, s)

	for _, name := range []string{"w1", "w2"} {
		if err := s.UpsertWorkflow(ctx, "s", name, nil); err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
		if err := s.SetWorkflowPauseOnMaintenance(ctx, "s", name, true); err != nil {
			t.Fatalf("set pause %s: %v", name, err)
		}
	}

	affected, err := s.BulkDisableWorkflowsForMaintenance(ctx)
	if err != nil {
		t.Fatalf("BulkDisable: %v", err)
	}
	if len(affected) != 2 {
		t.Fatalf("expected 2 affected, got %d", len(affected))
	}

	rows, err := s.GetPauseOnMaintenanceWorkflows(ctx)
	if err != nil {
		t.Fatalf("GetPauseOnMaintenanceWorkflows: %v", err)
	}
	for _, wf := range rows {
		if wf.MaintenanceDisabledAt == nil {
			t.Errorf("%s/%s: expected MaintenanceDisabledAt to be set", wf.ScriptName, wf.WorkflowName)
		}
		if wf.DisabledAt == nil {
			t.Errorf("%s/%s: expected DisabledAt to be set", wf.ScriptName, wf.WorkflowName)
		}
	}
}

func TestBulkDisableWorkflowsForMaintenance_PreservesExistingDisabledAt(t *testing.T) {
	s := newTestStore(t)
	ctx := newTestTenantContext(t, s)

	if err := s.UpsertWorkflow(ctx, "s", "w-manual", nil); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := s.SetWorkflowPauseOnMaintenance(ctx, "s", "w-manual", true); err != nil {
		t.Fatalf("set pause: %v", err)
	}
	if err := s.DisableWorkflow(ctx, "s", "w-manual"); err != nil {
		t.Fatalf("disable: %v", err)
	}

	// Capture disabled_at before bulk disable.
	rowsBefore, beforeErr := s.GetPauseOnMaintenanceWorkflows(ctx)
	if beforeErr != nil {
		t.Fatalf("GetPauseOnMaintenanceWorkflows before: %v", beforeErr)
	}
	if len(rowsBefore) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rowsBefore))
	}
	disabledAtBefore := rowsBefore[0].DisabledAt

	if _, err := s.BulkDisableWorkflowsForMaintenance(ctx); err != nil {
		t.Fatalf("BulkDisable: %v", err)
	}

	rowsAfter, err := s.GetPauseOnMaintenanceWorkflows(ctx)
	if err != nil {
		t.Fatalf("GetPauseOnMaintenanceWorkflows after: %v", err)
	}
	if len(rowsAfter) != 1 {
		t.Fatalf("expected 1 row after, got %d", len(rowsAfter))
	}
	wf := rowsAfter[0]
	if wf.MaintenanceDisabledAt == nil {
		t.Error("expected MaintenanceDisabledAt to be set after BulkDisable")
	}
	if wf.DisabledAt == nil || !wf.DisabledAt.Equal(*disabledAtBefore) {
		t.Errorf("expected DisabledAt to be preserved: before=%v after=%v", disabledAtBefore, wf.DisabledAt)
	}
}

func TestBulkEnableWorkflowsForMaintenance_ClearsMaintenanceDisabledAt(t *testing.T) {
	s := newTestStore(t)
	ctx := newTestTenantContext(t, s)

	for _, name := range []string{"w1", "w2"} {
		if err := s.UpsertWorkflow(ctx, "s", name, nil); err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
		if err := s.SetWorkflowPauseOnMaintenance(ctx, "s", name, true); err != nil {
			t.Fatalf("set pause %s: %v", name, err)
		}
	}
	if _, err := s.BulkDisableWorkflowsForMaintenance(ctx); err != nil {
		t.Fatalf("BulkDisable: %v", err)
	}
	affected, err := s.BulkEnableWorkflowsForMaintenance(ctx)
	if err != nil {
		t.Fatalf("BulkEnable: %v", err)
	}
	if len(affected) != 2 {
		t.Fatalf("expected 2 re-enabled, got %d", len(affected))
	}

	rows, err := s.GetPauseOnMaintenanceWorkflows(ctx)
	if err != nil {
		t.Fatalf("GetPauseOnMaintenanceWorkflows: %v", err)
	}
	for _, wf := range rows {
		if wf.MaintenanceDisabledAt != nil {
			t.Errorf("%s/%s: expected MaintenanceDisabledAt to be cleared", wf.ScriptName, wf.WorkflowName)
		}
		if wf.DisabledAt != nil {
			t.Errorf("%s/%s: expected DisabledAt to be cleared", wf.ScriptName, wf.WorkflowName)
		}
	}
}

func TestBulkDisableWorkflowsForMaintenance_TenantIsolation(t *testing.T) {
	s := newTestStore(t)
	ctxA := newTestTenantContext(t, s)
	ctxB := newTestTenantContext(t, s)

	for _, name := range []string{"w1", "w2"} {
		if err := s.UpsertWorkflow(ctxA, "s", name, nil); err != nil {
			t.Fatalf("upsert A/%s: %v", name, err)
		}
		if err := s.SetWorkflowPauseOnMaintenance(ctxA, "s", name, true); err != nil {
			t.Fatalf("set pause A/%s: %v", name, err)
		}
		if err := s.UpsertWorkflow(ctxB, "s", name, nil); err != nil {
			t.Fatalf("upsert B/%s: %v", name, err)
		}
		if err := s.SetWorkflowPauseOnMaintenance(ctxB, "s", name, true); err != nil {
			t.Fatalf("set pause B/%s: %v", name, err)
		}
	}

	// Disable only tenant A.
	affected, err := s.BulkDisableWorkflowsForMaintenance(ctxA)
	if err != nil {
		t.Fatalf("BulkDisable A: %v", err)
	}
	if len(affected) != 2 {
		t.Fatalf("expected 2 affected for tenant A, got %d", len(affected))
	}

	// Tenant B workflows must be unaffected.
	rowsB, err := s.GetPauseOnMaintenanceWorkflows(ctxB)
	if err != nil {
		t.Fatalf("GetPauseOnMaintenanceWorkflows B: %v", err)
	}
	for _, wf := range rowsB {
		if wf.MaintenanceDisabledAt != nil {
			t.Errorf("B/%s: should not be maintenance-disabled", wf.WorkflowName)
		}
	}
}

// NOW() is fixed within a transaction, so a manual disable and a pause in the
// same transaction must still leave the disable operator-owned, in either order.
func TestMaintenancePauseKeepsManualDisableInSameTransaction(t *testing.T) {
	s := newTestStore(t)
	ctx := newTestTenantContext(t, s)
	if _, err := s.AddNewScript(ctx, "s", "version one", store.DefaultUser); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"w-before", "w-after"} {
		if err := s.UpsertWorkflow(ctx, "s", name, nil); err != nil {
			t.Fatalf("upsert %s: %v", name, err)
		}
		if err := s.SetWorkflowPauseOnMaintenance(ctx, "s", name, true); err != nil {
			t.Fatalf("set pause %s: %v", name, err)
		}
	}
	if err := s.RunInTransaction(ctx, func(txCtx context.Context) error {
		if err := s.DisableWorkflow(txCtx, "s", "w-before"); err != nil {
			return err
		}
		if _, err := s.BulkDisableWorkflowsForMaintenance(txCtx); err != nil {
			return err
		}
		return s.DisableWorkflow(txCtx, "s", "w-after")
	}); err != nil {
		t.Fatalf("transaction: %v", err)
	}

	affected, err := s.BulkEnableWorkflowsForMaintenance(ctx)
	if err != nil {
		t.Fatalf("BulkEnable: %v", err)
	}
	if len(affected) != 0 {
		t.Fatalf("resumed %v, want none", affected)
	}
	for _, name := range []string{"w-before", "w-after"} {
		wf, err := s.GetWorkflow(ctx, "s", name)
		if err != nil {
			t.Fatalf("get %s: %v", name, err)
		}
		if wf.DisabledAt == nil || wf.MaintenanceDisabledAt != nil {
			t.Errorf("%s should stay manually disabled after resume: %+v", name, wf)
		}
	}
}

// An individual enable on another connection that races an uncommitted pause
// must wait for the pause's row lock and then honor its fence, so the pause
// keeps owning the disable and resume re-enables the workflow.
func TestEnableWorkflowWaitsForUncommittedMaintenancePause(t *testing.T) {
	s := newTestStore(t)
	ctx, cancel := context.WithTimeout(newTestTenantContext(t, s), 30*time.Second)
	defer cancel()
	if _, err := s.AddNewScript(ctx, "s", "version one", store.DefaultUser); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertWorkflow(ctx, "s", "w", nil); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := s.SetWorkflowPauseOnMaintenance(ctx, "s", "w", true); err != nil {
		t.Fatalf("set pause: %v", err)
	}

	// Buffered so the enable never blocks on send, whatever the test does.
	enabled := make(chan error, 1)
	var paused *store.Workflow
	if err := s.RunInTransaction(ctx, func(txCtx context.Context) error {
		affected, err := s.BulkDisableWorkflowsForMaintenance(txCtx)
		if err != nil {
			return err
		}
		if len(affected) != 1 {
			return fmt.Errorf("pause affected %v, want w", affected)
		}
		if paused, err = s.GetWorkflow(txCtx, "s", "w"); err != nil {
			return err
		}
		go func() { enabled <- s.EnableWorkflow(ctx, "s", "w") }()
		// Wait until the enable waits on the transaction ID this transaction
		// holds; the test has its own server and no other writers, and the
		// context bounds the wait.
		for blocked := false; !blocked; {
			select {
			case err := <-enabled:
				return fmt.Errorf("enable returned %v before the pause committed", err)
			default:
			}
			if err := s.Pool().QueryRow(ctx, `
				SELECT EXISTS (
					SELECT 1
					FROM pg_locks waiter
					JOIN pg_locks holder
					  ON holder.locktype = 'transactionid'
					 AND holder.transactionid = waiter.transactionid
					 AND holder.granted
					 AND holder.pid = ANY(pg_blocking_pids(waiter.pid))
					WHERE waiter.locktype = 'transactionid'
					  AND NOT waiter.granted
				)`,
			).Scan(&blocked); err != nil {
				return fmt.Errorf("wait for enable to block on the pause: %w", err)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("pause transaction: %v", err)
	}
	if err := <-enabled; !errors.Is(err, store.ErrMaintenancePaused) {
		t.Fatalf("enable after the pause committed = %v, want %v", err, store.ErrMaintenancePaused)
	}

	wf, err := s.GetWorkflow(ctx, "s", "w")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	// The rejected enable must not write the row at all.
	if wf.DisabledAt == nil || wf.MaintenanceDisabledAt == nil ||
		!wf.DisabledAt.Equal(*paused.DisabledAt) || !wf.MaintenanceDisabledAt.Equal(*paused.MaintenanceDisabledAt) || !wf.UpdatedAt.Equal(paused.UpdatedAt) {
		t.Fatalf("rejected enable changed the paused row: got %+v, want %+v", wf, paused)
	}
	affected, err := s.BulkEnableWorkflowsForMaintenance(ctx)
	if err != nil {
		t.Fatalf("BulkEnable: %v", err)
	}
	if len(affected) != 1 || affected[0] != (store.WorkflowKey{ScriptName: "s", WorkflowName: "w"}) {
		t.Fatalf("resume re-enabled %v, want s/w", affected)
	}
	wf, err = s.GetWorkflow(ctx, "s", "w")
	if err != nil {
		t.Fatalf("get after resume: %v", err)
	}
	if wf.IsDisabled() {
		t.Fatalf("resume should re-enable w: %+v", wf)
	}
}
