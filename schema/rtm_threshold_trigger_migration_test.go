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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func TestMigrateTo218_DropsAndRestoresRTMThresholdTriggerTable(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	schematest.MigrateTo(t, pool, 217)
	assertRTMThresholdTriggerRelationsExist(t, pool, true)

	schematest.MigrateTo(t, pool, 218)
	assertRTMThresholdTriggerRelationsExist(t, pool, false)

	schematest.MigrateTo(t, pool, 217)
	assertRTMThresholdTriggerRelationsExist(t, pool, true)
}

func assertRTMThresholdTriggerRelationsExist(t *testing.T, pool *pgxpool.Pool, want bool) {
	t.Helper()
	for _, relationName := range []string{
		"public.rtm_threshold_trigger",
		"public.idx_rtm_threshold_trigger_cluster_hostname_threshold",
	} {
		var exists bool
		if err := pool.QueryRow(t.Context(), `
			SELECT to_regclass(@relation_name) IS NOT NULL
		`, pgx.NamedArgs{"relation_name": relationName}).Scan(&exists); err != nil {
			t.Fatalf("query %s existence: %v", relationName, err)
		}
		if exists != want {
			t.Fatalf("%s existence = %t, want %t", relationName, exists, want)
		}
	}
}
