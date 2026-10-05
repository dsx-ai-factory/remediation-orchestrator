// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cdc

// cdc_tables.go — multi-table support: discover the tables to replicate and
// resolve each table's dedup key + column classification. REPLICA IDENTITY is
// managed by the cdc-prepare-source workflow (cdc_prepare.go), never here.
//
// The decoder/stager already handle any number of relations (the relation cache
// is keyed by relation OID and a single slot + the explicit table-list
// publication created by cdc-prepare-source streams every in-scope table). The
// per-table knowledge that the seed, applier, and dedup views need lives in a
// tablePlan, rebuilt by each activity via buildPlans (cdc_control.go).

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// keyKind classifies how a table's dedup key was resolved.
type keyKind string

const (
	keyPK        keyKind = "pk"        // declared primary key
	keyUnique    keyKind = "unique"    // a unique index (no PK, but a natural key exists)
	keySingleton keyKind = "singleton" // no PK / no unique index — one-row table (db_version)
)

// tablePlan is everything the seed, applier, and view need for one table.
type tablePlan struct {
	srcTable   string
	deltaTable string
	colTypes   map[string]string // source columns + CDC metadata columns
	keyCols    []string          // dedup/partition key; empty for a singleton
	keyKind    keyKind
	// nullableKeyCols are key columns the schema allows to be NULL (only
	// possible for keyUnique — PK columns are implicitly NOT NULL). A row
	// with a NULL key component has no identity in the dedup model: two such
	// rows collapse into one view partition. Both the seed and the applier
	// SKIP such rows, loudly (warn + count) — see seedTable / applier.drain.
	nullableKeyCols []string
	needsRIF        bool     // table REQUIRES REPLICA IDENTITY FULL (no PK — PG mandates an identity on published tables)
	srcCols         []string // source column names, sorted (colTypes minus CDC metadata)
	// toastableCols are the columns that can carry the unchanged-TOAST sentinel
	// (varlena PG types whose Delta type is STRING); the dedup view resolves
	// them from the key's history. numeric/bytea are excluded — the decoder
	// fails closed on those (cdc_rif_full_tables is the escape hatch).
	toastableCols []string
}

// discoverTables returns all public base tables, sorted.
func discoverTables(ctx context.Context, pool *pgxpool.Pool) ([]string, error) {
	rows, err := pool.Query(ctx,
		`SELECT table_name FROM information_schema.tables
		 WHERE table_schema='public' AND table_type='BASE TABLE'
		 ORDER BY table_name`)
	if err != nil {
		return nil, fmt.Errorf("discover tables: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// tablePrimaryKey returns the PK columns of public.<table> in index order, or an
// empty slice if the table has no primary key.
func tablePrimaryKey(ctx context.Context, pool *pgxpool.Pool, table string) ([]string, error) {
	return scanColNames(ctx, pool, `
		SELECT a.attname
		FROM pg_index i
		JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey)
		WHERE i.indrelid = ('public.' || $1)::regclass AND i.indisprimary
		ORDER BY a.attnum`, table)
}

// tableUniqueIndex returns the columns of one unique (non-PK, non-partial) index
// on public.<table>, deterministically the lowest indexrelid. Empty if none.
func tableUniqueIndex(ctx context.Context, pool *pgxpool.Pool, table string) ([]string, error) {
	return scanColNames(ctx, pool, `
		WITH ui AS (
		  SELECT i.indexrelid, i.indkey, i.indrelid
		  FROM pg_index i
		  WHERE i.indrelid = ('public.' || $1)::regclass
		    AND i.indisunique AND NOT i.indisprimary AND i.indpred IS NULL
		  ORDER BY i.indexrelid
		  LIMIT 1
		)
		SELECT a.attname
		FROM ui
		JOIN pg_attribute a ON a.attrelid = ui.indrelid AND a.attnum = ANY(ui.indkey)
		ORDER BY a.attnum`, table)
}

func scanColNames(ctx context.Context, pool *pgxpool.Pool, sql, table string) ([]string, error) {
	rows, err := pool.Query(ctx, sql, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		cols = append(cols, n)
	}
	return cols, rows.Err()
}

// resolveTableKey picks the dedup key for a table: primary key, else a unique
// index, else singleton (one-row tables like db_version, deduped by a constant).
// Any non-PK table needs REPLICA IDENTITY FULL so pgoutput emits the full old
// tuple for updates/deletes (the key columns aren't a replica-identity index).
func resolveTableKey(ctx context.Context, pool *pgxpool.Pool, table string) ([]string, keyKind, bool, error) {
	pk, err := tablePrimaryKey(ctx, pool, table)
	if err != nil {
		return nil, "", false, fmt.Errorf("primary key of %s: %w", table, err)
	}
	if len(pk) > 0 {
		return pk, keyPK, false, nil
	}
	uq, err := tableUniqueIndex(ctx, pool, table)
	if err != nil {
		return nil, "", false, fmt.Errorf("unique index of %s: %w", table, err)
	}
	if len(uq) > 0 {
		return uq, keyUnique, true, nil
	}
	return nil, keySingleton, true, nil
}

// keyColumnNullability returns the subset of cols that the table's schema
// allows to be NULL. Used for keyUnique plans: a plain UNIQUE index permits
// NULLs (NULL never equals NULL), so it is a uniqueness constraint but not
// necessarily a total row identity.
func keyColumnNullability(ctx context.Context, pool *pgxpool.Pool, table string, cols []string) ([]string, error) {
	if len(cols) == 0 {
		return nil, nil
	}
	rows, err := pool.Query(ctx, `
		SELECT a.attname
		FROM pg_attribute a
		WHERE a.attrelid = ('public.' || $1)::regclass
		  AND a.attname = ANY($2)
		  AND NOT a.attnotnull
		ORDER BY a.attnum`, table, cols)
	if err != nil {
		return nil, fmt.Errorf("key nullability of %s: %w", table, err)
	}
	defer rows.Close()
	var nullable []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan key nullability: %w", err)
		}
		nullable = append(nullable, name)
	}
	return nullable, rows.Err()
}

// sourceColumns returns the non-metadata column names, sorted (deterministic
// view projections).
func sourceColumns(colTypes map[string]string) []string {
	meta := cdcMetaColTypes()
	out := make([]string, 0, len(colTypes))
	for col := range colTypes {
		if _, isMeta := meta[col]; isMeta {
			continue
		}
		out = append(out, col)
	}
	sort.Strings(out)
	return out
}

// toastableStringCols returns the columns that can hold the unchanged-TOAST
// sentinel: toastable (varlena) PG types whose Delta mapping is STRING.
// numeric (-> DECIMAL) and bytea (-> BINARY) are deliberately excluded — the
// decoder fails closed on those instead (see cdc_decode.go). Non-toastable
// STRING columns (uuid, inet, ...) are excluded to keep views lean.
func toastableStringCols(colTypes map[string]string) []string {
	meta := cdcMetaColTypes()
	var out []string
	for col, typ := range colTypes {
		if _, isMeta := meta[col]; isMeta {
			continue
		}
		switch strings.ToLower(typ) {
		case "text", "character varying", "character", "json", "jsonb", "xml", "array", "user-defined":
			out = append(out, col)
		}
	}
	sort.Strings(out)
	return out
}
