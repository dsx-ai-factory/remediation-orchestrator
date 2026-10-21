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

// screentestTenantDefaultTables is every screentest tenant-scoped table whose
// tenant_uuid DEFAULT scaffolding migration 213 drops. Keep in sync with the
// migration.
var screentestTenantDefaultTables = []string{
	// Core run cluster (mig 165)
	"screentest_runs",
	"screentest_runs_nodes",
	"screentest_run_tag",
	"screentest_tags",
	"screentest_subscriptions",
	"screentest_node_locks",
	"screentest_phase_runs",
	"screentest_node_group_runs",
	// Node health cluster (mig 163)
	"screentest_node_health_history",
	"screentest_node_health",
	// History (mig 173)
	"screentest_history",
	// Results cluster (mig 175)
	"screentest_run_summaries",
	"screentest_run_results",
	"screentest_run_results_nodes",
	"screentest_run_result_metrics",
	"screentest_test_failures",
	"screentest_overrides",
	"screentest_run_artifacts",
	"screentest_run_analyses",
	"screentest_classification_corrections",
	"screentest_classification_metrics",
	"screentest_failure_classifications",
	// Dynamic thresholds (mig 180)
	"screentest_dynamic_thresholds",
}

// TestScreentestTenantUUIDColumnsHaveNoDefault asserts that at the latest schema
// version every screentest tenant table has tenant_uuid NOT NULL with no DEFAULT.
// Migration 213 drops the DEFAULT; running against head rather than pinning 213
// also catches a future migration that re-adds a DEFAULT or drops NOT NULL on one
// of these tables. The fail-loud INSERT behavior follows from Postgres once the
// schema is in this shape, so it is not re-tested here.
func TestScreentestTenantUUIDColumnsHaveNoDefault(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)

	for _, table := range screentestTenantDefaultTables {
		assertTenantUUIDColumn(t, pool, table, true, false)
	}
}

// TestMigrateTo213_DownRestoresScreentestTenantDefaults verifies the rollback
// re-adds the DEFAULT scaffolding on every table. The post-213 shape is asserted
// by TestScreentestTenantUUIDColumnsHaveNoDefault, so only the restore is checked
// here.
func TestMigrateTo213_DownRestoresScreentestTenantDefaults(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	schematest.MigrateTo(t, pool, 213)
	schematest.MigrateTo(t, pool, 212)

	for _, table := range screentestTenantDefaultTables {
		assertTenantUUIDColumn(t, pool, table, true, true)
	}
}
