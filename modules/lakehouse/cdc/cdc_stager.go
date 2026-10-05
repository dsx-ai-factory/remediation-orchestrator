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

// cdc_stager.go — the replication consumer. It owns the replication connection
// and slot, decodes the stream via decoder, writes committed transactions to
// the changeLog in *segments* (data object then completeness marker), and only
// THEN confirms the slot LSN back to Postgres. That ordering is the durability
// boundary: a crash can never advance the slot past a transaction whose data
// isn't durable in the changeLog.
//
// Segments: consecutive transactions that arrive close together are coalesced
// into one change-log object (see segmentBuf) so the per-object cost of the
// store — two PUTs here, a GET and two DELETEs in the applier — is paid per
// segment rather than per transaction. On object stores with ~100 ms
// per-operation latency that cost, not row volume, bounds the pipeline's
// throughput. A transaction that arrives alone still forms its own segment,
// byte-identical to the pre-coalescing format.
//
// Lifecycle (driven by the cdc-manager's activities, cdc_control.go):
//   1. CreateSlot  — bootstrap only: CREATE_REPLICATION_SLOT (no snapshot),
//                    returns the slot's creation LSN; the connection closes.
//   2. AttachSlot  — every stager activity run: connect to the existing slot.
//   3. Stream      — START_REPLICATION from the confirmed position; loop:
//                    decode → stage → confirm. The applier independently gates
//                    apply on commit_lsn >= C (strictly-below-C is the seed's).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pglogrepl"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
)

const (
	cdcOutputPlugin = "pgoutput"
	cdcStandbyEvery = 10 * time.Second // max interval between slot-position reports

	// Segment coalescing bounds. A segment is closed (written + confirmed) when
	// it holds cdcSegmentMaxTxns transactions, when adding the next transaction
	// would exceed cdcSegmentMaxBytes, or cdcSegmentLinger after its first
	// transaction arrived — whichever comes first. The count cap bounds how
	// many transactions one object-store failure can delay; the byte cap keeps
	// a segment a single small request and bounds the applier's prefetch
	// memory (cdcApplierParallelism segments in flight); the linger bounds the
	// added end-to-end latency to about one applier poll.
	cdcSegmentMaxTxns  = 200
	cdcSegmentMaxBytes = 1 << 20 // 1 MiB
	cdcSegmentLinger   = time.Second
	// A segment buffer whose backing array grew past this multiple of the
	// byte cap (one oversize transaction) is dropped after the segment closes
	// rather than kept resident for the stager's lifetime; normal-sized
	// segments keep reusing their capacity.
	cdcSegmentRetainFactor = 4

	// Change-log cap enforcement (admit). The backlog is re-measured with a
	// LIST at most every cdcSizeRefreshEvery (or on an apparent breach); an
	// over-cap segment waits up to cdcCapGraceTicks × cdcCapGraceTick for the
	// applier to drain before the stager fails closed.
	cdcSizeRefreshEvery = 10 * time.Second
	cdcCapGraceTicks    = 15
	cdcCapGraceTick     = 2 * time.Second
)

type stager struct {
	connString string // includes "replication=database"
	slotName   string
	pubName    string
	cl         changeLog
	maxBytes   int64 // change-log cap; fail closed if the backlog exceeds it (0 = no cap)
	coalesce   bool  // cdc_changelog_coalesce: segments (.jsonl) vs one legacy .json object per txn
	logger     *slog.Logger

	// Coalescing bounds (the cdcSegment* constants; fields so tests can tighten them).
	segMaxTxns  int
	segMaxBytes int
	segLinger   time.Duration

	// Cap-check bounds (the cdcSizeRefreshEvery / cdcCapGrace* constants).
	sizeRefresh time.Duration
	graceTicks  int
	graceTick   time.Duration
	// Backlog-size estimate: last SizeBytes measurement, when it was taken,
	// and the bytes this stager has written since (see backlogBytes).
	sizeMeasured   int64
	sizeMeasuredAt time.Time
	sizeWritten    int64

	// standby reports a confirmed position to the walsender and recv receives
	// the next replication message. Both default to conn; tests substitute a
	// recorder and a scripted frame source to drive the real stream loop.
	standby func(ctx context.Context, lsn pglogrepl.LSN) error
	recv    func(ctx context.Context) (pgproto3.BackendMessage, error)

	conn *pgconn.PgConn
	dec  *decoder
	seq  uint64 // monotonic change-log sequence

	seg          segmentBuf    // the open segment: committed but not yet staged
	confirmedLSN pglogrepl.LSN // last position reported to the walsender
	nextStandby  time.Time     // when the next periodic report is due
}

