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

// cdc_repair.go — repairing a lost replication slot in place, the pure half:
// the xid watermark the watchdog keeps, the window the repair seed reads, the
// per-table seed modes and the manifest helpers. The feature is OFF unless
// cdc_repair_enabled is set; every hook in the existing pipeline checks that
// flag (or a manifest field only a repair writes), so a deployment without
// the flag behaves exactly as before. The other halves:
//
//   cdc_repair_record.go   — the stopped-run record the manager's self-stop leaves
//   cdc_repair_control.go  — the controller steps (begin, cleanup, repair seed)
//   cdc_repair_seed.go     — the incremental read
//   cdc_repair_ckpt.go     — block-range seed checkpoints
//   cdc_repair_workflow.go — the lakehouse/cdc_repair workflow, its activities
//                            and POST /lakehouse/cdc/repair
//
// Why a repair and not a resume: PostgreSQL anchors a new logical slot at the
// current WAL position, and once the old slot is gone the WAL it retained and
// the catalog horizon needed to decode it are gone with it. The gap between
// the old slot's last confirmed position and the new slot's consistent point
// cannot be replayed — but it can be re-read. Every row version carries the
// xid of the transaction that wrote it (the xmin system column). While the
// slot is healthy the watchdog publishes a watermark: a xid below which every
// transaction is known to be durably staged. After a loss the repair seed
// re-reads the rows whose xmin is at or after that watermark and stamps them
// at the new consistent point like seed rows, which recovers every insert and
// update made while the slot was missing.
//
// Deletes are NOT recovered: a deleted row leaves nothing to re-read, so a
// row deleted on the source while the slot was missing can stay visible in
// Delta after the repair. That is the accepted cost of this repair; a fresh
// bootstrap (POST /start, which truncates the raw tables) remains the way to
// clear such rows.
//
// Tables that cannot be read incrementally — no key, no usable watermark,
// created by this repair's prepare step, or not a plain heap (partitioned or
// inheritance parents have no ctid ranges of their own) — are re-seeded in
// full at the new consistent point WITHOUT truncating the raw Delta table:
// the newer seed rows outrank everything older in the dedup views, so Delta
// stays queryable throughout.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pglogrepl"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// xidWatermarkKey is the object in the run's change-log namespace that
	// the watchdog tick refreshes while the slot is healthy and the repair
	// seed reads after a loss. Run-namespaced on purpose: a fresh bootstrap
	// starts without one, a repair keeps the run and the watermark.
	xidWatermarkKey = "xid_watermark"

	xidModulus = uint64(1) << 32

	// Incremental seeds scan the heap in ctid ranges (TID range scans), so a
	// range is bounded by I/O rather than by how many rows match the xid
	// window. The range halves whenever the chunk time budget cuts it short
	// and grows back afterwards.
	seedRangeBlocksStart int64 = 65536 // 512 MiB at the default 8 KiB block
	seedRangeBlocksMin   int64 = 1024  // 8 MiB

	// xidWatermarkRefreshTimeout bounds the watermark refresh inside the
	// watchdog tick activity: it is best-effort and must never hold the tick.
	xidWatermarkRefreshTimeout = 10 * time.Second
)

// --- xid watermark ---------------------------------------------------------------

