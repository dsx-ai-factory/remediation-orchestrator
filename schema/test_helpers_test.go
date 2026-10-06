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
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/schema"
)

const testTenantUUID = "00000000-0000-0000-0000-000000000002"

func migrateSchemaTo(t *testing.T, pool *pgxpool.Pool, version int32) {
	t.Helper()
	if err := schema.MigrateTo(t.Context(), slogt.New(t), pool.Config().ConnString(), version); err != nil {
		t.Fatalf("migrate to version %d: %v", version, err)
	}
}

func assertScreentestIndexExists(t *testing.T, pool *pgxpool.Pool, indexName string) {
	t.Helper()
	var exists bool
	if err := pool.QueryRow(t.Context(), `
		SELECT EXISTS (
			SELECT 1 FROM pg_class WHERE relname = @index_name AND relkind = 'i'
		)
	`, pgx.NamedArgs{"index_name": indexName}).Scan(&exists); err != nil {
		t.Fatalf("query %s existence: %v", indexName, err)
	}
	if !exists {
		t.Fatalf("expected index %s to exist", indexName)
	}
}

func assertScreentestIndexColumns(t *testing.T, pool *pgxpool.Pool, indexName, wantColumns string) {
	t.Helper()
	var gotColumns string
	if err := pool.QueryRow(t.Context(), `
		SELECT pg_get_indexdef(i.indexrelid, 0, false)
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		WHERE c.relname = @index_name
	`, pgx.NamedArgs{"index_name": indexName}).Scan(&gotColumns); err != nil {
		t.Fatalf("query %s definition: %v", indexName, err)
	}
	// pg_get_indexdef returns the full CREATE INDEX statement; a substring match
	// on the parenthesized column list is enough to assert key membership/order.
	want := "(" + wantColumns + ")"
	if !strings.Contains(gotColumns, want) {
		t.Fatalf("index %s definition = %q, want column list %q", indexName, gotColumns, want)
	}
}

func assertMigrationVersion(t *testing.T, pool *pgxpool.Pool, want int32) {
	t.Helper()
	var version int32
	if err := pool.QueryRow(t.Context(), `
		SELECT version FROM db_version
	`).Scan(&version); err != nil {
		t.Fatalf("query migration version: %v", err)
	}
	if version != want {
		t.Fatalf("db_version.version = %d, want %d", version, want)
	}
}

// assertTenantUUIDColumn checks the tenant_uuid column shape. wantDefault selects
// whether the default-tenant DEFAULT is expected: true for the add-column
// migrations that install the scaffolding, false after migration 212 drops it (the
// column stays NOT NULL either way).
func assertTenantUUIDColumn(t *testing.T, pool *pgxpool.Pool, tableName string, wantNotNull, wantDefault bool) {
	t.Helper()
	var dataType string
	var gotNotNull bool
	var defaultExpression string
	if err := pool.QueryRow(t.Context(), `
		SELECT
			format_type(a.atttypid, a.atttypmod),
			a.attnotnull,
			COALESCE(pg_get_expr(d.adbin, d.adrelid), '')
		FROM pg_attribute a
		LEFT JOIN pg_attrdef d
		  ON d.adrelid = a.attrelid
		 AND d.adnum = a.attnum
		WHERE a.attrelid = @table_name::regclass
		  AND a.attname = 'tenant_uuid'
		  AND NOT a.attisdropped
	`, pgx.NamedArgs{"table_name": tableName}).Scan(&dataType, &gotNotNull, &defaultExpression); err != nil {
		t.Fatalf("query %s tenant_uuid column: %v", tableName, err)
	}
	if dataType != "uuid" {
		t.Fatalf("%s.tenant_uuid type = %q, want uuid", tableName, dataType)
	}
	if gotNotNull != wantNotNull {
		t.Fatalf("%s.tenant_uuid attnotnull = %t, want %t", tableName, gotNotNull, wantNotNull)
	}
	wantDefaultExpression := ""
	if wantDefault {
		wantDefaultExpression = "'" + tenant.DefaultTenantUUID.String() + "'::uuid"
	}
	if defaultExpression != wantDefaultExpression {
		t.Fatalf("%s.tenant_uuid default = %q, want %q", tableName, defaultExpression, wantDefaultExpression)
	}
}

func queryConstraint(t *testing.T, pool *pgxpool.Pool, tableName, constraintName string) (bool, bool) {
	t.Helper()
	var exists bool
	var validated bool
	if err := pool.QueryRow(t.Context(), `
		SELECT EXISTS (
			SELECT 1
			FROM pg_constraint
			WHERE conrelid = @table_name::regclass
			  AND conname = @constraint_name
		),
		COALESCE((
			SELECT convalidated
			FROM pg_constraint
			WHERE conrelid = @table_name::regclass
			  AND conname = @constraint_name
		), false)
	`, pgx.NamedArgs{
		"table_name":      tableName,
		"constraint_name": constraintName,
	}).Scan(&exists, &validated); err != nil {
		t.Fatalf("query %s: %v", constraintName, err)
	}
	return exists, validated
}

func assertConstraintMissing(t *testing.T, pool *pgxpool.Pool, tableName, constraintName string) {
	t.Helper()
	exists, _ := queryConstraint(t, pool, tableName, constraintName)
	if exists {
		t.Fatalf("%s exists, want missing", constraintName)
	}
}

func assertUniqueConstraintColumns(t *testing.T, pool *pgxpool.Pool, tableName, constraintName, wantColumns string) {
	t.Helper()
	var columns string
	if err := pool.QueryRow(t.Context(), `
		SELECT string_agg(a.attname, ',' ORDER BY constraint_key.ordinality)
		FROM pg_constraint c
		JOIN unnest(c.conkey) WITH ORDINALITY AS constraint_key(attnum, ordinality)
		  ON true
		JOIN pg_attribute a
		  ON a.attrelid = c.conrelid
		 AND a.attnum = constraint_key.attnum
		WHERE c.conrelid = @table_name::regclass
		  AND c.conname = @constraint_name
		  AND c.contype = 'u'
		GROUP BY c.oid
	`, pgx.NamedArgs{
		"table_name":      tableName,
		"constraint_name": constraintName,
	}).Scan(&columns); err != nil {
		if err == pgx.ErrNoRows {
			t.Fatalf("%s unique constraint missing", constraintName)
		}
		t.Fatalf("query %s unique constraint: %v", constraintName, err)
	}
	if columns != wantColumns {
		t.Fatalf("%s columns = %q, want %q", constraintName, columns, wantColumns)
	}
}

func assertIndexMissing(t *testing.T, pool *pgxpool.Pool, indexName string) {
	t.Helper()
	var exists bool
	if err := pool.QueryRow(t.Context(), `
		SELECT EXISTS (
			SELECT 1
			FROM pg_class index_class
			JOIN pg_namespace index_namespace ON index_namespace.oid = index_class.relnamespace
			WHERE index_namespace.nspname = 'public'
			  AND index_class.relname = @index_name
			  AND index_class.relkind IN ('i', 'I')
		)
	`, pgx.NamedArgs{"index_name": indexName}).Scan(&exists); err != nil {
		t.Fatalf("query %s index existence: %v", indexName, err)
	}
	if exists {
		t.Fatalf("%s exists, want missing", indexName)
	}
}
