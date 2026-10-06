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

// TestScopeLevelColumnShape pins the storage type and defaulting behavior of
// scope_level on the threshold overrides table. It is derived from the phase's
// registered grouping unit at write time (Go side); the column default carries that
// derivation for pre-migration rows, since domain is today's only grouping unit.
func TestScopeLevelColumnShape(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := context.Background()

	rows, err := pool.Query(ctx, `
		SELECT data_type, is_nullable, column_default
		FROM information_schema.columns
		WHERE table_name = 'screentest_pipeline_domain_threshold_overrides'
			AND column_name = 'scope_level'
	`)
	if err != nil {
		t.Fatalf("query column: %v", err)
	}
	type columnShape struct {
		DataType      string
		IsNullable    string
		ColumnDefault *string
	}
	shape, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[columnShape])
	if err != nil {
		t.Fatalf("collect column shape: %v", err)
	}
	if shape.DataType != "text" {
		t.Errorf("scope_level data_type = %q, want %q", shape.DataType, "text")
	}
	if shape.IsNullable != "NO" {
		t.Errorf("scope_level is_nullable = %q, want %q", shape.IsNullable, "NO")
	}
	if shape.ColumnDefault == nil {
		t.Fatal("scope_level has no default")
	}
	if got := *shape.ColumnDefault; got != "'domain'::text" {
		t.Errorf("scope_level column_default = %q, want %q", got, "'domain'::text")
	}

	checkRows, err := pool.Query(ctx, `
		SELECT count(*)
		FROM pg_constraint con
		JOIN pg_class rel ON rel.oid = con.conrelid
		WHERE rel.relname = 'screentest_pipeline_domain_threshold_overrides'
			AND con.contype = 'c'
			AND pg_get_constraintdef(con.oid) ILIKE '%scope_level%'
			AND pg_get_constraintdef(con.oid) LIKE '%<>%'
	`)
	if err != nil {
		t.Fatalf("query check constraint: %v", err)
	}
	checkCount, err := pgx.CollectExactlyOneRow(checkRows, pgx.RowTo[int])
	if err != nil {
		t.Fatalf("collect check constraint count: %v", err)
	}
	if checkCount == 0 {
		t.Error("scope_level has no non-empty CHECK constraint")
	}

	defaultRows, err := pool.Query(ctx, `
		SELECT scope_level FROM screentest_pipeline_domain_threshold_overrides LIMIT 0
	`)
	if err != nil {
		t.Fatalf("query scope_level select: %v", err)
	}
	defaultRows.Close()
}
