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
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
)

// TestPhaseColumnsAreTextWithNonEmptyCheck pins the storage type of the four phase
// columns. They were enum-typed, which made the phase vocabulary closed: adding a
// phase name meant a schema migration. TEXT opens it, and the non-empty CHECK keeps
// it open rather than unbounded -- the enum made the empty string unrepresentable by
// construction and nothing else would.
func TestPhaseColumnsAreTextWithNonEmptyCheck(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := context.Background()

	columns := []struct {
		table  string
		column string
	}{
		{"screentest_pipeline_node_transitions", "phase"},
		{"screentest_pipeline_node_state", "current_phase"},
		{"screentest_pipeline_node_state", "next_step"},
		{"screentest_pipeline_domain_threshold_overrides", "phase"},
	}

	for _, c := range columns {
		t.Run(c.table+"."+c.column, func(t *testing.T) {
			rows, err := pool.Query(ctx, `
				SELECT data_type
				FROM information_schema.columns
				WHERE table_name = @table AND column_name = @column
			`, pgx.NamedArgs{"table": c.table, "column": c.column})
			if err != nil {
				t.Fatalf("query column type: %v", err)
			}
			dataType, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[string])
			if err != nil {
				t.Fatalf("collect column type: %v", err)
			}
			if dataType != "text" {
				t.Errorf("%s.%s data_type = %q, want %q", c.table, c.column, dataType, "text")
			}

			checkRows, err := pool.Query(ctx, `
				SELECT count(*)
				FROM pg_constraint con
				JOIN pg_class rel ON rel.oid = con.conrelid
				WHERE rel.relname = @table
					AND con.contype = 'c'
					AND pg_get_constraintdef(con.oid) ILIKE '%' || @column || '%'
					AND pg_get_constraintdef(con.oid) LIKE '%<>%'
			`, pgx.NamedArgs{"table": c.table, "column": c.column})
			if err != nil {
				t.Fatalf("query check constraint: %v", err)
			}
			checkCount, err := pgx.CollectExactlyOneRow(checkRows, pgx.RowTo[int])
			if err != nil {
				t.Fatalf("collect check constraint count: %v", err)
			}
			if checkCount == 0 {
				t.Errorf("%s.%s has no non-empty CHECK constraint", c.table, c.column)
			}
		})
	}
}

// TestPhaseEnumTypeStillExists guards the deliberate omission: the enum type is not
// dropped in the same change that stops using it. Old rows and concurrently deploying
// binaries still reference it, and the down-migration needs it to exist.
func TestPhaseEnumTypeStillExists(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)

	rows, err := pool.Query(context.Background(), `
		SELECT count(*) FROM pg_type WHERE typname = 'screentest_pipeline_phase_type'
	`)
	if err != nil {
		t.Fatalf("query enum type: %v", err)
	}
	count, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[int])
	if err != nil {
		t.Fatalf("collect enum type count: %v", err)
	}
	if count != 1 {
		t.Fatalf("screentest_pipeline_phase_type present = %d, want 1", count)
	}
}

// TestPhaseColumnIndexesSurviveTypeConversion guards the part of the type change that
// is invisible in the DDL: a column type change rewrites the table, and every index
// and constraint over that column is rebuilt with it. If one came back invalid, phase
// lookups would silently fall back to sequential scans on the pipeline's hottest path.
func TestPhaseColumnIndexesSurviveTypeConversion(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)

	wantIndexes := []string{
		"idx_screentest_pipeline_node_transitions_phase_type_time",
		"idx_screentest_pipeline_node_state_tenant_phase",
		"uq_screentest_pipeline_domain_threshold_overrides_active",
	}

	for _, name := range wantIndexes {
		rows, err := pool.Query(context.Background(), `
			SELECT i.indisvalid
			FROM pg_index i
			JOIN pg_class c ON c.oid = i.indexrelid
			WHERE c.relname = @name
		`, pgx.NamedArgs{"name": name})
		if err != nil {
			t.Fatalf("query index %s: %v", name, err)
		}
		valid, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[bool])
		if err != nil {
			t.Fatalf("index %s not found after conversion: %v", name, err)
		}
		if !valid {
			t.Errorf("index %s is invalid after conversion", name)
		}
	}

	// The unique table constraint on node_transitions includes phase and is backed by
	// an index whose name Postgres generated; assert it by constraint, not by name.
	conRows, err := pool.Query(context.Background(), `
		SELECT count(*)
		FROM pg_constraint con
		JOIN pg_class rel ON rel.oid = con.conrelid
		WHERE rel.relname = 'screentest_pipeline_node_transitions'
			AND con.contype = 'u'
			AND pg_get_constraintdef(con.oid) ILIKE '%phase%'
	`)
	if err != nil {
		t.Fatalf("query unique constraint: %v", err)
	}
	conCount, err := pgx.CollectExactlyOneRow(conRows, pgx.RowTo[int])
	if err != nil {
		t.Fatalf("collect unique constraint count: %v", err)
	}
	if conCount != 1 {
		t.Errorf("node_transitions unique constraint over phase count = %d, want 1", conCount)
	}
}