func newStager(connString, slotName, pubName string, cl changeLog, maxBytes int64, coalesce bool, logger *slog.Logger) *stager {
	s := &stager{
		connString:  connString,
		slotName:    slotName,
		pubName:     pubName,
		cl:          cl,
		maxBytes:    maxBytes,
		coalesce:    coalesce,
		logger:      logger,
		segMaxTxns:  cdcSegmentMaxTxns,
		segMaxBytes: cdcSegmentMaxBytes,
		segLinger:   cdcSegmentLinger,
		sizeRefresh: cdcSizeRefreshEvery,
		graceTicks:  cdcCapGraceTicks,
		graceTick:   cdcCapGraceTick,
		dec:         newDecoder(),
	}
	s.standby = s.sendStandbyToConn
	s.recv = func(ctx context.Context) (pgproto3.BackendMessage, error) { return s.conn.ReceiveMessage(ctx) }
	return s
}

// CreateSlot opens the replication connection and creates the logical slot,
// returning its creation LSN (the slot retains WAL from here on). No snapshot
// is exported — the seed reads the RO replica at >=C (see cdc_seed.go).
func (s *stager) CreateSlot(ctx context.Context) (pglogrepl.LSN, error) {
	conn, err := pgconn.Connect(ctx, s.connString)
	if err != nil {
		return 0, fmt.Errorf("connect replication conn: %w", err)
	}
	s.conn = conn

	if _, err = pglogrepl.IdentifySystem(ctx, conn); err != nil {
		return 0, fmt.Errorf("IDENTIFY_SYSTEM: %w", err)
	}

	// Drop a leftover slot from a prior aborted run so bootstrap re-runs are
	// idempotent (ignore the error if the slot doesn't exist).
	_ = pglogrepl.DropReplicationSlot(ctx, conn, s.slotName, pglogrepl.DropReplicationSlotOptions{})

	res, err := pglogrepl.CreateReplicationSlot(ctx, conn, s.slotName, cdcOutputPlugin,
		pglogrepl.CreateReplicationSlotOptions{
			Temporary: false,
			// C is the slot's own consistent point; the seed reads the RO replica
			// once it has replayed past C (dedup views absorb the overlap with the
			// stream), so an exported snapshot would be useless — the creating
			// connection closes immediately after.
			SnapshotAction: "NOEXPORT_SNAPSHOT",
			Mode:           pglogrepl.LogicalReplication,
		})
	if err != nil {
		return 0, fmt.Errorf("CREATE_REPLICATION_SLOT %q: %w", s.slotName, err)
	}
	c, err := pglogrepl.ParseLSN(res.ConsistentPoint)
	if err != nil {
		return 0, fmt.Errorf("parse consistent point %q: %w", res.ConsistentPoint, err)
	}
	s.logger.Info("created logical slot",
		slog.String("slot", s.slotName),
		slog.String("consistent_point", res.ConsistentPoint))
	return c, nil
}

// AttachSlot opens the replication connection to an EXISTING slot without
// creating it — the normal stager-activity path: the slot was created by the
// cdc-manager's bootstrap (or survives a restart) and streaming continues
// from its confirmed position.
func (s *stager) AttachSlot(ctx context.Context) error {
	conn, err := pgconn.Connect(ctx, s.connString)
	if err != nil {
		return fmt.Errorf("connect replication conn: %w", err)
	}
	s.conn = conn
	if _, err = pglogrepl.IdentifySystem(ctx, conn); err != nil {
		return fmt.Errorf("IDENTIFY_SYSTEM: %w", err)
	}
	s.logger.Info("attached to existing logical slot", slog.String("slot", s.slotName))
	return nil
}

