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
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

const (
	nodeHistoryTenantIndex            = "idx_node_history_tenant_uuid"
	nodeHistoryTenantIndexDefinition  = "CREATE INDEX idx_node_history_tenant_uuid ON public.node_history USING btree (tenant_uuid)"
	nodeHistoryBreakfixIndex          = "idx_node_history_breakfix_id"
	nodeHistoryBreakfixIndexCurrent   = "CREATE UNIQUE INDEX idx_node_history_breakfix_id ON public.node_history USING btree (tenant_uuid, breakfix_id, id)"
	nodeHistoryBreakfixIndexByRecency = "CREATE UNIQUE INDEX idx_node_history_breakfix_id ON public.node_history USING btree (tenant_uuid, breakfix_id, occurred_at DESC, id DESC)"
)

type nodeHistoryIndexSpec struct {
	name          string
	unique        bool
	legacyColumns string
	tenantColumns string
}

var nodeHistoryIndexSpecs = []nodeHistoryIndexSpec{
	{
		name:          "idx_node_history_occurred_at",
		unique:        true,
		legacyColumns: "occurred_at, id",
		tenantColumns: "tenant_uuid, occurred_at, id",
	},
	{
		name:          "idx_node_history_event_type",
		unique:        true,
		legacyColumns: "event_type, hostname, occurred_at, id",
		tenantColumns: "tenant_uuid, event_type, hostname, occurred_at, id",
	},
	{
		name:          "idx_node_history_node_id",
		unique:        true,
		legacyColumns: "hostname, occurred_at, id",
		tenantColumns: "tenant_uuid, hostname, occurred_at, id",
	},
	{
		name:          "idx_node_history_breakfix_id",
		unique:        true,
		legacyColumns: "breakfix_id, id",
		tenantColumns: "tenant_uuid, breakfix_id, id",
	},
	{
		name:          "idx_node_history_hostname_breakfix_id",
		unique:        true,
		legacyColumns: "hostname, breakfix_id, id",
		tenantColumns: "tenant_uuid, hostname, breakfix_id, id",
	},
	{
		name:          "idx_node_history_cluster_id",
		legacyColumns: "cluster_id, hostname",
		tenantColumns: "tenant_uuid, cluster_id, hostname, breakfix_id",
	},
}

func TestMigrateTo197_ReplacesNodeHistoryIndexes(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 196)

	assertNodeHistoryIndexes(t, pool, false)
	assertNodeHistoryIndex(t, pool, nodeHistoryTenantIndex, false, nodeHistoryTenantIndexDefinition)

	schematest.MigrateTo(t, pool, 197)

	assertMigrationVersion(t, pool, 197)
	assertNodeHistoryIndexes(t, pool, true)
	assertIndexMissing(t, pool, nodeHistoryTenantIndex)
	assertNodeHistoryTemporaryIndexesMissing(t, pool)

	schematest.MigrateTo(t, pool, 196)

	assertMigrationVersion(t, pool, 196)
	assertNodeHistoryIndexes(t, pool, false)
	assertNodeHistoryIndex(t, pool, nodeHistoryTenantIndex, false, nodeHistoryTenantIndexDefinition)
	assertNodeHistoryTemporaryIndexesMissing(t, pool)

	schematest.MigrateTo(t, pool, 197)

	assertMigrationVersion(t, pool, 197)
	assertNodeHistoryIndexes(t, pool, true)
	assertIndexMissing(t, pool, nodeHistoryTenantIndex)
	assertNodeHistoryTemporaryIndexesMissing(t, pool)
}

