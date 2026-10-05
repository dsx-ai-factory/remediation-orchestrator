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

// cdc_seed.go — the seed: read every in-scope table off the RO replica and write
// its rows to Delta as seed rows stamped at the consistent point C (= SlotLSN).
//
// Read semantics: the seed reads the RO replica (cdc_read_only_connection_string)
// after it has replayed to >= C (the manager gates on that). PK-keyed tables are
// read in KEYSET-PAGINATED CHUNKS, each in its own short REPEATABLE READ
// transaction cut on a time budget so no single snapshot outlives the standby's
// max_standby_streaming_delay (a long snapshot would be canceled by a recovery
// conflict). Non-PK tables (unique-keyed, singleton) are read in a single
// REPEATABLE READ snapshot — they cannot be keyset-paginated without a stable
// ordered key. Chunks may snapshot at different LSNs C' >= C; that is correct
// under the dedup views — every change after C also flows through the stream (the
// slot exists before any seed read), seed rows carry commit_lsn = C and sort BELOW
// stream rows for the same key, so the (C, C'] overlap is absorbed. Re-running the
// seed only adds duplicates the views already absorb.
//
// Restart resume: per-table done markers and per-chunk high-water marks
// (cdc_seed_ckpt.go, stored in the run's namespace) let a restarted seed
// activity skip finished tables and resume an in-progress table after its
// last flushed chunk, instead of re-seeding everything from row 0. Strictly
// fail-open — any missing/invalid checkpoint state degrades to the full
// re-seed the previous paragraph already proves correct.

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pglogrepl"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// seedChunkBudgetMargin: headroom subtracted from max_standby_streaming_delay
	// to derive the per-chunk time budget. Keeps each REPEATABLE READ snapshot
	// safely clear of a recovery conflict on the hot standby.
	seedChunkBudgetMargin = 30 * time.Second
	// seedChunkBudgetFloor: minimum per-chunk budget after subtracting the margin
	// (guards against misconfigured standbys with very low delay settings).
	seedChunkBudgetFloor = 30 * time.Second
	// seedChunkMaxRows bounds each keyset chunk's query with LIMIT. The time
	// budget below cuts ingest client-side only — without a LIMIT the server
	// still streams the whole remaining table and rows.Close() must drain it,
	// keeping the snapshot open past the budget and making each chunk O(rest).
	seedChunkMaxRows = 100_000
	// seedChunkBudgetDefault: used when max_standby_streaming_delay = -1 (wait
	// indefinitely — no conflict resolution). Matches the production setting of
	// 300 s minus the margin.
	seedChunkBudgetDefault = 270 * time.Second
)

type seeder struct {
	zb            *zerobusClient
	logger        *slog.Logger
	maxFlushBytes int64 // if > 0, flush the Zerobus stream after every maxFlushBytes of ingested JSON within a read
	// systemID is the source cluster's identity from the manifest; every seed
	// snapshot asserts it (beginAssertedSeedTx). Empty for legacy manifests
	// written before the identity was recorded — the compare is then skipped.
	systemID string
	// ckpt persists per-table done markers + per-chunk high-water marks in the
	// run's namespace so a restarted seed activity RESUMES instead of
	// re-reading every table from row 0 (cdc_seed_ckpt.go). nil disables
	// checkpointing; all its methods are nil-safe and FAIL-OPEN — checkpoints
	// are a resume optimization only, correctness rests on the dedup views.
	ckpt *seedCheckpointer
}

// beginAssertedSeedTx pins ONE pooled connection, asserts ON THAT CONNECTION
// that it is a standby of the RIGHT cluster already replayed past C, and only
// then opens the REPEATABLE READ snapshot. Because replay is monotonic per
// instance and the snapshot postdates the check on the same backend, the
// snapshot provably contains every commit ≤ C. This closes the gap the
// manager's one-time gate cannot (review threads C3/162f2d14): with a
// load-balanced RO endpoint, an individual chunk could land on a lagging —
// or entirely foreign — replica the gate never inspected, silently dropping
// commits in (snapshot, C]. Callers must invoke release after finishing
// (rollback first).
func (s *seeder) beginAssertedSeedTx(ctx context.Context, roPool *pgxpool.Pool, c uint64) (pgx.Tx, func(), error) {
	conn, err := roPool.Acquire(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("acquire seed connection: %w", err)
	}
	var inRecovery, caughtUp bool
	var sysID string
	if qerr := conn.QueryRow(ctx,
		`SELECT pg_is_in_recovery(),
		        (SELECT system_identifier::text FROM pg_control_system()),
		        coalesce(pg_last_wal_replay_lsn() >= $1::pg_lsn, false)`,
		pglogrepl.LSN(c).String()).Scan(&inRecovery, &sysID, &caughtUp); qerr != nil {
		conn.Release()
		return nil, nil, fmt.Errorf("assert seed snapshot preconditions: %w", qerr)
	}
	if !inRecovery {
		conn.Release()
		return nil, nil, fmt.Errorf("seed connection is not a standby (pg_is_in_recovery=false); refusing to seed off a primary at C=%s", pglogrepl.LSN(c))
	}
	if s.systemID != "" && sysID != s.systemID {
		conn.Release()
		return nil, nil, fmt.Errorf("seed connection belongs to cluster %s but the manifest records %s — RO DSN points at a different PostgreSQL cluster; refusing", sysID, s.systemID)
	}
	if !caughtUp {
		conn.Release()
		return nil, nil, fmt.Errorf("seed connection has not replayed past C=%s yet; retrying keeps the seed consistent", pglogrepl.LSN(c))
	}
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		conn.Release()
		return nil, nil, fmt.Errorf("begin seed tx: %w", err)
	}
	return tx, conn.Release, nil
}

