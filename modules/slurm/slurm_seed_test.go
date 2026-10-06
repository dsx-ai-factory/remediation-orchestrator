// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurm

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

func TestSlurmPrepopulateConfiguredTenantDBsSeedsDefaultAndActiveSlurmTenants(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)

	slurmType := "slurm"
	kubernetesType := "kubernetes"
	tenantStore := tenantstore.NewPgxTenantStore(pool)
	if err := tenantStore.UpsertDefaultTenant(ctx, tenant.DefaultTenantUUID, tenant.DefaultTenantID, ""); err != nil {
		t.Fatalf("failed to seed default tenant: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenants SET cluster_type = @cluster_type WHERE uuid = @uuid`, pgx.NamedArgs{
		"cluster_type": slurmType,
		"uuid":         tenant.DefaultTenantUUID,
	}); err != nil {
		t.Fatalf("failed to set default tenant cluster type: %v", err)
	}
	activeSlurmTenant, err := tenantStore.Create(ctx, &tenantstore.Tenant{Status: tenantstore.TenantStatusActive, ClusterType: &slurmType})
	if err != nil {
		t.Fatalf("failed to create active Slurm tenant: %v", err)
	}
	activeKubernetesTenant, err := tenantStore.Create(ctx, &tenantstore.Tenant{Status: tenantstore.TenantStatusActive, ClusterType: &kubernetesType})
	if err != nil {
		t.Fatalf("failed to create active non-Slurm tenant: %v", err)
	}
	inactiveSlurmTenant, err := tenantStore.Create(ctx, &tenantstore.Tenant{Status: tenantstore.TenantStatusSuspended, ClusterType: &slurmType})
	if err != nil {
		t.Fatalf("failed to create inactive Slurm tenant: %v", err)
	}

	totalNodeCount, err := PrepopulateConfiguredTenantDBs(ctx, pool, tenantStore, 3, 2, 2, false, false, false)
	if err != nil {
		t.Fatalf("PrepopulateConfiguredTenantDBs returned error: %v", err)
	}
	if totalNodeCount != 6 {
		t.Fatalf("totalNodeCount = %d, want 6", totalNodeCount)
	}

	if got := countSlurmRowsForTenant(t, pool, tenant.DefaultTenantUUID).nodes; got != 3 {
		t.Fatalf("default tenant Slurm nodes = %d, want 3", got)
	}
	if got := countSlurmRowsForTenant(t, pool, activeSlurmTenant.UUID).nodes; got != 3 {
		t.Fatalf("active Slurm tenant nodes = %d, want 3", got)
	}
	if got := countSlurmRowsForTenant(t, pool, activeKubernetesTenant.UUID).nodes; got != 0 {
		t.Fatalf("active non-Slurm tenant nodes = %d, want 0", got)
	}
	if got := countSlurmRowsForTenant(t, pool, inactiveSlurmTenant.UUID).nodes; got != 0 {
		t.Fatalf("inactive Slurm tenant nodes = %d, want 0", got)
	}
}

func TestSlurmPrepopulateDBNodeRegistryProjectionUsesCurrentTenantRows(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)

	tenantA := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	tenantB := uuid.MustParse("22222222-2222-2222-2222-222222222222")
	ctxA := tenantcontext.WithTenantUUIDInContext(ctx, tenantA.String())
	ctxB := tenantcontext.WithTenantUUIDInContext(ctx, tenantB.String())

	mustPrepopulateSlurmDB(t, ctxB, pool, 8, 2, 2, false, false)
	mustPrepopulateSlurmDB(t, ctxA, pool, 3, 2, 2, false, true)

	nodeCount := countRowsForTenant(t, pool, "SELECT COUNT(*) FROM datacenter_nodes WHERE tenant_uuid = @tenant_uuid", tenantA)
	if nodeCount != 3 {
		t.Fatalf("NodeRegistry projection copied rows outside tenant A: got %d want 3", nodeCount)
	}

	identifierCount := countRowsForTenant(t, pool, "SELECT COUNT(*) FROM datacenter_node_identifiers WHERE tenant_uuid = @tenant_uuid", tenantA)
	if identifierCount != 3 {
		t.Fatalf("NodeRegistry identifier projection copied rows outside tenant A: got %d want 3", identifierCount)
	}
}

func mustPrepopulateSlurmDB(t *testing.T, ctx context.Context, pool *pgxpool.Pool, nodeCount, partitionCount, reservationCount int, nvl72Racks, syncToNodeRegistry bool) {
	t.Helper()

	_, err := PrepopulateDB(ctx, pool, nodeCount, partitionCount, reservationCount, nvl72Racks, syncToNodeRegistry, false)
	if err != nil {
		t.Fatalf("PrepopulateDB failed: %v", err)
	}
}

func countSlurmTopologyRowsForTenant(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID) int {
	t.Helper()

	var count int
	err := pool.QueryRow(context.Background(), `
		SELECT COUNT(*)
		FROM slurm_topology_blocks
		WHERE tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	).Scan(&count)
	if err != nil {
		t.Fatalf("failed to count Slurm topology rows for tenant: %v", err)
	}
	return count
}

func countRowsForTenant(t *testing.T, pool *pgxpool.Pool, query string, tenantUUID uuid.UUID) int {
	t.Helper()

	var count int
	err := pool.QueryRow(context.Background(),
		query,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	).Scan(&count)
	if err != nil {
		t.Fatalf("failed to count rows for tenant: %v", err)
	}
	return count
}
