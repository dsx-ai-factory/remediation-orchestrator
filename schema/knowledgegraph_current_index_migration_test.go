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

const (
	currentKnowledgeGraphFactsIndex           = "idx_kg_facts_current_tenant_system_key"
	currentKnowledgeGraphFactsIndexDefinition = "CREATE INDEX idx_kg_facts_current_tenant_system_key ON public.knowledgegraph_facts USING btree (tenant_uuid, system, system_key) WHERE (upper(valid_at) IS NULL)"
)

func TestMigrateTo201_AddsCurrentKnowledgeGraphFactsIndex(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 200)

	assertIndexMissing(t, pool, currentKnowledgeGraphFactsIndex)

	schematest.MigrateTo(t, pool, 201)

	assertMigrationVersion(t, pool, 201)
	assertCurrentKnowledgeGraphFactsIndex(t, pool)

	schematest.MigrateTo(t, pool, 200)

	assertMigrationVersion(t, pool, 200)
	assertIndexMissing(t, pool, currentKnowledgeGraphFactsIndex)

	schematest.MigrateTo(t, pool, 201)

	assertMigrationVersion(t, pool, 201)
	assertCurrentKnowledgeGraphFactsIndex(t, pool)
}

func TestMigrateTo201_RebuildsExistingCurrentKnowledgeGraphFactsIndex(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, pool *pgxpool.Pool)
	}{
		{
			name: "valid",
			prepare: func(t *testing.T, pool *pgxpool.Pool) {
				t.Helper()
				if _, err := pool.Exec(t.Context(), `
					CREATE INDEX CONCURRENTLY idx_kg_facts_current_tenant_system_key
					ON knowledgegraph_facts (system)
				`); err != nil {
					t.Fatalf("create valid same-name knowledge graph index: %v", err)
				}
			},
		},
		{
			name: "invalid",
			prepare: func(t *testing.T, pool *pgxpool.Pool) {
				t.Helper()
				if _, err := pool.Exec(t.Context(), `
					INSERT INTO knowledgegraph_facts (system, system_key)
					VALUES ('slurm', 'node-1')
				`); err != nil {
					t.Fatalf("insert knowledge graph fact: %v", err)
				}

				if _, err := pool.Exec(t.Context(), `
					CREATE INDEX CONCURRENTLY idx_kg_facts_current_tenant_system_key
					ON knowledgegraph_facts ((1 / (fact_id - fact_id)))
				`); err == nil {
					t.Fatal("created invalid same-name knowledge graph index, want division-by-zero failure")
				}

				var valid bool
				if err := pool.QueryRow(t.Context(), `
					SELECT i.indisvalid
					FROM pg_index i
					WHERE i.indexrelid = @index_name::regclass
				`, pgx.NamedArgs{"index_name": "public." + currentKnowledgeGraphFactsIndex}).Scan(&valid); err != nil {
					t.Fatalf("query invalid same-name knowledge graph index: %v", err)
				}
				if valid {
					t.Fatal("invalid same-name knowledge graph index indisvalid = true, want false")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool := dbtest.NewMaestroTestDBNoMigrate(t)
			schematest.MigrateTo(t, pool, 200)
			tt.prepare(t, pool)

			schematest.MigrateTo(t, pool, 201)

			assertMigrationVersion(t, pool, 201)
			assertCurrentKnowledgeGraphFactsIndex(t, pool)
		})
	}
}

func assertCurrentKnowledgeGraphFactsIndex(t *testing.T, pool *pgxpool.Pool) {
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
		WHERE i.indexrelid = @index_name::regclass
	`, pgx.NamedArgs{"index_name": "public." + currentKnowledgeGraphFactsIndex}).Scan(&valid, &ready, &unique, &definition); err != nil {
		t.Fatalf("query current knowledge graph facts index: %v", err)
	}
	if !valid {
		t.Fatal("idx_kg_facts_current_tenant_system_key indisvalid = false, want true")
	}
	if !ready {
		t.Fatal("idx_kg_facts_current_tenant_system_key indisready = false, want true")
	}
	if unique {
		t.Fatal("idx_kg_facts_current_tenant_system_key indisunique = true, want false")
	}
	if definition != currentKnowledgeGraphFactsIndexDefinition {
		t.Fatalf("idx_kg_facts_current_tenant_system_key definition = %q, want %q", definition, currentKnowledgeGraphFactsIndexDefinition)
	}
}
