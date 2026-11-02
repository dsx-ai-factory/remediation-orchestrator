// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

// cdc_record_size.go — keep every raw row under the ingest transport's
// per-record limit.
//
// Zerobus rejects a record larger than its message limit (10 MiB) and the
// SDK surfaces the rejection as a closed stream that looks retryable. The
// applier then fails the same segment on every attempt and replication for
// the whole environment stops behind one row: a single unbounded json/jsonb
// or text value is enough. Every ingest path (streamed change, seed row,
// repair-seed row) therefore passes its record through fitRecord: a record
// over cdc_max_record_bytes is shrunk by replacing its largest droppable
// column values with NULL until it fits, and the drop is reported at ERROR
// with the row's key so an operator can backfill the value from the source.
// Key columns and the _cdc_* metadata are never dropped — the row keeps its
// identity and its position in the dedup order — so the current-state view
// shows NULL for the dropped column rather than a stale value (the view
// treats an explicit NULL as a supplied value; only the TOAST sentinel is
// resolved from history). A record that is still too large with every
// droppable value removed is an error: fail closed, as before.

import (
	"cmp"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
)

// cdcDefaultMaxRecordBytes is the default cdc_max_record_bytes: 9 MiB, under
// Zerobus's 10 MiB per-record limit with headroom for the message framing.
const cdcDefaultMaxRecordBytes = 9 << 20

// oversizedRecord describes a record fitRecord had to shrink.
type oversizedRecord struct {
	bytes   int      // serialized size before shrinking
	dropped []string // columns whose values became NULL, largest first
}

// fitRecord marshals rec; when the payload exceeds maxBytes (> 0) it replaces
// the largest droppable column values with NULL, one at a time, until the
// payload fits. Droppable: present and non-NULL in rec, not a key column, not
// a _cdc_* metadata column. Ties break on the column name so the result is
// deterministic. rec itself is left untouched. The second result is nil when
// nothing was dropped.
func fitRecord(rec map[string]any, keyCols []string, maxBytes int64) ([]byte, *oversizedRecord, error) {
	payload, err := json.Marshal(rec)
	if err != nil {
		return nil, nil, err
	}
	if maxBytes <= 0 || int64(len(payload)) <= maxBytes {
		return payload, nil, nil
	}
	type candidate struct {
		col  string
		size int
	}
	cands := make([]candidate, 0, len(rec))
	for col, v := range rec {
		if v == nil || strings.HasPrefix(col, "_cdc_") || slices.Contains(keyCols, col) {
			continue
		}
		b, merr := json.Marshal(v)
		if merr != nil {
			return nil, nil, merr
		}
		cands = append(cands, candidate{col: col, size: len(b)})
	}
	slices.SortFunc(cands, func(a, b candidate) int {
		if a.size != b.size {
			return cmp.Compare(b.size, a.size) // largest first
		}
		return cmp.Compare(a.col, b.col)
	})
	ov := &oversizedRecord{bytes: len(payload)}
	shrunk := maps.Clone(rec)
	for _, c := range cands {
		shrunk[c.col] = nil
		ov.dropped = append(ov.dropped, c.col)
		if payload, err = json.Marshal(shrunk); err != nil {
			return nil, nil, err
		}
		if int64(len(payload)) <= maxBytes {
			return payload, ov, nil
		}
	}
	return nil, nil, fmt.Errorf("record is %d B with every non-key column value dropped (limit %d B; key columns %v)", len(payload), maxBytes, keyCols)
}

// logOversizedRecord reports a shrunk record at ERROR with what an operator
// needs to backfill the dropped value(s) from the source row: the path that
// saw it (stream, seed, repair-seed), the table, the row's key, its operation
// and the sizes.
func logOversizedRecord(logger *slog.Logger, path, table string, rec map[string]any, keyCols []string, ov *oversizedRecord, maxBytes int64) {
	key := make(map[string]any, len(keyCols))
	for _, k := range keyCols {
		key[k] = rec[k]
	}
	logger.Error("record exceeds the ingest record-size limit; dropped its largest column value(s) — NULL in Delta — to keep the row",
		slog.String("path", path), slog.String("table", table), slog.Any("key", key), slog.Any("op", rec[cdcColOp]),
		slog.Int("bytes", ov.bytes), slog.Int64("limit", maxBytes), slog.Any("dropped", ov.dropped))
}
