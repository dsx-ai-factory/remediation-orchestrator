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

// cdc_decode.go — pure pgoutput decode: turn the stream of pglogrepl logical
// messages into committed transactions of typed change rows. No I/O here (the
// replication connection, receive loop, and slot management live in
// cdc_stager.go) so this logic stays unit-testable.
//
// Two correctness points baked in:
//   - Transaction-buffered: pgoutput emits row messages BEFORE the Commit that
//     carries the commit LSN, so we buffer a txn until Commit, then stamp every
//     row with (commit_lsn, change_index) and flush as a unit.
//   - Values are decoded from pgoutput TEXT bytes into Go values via the same
//     pgtype machinery the seed path uses, then run through formatValue — so a
//     given logical value serializes identically whether it arrived via the
//     seed (pgx) or the stream (pgoutput). That is what makes dedup work.

import (
	"fmt"

	"github.com/jackc/pglogrepl"
	"github.com/jackc/pgx/v5/pgtype"
)

// cdcUnavailableValue marks an unchanged-TOAST column the stream could not
// carry (under REPLICA IDENTITY DEFAULT pgoutput sends no old image for it).
// This is Debezium's __debezium_unavailable_value posture: raw rows keep the
// sentinel, and the v_bg_* views resolve it from the key's history back to
// the seed row (see ensureView). Only STRING-mapped columns can hold it —
// the decoder fails closed on toastable non-STRING types (numeric, bytea).
//
// ACCEPTED RISK (review thread 4583d5a5, decision 2026-08-20): the sentinel is
// in-band — a source string exactly equal to it would be misread as unchanged
// TOAST and resolved from history. This is the industry posture (Debezium's
// __debezium_unavailable_value works identically) and a collision requires a
// user value that is literally this marker; an out-of-band presence channel
// is the eventual fix if that ever stops being acceptable.
const cdcUnavailableValue = "__cdc_unavailable__"

// Toastable PG type OIDs whose Delta type is NOT STRING (numeric -> DECIMAL,
// bytea -> BINARY): a string sentinel cannot land in those columns, so an
// unresolvable 'u' there fails closed instead.
const (
	pgOIDBytea   = 17
	pgOIDNumeric = 1700
)

// json/jsonb OIDs: these columns map to Delta STRING and must carry the JSON
// TEXT verbatim on both CDC paths (review 2226fbf0) — decoding to `any` loses
// information: a jsonb SCALAR ('true'::jsonb, '123'::jsonb) becomes a native
// bool/number that fails Zerobus's STRING type check, a JSON null collapses
// into SQL NULL, and large integers round through float64.
const (
	pgOIDJSON  = 114
	pgOIDJSONB = 3802
)

type changeOp string

const (
	opInsert changeOp = "insert"
	opUpdate changeOp = "update"
	opDelete changeOp = "delete"
)

// decodedChange is one row-level change, stamped with its position in the txn.
type decodedChange struct {
	Op          changeOp
	Schema      string
	Table       string
	CommitLSN   pglogrepl.LSN
	ChangeIndex int
	// New is the post-image (insert/update). Nil for delete.
	New map[string]any
	// Key is the replica-identity key columns (PK by default). Set for
	// update/delete only — inserts carry no key image (recordFromChange reads
	// New for non-deletes; staging a key copy would just duplicate bytes in
	// every insert object).
	Key map[string]any
}

// decodedTxn is a committed transaction's worth of changes, in source order.
type decodedTxn struct {
	CommitLSN pglogrepl.LSN
	EndLSN    pglogrepl.LSN
	Changes   []decodedChange
}

// relationInfo caches a RelationMessage's column metadata + which columns form
// the replica-identity key. Rebuilt whenever a RelationMessage arrives (i.e. per
// reconnect, since pgoutput re-sends relations after START_REPLICATION).
type relationInfo struct {
	schema  string
	table   string
	columns []*pglogrepl.RelationMessageColumn
	keyIdx  []int // indexes into columns that are part of the replica-identity key
}

// pgoutput RelationMessageColumn.Flags: bit 0 set => column is part of the key.
const relColumnFlagKey = 1

// decoder buffers an in-flight transaction and holds the relation cache.
type decoder struct {
	relations map[uint32]*relationInfo
	typeMap   *pgtype.Map
	cur       *decodedTxn // in-flight txn between Begin and Commit
}

func newDecoder() *decoder {
	return &decoder{
		relations: make(map[uint32]*relationInfo),
		typeMap:   pgtype.NewMap(),
	}
}