// Close drops the replication connection (not the slot — cleanup is explicit).
func (s *stager) Close() {
	if s.conn != nil {
		_ = s.conn.Close(context.Background())
		s.conn = nil
	}
}

// Stream starts replication from the slot's confirmed position and runs until
// ctx is cancelled or an error occurs. Committed transactions are collected
// into the open segment; when the segment closes (caps or linger, see
// segmentBuf) it is written to the changeLog and the slot is confirmed to the
// end LSN of its last transaction — only after the marker is durable. An
// error return leaves the open segment unstaged and unconfirmed: the resumed
// stream re-delivers those transactions.
//
// Only three things close a segment: the count cap, the byte cap, and the
// linger. Keepalives and the periodic standby report never do — they reply
// with the last durable position (see streamLoop).
func (s *stager) Stream(ctx context.Context) error {
	if s.conn == nil {
		return fmt.Errorf("Stream called before CreateSlot/AttachSlot established the replication connection")
	}
	pluginArgs := []string{
		"proto_version '1'",
		fmt.Sprintf("publication_names '%s'", s.pubName),
	}
	if err := pglogrepl.StartReplication(ctx, s.conn, s.slotName, 0,
		pglogrepl.StartReplicationOptions{PluginArgs: pluginArgs}); err != nil {
		return fmt.Errorf("START_REPLICATION: %w", err)
	}
	s.logger.Info("started replication", slog.String("slot", s.slotName), slog.String("publication", s.pubName))
	return s.streamLoop(ctx)
}

// streamLoop is Stream after START_REPLICATION: receive → decode → stage →
// confirm until ctx ends. Separated so tests can drive it through recv/standby
// without a server.
func (s *stager) streamLoop(ctx context.Context) error {
	s.confirmedLSN = 0
	s.seg.reset()
	s.nextStandby = time.Now().Add(cdcStandbyEvery)

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(s.nextStandby) {
			// Periodic report of the last durable position, sent even if
			// nothing changed. An open segment is left to the linger (which is
			// far shorter than this interval); the report never stages.
			if err := s.confirm(ctx); err != nil {
				return err
			}
		}

		// Wake for whichever comes first: the periodic report or the open
		// segment's linger expiry.
		deadline := s.nextStandby
		if !s.seg.empty() {
			if lingerEnd := s.seg.opened.Add(s.segLinger); lingerEnd.Before(deadline) {
				deadline = lingerEnd
			}
		}
		recvCtx, cancel := context.WithDeadline(ctx, deadline)
		raw, err := s.recv(recvCtx)
		cancel()
		if err != nil {
			if pgconn.Timeout(err) || errors.Is(err, context.DeadlineExceeded) {
				// Idle wake-up: an expired linger closes the segment; a due
				// standby report is handled at the top of the loop.
				if !s.seg.empty() && !time.Now().Before(s.seg.opened.Add(s.segLinger)) {
					if cerr := s.closeSegment(ctx); cerr != nil {
						return cerr
					}
				}
				continue
			}
			return fmt.Errorf("receive message: %w", err)
		}

		cd, ok := raw.(*pgproto3.CopyData)
		if !ok {
			// Surface a walsender ErrorResponse with its real cause (slot
			// dropped, WAL removed, ...) instead of dying one iteration later
			// with a generic broken-stream error. Other non-CopyData messages
			// (notices, parameter status) are benign.
			if er, isErr := raw.(*pgproto3.ErrorResponse); isErr {
				return fmt.Errorf("walsender error %s: %s", er.Code, er.Message)
			}
			continue
		}
		switch cd.Data[0] {
		case pglogrepl.PrimaryKeepaliveMessageByteID:
			pkm, err := pglogrepl.ParsePrimaryKeepaliveMessage(cd.Data[1:])
			if err != nil {
				return fmt.Errorf("parse keepalive: %w", err)
			}
			// The walsender pings after every transaction it has sent while our
			// reported flush position lags what it sent (before it sleeps
			// waiting for more WAL, it sends a keepalive carrying the flush
			// location). Because the stager deliberately holds a segment open
			// past the last commit, nearly every commit is followed by such a
			// ping — so a keepalive must NOT close the open segment, or
			// coalescing collapses to one segment per transaction at any
			// realistic spacing. The open segment is left to the linger and
			// caps; we reply with the last DURABLE position, which is exactly
			// what the ping asks for (a reply older than sent is expected).
			// The slot is never confirmed past unstaged transactions.
			//
			// Idle-slot-bloat fix: with nothing staged-but-unconfirmed (segment
			// empty) and no transaction in flight, the keepalive's WAL position
			// is safe to confirm. Without this the slot pins WAL at the last
			// published commit — pgoutput (PG15+) skips unpublished/empty
			// transactions entirely, so on a cluster whose churn is mostly
			// outside the publication, confirmed_flush_lsn sits still while
			// retained WAL grows at the full cluster rate (and the watchdog
			// reads a healthy idle pipeline as wedged).
			advanced := false
			if s.seg.empty() && !s.dec.inTxn() && pkm.ServerWALEnd > s.confirmedLSN {
				s.confirmedLSN = pkm.ServerWALEnd
				advanced = true
			}
			if pkm.ReplyRequested || advanced {
				if err := s.confirm(ctx); err != nil {
					return err
				}
			}
		case pglogrepl.XLogDataByteID:
			xld, err := pglogrepl.ParseXLogData(cd.Data[1:])
			if err != nil {
				return fmt.Errorf("parse XLogData: %w", err)
			}
			logical, err := pglogrepl.Parse(xld.WALData)
			if err != nil {
				return fmt.Errorf("parse logical message: %w", err)
			}
			txn, err := s.dec.process(logical)
			if err != nil {
				return fmt.Errorf("decode: %w", err)
			}
			if txn == nil {
				continue // mid-transaction; nothing to stage yet
			}
			if err := s.addTxn(ctx, txn); err != nil {
				return fmt.Errorf("stage txn @ %s: %w", txn.CommitLSN, err)
			}
		}
	}
}

