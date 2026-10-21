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
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestMigrateTo229BackfillsMainPipelineTag(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 228)

	seedRun := func(tenantUUID, runID string, tags ...string) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO screentest_runs (
				tenant_uuid, workflow_id, run_id, script_name, entrypoint_name,
				node_selection, max_parallel_tests
			) VALUES (
				@tenant_uuid, @workflow_id, @run_id, 'test.star', 'test', '{}', 1
			)`, pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"workflow_id": runID + "-workflow",
			"run_id":      runID,
		}); err != nil {
			t.Fatalf("seed run %q: %v", runID, err)
		}
		for _, tag := range tags {
			if _, err := pool.Exec(t.Context(), `
				INSERT INTO screentest_tags (tenant_uuid, value)
				VALUES (@tenant_uuid, @tag)
				ON CONFLICT (tenant_uuid, value) DO NOTHING`, pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
				"tag":         tag,
			}); err != nil {
				t.Fatalf("seed tag %q: %v", tag, err)
			}
			if _, err := pool.Exec(t.Context(), `
				INSERT INTO screentest_run_tag (tenant_uuid, run_id, tag_id)
				SELECT @tenant_uuid, @run_id, id
				FROM screentest_tags
				WHERE tenant_uuid = @tenant_uuid AND value = @tag`, pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
				"run_id":      runID,
				"tag":         tag,
			}); err != nil {
				t.Fatalf("attach tag %q to run %q: %v", tag, runID, err)
			}
		}
	}

	seedRun(tenant.DefaultTenantUUID.String(), "legacy-main", "e2e_touchless_pipeline")
	seedRun(tenant.DefaultTenantUUID.String(), "legacy-canary", "e2e_touchless_pipeline", "e2e_v3_canary")
	seedRun(tenant.DefaultTenantUUID.String(), "manual", "manual")
	seedRun(tenant.DefaultTenantUUID.String(), "already-main", "e2e_touchless_pipeline", "main")
	seedRun(schematest.TestTenantUUID, "other-tenant-main", "e2e_touchless_pipeline")

	schematest.MigrateTo(t, pool, 229)
	assertMainTaggedRuns(t, pool, tenant.DefaultTenantUUID.String(), []string{"already-main", "legacy-main"})
	assertMainTaggedRuns(t, pool, schematest.TestTenantUUID, []string{"other-tenant-main"})

	// The down migration deliberately preserves data. Reapplying the migration
	// must therefore leave exactly one main association on every matching run.
	schematest.MigrateTo(t, pool, 228)
	schematest.MigrateTo(t, pool, 229)
	assertMainTaggedRuns(t, pool, tenant.DefaultTenantUUID.String(), []string{"already-main", "legacy-main"})
	assertMainTaggedRuns(t, pool, schematest.TestTenantUUID, []string{"other-tenant-main"})
}

func assertMainTaggedRuns(t *testing.T, pool *pgxpool.Pool, tenantUUID string, want []string) {
	t.Helper()
	rows, err := pool.Query(t.Context(), `
		SELECT run_tag.run_id
		FROM screentest_run_tag AS run_tag
		JOIN screentest_tags AS tag
		  ON tag.tenant_uuid = run_tag.tenant_uuid
		 AND tag.id = run_tag.tag_id
		WHERE run_tag.tenant_uuid = @tenant_uuid
		  AND tag.value = 'main'
		ORDER BY run_tag.run_id`, pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		t.Fatalf("query main-tagged runs: %v", err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("collect main-tagged runs: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("main-tagged runs = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("main-tagged runs = %v, want %v", got, want)
		}
	}
}
