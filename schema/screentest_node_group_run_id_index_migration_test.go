// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package schema_test

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

// nodeGroupRunIDIndex backs the screen test run analysis list's driving join leg,
// screentest_run_summaries -> node_group_runs on run_id.
const nodeGroupRunIDIndex = "idx_screentest_node_group_runs_tenant_run_id"

func TestMigrateTo216_AddsNodeGroupRunIDIndex(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	schematest.MigrateTo(t, pool, 215)
	if screentestIndexExists(t, pool, nodeGroupRunIDIndex) {
		t.Fatalf("index %s exists at migration 215, before the migration that adds it", nodeGroupRunIDIndex)
	}

	schematest.MigrateTo(t, pool, 216)
	// Column order, not just existence: (run_id, tenant_uuid) would create an
	// index of the same name.
	assertScreentestIndexColumns(t, pool, nodeGroupRunIDIndex, "tenant_uuid, run_id")
}

// TestMigrateTo216_DownDropsNodeGroupRunIDIndex pins the rollback. A down
// migration that leaves the index behind makes a re-run of 216 hit the
// DROP-then-CREATE path rather than a clean create.
func TestMigrateTo216_DownDropsNodeGroupRunIDIndex(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	schematest.MigrateTo(t, pool, 216)
	assertScreentestIndexExists(t, pool, nodeGroupRunIDIndex)

	schematest.MigrateTo(t, pool, 215)
	if screentestIndexExists(t, pool, nodeGroupRunIDIndex) {
		t.Errorf("index %s still exists after rolling back to 215, want dropped", nodeGroupRunIDIndex)
	}
}