// segmentBuf accumulates consecutive committed transactions into one
// change-log object. The encoding is each transaction's JSON value in commit
// order, newline-separated: for a single transaction that is exactly
// json.Marshal's output (the pre-coalescing format, so backlogs written by an
// older stager stay readable across a rolling upgrade), and a streaming
// json.Decoder reads any count back value by value (applier.applySegment).
type segmentBuf struct {
	buf    bytes.Buffer
	n      int           // transactions held
	endLSN pglogrepl.LSN // EndLSN of the last transaction: the position to confirm once durable
	last   pglogrepl.LSN // CommitLSN of the last transaction (diagnostics)
	opened time.Time     // arrival of the first transaction (linger clock)
}

func (b *segmentBuf) empty() bool { return b.n == 0 }

func (b *segmentBuf) reset() {
	b.buf.Reset()
	b.n, b.endLSN, b.last, b.opened = 0, 0, 0, time.Time{}
}

// release empties the segment after a close. bytes.Buffer.Reset keeps its
// capacity, so a single oversize transaction would otherwise pin a payload-
// sized array for the rest of the run; above the retain bound the buffer is
// replaced instead of reset.
func (b *segmentBuf) release(maxBytes int) {
	if b.buf.Cap() > cdcSegmentRetainFactor*maxBytes {
		b.buf = bytes.Buffer{}
	} else {
		b.buf.Reset()
	}
	b.n, b.endLSN, b.last, b.opened = 0, 0, 0, time.Time{}
}

// add appends an encoded transaction. The caller checks fits first; a segment
// is never split, so a transaction larger than the byte cap forms a segment of
// its own (exactly as it did before coalescing).
func (b *segmentBuf) add(data []byte, txn *decodedTxn, now time.Time) {
	if b.n == 0 {
		b.opened = now
	} else {
		b.buf.WriteByte('\n')
	}
	b.buf.Write(data)
	b.n++
	b.endLSN = txn.EndLSN
	b.last = txn.CommitLSN
}

// fits reports whether a transaction encoded in size bytes can join the
// segment within the caps. An empty segment accepts anything.
func (b *segmentBuf) fits(size, maxTxns, maxBytes int) bool {
	return b.n == 0 || (b.n < maxTxns && b.buf.Len()+1+size <= maxBytes)
}

// full reports whether the segment has reached a cap and should close now
// rather than wait for the linger.
func (b *segmentBuf) full(maxTxns, maxBytes int) bool {
	return b.n >= maxTxns || b.buf.Len() >= maxBytes
}

