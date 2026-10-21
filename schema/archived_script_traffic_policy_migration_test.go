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
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func TestArchivedScriptTrafficPolicyCleanupMigration(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 239)
	tenantA := insertReleaseStorageTenant(t, pool, "archive-policy-a")
	tenantB := insertReleaseStorageTenant(t, pool, "archive-policy-b")
	policies := []struct {
		tenant      uuid.UUID
		name        string
		designation string
		percentage  int
		archived    bool
	}{
		{tenantA, "removed.star", "stable", 40, true},
		{tenantA, "removed.star", "latest", 60, true},
		{tenantA, "kept.star", "stable", 30, false},
		{tenantA, "kept.star", "latest", 70, false},
		{tenantB, "removed.star", "stable", 20, false},
		{tenantB, "removed.star", "latest", 80, false},
		{tenantB, "also-removed.star", "latest", 100, true},
	}
	var want []string
	for _, policy := range policies {
		id := uuid.New()
		args := pgx.NamedArgs{
			"id": id, "tenant_uuid": policy.tenant, "name": policy.name,
			"designation": policy.designation, "percentage": policy.percentage,
			"archived": policy.archived,
		}
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO scripts (id, tenant_uuid, name, contents, created_at, archived_at)
			VALUES (@id, @tenant_uuid, @name, 'value = 1',
				CASE WHEN @designation::text = 'stable' THEN '2025-01-01'::timestamptz ELSE '2025-01-02'::timestamptz END,
				CASE WHEN @archived::boolean THEN NOW() END)`, args); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO script_versions_config (script_id, script_name, tenant_uuid, designation, traffic_percentage, updated_by)
			VALUES (@id, @name, @tenant_uuid, @designation, @percentage, 'test')`, args); err != nil {
			t.Fatal(err)
		}
		if !policy.archived {
			want = append(want, fmt.Sprintf("%s:%s:%d", id, policy.designation, policy.percentage))
		}
	}
	slices.Sort(want)

	// Down must not restore stale policies, and reapplying cleanup must be harmless.
	for _, version := range []int32{240, 239, 240} {
		schematest.MigrateTo(t, pool, version)
		rows, err := pool.Query(t.Context(), `
			SELECT script_id::text || ':' || designation::text || ':' || traffic_percentage::text
			FROM script_versions_config
			ORDER BY script_id`)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("policies at version %d = %v, want %v", version, got, want)
		}
		var scriptCount int
		if err = pool.QueryRow(t.Context(), "SELECT COUNT(*) FROM scripts").Scan(&scriptCount); err != nil {
			t.Fatal(err)
		}
		if scriptCount != len(policies) {
			t.Fatalf("scripts at version %d = %d, want %d", version, scriptCount, len(policies))
		}
	}
}