// xidWatermark is what the watchdog keeps in the run namespace while the
// slot is healthy, in two stages. Each tick records a CANDIDATE: the oldest
// transaction still in progress on the primary (a snapshot's xmin) together
// with the WAL insert position read right after that snapshot. Every
// transaction with a xid below that xmin had finished before the snapshot,
// so if it committed its commit record lies below that WAL position. The
// candidate is PUBLISHED once the slot's confirmed_flush_lsn has passed its
// WAL position: from then on every transaction below the xmin is durably
// staged, and anything the stager may still miss has a xid at or after it.
// A published watermark is therefore a lower bound on the xid of every
// transaction whose changes might not be in the change-log — exactly what a
// repair has to re-read. It never advances once the slot is lost.
type xidWatermark struct {
	// Xmin is the published watermark folded to 32 bits like a tuple's xmin
	// (0 = none published yet); Xmin8 is the same id with its epoch (xid8),
	// so a repair can tell how far the cluster's counter has moved since
	// (the modulo comparison only works within half the id space).
	Xmin         uint32 `json:"xmin"`
	Xmin8        uint64 `json:"xmin8,omitempty"`
	ConfirmedLSN string `json:"confirmed_lsn"` // slot position that made it safe
	At           string `json:"at"`
	// Candidate waits for the slot to confirm past its WAL position. It is
	// kept, not replaced, until then: a stager lagging by more than one tick
	// still publishes, just later.
	Candidate *xidWatermarkCandidate `json:"candidate,omitempty"`
}

type xidWatermarkCandidate struct {
	Xmin  uint32 `json:"xmin"`
	Xmin8 uint64 `json:"xmin8,omitempty"`
	WAL   string `json:"wal"`
	At    string `json:"at"`
}

// advanceXidWatermark applies one watchdog tick to the stored watermark:
// xmin8 (the snapshot's xmin as a full xid8) and wal were read in that order
// on the primary, confirmed is the slot's confirmed_flush_lsn now. Pure; the
// caller persists the result.
func advanceXidWatermark(prev *xidWatermark, xmin8 uint64, wal, confirmed uint64, now time.Time) xidWatermark {
	out := xidWatermark{}
	if prev != nil {
		out = *prev
	}
	ts := now.UTC().Format(time.RFC3339)
	if out.Candidate != nil {
		cw, perr := pglogrepl.ParseLSN(out.Candidate.WAL)
		if perr == nil && confirmed < uint64(cw) {
			return out // staging has not reached the candidate's point yet; keep waiting
		}
		if perr == nil {
			out.Xmin = out.Candidate.Xmin
			out.Xmin8 = out.Candidate.Xmin8
			out.ConfirmedLSN = pglogrepl.LSN(confirmed).String()
			out.At = ts
		}
	}
	out.Candidate = &xidWatermarkCandidate{Xmin: uint32(xmin8 % xidModulus), Xmin8: xmin8, WAL: pglogrepl.LSN(wal).String(), At: ts}
	return out
}

// xidWatermarkMaxAge is how far the cluster's xid counter may have moved past
// the watermark before the modulo-2^32 comparison stops telling old versions
// from new ones: half the id space. A stopped run can wait weeks for its
// repair while the counter moves on.
const xidWatermarkMaxAge = xidModulus / 2

// repairWindow derives the repair seed's window from the published watermark,
// or says why there is none: no watermark, one recorded without its full id,
// one ahead of the cluster's counter, or one older than xidWatermarkMaxAge
// (next8 is the cluster's next xid now). Pure.
func repairWindow(wm *xidWatermark, next8 uint64) (xidWindow, string) {
	switch {
	case wm == nil || wm.Xmin == 0:
		return xidWindow{}, "no published xid watermark"
	case wm.Xmin8 == 0:
		return xidWindow{}, "watermark was recorded without its full transaction id"
	case next8 < wm.Xmin8:
		return xidWindow{}, fmt.Sprintf("watermark xid %d is ahead of the cluster's next xid %d", wm.Xmin8, next8)
	case next8-wm.Xmin8 >= xidWatermarkMaxAge:
		return xidWindow{}, fmt.Sprintf("watermark is %d transaction ids old (limit %d)", next8-wm.Xmin8, xidWatermarkMaxAge)
	}
	return xidWindow{Lo: wm.Xmin}, ""
}

func readXidWatermark(ctx context.Context, cl changeLog) (*xidWatermark, error) {
	data, err := cl.Read(ctx, xidWatermarkKey)
	if err != nil {
		if errors.Is(err, errChangeLogKeyNotFound) {
			return nil, nil
		}
		return nil, err
	}
	var wm xidWatermark
	if jerr := json.Unmarshal(data, &wm); jerr != nil {
		return nil, fmt.Errorf("parse %s: %w", xidWatermarkKey, jerr)
	}
	return &wm, nil
}

