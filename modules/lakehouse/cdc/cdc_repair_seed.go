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

// cdc_repair_seed.go — the repair seed's incremental read: only the rows
// whose xmin falls in the xid window (cdc_repair.go) are re-read, scanning the
// heap in ctid ranges so every range is bounded by I/O rather than by how
// many rows match (a keyset chunk with a selective filter could scan the whole
// table before emitting its first row, and a deadline cut with zero rows
// would look exactly like "drained"). Rows are stamped at the repair's
// consistent point like seed rows. Methods on *seeder; nothing in cdc_seed.go
// changes — the full-mode read of a repair is the existing seedTable. The
// replica pinning the ranges rely on (exported snapshot, pin search, lag
// retry, typed errors) is cdc_repair_pin.go.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// seedTableIncremental seeds the rows of p changed inside w, reading the RO
// replica at >= c. Returns the number of rows sent.
func (s *seeder) seedTableIncremental(ctx context.Context, roPool *pgxpool.Pool, c uint64, chunkBudget time.Duration, p *tablePlan, w xidWindow) (int, error) {
	if !w.valid() {
		return 0, fmt.Errorf("no xid window to read %s incrementally", p.srcTable)
	}
	stream, err := s.zb.OpenStream(p.deltaTable)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stream.Close() }()

	// NULL-keyed rows are excluded exactly as the keyset seed and the stream
	// exclude them: they have no identity in the dedup model.
	guards := strings.TrimPrefix(seedChunkWhere(p, false), "WHERE ")
	where := joinNonEmpty(guards, w.predicate("xmin"))

	began := time.Now()
	// The whole table is read under ONE snapshot, imported into every range
	// transaction (pg_export_snapshot / SET TRANSACTION SNAPSHOT, as parallel
	// pg_dump does). Separate per-range snapshots would miss a row whose newer
	// version was written into an already-scanned block while the scan went
	// on: the stream carries that later change, but an unchanged-TOAST
	// sentinel in it would then be resolved from a version Delta never saw.
	// For the same reason a table is never resumed mid-way under a different
	// snapshot: a previous attempt's block progress is reported but the pass
	// starts over, and if the standby cancels the exporting transaction or a
	// range query (recovery conflict) the table starts over under a fresh
	// snapshot — a bounded number of times, then the error propagates. Every
	// read of the table is a numbered pass stamped into the rows' change
	// index, so a later pass (later snapshot) outranks an earlier one in the
	// views and two reads of a key never tie. The stream supersedes both.
	pass := 0
	if nb, rows, prevPass, ok := s.ckpt.loadBlockHWM(ctx, p.srcTable); ok {
		pass = prevPass + 1
		s.logger.Info("seed: previous incremental attempt is discarded — the table is re-read from block 0 under one snapshot",
			slog.String("table", p.srcTable), slog.Int64("reached_block", nb), slog.Int("rows_then", rows), slog.Int("pass", pass))
	}
	count := 0
	// The pass number is persisted before any row of the pass is emitted (see
	// markPassStarted): a retry after a crash never reuses it under another
	// snapshot.
	if merr := s.ckpt.markPassStarted(ctx, p.srcTable, pass); merr != nil {
		return count, merr
	}
	snap, serr := s.exportSeedSnapshot(ctx, roPool, c, p.srcTable)
	if serr != nil {
		return count, serr
	}
	defer func() { snap.end() }()
	// The scan boundary is the relation size as of the exporting transaction:
	// every row version the snapshot can see was written before it, hence
	// inside that size. Blocks appended later hold nothing the snapshot sees.
	blocks := snap.blocks
	rangeBlocks := seedRangeBlocksStart
	restarts := 0
	noDeadline := false // the smallest range was cut: redo it without a deadline so the pass progresses
	// restart replaces the lost snapshot with a fresh one so the pass can
	// start over from block 0; bounded, then the cause propagates.
	restart := func(reached int64, cause error) error {
		if restarts >= seedSnapshotRestarts {
			// The bounded restarts are spent: hand the table to the dispatcher,
			// which reads it in full (repairSeed) instead of failing the seed.
			return &seedRestartsExhaustedError{table: p.srcTable, losses: restarts + 1, cause: cause}
		}
		restarts++
		pass++
		if merr := s.ckpt.markPassStarted(ctx, p.srcTable, pass); merr != nil {
			return merr
		}
		snap.end()
		snap = nil // the deferred end must not touch the released snapshot if the export below fails
		next, xerr := s.exportSeedSnapshot(ctx, roPool, c, p.srcTable)
		if xerr != nil {
			return xerr
		}
		snap = next
		s.logger.Warn("seed: table snapshot lost — re-reading the table from block 0 under a fresh snapshot",
			slog.String("table", p.srcTable), slog.Int64("reached_block", reached), slog.Int("restart", restarts), slog.Int("pass", pass), slog.Any("cause", cause))
		return nil
	}
	for b0 := int64(0); b0 < blocks; {
		b1 := min(b0+rangeBlocks, blocks)
		tx, release, terr := s.beginRangeTx(ctx, roPool, c, snap)
		if terr != nil {
			var lost *seedSnapshotLostError
			if !errors.As(terr, &lost) {
				return count, fmt.Errorf("begin range tx: %w", terr)
			}
			if rerr := restart(b0, terr); rerr != nil {
				return count, rerr
			}
			b0, rangeBlocks, blocks = 0, seedRangeBlocksStart, snap.blocks
			continue
		}
		q := fmt.Sprintf("SELECT * FROM public.%s WHERE ctid >= '(%d,0)'::tid AND ctid < '(%d,0)'::tid AND %s",
			p.srcTable, b0, b1, where)
		rows, qerr := tx.Query(ctx, q)
		var n int
		var cut bool
		var ierr error
		if qerr == nil {
			deadline := time.Now().Add(chunkBudget)
			if noDeadline {
				deadline = time.Time{}
			}
			n, cut, ierr = s.ingestRows(rows, stream, c, pass, deadline)
			rows.Close()
		}
		_ = tx.Rollback(ctx) // read-only; release the snapshot promptly
		release()
		if rerr := errors.Join(qerr, ierr); rerr != nil {
			// A recovery conflict cancels the range query with SQLSTATE 40001
			// — the exporting transaction may still be alive, but the pass's
			// snapshot can no longer be trusted: start over like a lost one.
			if !isRecoveryConflict(rerr) {
				return count, fmt.Errorf("range select: %w", rerr)
			}
			if rerr = restart(b0, rerr); rerr != nil {
				return count, rerr
			}
			b0, rangeBlocks, blocks = 0, seedRangeBlocksStart, snap.blocks
			continue
		}
		if cut {
			// The time budget expired inside the range: shrink and redo it.
			// Rows already sent are re-sent — duplicates the views absorb.
			if rangeBlocks <= seedRangeBlocksMin {
				// Even the smallest range exceeds the budget (wide TOAST rows,
				// a slow ingest): redo it with no deadline rather than for
				// ever. The range is bounded by I/O, and a snapshot the standby
				// cancels meanwhile is handled by the restart above.
				noDeadline = true
				s.logger.Warn("seed: smallest range still cut by the time budget — re-reading it without a deadline",
					slog.String("table", p.srcTable), slog.Int64("from_block", b0), slog.Int64("range_blocks", rangeBlocks))
				continue
			}
			rangeBlocks = nextRangeBlocks(rangeBlocks, true)
			s.logger.Warn("seed: range cut by the time budget — retrying with a smaller range",
				slog.String("table", p.srcTable), slog.Int64("from_block", b0), slog.Int64("range_blocks", rangeBlocks))
			continue
		}
		noDeadline = false
		if ferr := stream.Flush(); ferr != nil {
			return count, fmt.Errorf("flush seed range: %w", ferr)
		}
		count += n
		s.ckpt.saveBlockHWM(ctx, p.srcTable, b1, count, pass)
		if n > 0 {
			s.logger.Info("seeded range", slog.String("table", p.srcTable),
				slog.Int64("from_block", b0), slog.Int64("to_block", b1), slog.Int("rows", n), slog.Int("total", count))
		}
		b0 = b1
		rangeBlocks = nextRangeBlocks(rangeBlocks, false)
	}
	if ferr := stream.Flush(); ferr != nil {
		return count, fmt.Errorf("flush seed stream: %w", ferr)
	}
	s.ckpt.markDone(ctx, p.srcTable, count)
	elapsed := time.Since(began)
	s.logger.Info("seeded table (incremental)", slog.String("table", p.srcTable),
		slog.Int("rows", count), slog.Int64("blocks", blocks), slog.Uint64("xid_lo", uint64(w.Lo)), slog.Int("pass", pass),
		slog.Duration("elapsed", elapsed), slog.Float64("blocks_per_s", float64(blocks)/max(elapsed.Seconds(), 0.001)))
	return count, nil
}

