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

// cdc_repair_pin.go — the incremental read's replica pinning: one exported
// snapshot per table pass (exportSeedSnapshot), range transactions that import
// it on the SAME standby (beginRangeTx's pin search, classifyPinAttempt), the
// bounded wait for a lagging connection (retryWhileLagging) and the typed
// errors that drive the pass restarts and the full-read fallback. Moved from
// cdc_repair_seed.go unchanged, except that the wait is injectable
// (seedLagWait) so tests never wait on the wall clock.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pglogrepl"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// seedSnapshotRestarts bounds how often an incremental table pass starts over
// after its snapshot became unusable (the standby cancelled the exporting
// transaction or a range query, the exporting replica could not be reached
// again); beyond it the pass is abandoned and repairSeed reads the table in
// full — the bootstrap's own reader, short per-range transactions, no
// snapshot held across ranges — so the seed always completes.
const seedSnapshotRestarts = 2

// seedExportLagAttempts and seedExportLagWait bound how long exportSeedSnapshot
// waits for a connection that has replayed past C before giving up the pass
// attempt (a pool of several standbys routes every fresh connection anew; a
// single lagging standby catches up or the activity retry decides).
const (
	seedExportLagAttempts = 10
	seedExportLagWait     = 2 * time.Second
)

// isRecoveryConflict reports a query the standby cancelled because of a
// conflict with recovery (SQLSTATE 40001, serialization_failure).
func isRecoveryConflict(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "40001"
}

// seedSnapshot is the exported snapshot a table's incremental pass runs under:
// its identifier, the replica that exported it (range transactions must land
// on the same server to import it) and the table's size in blocks as of the
// exporting transaction (the scan boundary). release ends that transaction.
type seedSnapshot struct {
	id      string
	server  string
	blocks  int64
	release func()
}

// end releases the exporting transaction; safe on a nil snapshot so a deferred
// call stays correct after a failed re-export.
func (s *seedSnapshot) end() {
	if s != nil && s.release != nil {
		s.release()
	}
}

// seedSnapshotLostError reports that the pass's exported snapshot cannot be
// used any more: SET TRANSACTION SNAPSHOT was refused (the exporting
// transaction is gone — a recovery conflict on the standby ends idle
// REPEATABLE READ sessions too), or the replica that exported it could not be
// reached again within seedPinAttempts (a pool of several standbys). The
// table pass starts over under a fresh snapshot, seedSnapshotRestarts times.
type seedSnapshotLostError struct{ err error }

func (e *seedSnapshotLostError) Error() string { return "seed snapshot lost: " + e.err.Error() }
func (e *seedSnapshotLostError) Unwrap() error { return e.err }

// seedRestartsExhaustedError reports that an incremental table pass started
// over seedSnapshotRestarts times and was abandoned; cause is the last
// restart's reason. repairSeed answers it by reading the table in full.
type seedRestartsExhaustedError struct {
	table  string
	losses int
	cause  error
}

func (e *seedRestartsExhaustedError) Error() string {
	return fmt.Sprintf("incremental pass of %s abandoned: its snapshot became unusable %d times (last cause: %v)", e.table, e.losses, e.cause)
}
func (e *seedRestartsExhaustedError) Unwrap() error { return e.cause }

// seedReplicaLaggingError reports a seed connection whose server has not
// replayed past C yet. beginAssertedSeedTxServer closes such a connection
// (not releases it — the pool's next idle connection would be the same one)
// so the caller can try another: beginRangeTx treats it like a connection
// that landed on another server, exportSeedSnapshot retries for a bounded
// time (retryWhileLagging).
type seedReplicaLaggingError struct {
	server string
	c      uint64
}

func (e *seedReplicaLaggingError) Error() string {
	return fmt.Sprintf("seed connection to %s has not replayed past C=%s yet", e.server, pglogrepl.LSN(e.c))
}