func TestMigrateTo197_RebuildsExistingNodeHistoryIndexes(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, pool *pgxpool.Pool)
	}{
		{
			name: "valid",
			prepare: func(t *testing.T, pool *pgxpool.Pool) {
				t.Helper()
				for _, index := range nodeHistoryIndexSpecs {
					statement := fmt.Sprintf(
						"CREATE %sINDEX CONCURRENTLY %s_new ON node_history (%s)",
						index.uniqueKeyword(), index.name, index.tenantColumns,
					)
					if _, err := pool.Exec(t.Context(), statement); err != nil {
						t.Fatalf("create valid replacement index %s: %v", index.name, err)
					}
				}
			},
		},
		{
			name: "invalid",
			prepare: func(t *testing.T, pool *pgxpool.Pool) {
				t.Helper()
				if _, err := pool.Exec(t.Context(), `
					INSERT INTO node_history (hostname, workflow_id, event_type)
					VALUES ('node-1', 'workflow-1', 'SEEN')
				`); err != nil {
					t.Fatalf("insert node history row: %v", err)
				}

				for _, index := range nodeHistoryIndexSpecs {
					indexName := index.name + "_new"
					if _, err := pool.Exec(t.Context(), fmt.Sprintf(
						"CREATE %sINDEX CONCURRENTLY %s ON node_history ((1 / (id - id)))",
						index.uniqueKeyword(), indexName,
					)); err == nil {
						t.Fatalf("created invalid index %s, want division-by-zero failure", indexName)
					}
					assertNodeHistoryIndexValidity(t, pool, indexName, false)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool := dbtest.NewMaestroTestDBNoMigrate(t)
			schematest.MigrateTo(t, pool, 196)
			tt.prepare(t, pool)

			schematest.MigrateTo(t, pool, 197)

			assertMigrationVersion(t, pool, 197)
			assertNodeHistoryIndexes(t, pool, true)
			assertIndexMissing(t, pool, nodeHistoryTenantIndex)
			assertNodeHistoryTemporaryIndexesMissing(t, pool)
		})
	}
}

func TestMigrateTo199_OrdersNodeHistoryBreakfixIndexByRecency(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 198)

	assertNodeHistoryIndex(t, pool, nodeHistoryBreakfixIndex, true, nodeHistoryBreakfixIndexCurrent)

	schematest.MigrateTo(t, pool, 199)

	assertMigrationVersion(t, pool, 199)
	assertNodeHistoryIndex(t, pool, nodeHistoryBreakfixIndex, true, nodeHistoryBreakfixIndexByRecency)
	assertNodeHistoryTemporaryIndexesMissing(t, pool)

	schematest.MigrateTo(t, pool, 198)

	assertMigrationVersion(t, pool, 198)
	assertNodeHistoryIndex(t, pool, nodeHistoryBreakfixIndex, true, nodeHistoryBreakfixIndexCurrent)
	assertNodeHistoryTemporaryIndexesMissing(t, pool)

	schematest.MigrateTo(t, pool, 200)

	assertMigrationVersion(t, pool, 200)
	assertNodeHistoryIndex(t, pool, nodeHistoryBreakfixIndex, true, nodeHistoryBreakfixIndexByRecency)
	assertNodeHistoryTemporaryIndexesMissing(t, pool)
}

func TestMigrateTo199_RebuildsExistingNodeHistoryBreakfixIndex(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, pool *pgxpool.Pool)
	}{
		{
			name: "valid",
			prepare: func(t *testing.T, pool *pgxpool.Pool) {
				t.Helper()
				if _, err := pool.Exec(t.Context(), `
					CREATE UNIQUE INDEX CONCURRENTLY idx_node_history_breakfix_id_new
					ON node_history (tenant_uuid, breakfix_id, occurred_at DESC, id DESC)
				`); err != nil {
					t.Fatalf("create valid replacement index: %v", err)
				}
			},
		},
		{
			name: "invalid",
			prepare: func(t *testing.T, pool *pgxpool.Pool) {
				t.Helper()
				if _, err := pool.Exec(t.Context(), `
					INSERT INTO node_history (hostname, workflow_id, event_type)
					VALUES ('node-1', 'workflow-1', 'SEEN')
				`); err != nil {
					t.Fatalf("insert node history row: %v", err)
				}
				if _, err := pool.Exec(t.Context(), `
					CREATE UNIQUE INDEX CONCURRENTLY idx_node_history_breakfix_id_new
					ON node_history ((1 / (id - id)))
				`); err == nil {
					t.Fatal("created invalid replacement index, want division-by-zero failure")
				}
				assertNodeHistoryIndexValidity(t, pool, nodeHistoryBreakfixIndex+"_new", false)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool := dbtest.NewMaestroTestDBNoMigrate(t)
			schematest.MigrateTo(t, pool, 198)
			tt.prepare(t, pool)

			schematest.MigrateTo(t, pool, 199)

			assertMigrationVersion(t, pool, 199)
			assertNodeHistoryIndex(t, pool, nodeHistoryBreakfixIndex, true, nodeHistoryBreakfixIndexByRecency)
			assertNodeHistoryTemporaryIndexesMissing(t, pool)
		})
	}
}