// ingestRows drains rows into stream as seed records stamped at c with the
// read's pass number. cut reports that the deadline expired before the rows
// were exhausted.
func (s *seeder) ingestRows(rows pgx.Rows, stream ingestStream, c uint64, pass int, deadline time.Time) (int, bool, error) {
	fields := rows.FieldDescriptions()
	n := 0
	var flushBytes int64
	for rows.Next() {
		vals, verr := rows.Values()
		if verr != nil {
			return n, false, fmt.Errorf("read seed row: %w", verr)
		}
		rawVals := rows.RawValues()
		src := make(map[string]any, len(fields))
		for i, f := range fields {
			if f.DataTypeOID == pgOIDJSON || f.DataTypeOID == pgOIDJSONB {
				src[f.Name] = jsonWireText(rawVals[i], f.Format, f.DataTypeOID)
				continue
			}
			src[f.Name] = cdcFormatValueOID(vals[i], f.DataTypeOID)
		}
		payload, merr := json.Marshal(recordFromSeedPass(src, c, pass))
		if merr != nil {
			return n, false, fmt.Errorf("marshal seed row: %w", merr)
		}
		if _, ierr := stream.IngestRecordOffset(string(payload)); ierr != nil {
			return n, false, fmt.Errorf("ingest seed row: %w", ierr)
		}
		n++
		flushBytes += int64(len(payload))
		if s.maxFlushBytes > 0 && flushBytes >= s.maxFlushBytes {
			if ferr := stream.Flush(); ferr != nil {
				return n, false, fmt.Errorf("flush seed bytes: %w", ferr)
			}
			flushBytes = 0
		}
		if !deadline.IsZero() && time.Now().After(deadline) {
			return n, true, rows.Err()
		}
	}
	return n, false, rows.Err()
}

// seedPassIndexBase puts every repair pass's change index below any stream
// change index (which starts at 0): pass p is stamped p - 2^30.
const seedPassIndexBase = 1 << 30

// recordFromSeedPass is recordFromSeed (cdc_record.go) with the read's pass
// number folded into the change index, below every stream index: within the
// same commit LSN the views order by change index, so a stream change at
// exactly C (index >= 0) always outranks a seed row at C — which is right,
// the stream carries the change's result while the seed row may predate it
// — and a table re-read under a later snapshot (a restarted pass, p+1) still
// outranks the earlier read's rows for the same key instead of tying with
// them. The historical full seed (recordFromSeed) keeps index 0 and relies
// on the views' is_seed tie-break; the repair passes never tie.
func recordFromSeedPass(row map[string]any, c uint64, pass int) map[string]any {
	rec := recordFromSeed(row, c)
	rec[cdcColChangeIndex] = pass - seedPassIndexBase
	return rec
}

// joinNonEmpty joins the non-blank SQL conditions with AND.
func joinNonEmpty(parts ...string) string {
	out := parts[:0]
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " AND ")
}