func writeXidWatermark(ctx context.Context, cl changeLog, wm xidWatermark) error {
	data, err := json.Marshal(wm)
	if err != nil {
		return err
	}
	return cl.Put(ctx, xidWatermarkKey, data)
}

// queryOldestRunningXid8 returns the xmin of a fresh snapshot on pool as a
// full xid8 (with its epoch); callers fold it to 32 bits where a tuple's xmin
// is compared.
func queryOldestRunningXid8(ctx context.Context, pool *pgxpool.Pool) (uint64, error) {
	var x int64
	if err := pool.QueryRow(ctx, "SELECT pg_snapshot_xmin(pg_current_snapshot())::text::bigint").Scan(&x); err != nil {
		return 0, fmt.Errorf("query snapshot xmin: %w", err)
	}
	return uint64(x), nil
}

// queryNextXid8 returns the next transaction id the cluster will assign, as a
// full xid8, without assigning one (a snapshot's xmax).
func queryNextXid8(ctx context.Context, pool *pgxpool.Pool) (uint64, error) {
	var x int64
	if err := pool.QueryRow(ctx, "SELECT pg_snapshot_xmax(pg_current_snapshot())::text::bigint").Scan(&x); err != nil {
		return 0, fmt.Errorf("query snapshot xmax: %w", err)
	}
	return uint64(x), nil
}

// queryCurrentWALLSN returns the WAL INSERT position on the primary. Read it
// AFTER queryOldestRunningXid8: a transaction that had finished before that
// snapshot then has its commit record below this position. The insert
// position rather than the write position: with asynchronous commit a
// transaction is visible (and gone from the snapshot) while its commit record
// is still in the WAL buffers, above pg_current_wal_lsn().
func queryCurrentWALLSN(ctx context.Context, pool *pgxpool.Pool) (uint64, error) {
	var s string
	if err := pool.QueryRow(ctx, "SELECT pg_current_wal_insert_lsn()::text").Scan(&s); err != nil {
		return 0, fmt.Errorf("query current wal lsn: %w", err)
	}
	lsn, err := pglogrepl.ParseLSN(s)
	if err != nil {
		return 0, fmt.Errorf("parse current wal lsn %q: %w", s, err)
	}
	return uint64(lsn), nil
}

// refreshXidWatermark advances the run's xid watermark by one watchdog tick
// while the slot is alive and valid; it never advances once the slot is lost
// — the watermark has to predate the loss. Best-effort under its own short
// deadline: a failure is logged and swallowed (the consequence is that a
// repair after a later slot loss re-seeds in full, or from an older
// watermark), never surfaced to the tick or the manager. Called from the
// watchdog tick activity only when cdc_repair_enabled is set.
func (mod *Service) refreshXidWatermark(ctx context.Context, pool *pgxpool.Pool, wd *cdcWatchdog) {
	ctx, cancel := context.WithTimeout(ctx, xidWatermarkRefreshTimeout)
	defer cancel()
	if err := mod.advanceStoredXidWatermark(ctx, pool, wd); err != nil {
		mod.logger.Warn("cdc watchdog: xid watermark not refreshed — a repair after a slot loss would re-seed from an older watermark or in full",
			slog.Any("err", err))
	}
}