// seedLagWait waits d between lag retries, or returns ctx's error when the
// context ends first. A variable so tests replace the wall-clock wait with an
// immediate return (restored afterwards); production never changes it.
var seedLagWait = func(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// retryWhileLagging calls try until it returns something other than
// *seedReplicaLaggingError, at most attempts times, waiting wait between
// attempts (seedLagWait) unless ctx ends first. The last error is returned
// as is.
func retryWhileLagging(ctx context.Context, attempts int, wait time.Duration, try func() error) error {
	var err error
	for attempt := 1; ; attempt++ {
		err = try()
		var lagging *seedReplicaLaggingError
		if err == nil || !errors.As(err, &lagging) || attempt >= attempts {
			return err
		}
		if werr := seedLagWait(ctx, wait); werr != nil {
			return fmt.Errorf("%w (gave up waiting: %w)", err, werr)
		}
	}
}

// pinOutcome classifies one attempt of beginRangeTx's search for the
// exporting replica.
type pinOutcome int

const (
	pinUse        pinOutcome = iota // the connection is on the exporting replica
	pinTryAnother                   // another server, or one that lags behind C: close it and try the next
	pinFail                         // any other error: the attempt fails as is
)

// classifyPinAttempt decides what beginRangeTx does with one acquired
// connection: err is beginAssertedSeedTxServer's result, server the one it
// landed on, want the exporting replica.
func classifyPinAttempt(err error, server, want string) pinOutcome {
	if err != nil {
		var lagging *seedReplicaLaggingError
		if errors.As(err, &lagging) {
			return pinTryAnother
		}
		return pinFail
	}
	if server != want {
		return pinTryAnother
	}
	return pinUse
}

// seedPinAttempts bounds how many connections beginRangeTx tries to reach the
// replica that exported the snapshot. A connection that landed elsewhere is
// closed, not held, so the search never exhausts the pool: each attempt is
// either an idle connection the pool still has (drained of other servers as
// they are met) or a fresh connection with a fresh routing decision.
const seedPinAttempts = 16

// exportSeedSnapshot opens a REPEATABLE READ transaction on the replica at
// >= c, exports its snapshot and measures the table under it. The snapshot
// identifier is server-generated and validated before it is spliced into
// SET TRANSACTION SNAPSHOT.
func (s *seeder) exportSeedSnapshot(ctx context.Context, roPool *pgxpool.Pool, c uint64, table string) (*seedSnapshot, error) {
	var tx pgx.Tx
	var conn *pgxpool.Conn
	var server string
	// The first connection of a pass decides the exporting replica. One that
	// has not replayed past C yet is closed and the acquisition retried for a
	// bounded time (each fresh connection is routed anew on a pool of several
	// standbys); past the bound the error propagates and the activity retries.
	err := retryWhileLagging(ctx, seedExportLagAttempts, seedExportLagWait, func() error {
		var terr error
		tx, conn, server, terr = s.beginAssertedSeedTxServer(ctx, roPool, c)
		return terr
	})
	if err != nil {
		return nil, fmt.Errorf("begin snapshot tx: %w", err)
	}
	release := conn.Release
	fail := func(ferr error) (*seedSnapshot, error) {
		_ = tx.Rollback(ctx)
		release()
		return nil, ferr
	}
	var id string
	if qerr := tx.QueryRow(ctx, "SELECT pg_export_snapshot()").Scan(&id); qerr != nil {
		return fail(fmt.Errorf("export seed snapshot: %w", qerr))
	}
	if !snapshotIDRe.MatchString(id) {
		return fail(fmt.Errorf("unexpected snapshot identifier %q", id))
	}
	var blocks int64
	if qerr := tx.QueryRow(ctx,
		"SELECT pg_relation_size(('public.' || @table)::regclass) / current_setting('block_size')::bigint",
		pgx.NamedArgs{"table": table}).Scan(&blocks); qerr != nil {
		return fail(fmt.Errorf("relation size of %s: %w", table, qerr))
	}
	return &seedSnapshot{id: id, server: server, blocks: blocks, release: func() { _ = tx.Rollback(context.Background()); release() }}, nil
}

// beginRangeTx opens a range transaction on the replica that exported snap
// and imports the snapshot as the transaction's first statement. A connection
// that lands on another server (a read-only service fronting several
// standbys), or on one that has not replayed past C (the exporting replica
// has, by construction), is taken out of the pool and closed — holding it
// would let the search exhaust the pool and block on Acquire — and the next
// attempt gets another idle or a fresh connection, up to seedPinAttempts. A
// refused import, and an exhausted search, are reported as
// *seedSnapshotLostError: the pass starts over under a snapshot exported by
// whichever replica the next connection lands on.
func (s *seeder) beginRangeTx(ctx context.Context, roPool *pgxpool.Pool, c uint64, snap *seedSnapshot) (pgx.Tx, func(), error) {
	for attempt := 0; attempt < seedPinAttempts; attempt++ {
		tx, conn, server, err := s.beginAssertedSeedTxServer(ctx, roPool, c)
		switch classifyPinAttempt(err, server, snap.server) {
		case pinFail:
			return nil, nil, err
		case pinTryAnother:
			if err == nil { // another server: the lagging case was already closed by the assertion
				_ = tx.Rollback(ctx)
				_ = conn.Hijack().Close(ctx)
			}
			continue
		}
		if _, xerr := tx.Exec(ctx, "SET TRANSACTION SNAPSHOT '"+snap.id+"'"); xerr != nil {
			_ = tx.Rollback(ctx)
			conn.Release()
			return nil, nil, &seedSnapshotLostError{err: xerr}
		}
		return tx, conn.Release, nil
	}
	return nil, nil, &seedSnapshotLostError{err: pinExhaustedError(snap.server, seedPinAttempts)}
}

// pinExhaustedError names the cause when no connection reached the exporting
// replica: it is not a recovery conflict, and the log must not say so.
func pinExhaustedError(server string, attempts int) error {
	return fmt.Errorf("no connection reached replica %s (which exported the seed snapshot) in %d attempts — the read-only service spans several standbys or that replica lags behind C", server, attempts)
}

// snapshotIDRe matches pg_export_snapshot identifiers (hex groups joined by '-').
var snapshotIDRe = regexp.MustCompile(`^[0-9A-Fa-f-]+$`)

// beginAssertedSeedTxServer — COPIED from beginAssertedSeedTx (cdc_seed.go),
// with ONE difference: the assertion query also reports which server the
// pooled connection landed on (address:port), and the connection itself is
// handed back instead of only its release, so callers importing an exported
// snapshot can insist on the replica that exported it — a read-only service
// may front several standbys — and can close a connection that landed
// elsewhere instead of returning it. The assertion itself (standby of the
// RIGHT cluster, replayed past C, then REPEATABLE READ) is deliberately the
// same text; a change to one must be made to both. Two further differences:
// C is bound as a named argument (pgx.NamedArgs) rather than a positional
// one, and a connection that has not replayed past C is CLOSED (not
// released) and reported as *seedReplicaLaggingError, so the callers can
// try another connection instead of failing the pass (the original releases
// it and fails, which is right for its single-connection chunk loop).
func (s *seeder) beginAssertedSeedTxServer(ctx context.Context, roPool *pgxpool.Pool, c uint64) (pgx.Tx, *pgxpool.Conn, string, error) {
	conn, err := roPool.Acquire(ctx)
	if err != nil {
		return nil, nil, "", fmt.Errorf("acquire seed connection: %w", err)
	}
	var inRecovery, caughtUp bool
	var sysID, server string
	if qerr := conn.QueryRow(ctx,
		`SELECT pg_is_in_recovery(),
		        (SELECT system_identifier::text FROM pg_control_system()),
		        coalesce(pg_last_wal_replay_lsn() >= @c::pg_lsn, false),
		        coalesce(inet_server_addr()::text, 'local') || ':' || coalesce(inet_server_port()::text, '')`,
		pgx.NamedArgs{"c": pglogrepl.LSN(c).String()}).Scan(&inRecovery, &sysID, &caughtUp, &server); qerr != nil {
		conn.Release()
		return nil, nil, "", fmt.Errorf("assert seed snapshot preconditions: %w", qerr)
	}
	if !inRecovery {
		conn.Release()
		return nil, nil, "", fmt.Errorf("seed connection is not a standby (pg_is_in_recovery=false); refusing to seed off a primary at C=%s", pglogrepl.LSN(c))
	}
	if s.systemID != "" && sysID != s.systemID {
		conn.Release()
		return nil, nil, "", fmt.Errorf("seed connection belongs to cluster %s but the manifest records %s — RO DSN points at a different PostgreSQL cluster; refusing", sysID, s.systemID)
	}
	if !caughtUp {
		// Closed, not released: a released connection would be the pool's
		// next idle one and the caller would meet the same lagging server.
		_ = conn.Hijack().Close(ctx)
		return nil, nil, server, &seedReplicaLaggingError{server: server, c: c}
	}
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		conn.Release()
		return nil, nil, "", fmt.Errorf("begin seed tx: %w", err)
	}
	return tx, conn, server, nil
}
