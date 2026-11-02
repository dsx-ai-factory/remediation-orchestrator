// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package schema_test

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

const slurmNodesTenantNodeIndex = "idx_slurm_nodes_tenant_node"

func TestMigrateTo264_AddsSlurmNodesTenantNodeIndex(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	schematest.MigrateTo(t, pool, 263)
	assertIndexMissing(t, pool, slurmNodesTenantNodeIndex)

	schematest.MigrateTo(t, pool, 264)
	assertScreentestIndexColumns(t, pool, slurmNodesTenantNodeIndex, "tenant_uuid, node_id")

	schematest.MigrateTo(t, pool, 263)
	assertIndexMissing(t, pool, slurmNodesTenantNodeIndex)
}