// runAll seeds every table in plans by reading roPool (the RO replica).
// The Delta tables must already exist + be granted (the controller pre-creates
// them before the seed so the Zerobus streams authorize). Returns total rows.
func (s *seeder) runAll(ctx context.Context, roPool *pgxpool.Pool, c uint64, plans []*tablePlan) (int, error) {
	budget, err := queryChunkBudget(ctx, roPool)
	if err != nil {
		return 0, err
	}
	s.logger.Info("seed chunk budget", slog.Duration("budget", budget))
	// Resume: skip tables a previous attempt of THIS RUN already finished
	// (their rows are durably in Zerobus behind a .done marker). A fresh run
	// has a fresh namespace, so done is empty by construction there.
	done := s.ckpt.doneTables(ctx)
	todo := seedPlansToRun(plans, done)
	if skipped := len(plans) - len(todo); skipped > 0 {
		s.logger.Info("seed: resuming — skipping tables already seeded in this run",
			slog.Int("skipped", skipped), slog.Int("remaining", len(todo)))
	}
	total := 0
	for _, p := range todo {
		n, err := s.seedTable(ctx, roPool, c, budget, p)
		if err != nil {
			return total, fmt.Errorf("seed %s: %w", p.srcTable, err)
		}
		total += n
	}
	s.logger.Info("seed complete (all tables)", slog.Int("tables", len(plans)), slog.Int("rows", total), slog.Uint64("C", c))
	return total, nil
}

// queryChunkBudget reads max_standby_streaming_delay from the RO replica and
// returns the per-chunk time budget (delay minus seedChunkBudgetMargin, floored
// at seedChunkBudgetFloor). A delay of -1 (wait indefinitely) falls back to
// seedChunkBudgetDefault.
func queryChunkBudget(ctx context.Context, roPool *pgxpool.Pool) (time.Duration, error) {
	var ms int64
	if err := roPool.QueryRow(ctx,
		"SELECT setting::bigint FROM pg_settings WHERE name = 'max_standby_streaming_delay'").Scan(&ms); err != nil {
		return 0, fmt.Errorf("query max_standby_streaming_delay: %w", err)
	}
	if ms < 0 {
		return seedChunkBudgetDefault, nil
	}
	budget := time.Duration(ms)*time.Millisecond - seedChunkBudgetMargin
	if budget < seedChunkBudgetFloor {
		budget = seedChunkBudgetFloor
	}
	return budget, nil
}

