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

// pgtypes.go — PG column-type introspection, PG→Delta type mapping, and value
// formatting for the Zerobus wire.
//
// COPIED from the datainsight module (types.go) so the lakehouse module is fully
// self-contained (no cross-module import). This is a deliberate duplicate; the
// two copies are independent and may diverge.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// fetchPGColumnTypes queries information_schema.columns to get the PG data type
// for each column in public.{table}. Returns a map of column name → PG type string
// (e.g. "timestamp with time zone", "integer", "jsonb"). Used to build Delta DDL.
//
// KNOWN LIMITATION (accepted risk, decision 2026-08-24): STORED generated
// columns are included here (the seed's SELECT * sees them) but PG16 logical
// replication does NOT emit them — so in Delta such a column holds the real
// value on seed rows and NULL on any row changed after the seed. No error is
// raised anywhere; dedup keys are unaffected (generated columns are never key
// columns here). Today exactly one such column exists: scripts.contents_sha256
// — recomputable downstream as sha2(contents, 256). If more generated columns
// appear or the NULLs matter, exclude them by requiring an empty attgenerated in this
// query (and re-seed) so both paths agree.
func fetchPGColumnTypes(ctx context.Context, pool *pgxpool.Pool, table string) (map[string]string, error) {
	rows, err := pool.Query(ctx,
		`SELECT column_name, data_type
		 FROM information_schema.columns
		 WHERE table_schema = 'public' AND table_name = $1`,
		table)
	if err != nil {
		return nil, fmt.Errorf("query column types: %w", err)
	}
	defer rows.Close()

	types := make(map[string]string)
	for rows.Next() {
		var name, dataType string
		if err := rows.Scan(&name, &dataType); err != nil {
			return nil, fmt.Errorf("scan column type: %w", err)
		}
		types[name] = dataType
	}
	// A mid-iteration error must not yield a silently partial type map — it
	// becomes the authoritative schema plan (missing columns would be dropped
	// or fall back to STRING).
	return types, rows.Err()
}

// pgTypeToDeltaType maps a PG data_type string (from information_schema.columns)
// to a Delta/Spark SQL type string. Unknown types fall back to STRING, which is
// always safe since we send all values as strings over Zerobus.
func pgTypeToDeltaType(pgType string) string {
	switch strings.ToLower(pgType) {
	case "boolean":
		return "BOOLEAN"
	case "smallint", "integer":
		return "INT"
	case "bigint":
		return "BIGINT"
	case "real":
		return "FLOAT"
	case "double precision":
		return "DOUBLE"
	case "numeric", "decimal":
		return "DECIMAL(38,10)"
	case "date":
		return "DATE"
	case "timestamp without time zone", "timestamp with time zone":
		return "TIMESTAMP"
	case "bytea":
		return "BINARY"
	default:
		// text, character varying, uuid, jsonb, json, inet, time, arrays, etc.
		// All safe as STRING — queries can CAST as needed.
		return "STRING"
	}
}

// formatValue converts a Go value (as returned by pgx's rows.Values()) into a
// form that Zerobus accepts and Delta can parse into the declared column type.
// The Zerobus /insert API type-checks JSON values against the Delta schema
// (strings are NOT auto-cast), so we preserve native JSON types for primitives
// and format domain types into what each Delta type expects:
//   - bool, int*, uint*, float*  → preserved (JSON bool / number)
//   - string                     → preserved (JSON string)
//   - time.Time                  → epoch microseconds (int64) — Delta TIMESTAMP wire format.
//     ISO strings are rejected with "invalid digit found in string";
//     epoch milliseconds are silently misinterpreted as µs.
//     (`date` columns need days-since-epoch instead — cdcFormatValueOID
//     converts them before this case; both CDC paths call it with the OID.)
//   - []byte                     → string (JSONB/text columns arrive as []byte from pgx)
//   - slices, maps               → JSON-encoded string (for Delta STRING columns)
//
// Returns nil for nil input (Zerobus passes nil through as SQL NULL).
func formatValue(v interface{}) interface{} {
	if v == nil {
		return nil
	}
	switch val := v.(type) {
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, string:
		return val
	case time.Time:
		return val.UnixMicro()
	case []byte:
		return string(val)
	case []interface{}, map[string]interface{}:
		b, err := json.Marshal(val)
		if err != nil {
			return fmt.Sprintf("%v", val)
		}
		return string(b)
	default:
		// pgtype.UUID, pgtype.Numeric, net.IP, etc. — most implement Stringer or
		// marshal reasonably via %v. Fall back to string; known-bad cases should
		// be added above as they're encountered.
		return fmt.Sprintf("%v", val)
	}
}
