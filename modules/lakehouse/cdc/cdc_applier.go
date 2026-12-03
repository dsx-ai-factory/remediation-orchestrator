// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

// cdc_applier.go — the applier: a poller that reads marker-gated segments
// from the changeLog and writes their changes to the per-table raw Delta
// tables via the Zerobus SDK. Fully decoupled from the stager: a lagging
// applier doesn't stall streaming — the change-log absorbs the lag up to
// cdc_changelog_max_bytes, past which the stager fails closed and the watchdog
// + max_slot_wal_keep_size guard the source.
//
// Object I/O is the cost that bounds throughput on object stores with ~100 ms
// per-operation latency, so a drain lists only the unconsumed key range
// (ListFrom past the last sequence), prefetches segment bytes with a bounded
// window, and prunes with bounded concurrency. Applying stays strictly
// sequential in sequence order — Zerobus ingest order per table is the
// change order the dedup views rely on.
//
// Multi-table: one slot streams every table interleaved, so each change carries
// its own source table. The applier routes by change.Table to that table's
// tablePlan (delta table + colTypes) and its own Zerobus stream, opened lazily
// and cached. Streams are flushed together after each drain and closed on exit.
//
// Boundary: any txn with commit_lsn STRICTLY below cFloor (the seed's consistent
// point C) is skipped; those rows are covered by the seed (see cdcCoveredBySeed
// for why == C must be applied). Restart safety: lastSeq resets to 0 and all
// marker-gated txns are re-read; the v_bg_* dedup views absorb replay.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// cdcApplierParallelism bounds the segment prefetch window (payloads held, in
// flight or awaiting consumption) and concurrent DELETEs during prune.
const cdcApplierParallelism = 8

// ingestStream is the part of *zerobus.ZerobusStream the applier uses, so
// tests can substitute a recording sink.
type ingestStream interface {
	IngestRecordOffset(payload interface{}) (int64, error)
	Flush() error
	Close() error
}

// schemaEnsurer is the part of *schemaManager the applier needs: make the
// Delta table exist with (at least) the record's columns. A test double
// stands in for it.
type schemaEnsurer interface {
	ensureTableAndColumns(ctx context.Context, table string, record map[string]interface{}, colTypes map[string]string) (bool, error)
}

type applier struct {
	cl        changeLog
	zb        *zerobusClient
	sm        schemaEnsurer
	plans     map[string]*tablePlan // keyed by source table name
	cFloor    uint64
	pollEvery time.Duration
	logger    *slog.Logger
	// maxRecordBytes is cdc_max_record_bytes: every change's record goes
	// through fitRecord (cdc_record_size.go) before ingest. 0 = no cap.
	maxRecordBytes int64

	// openStream opens the ingest stream for a delta table; nil means zb.OpenStream.
	openStream func(deltaTable string) (ingestStream, error)

	streams map[string]ingestStream // per delta table, lazily opened
	// seen holds, per delta table, the record columns already checked against
	// the table in this applier; a record with a column outside the set runs
	// the schema check again (see ensureColumns).
	seen map[string]map[string]bool
}

