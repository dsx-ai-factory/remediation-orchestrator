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
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func TestSlurmKnowledgeGraphPrepopulatePublishesNonDefaultTenant(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)

	tenantA := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	ctxA := tenantcontext.WithTenantUUIDInContext(ctx, tenantA.String())

	if _, err := PrepopulateDB(ctxA, pool, 5, 2, 2, true, false, false); err != nil {
		t.Fatalf("PrepopulateDB failed: %v", err)
	}

	if got := countCurrentSlurmKnowledgeFactsForTenant(t, pool, tenantA); got != 5 {
		t.Fatalf("non-default Slurm seed KG facts = %d, want 5", got)
	}
	if !currentSlurmFactExists(t, pool, tenantA, "nvl72001-T01") {
		t.Fatalf("expected non-default seeded Slurm KG fact")
	}
}

func slurmKGRows(clusterID string, nodes ...NodeRowContent) SlurmDBRowsContent {
	return SlurmDBRowsContent{
		ClusterID: clusterID,
		NodeRows:  nodes,
	}
}

func slurmKGNode(clusterID, nodeID, state string) NodeRowContent {
	return NodeRowContent{
		ClusterID:     clusterID,
		NodeID:        nodeID,
		ScontrolState: []string{state},
	}
}

func currentSlurmFactExists(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID, systemKey string) bool {
	t.Helper()

	var count int
	if err := pool.QueryRow(context.Background(), `
		SELECT COUNT(*)
		FROM knowledgegraph_facts
		WHERE system = @system
		  AND tenant_uuid = @tenant_uuid
		  AND system_key = @system_key
		  AND upper(valid_at) IS NULL`,
		pgx.NamedArgs{
			"system":      slurmKnowledgeGraphSystem,
			"tenant_uuid": tenantUUID,
			"system_key":  systemKey,
		},
	).Scan(&count); err != nil {
		t.Fatalf("count current Slurm KG fact: %v", err)
	}
	return count > 0
}

func countCurrentSlurmKnowledgeFactsForTenant(t *testing.T, pool *pgxpool.Pool, tenantUUID uuid.UUID) int {
	t.Helper()

	var count int
	err := pool.QueryRow(context.Background(), `
		SELECT COUNT(DISTINCT f.fact_id)
		FROM knowledgegraph_facts f
		WHERE f.system = @system
		  AND f.tenant_uuid = @tenant_uuid
		  AND upper(f.valid_at) IS NULL
		`,
		pgx.NamedArgs{
			"system":      slurmKnowledgeGraphSystem,
			"tenant_uuid": tenantUUID,
		},
	).Scan(&count)
	if err != nil {
		t.Fatalf("count current Slurm KG facts for tenant: %v", err)
	}
	return count
}