// inTxn reports whether a transaction is buffered mid-decode (Begin seen, no
// Commit yet). The stager must not confirm keepalive WAL positions mid-txn.
func (d *decoder) inTxn() bool { return d.cur != nil }

// process consumes one logical message. It returns a non-nil *decodedTxn exactly
// once per transaction, on the Commit message. All other messages return nil.
// TRUNCATE/unsupported messages are rejected (fail-closed) — a source-side
// TRUNCATE requires a re-seed.
func (d *decoder) process(msg pglogrepl.Message) (*decodedTxn, error) {
	switch m := msg.(type) {
	case *pglogrepl.RelationMessage:
		d.cacheRelation(m)
		return nil, nil

	case *pglogrepl.BeginMessage:
		d.cur = &decodedTxn{}
		return nil, nil

	case *pglogrepl.InsertMessage:
		return nil, d.appendChange(opInsert, m.RelationID, nil, m.Tuple, false)

	case *pglogrepl.UpdateMessage:
		// OldTupleType 'O' = a FULL old image (REPLICA IDENTITY FULL); 'K' = a
		// key-only image whose non-key columns are genuine NULLs — those must
		// never be coalesced over unchanged-TOAST markers.
		return nil, d.appendChange(opUpdate, m.RelationID, m.OldTuple, m.NewTuple, m.OldTupleType == 'O')

	case *pglogrepl.DeleteMessage:
		return nil, d.appendChange(opDelete, m.RelationID, m.OldTuple, nil, m.OldTupleType == 'O')

	case *pglogrepl.CommitMessage:
		return d.commit(m)

	case *pglogrepl.TruncateMessage:
		return nil, fmt.Errorf("source TRUNCATE reached the slot — not replicable as row changes; fail closed (POST /lakehouse/cdc/stop then /start re-seeds the truncated state)")

	default:
		// Begin/Commit/Relation/DML handled above; Type/Origin/keepalive are
		// benign and ignored.
		return nil, nil
	}
}

func (d *decoder) cacheRelation(m *pglogrepl.RelationMessage) {
	ri := &relationInfo{
		schema:  m.Namespace,
		table:   m.RelationName,
		columns: m.Columns,
	}
	for i, c := range m.Columns {
		if c.Flags&relColumnFlagKey != 0 {
			ri.keyIdx = append(ri.keyIdx, i)
		}
	}
	d.relations[m.RelationID] = ri
}

// appendChange decodes the tuple(s) and appends a change to the in-flight txn.
// commit_lsn/change_index are stamped later, at Commit.
func (d *decoder) appendChange(op changeOp, relID uint32, oldTuple, newTuple *pglogrepl.TupleData, oldFull bool) error {
	if d.cur == nil {
		return fmt.Errorf("%s for relation %d outside a transaction (missing Begin)", op, relID)
	}
	rel, ok := d.relations[relID]
	if !ok {
		return fmt.Errorf("%s for unknown relation %d (no RelationMessage cached)", op, relID)
	}

	ch := decodedChange{Op: op, Schema: rel.schema, Table: rel.table}

	// Decode the old tuple once (a FULL image under REPLICA IDENTITY FULL, or a
	// key-only image when the key changed / on delete); used to coalesce
	// unchanged-TOAST columns (FULL images only) and to derive the key.
	var oldRow map[string]any
	if oldTuple != nil {
		var err error
		oldRow, err = d.tupleToMap(rel, oldTuple)
		if err != nil {
			return fmt.Errorf("decode old tuple for %s.%s: %w", rel.schema, rel.table, err)
		}
	}

	if newTuple != nil {
		newRow, err := d.tupleToMap(rel, newTuple)
		if err != nil {
			return fmt.Errorf("decode new tuple for %s.%s: %w", rel.schema, rel.table, err)
		}
		// Unchanged-TOAST columns ('u') are absent from newRow. When the old
		// tuple is a FULL image (the no-PK tables + cdc_rif_full_tables
		// overrides), coalesce the value from it. On the ordinary PK-table path
		// there is no old image: mark the column with the sentinel and let the
		// dedup view resolve it from the key's history (the Debezium posture).
		if oldFull {
			for k, v := range oldRow {
				if _, present := newRow[k]; !present {
					newRow[k] = v
				}
			}
		}
		for i := range rel.columns {
			name := rel.columns[i].Name
			if _, present := newRow[name]; present {
				continue
			}
			switch rel.columns[i].DataType {
			case pgOIDNumeric, pgOIDBytea:
				return fmt.Errorf("unchanged-TOAST column %s.%s.%s maps to a non-STRING Delta type; the sentinel cannot represent it — add %q to cdc_rif_full_tables and re-run prepare-source",
					rel.schema, rel.table, name, rel.table)
			}
			newRow[name] = cdcUnavailableValue
		}
		ch.New = newRow
		if op == opUpdate {
			// Fallback key for a REPLICA IDENTITY DEFAULT update whose old
			// tuple is omitted (key unchanged) — overwritten below when an old
			// tuple is present.
			ch.Key = keyOf(rel, newRow)
		}
	}
	if op != opInsert {
		// For update/delete the key comes from the old tuple (the replica-identity
		// image). If oldTuple is nil (REPLICA IDENTITY DEFAULT update that didn't
		// change the key), fall back to the new-row key.
		if oldRow != nil {
			if len(rel.keyIdx) > 0 {
				ch.Key = keyOf(rel, oldRow)
			} else {
				// REPLICA IDENTITY FULL: pgoutput flags no key columns but sends
				// the whole old row. Carry it as the key image; the dedup view
				// partitions by the resolved key subset, and a delete tombstone
				// then holds every column.
				ch.Key = oldRow
			}
		}
		if ch.Key == nil {
			return fmt.Errorf("%s on %s.%s has no key image", op, rel.schema, rel.table)
		}
	}

	d.cur.Changes = append(d.cur.Changes, ch)
	return nil
}