// run polls the changeLog and applies new marker-gated transactions until ctx is
// cancelled.
func (a *applier) run(ctx context.Context) error {
	a.streams = map[string]ingestStream{}
	a.seen = map[string]map[string]bool{}
	defer a.closeStreams()

	if err := a.recoverSkippedSegments(ctx); err != nil {
		return err
	}

	poll := a.pollEvery
	if poll <= 0 {
		poll = time.Second
	}
	var lastSeq uint64

	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		applied, newLast, processed, err := a.drain(ctx, lastSeq)
		if err != nil {
			return err
		}
		lastSeq = newLast
		if applied > 0 {
			if err := a.flushAll(); err != nil {
				return err
			}
		}
		// Checkpoint only AFTER a successful flush, so applied changes are
		// durable in Delta before their source objects are deleted; see
		// checkpoint for the hwm-before-prune crash-window ordering.
		if err := a.checkpoint(ctx, lastSeq, processed); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// recoverSkippedSegments is a start-up guard for the mixed-version window: a
// pre-coalescing applier does not recognize ".jsonl" segments, so it can
// advance the persisted high-water past one it never applied. A segment
// data+marker pair at or below the hwm is therefore either such a leftover or
// an already-applied-but-unpruned one from a crash between hwm write and
// prune; the two are indistinguishable here and applying is idempotent (the
// dedup views absorb replay — the existing crash-window contract). They are
// applied, flushed and pruned, loudly, before the regular drain starts.
func (a *applier) recoverSkippedSegments(ctx context.Context) error {
	hwm, err := a.readHWM(ctx)
	if err != nil {
		return err
	}
	if hwm == 0 {
		return nil
	}
	keys, err := a.cl.List(ctx, txnKeyPrefix)
	if err != nil {
		return err
	}
	gated, err := markerGatedTxns(keys)
	if err != nil {
		return err
	}
	var skipped []gatedTxn
	for _, g := range gated {
		if g.seq <= hwm && strings.HasSuffix(g.dataKey, txnSegmentExt) {
			skipped = append(skipped, g)
		}
	}
	if len(skipped) == 0 {
		return nil
	}
	a.logger.Error("change-log segments at or below the persisted high-water were still present (skipped by a pre-coalescing applier, or applied but not yet pruned); applying them now (idempotent)",
		slog.Uint64("hwm", hwm), slog.Int("segments", len(skipped)),
		slog.Uint64("first_seq", skipped[0].seq), slog.Uint64("last_seq", skipped[len(skipped)-1].seq))
	applied, _, processed, err := a.applyTxns(ctx, skipped)
	if err != nil {
		return fmt.Errorf("recover skipped segments: %w", err)
	}
	if applied > 0 {
		if err := a.flushAll(); err != nil {
			return err
		}
	}
	// The hwm already covers these sequences (persistHWM is monotonic, so the
	// write is a no-op); the prune is what matters.
	return a.checkpoint(ctx, hwm, processed)
}

// checkpoint makes a drain's progress durable, in the crash-safe order: the
// sequence high-water FIRST, the prune after. A crash between the two leaves
// both the objects and the hwm — the stager floor is max(surviving keys, hwm),
// so nothing gets renumbered. The reverse order has a permanent-skip window:
// prune, crash before the hwm write, and a restarted stager (with the applier
// still live) derives an old floor from the emptied backlog and numbers new
// txns at sequences the applier has already passed — those txns are never
// applied. A failed hwm write aborts before any delete, retaining the objects.
func (a *applier) checkpoint(ctx context.Context, lastSeq uint64, processed []gatedTxn) error {
	if len(processed) == 0 {
		return nil
	}
	if err := a.persistHWM(ctx, lastSeq); err != nil {
		return err
	}
	return a.prune(ctx, processed)
}

// readHWM returns the persisted sequence high-water, 0 when none exists yet.
// A transport failure is an error: it must not be mistaken for "no hwm".
func (a *applier) readHWM(ctx context.Context) (uint64, error) {
	data, err := a.cl.Read(ctx, "hwm")
	if err != nil {
		if errors.Is(err, errChangeLogKeyNotFound) {
			return 0, nil
		}
		return 0, fmt.Errorf("read seq high-water: %w", err)
	}
	cur, ok := parseSeq(strings.TrimSpace(string(data)))
	if !ok {
		return 0, nil
	}
	return cur, nil
}

// persistHWM writes the sequence high-water monotonically — best-effort: the
// guard is a read-then-write (no compare-and-swap on the object store), so a
// stale writer whose guard-read races the live applier's write can still
// regress the floor in a narrow window (zombie attempt + concurrent write +
// stager restart before the next checkpoint). Run/epoch fencing is the
// deferred full fix (see cdc_workflows.go); the guard removes the common
// stale-writer case, not the adversarial interleaving.
func (a *applier) persistHWM(ctx context.Context, seq uint64) error {
	cur, err := a.readHWM(ctx)
	if err != nil {
		return err
	}
	if cur >= seq {
		return nil
	}
	if err := a.cl.Put(ctx, "hwm", []byte(strconv.FormatUint(seq, 10))); err != nil {
		return fmt.Errorf("persist seq high-water: %w", err)
	}
	return nil
}

// prune deletes each processed segment's data + marker objects, keeping the
// change-log bounded by the unconsumed backlog. Segments are pruned with
// bounded concurrency — their relative order is irrelevant because the hwm
// written just before already covers every one of these sequences (see
// checkpoint). WITHIN a segment the order is load-bearing and sequential:
// the data object first, the marker only if that succeeded. A failed data
// delete then leaves the pair intact and marker-gated, so the next drain
// re-applies and re-prunes it (the dedup views absorb the replay). Deleting
// the marker regardless would leave an unmarked data object that gating
// skips forever — no loss (it was applied and flushed before prune), but an
// orphan counting toward the size cap until a stager restart sweeps it. Any
// failure is returned after all segments have been attempted.
func (a *applier) prune(ctx context.Context, txns []gatedTxn) error {
	return forEachBounded(ctx, len(txns), cdcApplierParallelism, func(i int) error {
		dataKey := txns[i].dataKey
		if err := a.cl.Delete(ctx, dataKey); err != nil {
			return fmt.Errorf("prune %s: %w", dataKey, err)
		}
		markerKey := txnMarkerKeyFor(dataKey)
		if err := a.cl.Delete(ctx, markerKey); err != nil {
			return fmt.Errorf("prune %s: %w", markerKey, err)
		}
		return nil
	})
}

// forEachBounded calls fn(0..n-1) with at most limit calls in flight and
// returns the first error once every started call has finished. A cancelled
// ctx stops new calls from starting.
func forEachBounded(ctx context.Context, n, limit int, fn func(i int) error) error {
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	for i := 0; i < n; i++ {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			if first != nil {
				return first
			}
			return ctx.Err()
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := fn(i); err != nil {
				mu.Lock()
				if first == nil {
					first = err
				}
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	return first
}

func (a *applier) closeStreams() {
	for _, s := range a.streams {
		_ = s.Close()
	}
}

func (a *applier) flushAll() error {
	for t, s := range a.streams {
		if err := s.Flush(); err != nil {
			return fmt.Errorf("flush stream %s: %w", t, err)
		}
	}
	return nil
}

// stream returns the (cached) Zerobus stream for a delta table, opening it once.
func (a *applier) stream(deltaTable string) (ingestStream, error) {
	if s, ok := a.streams[deltaTable]; ok {
		return s, nil
	}
	open := a.openStream
	if open == nil {
		open = func(t string) (ingestStream, error) { return a.zb.OpenStream(t) }
	}
	s, err := open(deltaTable)
	if err != nil {
		return nil, err
	}
	a.streams[deltaTable] = s
	return s, nil
}

// drain applies all marker-gated segments with sequence > lastSeq, routing each
// change to its table's stream. Returns how many changes were ingested, the new
// high-water sequence, and the segments fully processed this pass (for the
// caller to prune after flush). On any error it returns nil processed, so
// nothing is pruned.
func (a *applier) drain(ctx context.Context, lastSeq uint64) (int, uint64, []gatedTxn, error) {
	keys, err := a.cl.ListFrom(ctx, txnKeyPrefix, txnListStartAfter(lastSeq))
	if err != nil {
		return 0, lastSeq, nil, err
	}
	gated, err := markerGatedTxns(keys) // sorted ascending [(seq, dataKey)]
	if err != nil {
		return 0, lastSeq, nil, err
	}
	var todo []gatedTxn
	for _, g := range gated {
		if g.seq > lastSeq { // ListFrom already excludes these; keep the guard explicit
			todo = append(todo, g)
		}
	}
	if len(todo) == 0 {
		return 0, lastSeq, nil, nil
	}
	applied, newLast, processed, err := a.applyTxns(ctx, todo)
	if err != nil {
		return applied, lastSeq, nil, err
	}
	if applied > 0 {
		a.logger.Info("applied changes",
			slog.Int("count", applied), slog.Int("segments", len(processed)), slog.Uint64("through_seq", newLast))
	}
	return applied, newLast, processed, nil
}

// applyTxns applies the given gated segments in order: bytes are prefetched
// within a bounded window (see prefetcher) but decoded and ingested strictly
// in sequence order; a segment's window credit is released only after it has
// been applied, so the payload being applied counts toward the window. Returns changes ingested, the last sequence applied, and
// the segments fully applied (nil on error, so nothing is pruned).
func (a *applier) applyTxns(ctx context.Context, todo []gatedTxn) (int, uint64, []gatedTxn, error) {
	p := a.prefetch(ctx, todo)
	defer p.stop()

	applied := 0
	var lastSeq uint64
	var processed []gatedTxn
	for i, g := range todo {
		data, err := p.get(i)
		if err != nil {
			return applied, lastSeq, nil, err
		}
		n, err := a.applySegment(ctx, g.dataKey, data)
		applied += n
		if err != nil {
			return applied, lastSeq, nil, err
		}
		p.release(i) // payload no longer referenced: admit the next fetch
		lastSeq = g.seq
		processed = append(processed, g) // applied OK; prunable once this pass flushes
	}
	return applied, lastSeq, processed, nil
}

// prefetcher reads segment data objects ahead of the consumer within a window
// of cdcApplierParallelism segments: index i is fetched only once the consumer
// has RELEASED every result before i-cdcApplierParallelism (release is called
// after the segment has been applied, not when its bytes were taken). So at
// most that many payloads are ever live — in flight, awaiting consumption, or
// being applied — regardless of backlog depth or consumer speed. Fetches are
// dispatched in sequence order, so the segment the consumer needs next is
// always the one requested earliest.
type prefetcher struct {
	results  []fetchResult
	consumed atomic.Int64  // results released (get/release are called in index order)
	progress chan struct{} // pulsed on each release; wakes the dispatcher
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

type fetchResult struct {
	data []byte
	err  error
	done chan struct{}
}

func (a *applier) prefetch(ctx context.Context, txns []gatedTxn) *prefetcher {
	p := &prefetcher{results: make([]fetchResult, len(txns)), progress: make(chan struct{}, 1)}
	for i := range p.results {
		p.results[i].done = make(chan struct{})
	}
	fctx, cancel := context.WithCancel(ctx)
	p.cancel = cancel
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		for i := range txns {
			for int64(i) >= p.consumed.Load()+cdcApplierParallelism {
				select {
				case <-p.progress:
				case <-fctx.Done():
					p.failFrom(i, fctx.Err())
					return
				}
			}
			p.wg.Add(1)
			go func(i int) {
				defer p.wg.Done()
				p.results[i].data, p.results[i].err = a.cl.Read(fctx, txns[i].dataKey)
				close(p.results[i].done)
			}(i)
		}
	}()
	return p
}

// failFrom resolves every result from index i on with err (dispatch stopped).
func (p *prefetcher) failFrom(i int, err error) {
	for j := i; j < len(p.results); j++ {
		p.results[j].err = err
		close(p.results[j].done)
	}
}

// get blocks until segment i has been read and hands its bytes to the caller;
// the prefetcher drops its own reference. The window credit is returned by
// release once the caller is done with the payload. Callers proceed in index
// order.
func (p *prefetcher) get(i int) ([]byte, error) {
	<-p.results[i].done
	data, err := p.results[i].data, p.results[i].err
	p.results[i].data = nil
	return data, err
}

// release returns segment i's window credit, admitting one more fetch.
func (p *prefetcher) release(i int) {
	p.consumed.Store(int64(i) + 1)
	select {
	case p.progress <- struct{}{}:
	default:
	}
}

// stop cancels outstanding reads and waits for every worker to exit. Call it
// once the consumer is done, on every path.
func (p *prefetcher) stop() {
	p.cancel()
	p.wg.Wait()
}

// applySegment decodes every transaction in a segment, in order, and ingests
// its in-scope changes, returning how many were ingested. A segment holds one
// or more JSON-encoded transactions back to back (segmentBuf, cdc_stager.go);
// a legacy ".json" object is exactly one such value and decodes through the
// same loop, so a backlog written by an older stager drains unchanged. An
// empty segment is an error: the stager never writes one, so it signals a
// torn or foreign object rather than "nothing to do".
func (a *applier) applySegment(ctx context.Context, key string, data []byte) (int, error) {
	// UseNumber keeps staged integers exact: plain Unmarshal into
	// map[string]any turns every JSON number into float64, silently
	// rounding bigints > 2^53 (the seed path writes the same value
	// exactly, so the two images of one row would diverge). json.Number
	// re-marshals as the original literal on the Zerobus payload.
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	applied, txns := 0, 0
	for {
		var txn decodedTxn
		if err := dec.Decode(&txn); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return applied, fmt.Errorf("unmarshal %s (txn %d): %w", key, txns, err)
		}
		txns++
		if cdcCoveredBySeed(uint64(txn.CommitLSN), a.cFloor) {
			continue // committed strictly before C — provably in the seed snapshot
		}
		n, err := a.applyChanges(ctx, txn.Changes)
		applied += n
		if err != nil {
			return applied, err
		}
	}
	if txns == 0 {
		return 0, fmt.Errorf("unmarshal %s: empty segment", key)
	}
	return applied, nil
}

// applyChanges ingests one transaction's changes in order, returning how many
// were ingested (out-of-scope tables and NULL-key rows are skipped; a record
// over maxRecordBytes is shrunk by fitRecord and still counts).
func (a *applier) applyChanges(ctx context.Context, changes []decodedChange) (int, error) {
	applied := 0
	for _, ch := range changes {
		plan, ok := a.plans[ch.Table]
		if !ok {
			continue // change for a table not in scope — ignore
		}
		if col, isNull := changeNullKeyCol(plan, ch); isNull {
			// Mirror of the seed's NULL-key exclusion: a row with a NULL
			// dedup-key component has no identity in the key model — the
			// v_bg_* window would collapse distinct such rows. Skip it
			// loudly; seed and stream must agree on which rows exist.
			a.logger.Warn("skipping change with NULL dedup-key column (no identity in the key model)",
				slog.String("table", ch.Table), slog.String("op", string(ch.Op)), slog.String("key_col", col))
			continue
		}
		rec := recordFromChange(ch)
		if err := a.ensureColumns(ctx, plan, rec); err != nil {
			return applied, err
		}
		st, sErr := a.stream(plan.deltaTable)
		if sErr != nil {
			return applied, sErr
		}
		payload, oversized, mErr := fitRecord(rec, plan.keyCols, a.maxRecordBytes)
		if mErr != nil {
			return applied, fmt.Errorf("marshal change for %s: %w", ch.Table, mErr)
		}
		if oversized != nil {
			logOversizedRecord(a.logger, "stream", ch.Table, rec, plan.keyCols, oversized, a.maxRecordBytes)
		}
		if _, iErr := st.IngestRecordOffset(string(payload)); iErr != nil {
			return applied, fmt.Errorf("ingest change into %s: %w", plan.deltaTable, iErr)
		}
		applied++
	}
	return applied, nil
}

// ensureColumns makes sure the Delta table holds every column of rec before
// rec is ingested, and keeps the table's open stream consistent with it.
//
// The schema check runs for the first record of a table in this applier and
// again for any later record that carries a column not checked yet. Once per
// table is not enough: a schema migration on the source can land in the
// middle of a batch, so the first record (a row staged before the migration,
// or a delete tombstone, which carries key columns only) passes the check
// while a later one brings the new column. The Zerobus stream, opened against
// the old table, then rejects that field on every attempt and the batch
// never moves.
//
// The check runs before the table's first stream is opened, and when a later
// record widens the table the stream already open for it (created against
// the old schema) is flushed and closed, so the next record opens one that
// sees the new column.
func (a *applier) ensureColumns(ctx context.Context, plan *tablePlan, rec map[string]any) error {
	if a.seen == nil {
		a.seen = map[string]map[string]bool{}
	}
	seen, checked := a.seen[plan.deltaTable]
	if checked && recordColumnsIn(rec, seen) {
		return nil
	}
	if _, err := a.sm.ensureTableAndColumns(ctx, plan.deltaTable, rec, plan.colTypes); err != nil {
		return fmt.Errorf("ensure delta table %s: %w", plan.deltaTable, err)
	}
	if seen == nil {
		seen = make(map[string]bool, len(rec))
		a.seen[plan.deltaTable] = seen
	}
	for col := range rec {
		seen[col] = true
	}
	if !checked {
		return nil
	}
	if st, ok := a.streams[plan.deltaTable]; ok {
		if err := st.Flush(); err != nil {
			return fmt.Errorf("flush stream %s before reopening it: %w", plan.deltaTable, err)
		}
		delete(a.streams, plan.deltaTable)
		if err := st.Close(); err != nil {
			return fmt.Errorf("close stream %s before reopening it: %w", plan.deltaTable, err)
		}
		a.logger.Info("reopening ingest stream after the table gained columns", slog.String("table", plan.deltaTable))
	}
	return nil
}

// recordColumnsIn reports whether every column of rec is in seen.
func recordColumnsIn(rec map[string]any, seen map[string]bool) bool {
	for col := range rec {
		if !seen[col] {
			return false
		}
	}
	return true
}

type gatedTxn struct {
	seq     uint64
	dataKey string
}

// changeNullKeyCol reports whether the change's image carries a NULL (or
// absent) value for any nullable dedup-key column, returning the first such
// column. Only keyUnique plans can have nullableKeyCols — PK columns are
// NOT NULL by definition, so this is a no-op for PK tables. Deletes carry the
// key image in Key; inserts/updates carry the full row in New (unique-keyed
// tables run REPLICA IDENTITY FULL, so key columns are never TOAST-omitted).
func changeNullKeyCol(plan *tablePlan, ch decodedChange) (string, bool) {
	if len(plan.nullableKeyCols) == 0 {
		return "", false
	}
	img := ch.New
	if ch.Op == opDelete {
		img = ch.Key
	}
	for _, col := range plan.nullableKeyCols {
		if v, present := img[col]; !present || v == nil {
			return col, true
		}
	}
	return "", false
}

// markerGatedTxns returns, sorted by sequence, the data keys whose completeness
// marker is present (key scheme: cdc_keys.go). A sequence with BOTH a legacy
// ".json" and a ".jsonl" data object is ambiguous — two writers numbered the
// same slot, which the mixed-version rollout rules are meant to exclude — and
// is an error rather than a silent pick: fail closed and let an operator look.
func markerGatedTxns(keys []string) ([]gatedTxn, error) {
	dataBySeq := map[uint64]string{}
	doneSeqs := map[uint64]bool{}
	for _, k := range keys {
		seq, isMarker, ok := parseTxnKey(k)
		if !ok {
			continue
		}
		if isMarker {
			doneSeqs[seq] = true
			continue
		}
		if prev, dup := dataBySeq[seq]; dup && prev != k {
			return nil, fmt.Errorf("change-log sequence %d has two data objects (%s and %s) — ambiguous; refusing to apply either (fail-closed)", seq, prev, k)
		}
		dataBySeq[seq] = k
	}
	var out []gatedTxn
	for seq, dataKey := range dataBySeq {
		if doneSeqs[seq] {
			out = append(out, gatedTxn{seq: seq, dataKey: dataKey})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].seq < out[j].seq })
	return out, nil
}

// cdcCoveredBySeed reports whether a streamed txn is already covered by the
// seed snapshot and must be skipped. The comparison is STRICT: the walsender
// only skips commits whose record starts before the slot's consistent point,
// so a commit landing exactly AT C is streamed with CommitLSN == C — and the
// RO seed gate (replay >= C) only proves the snapshot contains commits that
// END at or before C, which a commit starting at C does not. Skipping == C
// could therefore lose that txn entirely; applying it is always safe, because
// if the seed DID capture it the v_bg_* is_seed tiebreaker prefers the stream
// row at the same position (cdc_record.go).
func cdcCoveredBySeed(commitLSN, cFloor uint64) bool {
	return commitLSN < cFloor
}