func (index nodeHistoryIndexSpec) definition(tenantScoped bool) string {
	columns := index.legacyColumns
	if tenantScoped {
		columns = index.tenantColumns
	}
	return fmt.Sprintf(
		"CREATE %sINDEX %s ON public.node_history USING btree (%s)",
		index.uniqueKeyword(), index.name, columns,
	)
}

func (index nodeHistoryIndexSpec) uniqueKeyword() string {
	if index.unique {
		return "UNIQUE "
	}
	return ""
}

func assertNodeHistoryIndexes(t *testing.T, pool *pgxpool.Pool, tenantScoped bool) {
	t.Helper()
	for _, index := range nodeHistoryIndexSpecs {
		assertNodeHistoryIndex(t, pool, index.name, index.unique, index.definition(tenantScoped))
	}
}

func assertNodeHistoryIndex(t *testing.T, pool *pgxpool.Pool, indexName string, wantUnique bool, wantDefinition string) {
	t.Helper()
	var valid bool
	var ready bool
	var unique bool
	var definition string
	if err := pool.QueryRow(t.Context(), `
		SELECT
			i.indisvalid,
			i.indisready,
			i.indisunique,
			pg_get_indexdef(i.indexrelid, 0, false)
		FROM pg_index i
		JOIN pg_class index_class ON index_class.oid = i.indexrelid
		JOIN pg_namespace index_namespace ON index_namespace.oid = index_class.relnamespace
		WHERE index_namespace.nspname = 'public'
		  AND index_class.relname = @index_name
	`, pgx.NamedArgs{"index_name": indexName}).Scan(&valid, &ready, &unique, &definition); err != nil {
		t.Fatalf("query index %s: %v", indexName, err)
	}
	if !valid {
		t.Fatalf("%s indisvalid = false, want true", indexName)
	}
	if !ready {
		t.Fatalf("%s indisready = false, want true", indexName)
	}
	if unique != wantUnique {
		t.Fatalf("%s indisunique = %t, want %t", indexName, unique, wantUnique)
	}
	if definition != wantDefinition {
		t.Fatalf("%s definition = %q, want %q", indexName, definition, wantDefinition)
	}
}

func assertNodeHistoryIndexValidity(t *testing.T, pool *pgxpool.Pool, indexName string, wantValid bool) {
	t.Helper()
	var valid bool
	if err := pool.QueryRow(t.Context(), `
		SELECT i.indisvalid
		FROM pg_index i
		JOIN pg_class index_class ON index_class.oid = i.indexrelid
		JOIN pg_namespace index_namespace ON index_namespace.oid = index_class.relnamespace
		WHERE index_namespace.nspname = 'public'
		  AND index_class.relname = @index_name
	`, pgx.NamedArgs{"index_name": indexName}).Scan(&valid); err != nil {
		t.Fatalf("query index %s validity: %v", indexName, err)
	}
	if valid != wantValid {
		t.Fatalf("%s indisvalid = %t, want %t", indexName, valid, wantValid)
	}
}

func assertNodeHistoryTemporaryIndexesMissing(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	for _, index := range nodeHistoryIndexSpecs {
		assertIndexMissing(t, pool, index.name+"_new")
		assertIndexMissing(t, pool, index.name+"_old")
	}
	assertIndexMissing(t, pool, nodeHistoryTenantIndex+"_old")
}