func (d *decoder) commit(m *pglogrepl.CommitMessage) (*decodedTxn, error) {
	if d.cur == nil {
		return nil, fmt.Errorf("Commit without a matching Begin")
	}
	txn := d.cur
	txn.CommitLSN = m.CommitLSN
	txn.EndLSN = m.TransactionEndLSN
	for i := range txn.Changes {
		txn.Changes[i].CommitLSN = m.CommitLSN
		txn.Changes[i].ChangeIndex = i
	}
	d.cur = nil
	return txn, nil
}

// tupleToMap decodes a pgoutput tuple into column→Go-value, applying formatValue
// so the representation matches the seed path. Unchanged-TOAST columns ('u') are
// omitted here; appendChange coalesces them from a FULL old image or marks them
// with cdcUnavailableValue.
func (d *decoder) tupleToMap(rel *relationInfo, t *pglogrepl.TupleData) (map[string]any, error) {
	if len(t.Columns) != len(rel.columns) {
		return nil, fmt.Errorf("tuple has %d columns, relation has %d", len(t.Columns), len(rel.columns))
	}
	row := make(map[string]any, len(rel.columns))
	for i, col := range t.Columns {
		name := rel.columns[i].Name
		switch col.DataType {
		case pglogrepl.TupleDataTypeNull:
			row[name] = nil
		case pglogrepl.TupleDataTypeToast:
			// unchanged TOAST — leave absent; resolved by appendChange
			continue
		case pglogrepl.TupleDataTypeText:
			v, err := d.decodeText(rel.columns[i].DataType, col.Data)
			if err != nil {
				return nil, fmt.Errorf("column %q: %w", name, err)
			}
			row[name] = cdcFormatValueOID(v, rel.columns[i].DataType)
		default:
			// binary ('b') not requested for pgoutput text streams
			return nil, fmt.Errorf("column %q: unexpected tuple data kind %q", name, rune(col.DataType))
		}
	}
	return row, nil
}

// decodeText turns a pgoutput text value into a Go value using the column's OID,
// via the same pgtype machinery pgx uses. Falls back to the raw string for OIDs
// the type map doesn't know.
func (d *decoder) decodeText(oid uint32, data []byte) (any, error) {
	// json/jsonb: keep the exact JSON text (see the pgOIDJSON const note) —
	// pgoutput's text value IS the canonical JSON, so no decode round-trip.
	if oid == pgOIDJSON || oid == pgOIDJSONB {
		return string(data), nil
	}
	if t, ok := d.typeMap.TypeForOID(oid); ok {
		v, err := t.Codec.DecodeValue(d.typeMap, oid, pgtype.TextFormatCode, data)
		if err != nil {
			return nil, fmt.Errorf("decode oid %d: %w", oid, err)
		}
		return v, nil
	}
	return string(data), nil
}

// keyOf extracts the replica-identity key columns from a decoded row.
func keyOf(rel *relationInfo, row map[string]any) map[string]any {
	if len(rel.keyIdx) == 0 {
		return nil
	}
	key := make(map[string]any, len(rel.keyIdx))
	for _, idx := range rel.keyIdx {
		name := rel.columns[idx].Name
		key[name] = row[name]
	}
	return key
}