// seedTable seeds one table: keyset-paginated REPEATABLE READ chunks for every
// keyed table (PK or unique-index; each chunk cut by chunkBudget), or a single
// snapshot for singletons. chunkBudget is the per-chunk time cut derived from
// max_standby_streaming_delay.
func (s *seeder) seedTable(ctx context.Context, roPool *pgxpool.Pool, c uint64, chunkBudget time.Duration, p *tablePlan) (int, error) {
	chunked := seedIsChunked(p)

	stream, err := s.zb.OpenStream(p.deltaTable)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stream.Close() }()

	// ingest drains rows into the stream; when keyCols is set it also returns the
	// last row's raw key tuple (for the next keyset chunk) and cuts at the deadline.
	// When s.maxFlushBytes > 0 the stream is flushed every maxFlushBytes of JSON so
	// SDK memory is bounded even within a long time-budget window.
	ingest := func(rows pgx.Rows, keyCols []string, deadline time.Time) (int, []any, error) {
		fields := rows.FieldDescriptions()
		var keyIdx []int
		if len(keyCols) > 0 {
			keyIdx = make([]int, len(keyCols))
			for j, kc := range keyCols {
				keyIdx[j] = -1
				for i, f := range fields {
					if f.Name == kc {
						keyIdx[j] = i
						break
					}
				}
			}
		}
		n := 0
		var lastKey []any
		var flushBytes int64
		for rows.Next() {
			vals, verr := rows.Values()
			if verr != nil {
				return n, lastKey, fmt.Errorf("read seed row: %w", verr)
			}
			rawVals := rows.RawValues()
			src := make(map[string]any, len(fields))
			for i, f := range fields {
				// json/jsonb: take the wire text verbatim (review 2226fbf0) —
				// Values() decodes to any, losing scalars/JSON-null/precision.
				if f.DataTypeOID == pgOIDJSON || f.DataTypeOID == pgOIDJSONB {
					src[f.Name] = jsonWireText(rawVals[i], f.Format, f.DataTypeOID)
					continue
				}
				src[f.Name] = cdcFormatValueOID(vals[i], f.DataTypeOID)
			}
			rec := recordFromSeed(src, c)
			payload, merr := json.Marshal(rec)
			if merr != nil {
				return n, lastKey, fmt.Errorf("marshal seed row: %w", merr)
			}
			if _, ierr := stream.IngestRecordOffset(string(payload)); ierr != nil {
				return n, lastKey, fmt.Errorf("ingest seed row: %w", ierr)
			}
			if keyIdx != nil {
				lastKey = make([]any, len(keyIdx))
				for j, idx := range keyIdx {
					lastKey[j] = vals[idx]
				}
			}
			n++
			flushBytes += int64(len(payload))
			if s.maxFlushBytes > 0 && flushBytes >= s.maxFlushBytes {
				if ferr := stream.Flush(); ferr != nil {
					return n, lastKey, fmt.Errorf("flush seed bytes: %w", ferr)
				}
				flushBytes = 0
			}
			if !deadline.IsZero() && time.Now().After(deadline) {
				break
			}
		}
		return n, lastKey, rows.Err()
	}

	count := 0
	if chunked {
		if skipped, serr := seedCountNullKeyRows(ctx, roPool, p); serr != nil {
			return 0, fmt.Errorf("count NULL-key rows of %s: %w", p.srcTable, serr)
		} else if skipped > 0 {
			s.logger.Warn("seed: skipping rows with NULL dedup-key columns (no identity in the key model — they cannot be represented in Delta without collapsing)",
				slog.String("table", p.srcTable), slog.Int64("skipped", skipped), slog.Any("nullable_key_cols", p.nullableKeyCols))
		}
		orderBy := seedJoinIdents(p.keyCols)
		var last []any
		// Resume mid-table: if a previous attempt of this run checkpointed a
		// flushed chunk boundary, restart the keyset scan strictly AFTER it —
		// the cursor slots into the same keyset predicate the in-memory loop
		// uses, so earlier chunks are never re-read. Fail-open: no/invalid hwm
		// (ok=false) seeds from row 0, exactly the pre-checkpoint behavior.
		if cur, rows, ok := s.ckpt.loadHWM(ctx, p); ok {
			last = cur
			count = rows
			s.logger.Info("seed: resuming table after checkpointed boundary",
				slog.String("table", p.srcTable), slog.Int("rows_already_flushed", rows))
		}
		for {
			tx, release, terr := s.beginAssertedSeedTx(ctx, roPool, c)
			if terr != nil {
				return count, fmt.Errorf("begin chunk tx: %w", terr)
			}
			where := seedChunkWhere(p, last != nil)
			var args []any
			if last != nil {
				args = last
			}
			q := fmt.Sprintf("SELECT * FROM public.%s %s ORDER BY %s LIMIT %d", p.srcTable, where, orderBy, seedChunkMaxRows)
			rows, qerr := tx.Query(ctx, q, args...)
			if qerr != nil {
				_ = tx.Rollback(ctx)
				release()
				return count, fmt.Errorf("chunk select: %w", qerr)
			}
			n, lastKey, ierr := ingest(rows, p.keyCols, time.Now().Add(chunkBudget))
			rows.Close()
			_ = tx.Rollback(ctx) // read-only; release the snapshot promptly
			release()
			if ierr != nil {
				return count, ierr
			}
			count += n
			if n == 0 {
				break // drained
			}
			if ferr := stream.Flush(); ferr != nil {
				return count, fmt.Errorf("flush seed chunk: %w", ferr)
			}
			last = lastKey
			// Checkpoint the boundary only now — AFTER the flush returned — so
			// the hwm never points past data that is not durably in Zerobus.
			// One tiny PUT per chunk (~23 s of reading at events scale): noise.
			s.ckpt.saveHWM(ctx, p, last, count)
			s.logger.Info("seeded chunk", slog.String("table", p.srcTable), slog.Int("chunk_rows", n), slog.Int("total", count))
		}
	} else {
		// Singleton path (no key at all, e.g. db_version): one-row tables,
		// a single snapshot read with no pagination or budget needed.
		tx, release, terr := s.beginAssertedSeedTx(ctx, roPool, c)
		if terr != nil {
			return 0, fmt.Errorf("begin seed tx: %w", terr)
		}
		rows, qerr := tx.Query(ctx, fmt.Sprintf("SELECT * FROM public.%s", p.srcTable))
		if qerr != nil {
			_ = tx.Rollback(ctx)
			release()
			return 0, fmt.Errorf("seed select: %w", qerr)
		}
		n, _, ierr := ingest(rows, nil, time.Time{})
		rows.Close()
		_ = tx.Rollback(ctx)
		release()
		if ierr != nil {
			return n, ierr
		}
		count = n
	}

	if err := stream.Flush(); err != nil {
		return count, fmt.Errorf("flush seed stream: %w", err)
	}
	// The table is fully flushed — mark it done so a restarted attempt of this
	// run skips it entirely (best-effort; a lost marker only re-seeds one table).
	s.ckpt.markDone(ctx, p.srcTable, count)
	if count > 0 {
		s.logger.Info("seeded table", slog.String("table", p.srcTable),
			slog.Int("rows", count), slog.Bool("chunked", chunked))
	}
	return count, nil
}

