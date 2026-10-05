// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tenantreaper

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

func TestReapStaleConfiguringTenants(t *testing.T) {
	store := tenantstore.NewMockTenantStore()

	staleAfter := 14 * 24 * time.Hour
	stale := time.Now().Add(-20 * 24 * time.Hour)
	fresh := time.Now().Add(-2 * 24 * time.Hour)

	staleConfiguring := uuid.New()
	store.Tenants[staleConfiguring] = &tenantstore.Tenant{UUID: staleConfiguring, Status: tenantstore.TenantStatusConfiguring, UpdatedAt: stale}

	freshConfiguring := uuid.New()
	store.Tenants[freshConfiguring] = &tenantstore.Tenant{UUID: freshConfiguring, Status: tenantstore.TenantStatusConfiguring, UpdatedAt: fresh}

	staleActive := uuid.New()
	store.Tenants[staleActive] = &tenantstore.Tenant{UUID: staleActive, Status: tenantstore.TenantStatusActive, UpdatedAt: stale}

	// A stale tenant that then saves wizard progress is kept: CreateConfig
	// marks tenant activity by bumping the tenant row's updated_at, which is
	// the clock the reap keys on.
	staleThenSaved := uuid.New()
	store.Tenants[staleThenSaved] = &tenantstore.Tenant{UUID: staleThenSaved, Status: tenantstore.TenantStatusConfiguring, UpdatedAt: stale}
	if _, err := store.CreateConfig(t.Context(), staleThenSaved, "[modules.noderegistry]", "", nil); err != nil {
		t.Fatal(err)
	}

	a := &reaperActivities{tenantStore: store, staleAfter: staleAfter, logger: slogt.New(t)}

	result, err := a.reapStaleConfiguringTenants(t.Context(), reapArgs{})
	if err != nil {
		t.Fatal(err)
	}

	if len(result.DeletedUUIDs) != 1 || result.DeletedUUIDs[0] != staleConfiguring.String() {
		t.Fatalf("got deleted %v, want [%s]", result.DeletedUUIDs, staleConfiguring)
	}

	if _, ok := store.Tenants[staleConfiguring]; ok {
		t.Error("stale configuring tenant should have been deleted")
	}
	if _, ok := store.Tenants[freshConfiguring]; !ok {
		t.Error("fresh configuring tenant should have been kept")
	}
	if _, ok := store.Tenants[staleActive]; !ok {
		t.Error("stale active tenant should have been kept")
	}
	if _, ok := store.Tenants[staleThenSaved]; !ok {
		t.Error("stale tenant with a recent config save should have been kept")
	}
}
