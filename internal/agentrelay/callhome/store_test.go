// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package callhome

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

func TestPGSessionStoreClaimReplacesOwner(t *testing.T) {
	store := newTestPGSessionStore(t)
	firstSessionID := uuid.New()
	first, err := store.Claim(t.Context(), ClaimSessionParams{
		TenantUUID:      tenant.DefaultTenantUUID,
		SiteID:          "site-one",
		AgentInstanceID: "agent-one",
		SessionID:       firstSessionID,
		OwnerReplica:    "replica-one",
		LeaseDuration:   time.Minute,
	})
	if err != nil {
		t.Fatalf("Claim first session: %v", err)
	}
	if first.SessionGeneration != 1 {
		t.Fatalf("first generation = %d, want 1", first.SessionGeneration)
	}

	secondSessionID := uuid.New()
	second, err := store.Claim(t.Context(), ClaimSessionParams{
		TenantUUID:      tenant.DefaultTenantUUID,
		SiteID:          "site-one",
		AgentInstanceID: "agent-two",
		SessionID:       secondSessionID,
		OwnerReplica:    "replica-two",
		LeaseDuration:   time.Minute,
	})
	if err != nil {
		t.Fatalf("Claim replacement session: %v", err)
	}
	if second.SessionGeneration != 2 {
		t.Fatalf("replacement generation = %d, want 2", second.SessionGeneration)
	}
	if second.SessionID != secondSessionID || second.OwnerReplica != "replica-two" {
		t.Fatalf("replacement lease = %+v, want second session on replica-two", second)
	}

	if _, renewErr := store.Renew(
		t.Context(),
		tenant.DefaultTenantUUID,
		"site-one",
		firstSessionID,
		"replica-one",
		time.Minute,
	); !errors.Is(renewErr, ErrSessionNotFound) {
		t.Fatalf("Renew stale session = %v, want ErrSessionNotFound", renewErr)
	}
	if releaseErr := store.Release(
		t.Context(),
		tenant.DefaultTenantUUID,
		"site-one",
		firstSessionID,
		"replica-one",
	); releaseErr != nil {
		t.Fatalf("Release stale session: %v", releaseErr)
	}
	got, err := store.Lookup(t.Context(), tenant.DefaultTenantUUID, "site-one")
	if err != nil {
		t.Fatalf("Lookup replacement session: %v", err)
	}
	if got.SessionID != secondSessionID {
		t.Fatalf("Lookup session ID = %s, want %s", got.SessionID, secondSessionID)
	}
}

func TestPGSessionStoreRenewAndRelease(t *testing.T) {
	store := newTestPGSessionStore(t)
	sessionID := uuid.New()
	lease, err := store.Claim(t.Context(), ClaimSessionParams{
		TenantUUID:      tenant.DefaultTenantUUID,
		SiteID:          "site-one",
		AgentInstanceID: "agent-one",
		SessionID:       sessionID,
		OwnerReplica:    "replica-one",
		LeaseDuration:   time.Minute,
	})
	if err != nil {
		t.Fatalf("Claim session: %v", err)
	}

	renewedUntil, err := store.Renew(
		t.Context(),
		tenant.DefaultTenantUUID,
		"site-one",
		sessionID,
		"replica-one",
		2*time.Minute,
	)
	if err != nil {
		t.Fatalf("Renew session: %v", err)
	}
	if !renewedUntil.After(lease.LeaseExpiresAt) {
		t.Fatalf("renewed lease expires at %s, want after %s", renewedUntil, lease.LeaseExpiresAt)
	}

	if releaseErr := store.Release(
		t.Context(),
		tenant.DefaultTenantUUID,
		"site-one",
		sessionID,
		"replica-one",
	); releaseErr != nil {
		t.Fatalf("Release session: %v", releaseErr)
	}
	if _, renewErr := store.Renew(
		t.Context(),
		tenant.DefaultTenantUUID,
		"site-one",
		sessionID,
		"replica-one",
		time.Minute,
	); !errors.Is(renewErr, ErrSessionNotFound) {
		t.Fatalf("Renew expired session = %v, want ErrSessionNotFound", renewErr)
	}
	if _, lookupErr := store.Lookup(t.Context(), tenant.DefaultTenantUUID, "site-one"); !errors.Is(lookupErr, ErrSessionNotFound) {
		t.Fatalf("Lookup released session = %v, want ErrSessionNotFound", lookupErr)
	}
}

func newTestPGSessionStore(t *testing.T) *PGSessionStore {
	t.Helper()
	pool := dbtest.NewMaestroTestDB(t)
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO tenants (uuid, id, status)
		VALUES (@tenant_uuid, @tenant_id, 'active')
	`, pgx.NamedArgs{
		"tenant_uuid": tenant.DefaultTenantUUID,
		"tenant_id":   "callhome-test",
	}); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	return NewPGSessionStore(pool)
}