// addTxn adds a committed transaction to the open segment, closing the
// segment around it as the caps require: a transaction that does not fit
// closes the current segment first; a segment that reaches a cap closes
// immediately. Otherwise the segment stays open for the linger window.
//
// With coalescing off every transaction is staged at once as its own legacy
// object — the pre-coalescing behaviour, byte for byte and key for key, and
// without touching the segment buffer (no extra payload copy).
func (s *stager) addTxn(ctx context.Context, txn *decodedTxn) error {
	data, err := json.Marshal(txn)
	if err != nil {
		return fmt.Errorf("marshal txn: %w", err)
	}
	if !s.coalesce {
		if err := s.stageSegment(ctx, data); err != nil {
			return err
		}
		return s.confirmAt(ctx, txn.EndLSN)
	}
	if !s.seg.fits(len(data), s.segMaxTxns, s.segMaxBytes) {
		if err := s.closeSegment(ctx); err != nil {
			return err
		}
	}
	s.seg.add(data, txn, time.Now())
	if s.seg.full(s.segMaxTxns, s.segMaxBytes) {
		return s.closeSegment(ctx)
	}
	return nil
}

// closeSegment stages the open segment and, once both objects are durable,
// confirms the slot to the end LSN of the segment's last transaction. A no-op
// when the segment is empty. On error the segment stays open and unconfirmed
// — nothing is acknowledged that is not in the changeLog under a marker.
func (s *stager) closeSegment(ctx context.Context) error {
	if s.seg.empty() {
		return nil
	}
	if err := s.stageSegment(ctx, s.seg.buf.Bytes()); err != nil {
		return fmt.Errorf("stage segment of %d txn(s) ending @ %s: %w", s.seg.n, s.seg.last, err)
	}
	end := s.seg.endLSN
	s.seg.release(s.segMaxBytes)
	return s.confirmAt(ctx, end)
}

// confirmAt records a newly durable position and reports it. Called only after
// the segment's data and marker PUTs both succeeded (the durability boundary);
// a failed report leaves the position recorded — the data is in the changeLog
// — and surfaces the error, so the retry never re-confirms an older position.
func (s *stager) confirmAt(ctx context.Context, end pglogrepl.LSN) error {
	s.confirmedLSN = end
	return s.confirm(ctx)
}

// stageSegment writes a segment's data object then its completeness marker.
// Keys embed a zero-padded monotonic sequence so the applier reads in order;
// the suffix follows the coalesce flag (cdc_keys.go).
func (s *stager) stageSegment(ctx context.Context, data []byte) error {
	if err := s.admit(ctx, int64(len(data))); err != nil {
		return err
	}
	s.seq++
	key := txnSegmentKey(s.seq)
	if !s.coalesce {
		key = txnDataKey(s.seq) // legacy naming: readable by every deployed applier
	}
	if err := s.cl.Put(ctx, key, data); err != nil {
		return err
	}
	s.sizeWritten += int64(len(data)) // in the store now, whatever the marker does
	// Marker written last; its success is what makes the segment safe to confirm.
	if err := s.cl.Put(ctx, txnMarkerKey(s.seq), nil); err != nil {
		return err
	}
	return nil
}

