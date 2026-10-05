// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package session

import (
	"context"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
)

func TestPgStore_CreateAndLookup(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewPgStore(pool)
	ctx := context.Background()

	err := store.Create(ctx, "sess-1", "token-abc", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := store.Lookup(ctx, "sess-1")
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if got != "token-abc" {
		t.Errorf("Lookup = %q, want %q", got, "token-abc")
	}
}

func TestPgStore_LookupNotFound(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewPgStore(pool)
	ctx := context.Background()

	_, err := store.Lookup(ctx, "nonexistent")
	if err != ErrSessionNotFound {
		t.Errorf("Lookup = %v, want ErrSessionNotFound", err)
	}
}

func TestPgStore_LookupExpired(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewPgStore(pool)
	ctx := context.Background()

	err := store.Create(ctx, "sess-expired", "token-old", time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	_, err = store.Lookup(ctx, "sess-expired")
	if err != ErrSessionNotFound {
		t.Errorf("Lookup expired = %v, want ErrSessionNotFound", err)
	}

	// Verify the row was cleaned up
	_, err = store.Lookup(ctx, "sess-expired")
	if err != ErrSessionNotFound {
		t.Errorf("second Lookup = %v, want ErrSessionNotFound", err)
	}
}

func TestPgStore_Delete(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewPgStore(pool)
	ctx := context.Background()

	err := store.Create(ctx, "sess-del", "token-del", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	err = store.Delete(ctx, "sess-del")
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}

	_, err = store.Lookup(ctx, "sess-del")
	if err != ErrSessionNotFound {
		t.Errorf("Lookup after Delete = %v, want ErrSessionNotFound", err)
	}
}

func TestPgStore_DeleteExpired(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewPgStore(pool)
	ctx := context.Background()

	// Create one expired and one valid session
	err := store.Create(ctx, "sess-exp", "token-exp", time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("Create expired: %v", err)
	}
	err = store.Create(ctx, "sess-valid", "token-valid", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("Create valid: %v", err)
	}

	n, err := store.DeleteExpired(ctx)
	if err != nil {
		t.Fatalf("DeleteExpired: %v", err)
	}
	if n != 1 {
		t.Errorf("DeleteExpired removed %d rows, want 1", n)
	}

	// Valid session should still be accessible
	got, err := store.Lookup(ctx, "sess-valid")
	if err != nil {
		t.Fatalf("Lookup valid after DeleteExpired: %v", err)
	}
	if got != "token-valid" {
		t.Errorf("Lookup = %q, want %q", got, "token-valid")
	}
}

func TestPgStore_CreateUpsert(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewPgStore(pool)
	ctx := context.Background()

	err := store.Create(ctx, "sess-up", "token-v1", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("Create v1: %v", err)
	}

	err = store.Create(ctx, "sess-up", "token-v2", time.Now().Add(2*time.Hour))
	if err != nil {
		t.Fatalf("Create v2: %v", err)
	}

	got, err := store.Lookup(ctx, "sess-up")
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if got != "token-v2" {
		t.Errorf("Lookup after upsert = %q, want %q", got, "token-v2")
	}
}
