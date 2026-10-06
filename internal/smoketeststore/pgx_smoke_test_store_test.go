// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package smoketeststore

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
)

// setupTenantAndConfig inserts a tenant + a tenant_configs row directly using
// SQL so this test stays decoupled from the tenantstore package. Returns the
// tenant UUID and the config_id.
func setupTenantAndConfig(t *testing.T, pool *pgxpool.Pool) (uuid.UUID, int64) {
	t.Helper()
	ctx := t.Context()

	var tenantUUID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO tenants (status) VALUES ('pending')
		RETURNING uuid`).Scan(&tenantUUID); err != nil {
		t.Fatalf("insert tenant: %v", err)
	}

	var configID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO tenant_configs (tenant_uuid, config_toml, config_sha, version)
		VALUES ($1, '', $2, 1)
		RETURNING id`,
		tenantUUID, "sha-"+tenantUUID.String(),
	).Scan(&configID); err != nil {
		t.Fatalf("insert tenant_config: %v", err)
	}
	return tenantUUID, configID
}

func newPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pg := dbtest.NewTestPostgres(t)
	t.Cleanup(func() { pg.Close() })
	pool, err := pgxpool.New(t.Context(), pg.ConnectionURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func makeRow(tenantUUID uuid.UUID, configID int64, workflowID, status string) SmokeTestRow {
	evidence := "https://temporal.example/runs/abc"
	runID := "run-abc-1"
	ranBy := "user@example.com"
	return SmokeTestRow{
		TenantUUID:  tenantUUID,
		ConfigID:    configID,
		WorkflowID:  workflowID,
		Attempt:     3,
		ModuleName:  "ssh",
		Status:      status,
		Message:     "ok",
		DetailsJSON: json.RawMessage(`{"attempts":1}`),
		EvidenceURL: &evidence,
		RunID:       &runID,
		InputsJSON:  json.RawMessage(`{"hostname":"host-1"}`),
		RanBy:       &ranBy,
		RanAt:       time.Date(2026, 5, 11, 9, 0, 0, 0, time.UTC),
	}
}

func TestSmokeTestStore(t *testing.T) {
	pool := newPool(t)
	store := NewPGX(pool)
	ctx := t.Context()

	t.Run("Upsert insert then Get round-trips fields", func(t *testing.T) {
		tenantUUID, configID := setupTenantAndConfig(t, pool)
		row := makeRow(tenantUUID, configID, "ssh.connectivity", "passed")

		if err := store.Upsert(ctx, row); err != nil {
			t.Fatalf("upsert: %v", err)
		}

		got, err := store.Get(ctx, tenantUUID.String(), configID, "ssh.connectivity")
		if err != nil {
			t.Fatalf("get: %v", err)
		}

		if got.TenantUUID != tenantUUID {
			t.Errorf("TenantUUID = %v, want %v", got.TenantUUID, tenantUUID)
		}
		if got.ConfigID != configID {
			t.Errorf("ConfigID = %d, want %d", got.ConfigID, configID)
		}
		if got.WorkflowID != "ssh.connectivity" {
			t.Errorf("WorkflowID = %q, want %q", got.WorkflowID, "ssh.connectivity")
		}
		if got.Attempt != row.Attempt {
			t.Errorf("Attempt = %d, want %d", got.Attempt, row.Attempt)
		}
		if got.ModuleName != "ssh" {
			t.Errorf("ModuleName = %q, want %q", got.ModuleName, "ssh")
		}
		if got.Status != "passed" {
			t.Errorf("Status = %q, want %q", got.Status, "passed")
		}
		if got.Message != "ok" {
			t.Errorf("Message = %q, want %q", got.Message, "ok")
		}
		if got.EvidenceURL == nil || *got.EvidenceURL != *row.EvidenceURL {
			t.Errorf("EvidenceURL = %v, want %q", got.EvidenceURL, *row.EvidenceURL)
		}
		if got.RunID == nil || *got.RunID != *row.RunID {
			t.Errorf("RunID = %v, want %q", got.RunID, *row.RunID)
		}
		if got.RanBy == nil || *got.RanBy != *row.RanBy {
			t.Errorf("RanBy = %v, want %q", got.RanBy, *row.RanBy)
		}
		if !got.RanAt.Equal(row.RanAt) {
			t.Errorf("RanAt = %v, want %v", got.RanAt, row.RanAt)
		}
		if string(got.DetailsJSON) == "" {
			t.Errorf("DetailsJSON empty, want %s", row.DetailsJSON)
		}
		if string(got.InputsJSON) == "" {
			t.Errorf("InputsJSON empty, want %s", row.InputsJSON)
		}
	})

	t.Run("BeginDispatch serializes concurrent terminal retries", func(t *testing.T) {
		tenantUUID, configID := setupTenantAndConfig(t, pool)
		intent := SmokeTestRow{
			TenantUUID: tenantUUID,
			ConfigID:   configID,
			WorkflowID: "ssh.concurrent",
			ModuleName: "ssh",
			Message:    "dispatching",
		}
		first, err := store.BeginDispatch(ctx, intent)
		if err != nil {
			t.Fatalf("begin first dispatch: %v", err)
		}
		first.Status = "failed"
		if err := store.Upsert(ctx, first); err != nil {
			t.Fatalf("complete first dispatch: %v", err)
		}

		start := make(chan struct{})
		results := make(chan SmokeTestRow, 2)
		errs := make(chan error, 2)
		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				row, beginErr := store.BeginDispatch(ctx, intent)
				results <- row
				errs <- beginErr
			}()
		}
		close(start)
		wg.Wait()
		close(results)
		close(errs)

		for err := range errs {
			if err != nil {
				t.Errorf("concurrent BeginDispatch() error = %v", err)
			}
		}
		for row := range results {
			if row.Attempt != 2 || row.Status != "pending" {
				t.Errorf("concurrent dispatch = %+v, want pending attempt 2", row)
			}
		}
	})

	t.Run("BeginDispatch preserves pending attempt and advances terminal attempt", func(t *testing.T) {
		tenantUUID, configID := setupTenantAndConfig(t, pool)
		intent := SmokeTestRow{
			TenantUUID: tenantUUID,
			ConfigID:   configID,
			WorkflowID: "ssh.connectivity",
			ModuleName: "ssh",
			Message:    "dispatching",
		}

		first, err := store.BeginDispatch(ctx, intent)
		if err != nil {
			t.Fatalf("begin first dispatch: %v", err)
		}
		if first.Attempt != 1 || first.Status != "pending" || first.RunID != nil {
			t.Fatalf("first dispatch = %+v, want pending attempt 1", first)
		}
		runID := "run-1"
		first.RunID = &runID
		first.Message = "dispatched"
		if upsertErr := store.Upsert(ctx, first); upsertErr != nil {
			t.Fatalf("confirm first dispatch: %v", upsertErr)
		}

		pending, err := store.BeginDispatch(ctx, intent)
		if err != nil {
			t.Fatalf("resume pending dispatch: %v", err)
		}
		if pending.Attempt != 1 || pending.RunID == nil || *pending.RunID != runID {
			t.Fatalf("pending dispatch = %+v, want confirmed attempt 1", pending)
		}

		pending.Status = "failed"
		if upsertErr := store.Upsert(ctx, pending); upsertErr != nil {
			t.Fatalf("complete first dispatch: %v", upsertErr)
		}
		retry, err := store.BeginDispatch(ctx, intent)
		if err != nil {
			t.Fatalf("begin retry dispatch: %v", err)
		}
		if retry.Attempt != 2 || retry.Status != "pending" || retry.RunID != nil {
			t.Fatalf("retry dispatch = %+v, want pending attempt 2 without run ID", retry)
		}

		pending.Status = "passed"
		pending.Message = "stale completion"
		if staleErr := store.Upsert(ctx, pending); !errors.Is(staleErr, ErrAttemptSuperseded) {
			t.Fatalf("stale attempt Upsert() error = %v, want ErrAttemptSuperseded", staleErr)
		}
		current, err := store.Get(ctx, tenantUUID.String(), configID, intent.WorkflowID)
		if err != nil {
			t.Fatalf("load current attempt: %v", err)
		}
		if current.Attempt != 2 || current.Status != "pending" {
			t.Fatalf("current row after stale completion = %+v, want pending attempt 2", current)
		}
	})

	t.Run("Upsert on conflict overrides prior row", func(t *testing.T) {
		tenantUUID, configID := setupTenantAndConfig(t, pool)
		first := makeRow(tenantUUID, configID, "ssh.connectivity", "pending")
		first.Message = "running"
		if err := store.Upsert(ctx, first); err != nil {
			t.Fatalf("first upsert: %v", err)
		}

		second := makeRow(tenantUUID, configID, "ssh.connectivity", "failed")
		second.Message = "ssh refused"
		second.RanAt = first.RanAt.Add(5 * time.Minute)
		if err := store.Upsert(ctx, second); err != nil {
			t.Fatalf("second upsert: %v", err)
		}

		got, err := store.Get(ctx, tenantUUID.String(), configID, "ssh.connectivity")
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if got.Status != "failed" {
			t.Errorf("Status = %q, want %q (override)", got.Status, "failed")
		}
		if got.Message != "ssh refused" {
			t.Errorf("Message = %q, want %q", got.Message, "ssh refused")
		}
		if !got.RanAt.Equal(second.RanAt) {
			t.Errorf("RanAt = %v, want %v", got.RanAt, second.RanAt)
		}

		// Only one row should exist for this PK tuple.
		var count int
		if err := pool.QueryRow(ctx, `
			SELECT count(*) FROM tenant_module_smoke_tests
			WHERE tenant_uuid = $1 AND config_id = $2 AND workflow_id = $3`,
			tenantUUID, configID, "ssh.connectivity",
		).Scan(&count); err != nil {
			t.Fatalf("count: %v", err)
		}
		if count != 1 {
			t.Errorf("row count = %d, want 1", count)
		}
	})

	t.Run("Get returns ErrNotFound for missing row", func(t *testing.T) {
		tenantUUID, configID := setupTenantAndConfig(t, pool)
		_, err := store.Get(ctx, tenantUUID.String(), configID, "does.not.exist")
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("got err %v, want ErrNotFound", err)
		}
	})

	t.Run("ListForConfig filters by (tenant, config)", func(t *testing.T) {
		tenantUUID, configIDA := setupTenantAndConfig(t, pool)
		configIDB := insertExtraConfig(t, pool, tenantUUID)
		otherTenantUUID, otherConfigID := setupTenantAndConfig(t, pool)

		// Rows we expect to see (same tenant + configIDA).
		want := []SmokeTestRow{
			makeRow(tenantUUID, configIDA, "ssh.connectivity", "passed"),
			makeRow(tenantUUID, configIDA, "datainsight.spyglass", "skipped"),
		}
		// Rows we expect to be filtered out: same tenant different config,
		// and different tenant entirely.
		excluded := []SmokeTestRow{
			makeRow(tenantUUID, configIDB, "ssh.connectivity", "passed"),
			makeRow(otherTenantUUID, otherConfigID, "ssh.connectivity", "passed"),
		}
		for _, r := range append(append([]SmokeTestRow{}, want...), excluded...) {
			if err := store.Upsert(ctx, r); err != nil {
				t.Fatalf("upsert %s/%d: %v", r.WorkflowID, r.ConfigID, err)
			}
		}

		got, err := store.ListForConfig(ctx, tenantUUID.String(), configIDA)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("len(got) = %d, want 2; rows=%+v", len(got), got)
		}
		// Ordered ascending by workflow_id: "datainsight.spyglass" < "ssh.connectivity".
		if got[0].WorkflowID != "datainsight.spyglass" {
			t.Errorf("got[0].WorkflowID = %q, want %q", got[0].WorkflowID, "datainsight.spyglass")
		}
		if got[1].WorkflowID != "ssh.connectivity" {
			t.Errorf("got[1].WorkflowID = %q, want %q", got[1].WorkflowID, "ssh.connectivity")
		}
		for _, r := range got {
			if r.ConfigID != configIDA {
				t.Errorf("ConfigID = %d, want %d", r.ConfigID, configIDA)
			}
			if r.TenantUUID != tenantUUID {
				t.Errorf("TenantUUID = %v, want %v", r.TenantUUID, tenantUUID)
			}
		}
	})

	t.Run("ListForConfig empty when no rows", func(t *testing.T) {
		tenantUUID, configID := setupTenantAndConfig(t, pool)
		got, err := store.ListForConfig(ctx, tenantUUID.String(), configID)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("len(got) = %d, want 0", len(got))
		}
	})
}

// insertExtraConfig adds a second tenant_configs row for an existing tenant
// and returns its id. Used to confirm ListForConfig narrows on config_id.
func insertExtraConfig(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(t.Context(), `
		INSERT INTO tenant_configs (tenant_uuid, config_toml, config_sha, version)
		VALUES ($1, '', $2, 2)
		RETURNING id`,
		tenantUUID, "sha2-"+tenantUUID.String(),
	).Scan(&id)
	if err != nil {
		t.Fatalf("insert extra tenant_config: %v", err)
	}
	return id
}