// admit enforces the change-log cap for a pending segment of the given size.
//
// Soft cap with a bounded grace drain. If the backlog exceeds the cap, give
// the applier (which prunes as it drains) a few seconds to catch up before
// failing closed — so transient lag (a slow Zerobus flush, an unelapsed poll)
// doesn't stop CDC. The grace stays well under wal_sender_timeout so the
// replication connection isn't dropped while we wait; the applier is an
// independent workflow, so if it has died the backlog never drops and this
// fails closed below. Genuine inability leaves the slot un-confirmed
// so WAL is retained on the source — bounded by the source's
// max_slot_wal_keep_size (set on real environments via maestro-db
// deployment values; unset on the local dev DB) and by the slot watchdog.
// (Future: true pause/resume back-pressure with keepalives instead of a
// hard stop.)
//
// Admission bound INCLUDING the pending segment: checking the backlog
// alone lets one large segment pass the gate under-cap and then be
// written and acknowledged far over it.
func (s *stager) admit(ctx context.Context, pending int64) error {
	if s.maxBytes <= 0 {
		return nil
	}
	if pending > s.maxBytes {
		return fmt.Errorf("segment (%d B) exceeds the change-log cap (%d B) — raise cdc_changelog_max_bytes; stopping (fail-closed)", pending, s.maxBytes)
	}
	sz, fresh, err := s.backlogBytes(ctx, false)
	if err != nil {
		return fmt.Errorf("change-log size check: %w", err)
	}
	if sz+pending > s.maxBytes && !fresh {
		// The estimate never credits the applier's prunes, so confirm an
		// apparent breach against a fresh measurement before waiting on it.
		if sz, _, err = s.backlogBytes(ctx, true); err != nil {
			return fmt.Errorf("change-log size check: %w", err)
		}
	}
	if sz+pending <= s.maxBytes {
		return nil
	}
	s.logger.Warn("change-log over cap; waiting for applier to drain",
		slog.Int64("bytes", sz), slog.Int64("pending", pending), slog.Int64("cap", s.maxBytes))
	// KNOWN LIMITATION (accepted risk): this drain target is
	// unsatisfiable when pending > cap/2 — such a segment fails closed
	// after the grace even against a perfectly draining applier. Accepted because a
	// segment is at most cdcSegmentMaxBytes plus one transaction, orders
	// of magnitude below cap/2 (2 GiB at the default cap), so the case
	// cannot occur under realistic workloads; if it ever does, the
	// stager stops LOUDLY and the remedy is raising
	// cdc_changelog_max_bytes and POST /lakehouse/cdc/start. If this is
	// ever revisited, the satisfiable-and-cap-bounded target is
	// min(cap/2, cap-pending).
	low := s.maxBytes / 2    // hysteresis: resume once well below the cap
	for range s.graceTicks { // ~30s grace by default, < wal_sender_timeout (default 60s)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.graceTick):
		}
		if cur, e := s.cl.SizeBytes(ctx); e == nil {
			s.noteMeasured(cur)
			if cur+pending <= low {
				return nil
			}
		}
	}
	return fmt.Errorf("change-log backlog exceeds cap %d B after grace — applier not draining; stopping (fail-closed)", s.maxBytes)
}

// backlogBytes returns the change-log size for the cap check, and whether it
// was measured just now. SizeBytes is a full-prefix LIST on every backend and
// grows with the backlog — exactly when the stager is under pressure — so it
// is measured at most once per sizeRefresh unless force is set. In between,
// the estimate is the last measurement plus the bytes this stager has written
// since: an upper bound, because the applier's prunes only ever shrink the
// backlog, so a stale estimate can delay a write but never admit one over cap.
func (s *stager) backlogBytes(ctx context.Context, force bool) (size int64, fresh bool, err error) {
	if force || s.sizeMeasuredAt.IsZero() || time.Since(s.sizeMeasuredAt) >= s.sizeRefresh {
		cur, err := s.cl.SizeBytes(ctx)
		if err != nil {
			return 0, false, err
		}
		s.noteMeasured(cur)
		fresh = true
	}
	return s.sizeMeasured + s.sizeWritten, fresh, nil
}

// noteMeasured records a fresh SizeBytes result as the estimate's base.
func (s *stager) noteMeasured(cur int64) {
	s.sizeMeasured = cur
	s.sizeWritten = 0
	s.sizeMeasuredAt = time.Now()
}

// confirm reports confirmedLSN to the walsender and rearms the periodic report.
func (s *stager) confirm(ctx context.Context) error {
	if err := s.standby(ctx, s.confirmedLSN); err != nil {
		return err
	}
	s.nextStandby = time.Now().Add(cdcStandbyEvery)
	return nil
}

func (s *stager) sendStandbyToConn(ctx context.Context, lsn pglogrepl.LSN) error {
	if err := pglogrepl.SendStandbyStatusUpdate(ctx, s.conn,
		pglogrepl.StandbyStatusUpdate{WALWritePosition: lsn}); err != nil {
		return fmt.Errorf("send standby status @ %s: %w", lsn, err)
	}
	return nil
}
