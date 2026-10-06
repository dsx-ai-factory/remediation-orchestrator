// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cspdiscovereddomainsstore_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/cspdiscovereddomainsstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func TestStore(t *testing.T) {
	t.Run("mock", func(t *testing.T) {
		allTests(t, func(t *testing.T, name string, testFunc func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore)) {
			t.Run(name, func(t *testing.T) {
				testFunc(t, cspdiscovereddomainsstore.NewMockCSPDiscoveredDomainsStore())
			})
		})
	})

	t.Run("pgstore", func(t *testing.T) {
		allTests(t, func(t *testing.T, name string, testFunc func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore)) {
			t.Run(name, func(t *testing.T) {
				pg := dbtest.NewTestPostgres(t)
				t.Cleanup(func() { pg.Close() })

				pool, err := pgxpool.New(t.Context(), pg.ConnectionURL)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(pool.Close)

				testFunc(t, cspdiscovereddomainsstore.NewPgxCSPDiscoveredDomainsStore(pool))
			})
		})
	})
}

type testRunner func(t *testing.T, name string, testFunc func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore))

func TestPgxStoreWritesTenantUUID(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := cspdiscovereddomainsstore.NewPgxCSPDiscoveredDomainsStore(pool)
	tenantA := uuid.New()
	ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA.String())

	snapshot := &cspdiscovereddomainsstore.CSPDiscoveredDomainSnapshot{
		Provider:         cspdiscovereddomainsstore.ProviderOCI,
		AccountID:        "tenant-a-account",
		TotalDomains:     1,
		AvailableDomains: 1,
	}
	if err := store.InsertCSPDiscoveredDomainSnapshot(ctxA, snapshot); err != nil {
		t.Fatal(err)
	}

	var got uuid.UUID
	if err := pool.QueryRow(t.Context(), `
		SELECT tenant_uuid
		FROM csp_discovered_domain_snapshots
		WHERE provider = $1 AND account_id = $2`,
		cspdiscovereddomainsstore.ProviderOCI, snapshot.AccountID).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != tenantA {
		t.Fatalf("snapshot tenant_uuid = %s, want %s", got, tenantA)
	}

	domains := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{{
		Provider:     cspdiscovereddomainsstore.ProviderOCI,
		ResourceID:   "tenant-a-domain",
		HostCount:    1,
		HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy,
	}}
	if err := store.UpsertCSPDiscoveredDomains(ctxA, cspdiscovereddomainsstore.ProviderOCI, domains); err != nil {
		t.Fatal(err)
	}

	if err := pool.QueryRow(t.Context(), `
		SELECT tenant_uuid
		FROM csp_discovered_domains
		WHERE provider = $1 AND resource_id = $2`,
		cspdiscovereddomainsstore.ProviderOCI, domains[0].ResourceID).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != tenantA {
		t.Fatalf("domain tenant_uuid = %s, want %s", got, tenantA)
	}

	defaultDomains := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{{
		Provider:     cspdiscovereddomainsstore.ProviderOCI,
		ResourceID:   "default-domain",
		HostCount:    1,
		HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy,
	}}
	if err := store.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, defaultDomains); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `
		SELECT tenant_uuid
		FROM csp_discovered_domains
		WHERE provider = $1 AND resource_id = $2`,
		cspdiscovereddomainsstore.ProviderOCI, defaultDomains[0].ResourceID).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != tenant.DefaultTenantUUID {
		t.Fatalf("default domain tenant_uuid = %s, want %s", got, tenant.DefaultTenantUUID)
	}
}

func allTests(t *testing.T, runTest testRunner) {
	snapshotTests(t, runTest)
	domainTests(t, runTest)
}