// seedIsChunked reports whether a table is read in keyset-paginated chunks:
// every keyed table (PK or unique-index) — the key is ordered and unique, so
// it paginates. Only singletons (no key at all) take the single-snapshot path.
// For unique keys with nullable columns the chunk queries carry explicit
// IS NOT NULL guards (seedChunkWhere): the keyset predicate's row-value
// comparison is UNKNOWN for NULL components, which would otherwise exclude
// NULL-keyed rows inconsistently (chunk-boundary-dependent) and could poison
// the cursor — an explicit filter makes the exclusion deterministic, and the
// skipped rows are counted and warned (they have no identity in the dedup
// model; see tablePlan.nullableKeyCols).
func seedIsChunked(p *tablePlan) bool {
	return len(p.keyCols) > 0
}

// seedChunkWhere builds the chunk query's WHERE clause: NULL-guards for
// nullable key columns, plus the keyset cursor predicate after chunk one.
func seedChunkWhere(p *tablePlan, withCursor bool) string {
	var conds []string
	for _, col := range p.nullableKeyCols {
		conds = append(conds, seedQuoteIdent(col)+" IS NOT NULL")
	}
	if withCursor {
		conds = append(conds, seedKeysetPredicate(p.keyCols))
	}
	if len(conds) == 0 {
		return ""
	}
	return "WHERE " + strings.Join(conds, " AND ")
}

// seedCountNullKeyRows counts the rows a NULL-guarded seed will skip.
func seedCountNullKeyRows(ctx context.Context, roPool *pgxpool.Pool, p *tablePlan) (int64, error) {
	if len(p.nullableKeyCols) == 0 {
		return 0, nil
	}
	conds := make([]string, len(p.nullableKeyCols))
	for i, col := range p.nullableKeyCols {
		conds[i] = seedQuoteIdent(col) + " IS NULL"
	}
	var n int64
	err := roPool.QueryRow(ctx,
		fmt.Sprintf("SELECT count(*) FROM public.%s WHERE %s", p.srcTable, strings.Join(conds, " OR "))).Scan(&n)
	return n, err
}

// seedQuoteIdent double-quotes a SQL identifier.
func seedQuoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// seedJoinIdents quotes + comma-joins identifiers (for ORDER BY / row-value lists).
func seedJoinIdents(cols []string) string {
	q := make([]string, len(cols))
	for i, c := range cols {
		q[i] = seedQuoteIdent(c)
	}
	return strings.Join(q, ", ")
}

// seedKeysetPredicate builds the keyset-pagination WHERE clause: `k > $1` for a
// single-column key, or row-value `(a,b) > ($1,$2)` for a composite key.
func seedKeysetPredicate(cols []string) string {
	if len(cols) == 1 {
		return seedQuoteIdent(cols[0]) + " > $1"
	}
	ph := make([]string, len(cols))
	for i := range cols {
		ph[i] = fmt.Sprintf("$%d", i+1)
	}
	return "(" + seedJoinIdents(cols) + ") > (" + strings.Join(ph, ", ") + ")"
}
