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

// cdc_value.go — the single value formatter shared by BOTH the seed path
// (cdc_seed.go, pgx rows.Values()) and the stream path (cdc_decode.go, pgoutput
// text decoded via pgtype). Dedup correctness depends on a given logical value
// serializing IDENTICALLY regardless of which path produced it — the row-number
// window in v_bg_* partitions by the key columns, so if the seed image and the
// stream image of the same PK differ by a single byte they become two partitions
// and the row is double-counted.
//
// The base formatValue (pgtypes.go, copied from datainsight's types.go) is
// left untouched. cdcFormatValue wraps it, first canonicalizing the types where the
// two paths would otherwise disagree or produce garbage:
//
//   - UUID: pgx returns uuid columns as a [16]byte array (not []byte), which
//     formatValue does not match, so it falls through to fmt.Sprintf("%v", …) →
//     "[212 45 …]" — unqueryable, and only accidentally identical across paths
//     because both happen to yield the same [16]byte. We normalize to the
//     canonical 36-char hex string so UUIDs are both queryable in Delta AND
//     parity is guaranteed by construction. This matters most for tables whose
//     PK is a uuid (scripts.id, kubernetes_nodes.id, tenants.uuid, …).
//
// Add further normalizations here (not in formatValue) as new type mismatches
// between the seed and stream paths are found.

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// pgOIDDate is PostgreSQL's `date` type OID. Delta DATE columns take
// days-since-epoch (int) on the wire — NOT epoch microseconds like TIMESTAMP —
// but pgx decodes both `date` and `timestamp*` columns to time.Time, so the
// value alone cannot disambiguate. cdcFormatValueOID converts dates before
// formatValue's generic time.Time→UnixMicro case can misencode them.
const pgOIDDate = 1082

// cdcFormatValueOID is cdcFormatValue for call sites that know the column's PG
// type OID (the seed's pgx FieldDescriptions, the decoder's pgoutput relation
// columns). Both paths must use it so date values keep seed/stream parity.
func cdcFormatValueOID(v any, typeOID uint32) any {
	switch typeOID {
	case pgOIDDate:
		if t, ok := v.(time.Time); ok {
			secs := t.UTC().Unix()
			days := secs / 86400
			if secs%86400 < 0 { // floor division: pre-1970 dates
				days--
			}
			return days
		}
	case pgOIDBytea:
		// bytea → Delta BINARY takes base64 on the JSON wire. The generic
		// []byte→string branch in formatValue exists for text/jsonb bytes and
		// DESTROYS arbitrary binary: JSON marshaling replaces invalid UTF-8
		// sequences with U+FFFD, irreversibly (review finding C6 — the
		// schema-215 digest columns are real 32-byte payloads). Both CDC
		// paths deliver bytea as []byte (pgx Values() on the seed; the
		// pgtype text codec on the stream); the string case is a defensive
		// fallback for an unregistered type map, where the text form is
		// PostgreSQL hex (`\x…`).
		switch b := v.(type) {
		case []byte:
			return base64.StdEncoding.EncodeToString(b)
		case string:
			if raw, ok := strings.CutPrefix(b, `\x`); ok {
				if decoded, err := hex.DecodeString(raw); err == nil {
					return base64.StdEncoding.EncodeToString(decoded)
				}
			}
			return base64.StdEncoding.EncodeToString([]byte(b))
		}
	case pgOIDJSON, pgOIDJSONB:
		// Delta STRING must receive the JSON TEXT verbatim (review 2226fbf0).
		// Both paths now deliver these columns as raw text (stream: decodeText
		// passthrough; seed: jsonWireText over RawValues); re-marshaling here
		// is the defensive fallback for a value some path already decoded.
		switch j := v.(type) {
		case string:
			return j
		case []byte:
			return string(j)
		case nil:
			return nil // SQL NULL (a JSON null VALUE arrives as the text "null")
		default:
			if b, err := json.Marshal(j); err == nil {
				return string(b)
			}
		}
	}
	return cdcFormatValue(v)
}

// jsonWireText returns the exact JSON text of a json/jsonb wire value from
// pgx RawValues (nil = SQL NULL — distinguishable from the JSON null VALUE,
// whose text is "null"). jsonb's binary wire format prefixes a 1-byte version
// (currently 1); json (and all text-format values) are the plain text.
func jsonWireText(raw []byte, format int16, oid uint32) any {
	if raw == nil {
		return nil
	}
	if oid == pgOIDJSONB && format == pgtype.BinaryFormatCode && len(raw) > 0 && raw[0] == 1 {
		return string(raw[1:])
	}
	return string(raw)
}

// cdcFormatValue canonicalizes CDC-sensitive types, then delegates to formatValue.
func cdcFormatValue(v any) any {
	switch val := v.(type) {
	case [16]byte:
		return uuidString(val)
	case pgtype.UUID:
		if !val.Valid {
			return nil
		}
		return uuidString(val.Bytes)
	case pgtype.Numeric:
		// pgx decodes numeric/decimal columns to pgtype.Numeric; formatValue's
		// default %v renders it as text Delta's DECIMAL parser rejects
		// ("malformed text value ... MultipleExponentMarkers"). Emit a plain
		// fixed-point decimal string, which both paths produce identically.
		if s, ok := numericPlainString(val); ok {
			return s
		}
		return nil
	default:
		return formatValue(v)
	}
}

// numericPlainString renders a pgtype.Numeric as a fixed-point decimal string
// with no exponent (value = Int * 10^Exp). Invalid/NaN -> (,"false") so the
// column lands as SQL NULL.
func numericPlainString(n pgtype.Numeric) (string, bool) {
	if !n.Valid || n.NaN || n.Int == nil {
		return "", false
	}
	digits := n.Int.String()
	neg := strings.HasPrefix(digits, "-")
	if neg {
		digits = digits[1:]
	}
	var s string
	switch {
	case n.Exp == 0:
		s = digits
	case n.Exp > 0:
		s = digits + strings.Repeat("0", int(n.Exp))
	default: // Exp < 0: insert a decimal point frac places from the right
		frac := int(-n.Exp)
		if len(digits) <= frac {
			digits = strings.Repeat("0", frac-len(digits)+1) + digits
		}
		s = digits[:len(digits)-frac] + "." + digits[len(digits)-frac:]
	}
	if neg {
		s = "-" + s
	}
	return s, true
}

// uuidString renders 16 raw bytes as the canonical 8-4-4-4-12 lowercase-hex UUID.
func uuidString(b [16]byte) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