func assertLatestSnapshot(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore, ctx context.Context, provider cspdiscovereddomainsstore.Provider, wantTenant uuid.UUID, wantAccountID string) {
	t.Helper()
	got, err := s.GetLatestCSPDiscoveredDomainSnapshot(ctx, provider)
	if err != nil {
		t.Fatal(err)
	}
	if got.TenantUUID != wantTenant {
		t.Fatalf("snapshot TenantUUID = %s, want %s", got.TenantUUID, wantTenant)
	}
	if got.AccountID != wantAccountID {
		t.Fatalf("snapshot AccountID = %q, want %q", got.AccountID, wantAccountID)
	}
}

func assertActiveDomainIDs(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore, ctx context.Context, provider cspdiscovereddomainsstore.Provider, filter cspdiscovereddomainsstore.ActiveDomainFilter, wantTenant uuid.UUID, wantIDs ...string) {
	t.Helper()
	got, err := s.GetActiveCSPDiscoveredDomains(ctx, provider, filter)
	if err != nil {
		t.Fatal(err)
	}
	gotIDs := make([]string, 0, len(got))
	for _, domain := range got {
		if domain.TenantUUID != wantTenant {
			t.Fatalf("domain %q TenantUUID = %s, want %s", domain.ResourceID, domain.TenantUUID, wantTenant)
		}
		gotIDs = append(gotIDs, domain.ResourceID)
	}
	want := slices.Clone(wantIDs)
	slices.Sort(gotIDs)
	slices.Sort(want)
	if !slices.Equal(gotIDs, want) {
		t.Fatalf("active domain IDs = %v, want %v", gotIDs, want)
	}
}

func snapshotTests(t *testing.T, runTest testRunner) {
	runTest(t, "insert and retrieve latest snapshot", func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore) {
		snap := &cspdiscovereddomainsstore.CSPDiscoveredDomainSnapshot{
			Provider:         cspdiscovereddomainsstore.ProviderOCI,
			AccountID:        "tenancy-abc",
			TotalDomains:     10,
			AvailableDomains: 7,
			InUseDomains:     3,
		}
		if err := s.InsertCSPDiscoveredDomainSnapshot(t.Context(), snap); err != nil {
			t.Fatal(err)
		}

		got, err := s.GetLatestCSPDiscoveredDomainSnapshot(t.Context(), cspdiscovereddomainsstore.ProviderOCI)
		if err != nil {
			t.Fatal(err)
		}
		if got.TotalDomains != snap.TotalDomains {
			t.Errorf("TotalDomains: got %d, want %d", got.TotalDomains, snap.TotalDomains)
		}
		if got.AvailableDomains != snap.AvailableDomains {
			t.Errorf("AvailableDomains: got %d, want %d", got.AvailableDomains, snap.AvailableDomains)
		}
		if got.InUseDomains != snap.InUseDomains {
			t.Errorf("InUseDomains: got %d, want %d", got.InUseDomains, snap.InUseDomains)
		}
		if got.SnapshotTime.IsZero() {
			t.Error("expected snapshot_time to be set")
		}
		if got.TenantUUID != tenant.DefaultTenantUUID {
			t.Errorf("TenantUUID: got %s, want %s", got.TenantUUID, tenant.DefaultTenantUUID)
		}
	})

	runTest(t, "get latest returns most recent snapshot", func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore) {
		first := &cspdiscovereddomainsstore.CSPDiscoveredDomainSnapshot{Provider: cspdiscovereddomainsstore.ProviderGCP, AccountID: "proj-1", TotalDomains: 5}
		second := &cspdiscovereddomainsstore.CSPDiscoveredDomainSnapshot{Provider: cspdiscovereddomainsstore.ProviderGCP, AccountID: "proj-1", TotalDomains: 8}

		if err := s.InsertCSPDiscoveredDomainSnapshot(t.Context(), first); err != nil {
			t.Fatal(err)
		}
		if err := s.InsertCSPDiscoveredDomainSnapshot(t.Context(), second); err != nil {
			t.Fatal(err)
		}

		got, err := s.GetLatestCSPDiscoveredDomainSnapshot(t.Context(), cspdiscovereddomainsstore.ProviderGCP)
		if err != nil {
			t.Fatal(err)
		}
		if got.TotalDomains != second.TotalDomains {
			t.Errorf("expected latest TotalDomains=%d, got %d", second.TotalDomains, got.TotalDomains)
		}
	})

	runTest(t, "get latest returns ErrCSPDiscoveredDomainNotFound when no snapshot exists", func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore) {
		_, err := s.GetLatestCSPDiscoveredDomainSnapshot(t.Context(), cspdiscovereddomainsstore.ProviderAWS)
		if !errors.Is(err, cspdiscovereddomainsstore.ErrCSPDiscoveredDomainNotFound) {
			t.Errorf("expected ErrCSPDiscoveredDomainNotFound, got %v", err)
		}
	})

	runTest(t, "tenants have isolated latest snapshots", func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore) {
		tenantA := uuid.New()
		tenantB := uuid.New()
		ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA.String())
		ctxB := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantB.String())

		for _, tc := range []struct {
			ctx       context.Context
			accountID string
		}{
			{ctx: ctxA, accountID: "tenant-a-account"},
			{ctx: ctxB, accountID: "tenant-b-account"},
			{ctx: t.Context(), accountID: "default-account"},
		} {
			snap := &cspdiscovereddomainsstore.CSPDiscoveredDomainSnapshot{
				Provider:         cspdiscovereddomainsstore.ProviderOCI,
				AccountID:        tc.accountID,
				TotalDomains:     2,
				AvailableDomains: 1,
				InUseDomains:     1,
			}
			if err := s.InsertCSPDiscoveredDomainSnapshot(tc.ctx, snap); err != nil {
				t.Fatal(err)
			}
		}

		assertLatestSnapshot(t, s, ctxA, cspdiscovereddomainsstore.ProviderOCI, tenantA, "tenant-a-account")
		assertLatestSnapshot(t, s, ctxB, cspdiscovereddomainsstore.ProviderOCI, tenantB, "tenant-b-account")
		assertLatestSnapshot(t, s, t.Context(), cspdiscovereddomainsstore.ProviderOCI, tenant.DefaultTenantUUID, "default-account")
	})
}