func (mod *Service) advanceStoredXidWatermark(ctx context.Context, pool *pgxpool.Pool, wd *cdcWatchdog) error {
	obs, err := wd.observe(ctx, pool)
	if err != nil {
		return fmt.Errorf("observe slot: %w", err)
	}
	if !obs.exists || obs.walStatus == "lost" {
		return nil // nothing to record; the manager's probe handles the loss
	}
	// Snapshot first, WAL position second (see queryCurrentWALLSN).
	xmin8, err := queryOldestRunningXid8(ctx, pool)
	if err != nil {
		return err
	}
	wal, err := queryCurrentWALLSN(ctx, pool)
	if err != nil {
		return err
	}
	cs, err := newCDCStore(ctx, mod.cfg)
	if err != nil {
		return fmt.Errorf("state store: %w", err)
	}
	defer func() { _ = cs.close() }()
	m, err := readManifest(ctx, cs)
	if err != nil {
		return fmt.Errorf("read manifest: %w", err)
	}
	if m == nil || m.RunID == "" {
		return nil
	}
	cl, err := cs.changeLogFor(m.RunID)
	if err != nil {
		return fmt.Errorf("change-log %s: %w", m.RunID, err)
	}
	prev, err := readXidWatermark(ctx, cl)
	if err != nil {
		return err
	}
	if err = writeXidWatermark(ctx, cl, advanceXidWatermark(prev, xmin8, wal, obs.confirmed, time.Now())); err != nil {
		return fmt.Errorf("write xid watermark: %w", err)
	}
	return nil
}

// --- xid window and seed modes -------------------------------------------------

// xidWindow is the open-ended set of 32-bit xids at or after Lo. Transaction
// ids wrap, so membership is decided modulo 2^32: a xid is inside when it lies
// in the half of the id space that starts at Lo. Lo = 0 is no window.
type xidWindow struct {
	Lo uint32
}

func (w xidWindow) valid() bool { return w.Lo != 0 }

// predicate renders the window as SQL over a 32-bit xid column (xmin; read as
// text then bigint, xid having no integer cast). There is deliberately no
// upper bound: a key inserted during the gap and updated again before the
// seed read it has only one visible version, the later one, and a bound
// would skip it; the stream carries that later update too, but an
// unchanged-TOAST sentinel in it can only be resolved from an earlier version
// of the key, which Delta would then never have. Versions written after the
// new slot's point are also streamed; the LSN-ordered dedup absorbs the
// overlap. Frozen tuples keep their raw xmin, so on a cluster whose xid
// counter is more than 2^31 ids past an old row's xmin that row wraps into
// the "after" half and is re-read needlessly — correct data, extra I/O, a
// cost proportional to the table's age rather than to the gap.
func (w xidWindow) predicate(col string) string {
	return fmt.Sprintf("(((%s::text::bigint - %d + %d) %% %d) < %d)", col, w.Lo, xidModulus, xidModulus, xidModulus/2)
}

type seedMode string

const (
	seedModeFull        seedMode = "full"
	seedModeIncremental seedMode = "incremental"
	// seedModeFullFallback: the incremental pass was abandoned after the
	// bounded snapshot restarts and the table was read in full instead
	// (repairSeed); distinct from the planned full mode so the manifest's
	// last_repair_modes tells them apart.
	seedModeFullFallback seedMode = "full-fallback"
)

// repairModes decides how the repair seed reads each table. Incremental needs
// a key (the dedup view of a table without one keeps only its latest row, so
// a partial read would be a partial table), a usable xid window, and a raw
// table that still holds the previous seed and is a plain heap: forceFull
// names the tables created by this repair's prepare step (empty, so read in
// full) and the ones that are not plain heaps (queryNonPlainTables).
func repairModes(plans []*tablePlan, haveWindow bool, forceFull map[string]bool) map[string]seedMode {
	modes := make(map[string]seedMode, len(plans))
	for _, p := range plans {
		switch {
		case !haveWindow, forceFull[p.srcTable], len(p.keyCols) == 0:
			modes[p.srcTable] = seedModeFull
		default:
			modes[p.srcTable] = seedModeIncremental
		}
	}
	return modes
}