func domainTests(t *testing.T, runTest testRunner) {
	runTest(t, "upsert and retrieve active domains", func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore) {
		domains := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "domain-1", HostCount: 4, InUseCount: 1, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "domain-2", HostCount: 8, InUseCount: 0, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
		}
		if err := s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, domains); err != nil {
			t.Fatal(err)
		}

		got, err := s.GetActiveCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 {
			t.Fatalf("expected 2 active domains, got %d", len(got))
		}
		for _, domain := range got {
			if domain.TenantUUID != tenant.DefaultTenantUUID {
				t.Fatalf("TenantUUID = %s, want %s", domain.TenantUUID, tenant.DefaultTenantUUID)
			}
		}
	})

	runTest(t, "nil metadata is stored as empty map", func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore) {
		domains := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "domain-1", HostCount: 4, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy, Metadata: nil},
		}
		if err := s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, domains); err != nil {
			t.Fatal(err)
		}
		got, err := s.GetActiveCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 domain, got %d", len(got))
		}
		if got[0].Metadata == nil {
			t.Error("expected non-nil metadata map, got nil")
		}
	})

	runTest(t, "metadata round-trips through upsert and get", func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore) {
		meta := map[string]any{"zone": "us-east-1a", "rack": "r42"}
		domains := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "domain-1", HostCount: 4, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy, Metadata: meta},
		}
		if err := s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, domains); err != nil {
			t.Fatal(err)
		}

		got, err := s.GetActiveCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("expected 1 domain, got %d", len(got))
		}
		if got[0].Metadata["zone"] != "us-east-1a" || got[0].Metadata["rack"] != "r42" {
			t.Errorf("metadata not preserved: got %v", got[0].Metadata)
		}
	})

	runTest(t, "second upsert tombstones removed domains", func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore) {
		first := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "domain-1", HostCount: 4, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusUnknown},
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "domain-2", HostCount: 8, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusUnknown},
		}
		if err := s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, first); err != nil {
			t.Fatal(err)
		}

		if err := s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, first[:1]); err != nil {
			t.Fatal(err)
		}

		got, err := s.GetActiveCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].ResourceID != "domain-1" {
			t.Errorf("expected only domain-1 active, got %v", got)
		}
	})

	runTest(t, "upsert updates existing domain fields", func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore) {
		initial := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
			{Provider: cspdiscovereddomainsstore.ProviderGCP, ResourceID: "domain-1", HostCount: 4, InUseCount: 0, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusUnknown},
		}
		if err := s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderGCP, initial); err != nil {
			t.Fatal(err)
		}

		updated := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
			{Provider: cspdiscovereddomainsstore.ProviderGCP, ResourceID: "domain-1", HostCount: 4, InUseCount: 2, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusUnknown},
		}
		if err := s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderGCP, updated); err != nil {
			t.Fatal(err)
		}

		got, err := s.GetActiveCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderGCP, cspdiscovereddomainsstore.ActiveDomainFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].InUseCount != 2 {
			t.Errorf("expected InUseCount=2, got %v", got)
		}
	})

	runTest(t, "available-only filter excludes in-use and empty domains", func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore) {
		domains := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "available", HostCount: 4, InUseCount: 0, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "in-use", HostCount: 4, InUseCount: 2, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "empty", HostCount: 0, InUseCount: 0, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
		}
		if err := s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, domains); err != nil {
			t.Fatal(err)
		}

		got, err := s.GetActiveCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{AvailableOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].ResourceID != "available" {
			t.Errorf("expected only 'available' domain, got %v", got)
		}
	})

	runTest(t, "first_seen_at is preserved and last_seen_at is updated on re-upsert", func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore) {
		domains := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "domain-1", HostCount: 4, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
		}
		if err := s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, domains); err != nil {
			t.Fatal(err)
		}
		first, err := s.GetActiveCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{})
		if err != nil || len(first) != 1 {
			t.Fatal(err)
		}
		firstSeenAt := first[0].FirstSeenAt
		if firstSeenAt.IsZero() {
			t.Fatal("expected first_seen_at to be set")
		}

		if err = s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, domains); err != nil {
			t.Fatal(err)
		}
		second, err := s.GetActiveCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{})
		if err != nil || len(second) != 1 {
			t.Fatal(err)
		}
		if !second[0].FirstSeenAt.Equal(firstSeenAt) {
			t.Errorf("first_seen_at changed on re-upsert: got %v, want %v", second[0].FirstSeenAt, firstSeenAt)
		}
		if second[0].LastSeenAt.IsZero() {
			t.Error("expected last_seen_at to be set")
		}
	})

	runTest(t, "empty batch tombstones all active domains", func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore) {
		domains := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "domain-1", HostCount: 4, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "domain-2", HostCount: 8, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
		}
		if err := s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, domains); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, nil); err != nil {
			t.Fatal(err)
		}
		got, err := s.GetActiveCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Errorf("expected 0 active domains after empty batch, got %d", len(got))
		}
		// Re-upsert to confirm disappeared_at was set (not the rows deleted): domains come back active.
		if err = s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, domains); err != nil {
			t.Fatal(err)
		}
		reactivated, err := s.GetActiveCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if len(reactivated) != 2 {
			t.Errorf("expected 2 active domains after re-upsert, got %d", len(reactivated))
		}
	})

	runTest(t, "rejects duplicate resource_id in batch", func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore) {
		domains := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "domain-1", HostCount: 4, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "domain-1", HostCount: 8, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
		}
		if err := s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, domains); err == nil {
			t.Error("expected error for duplicate resource_id, got nil")
		}
	})

	runTest(t, "rejects mixed providers", func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore) {
		domains := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "domain-1", HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusUnknown},
			{Provider: cspdiscovereddomainsstore.ProviderGCP, ResourceID: "domain-2", HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusUnknown},
		}
		if err := s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, domains); err == nil {
			t.Error("expected error for mixed providers, got nil")
		}
	})

	runTest(t, "providers are isolated", func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore) {
		oci := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "oci-1", HostCount: 2, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusUnknown},
		}
		gcp := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
			{Provider: cspdiscovereddomainsstore.ProviderGCP, ResourceID: "gcp-1", HostCount: 3, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusUnknown},
			{Provider: cspdiscovereddomainsstore.ProviderGCP, ResourceID: "gcp-2", HostCount: 5, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusUnknown},
		}
		if err := s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, oci); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderGCP, gcp); err != nil {
			t.Fatal(err)
		}

		gotOCI, err := s.GetActiveCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{})
		if err != nil {
			t.Fatal(err)
		}
		gotGCP, err := s.GetActiveCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderGCP, cspdiscovereddomainsstore.ActiveDomainFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if len(gotOCI) != 1 {
			t.Errorf("expected 1 OCI domain, got %d", len(gotOCI))
		}
		if len(gotGCP) != 2 {
			t.Errorf("expected 2 GCP domains, got %d", len(gotGCP))
		}
	})

	runTest(t, "tenants have isolated active domains", func(t *testing.T, s cspdiscovereddomainsstore.CSPDiscoveredDomainsStore) {
		tenantA := uuid.New()
		tenantB := uuid.New()
		ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA.String())
		ctxB := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantB.String())

		tenantADomains := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "shared-domain", HostCount: 4, InUseCount: 0, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "tenant-a-removed", HostCount: 4, InUseCount: 1, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
		}
		tenantBDomains := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "shared-domain", HostCount: 4, InUseCount: 0, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "tenant-b-in-use", HostCount: 4, InUseCount: 1, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
		}
		defaultDomains := []*cspdiscovereddomainsstore.CSPDiscoveredDomain{
			{Provider: cspdiscovereddomainsstore.ProviderOCI, ResourceID: "shared-domain", HostCount: 4, InUseCount: 0, HealthStatus: cspdiscovereddomainsstore.DomainHealthStatusHealthy},
		}

		if err := s.UpsertCSPDiscoveredDomains(ctxA, cspdiscovereddomainsstore.ProviderOCI, tenantADomains); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertCSPDiscoveredDomains(ctxB, cspdiscovereddomainsstore.ProviderOCI, tenantBDomains); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertCSPDiscoveredDomains(t.Context(), cspdiscovereddomainsstore.ProviderOCI, defaultDomains); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertCSPDiscoveredDomains(ctxA, cspdiscovereddomainsstore.ProviderOCI, tenantADomains[:1]); err != nil {
			t.Fatal(err)
		}

		assertActiveDomainIDs(t, s, ctxA, cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{}, tenantA, "shared-domain")
		assertActiveDomainIDs(t, s, ctxB, cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{}, tenantB, "shared-domain", "tenant-b-in-use")
		assertActiveDomainIDs(t, s, t.Context(), cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{}, tenant.DefaultTenantUUID, "shared-domain")
		assertActiveDomainIDs(t, s, ctxB, cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{AvailableOnly: true}, tenantB, "shared-domain")

		if err := s.UpsertCSPDiscoveredDomains(ctxB, cspdiscovereddomainsstore.ProviderOCI, nil); err != nil {
			t.Fatal(err)
		}

		assertActiveDomainIDs(t, s, ctxA, cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{}, tenantA, "shared-domain")
		assertActiveDomainIDs(t, s, ctxB, cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{}, tenantB)
		assertActiveDomainIDs(t, s, t.Context(), cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{}, tenant.DefaultTenantUUID, "shared-domain")
	})
}