// queryNonPlainTables returns the in-scope tables that cannot be scanned in
// ctid ranges: a partitioned parent (relkind 'p') has no storage of its own,
// so a TID range scan of it returns nothing and the pass would silently skip
// every partition; an inheritance parent (relhassubclass) interleaves its
// children's rows, whose ctids belong to other relations. Such tables are
// read in full, where SELECT * covers the children exactly as the original
// seed did.
func queryNonPlainTables(ctx context.Context, pool *pgxpool.Pool, tables []string) (map[string]bool, error) {
	rows, err := pool.Query(ctx, `
		SELECT c.relname
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relname = ANY(@tables)
		  AND (c.relkind <> 'r' OR c.relhassubclass)`, pgx.NamedArgs{"tables": tables})
	if err != nil {
		return nil, fmt.Errorf("query table kinds: %w", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(names))
	for _, t := range names {
		out[t] = true
	}
	return out, nil
}

// nextRangeBlocks adapts the ctid range size: halve after a range was cut by
// the time budget (its rows are re-sent on the retry — duplicates the dedup
// views absorb), double back up to the start size after a clean range.
func nextRangeBlocks(cur int64, cut bool) int64 {
	if cut {
		return max(cur/2, seedRangeBlocksMin)
	}
	return min(cur*2, seedRangeBlocksStart)
}

// repairSeedMode is the mode a table is actually read in: a fallback marker
// left by an earlier attempt (markFallback) overrides the plan — the table
// goes straight to the full read, never to another incremental pass.
func repairSeedMode(planned seedMode, fallbackMarked bool) seedMode {
	if fallbackMarked {
		return seedModeFullFallback
	}
	return planned
}

// seedModeNames is the manifest's form of the per-table modes.
func seedModeNames(modes map[string]seedMode) map[string]string {
	out := make(map[string]string, len(modes))
	for t, m := range modes {
		out[t] = string(m)
	}
	return out
}

// repairModesSummary renders per-table modes for logs: counts, plus the
// names of the tables read in full when there are few of them.
func repairModesSummary(modes map[string]string) string {
	if len(modes) == 0 {
		return "none"
	}
	inc := 0
	var full, fallback []string
	for t, m := range modes {
		switch m {
		case string(seedModeIncremental):
			inc++
		case string(seedModeFullFallback):
			fallback = append(fallback, t)
		default:
			full = append(full, t)
		}
	}
	s := fmt.Sprintf("incremental=%d full=%d", inc, len(full))
	if n := len(fallback); n > 0 {
		s += fmt.Sprintf(" full-fallback=%d", n)
	}
	if n := len(full); n > 0 && n <= 10 {
		sort.Strings(full)
		s += " (full: " + strings.Join(full, ", ") + ")"
	}
	if n := len(fallback); n > 0 && n <= 10 {
		sort.Strings(fallback)
		s += " (fallback: " + strings.Join(fallback, ", ") + ")"
	}
	return s
}

// --- manifest helpers -----------------------------------------------------------

// applierFloor is the LSN the applier floors on: the run's FIRST consistent
// point once a repair has recorded it, else the manifest's C. After a repair,
// segments staged before the slot loss (commit LSNs below the repair's new
// point) still have to be applied; flooring on the new C would drop them.
// Zero-cost for runs never repaired: the field is empty and C is returned.
func (m *cdcManifest) applierFloor() string {
	if m.ApplierFloorLSN != "" {
		return m.ApplierFloorLSN
	}
	return m.ConsistentLSN
}

// finishRepairSeed closes a pending repair on the manifest the seed just
// completed: the stale C can no longer be paired with this slot, the recorded
// tables have been read in full, and the modes are kept for inspection. A
// no-op for a manifest with no repair pending (every run before this change).
func finishRepairSeed(cur *cdcManifest, modes map[string]string) {
	if !cur.RepairPending {
		return
	}
	cur.RepairPending = false
	cur.FullTables = nil
	cur.LastRepairModes = modes
}

// repairPendingManifest reports whether m is a repair's record between the
// new slot and the completed repair seed — the only manifest state the
// repair workflow itself creates and may remove again.
func repairPendingManifest(m *cdcManifest) bool {
	return m != nil && m.RepairPending && !m.SeedComplete
}
