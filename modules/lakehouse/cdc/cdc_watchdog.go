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

// cdc_watchdog.go — the slot watchdog (the design doc's "Slot hygiene" item):
// an independent monitor for the CDC replication slot, deliberately decoupled
// from the stager/applier lifecycle so it keeps watching when the CDC pipeline
// is stopped, wedged, or failed closed — exactly the states in which the
// persistent slot pins WAL on the source.
//
// Execution model: one observe/decide/act tick per call (tick), driven by the
// eternal cdc-manager workflow (cdc_manager.go) which carries wdState between
// ticks and survives process restarts and pod failover.
//
// Escalation ladder (the 3-layer design):
//   L1 (guarantee): max_slot_wal_keep_size on the source, enforced by the
//       Postgres checkpointer — it cannot die with any Remediation Orchestrator process. Set on
//       the local dev PG; real sources set it via maestro-db deployment values.
//   L2 (this file): warn at 50% of cdc_slot_budget_bytes, error at 80%, and
//       DROP the slot only on a sustained compound predicate — retained >=
//       budget AND not draining (confirmed_flush_lsn not moving) for
//       cdcWatchdogBreachPolls consecutive polls, re-checked on fresh state
//       immediately before the drop. A slot that is over budget but actively
//       catching up is never killed: a backfill burst is lag, not failure. A
//       healthy-but-idle pipeline never trips it either — the stager confirms
//       keepalive WAL positions between transactions (see cdc_stager.go), so
//       sustained non-advancement while over budget genuinely means the
//       consumer is gone or wedged (an attached walsender is terminated before
//       the drop). An idle-too-long slot (not confirming for
//       cdc_slot_max_idle_seconds while holding WAL) is notified, not killed.
//   L3: wal_status='lost' means L1 already fired and the slot is unusable —
//       drop the husk and declare replication failed.
//
// Recovery after any drop is deliberate: the cdc-manager notices the lost
// slot on its next probe and STOPS (no auto-re-seed — see cdc_manager.go
// "Stop-on-slot-loss"); an operator re-seeds with POST /lakehouse/cdc/start.
// Never "resume from an old backup" — a new slot plus an older seed leaves a
// silent gap.

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pglogrepl"
	"github.com/jackc/pgx/v5/pgxpool"
)

// cdcWatchdogBreachPolls is how many consecutive over-budget-and-stalled polls
// it takes to drop the slot (hysteresis against transient spikes / races with a
// restarting stager). With the 30s workflow poll this is ~90s sustained.
const cdcWatchdogBreachPolls = 3

type cdcWatchdog struct {
	connString string // query DSN (replication= stripped)
	slotName   string
	budget     int64         // drop threshold in retained-WAL bytes
	maxIdle    time.Duration // notify when the slot hasn't confirmed for this long
	logger     *slog.Logger
}

// slotObs is one poll's view of pg_replication_slots for our slot.
type slotObs struct {
	exists    bool
	active    bool
	activePID int
	walStatus string // reserved | extended | unreserved | lost
	retained  int64  // pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn)
	confirmed uint64 // confirmed_flush_lsn
}

// wdState is the cross-poll memory, carried between ticks by the watchdog
// workflow (exported fields: it is serialized into workflow state).
type wdState struct {
	Breach        int       `json:"breach"`         // consecutive over-budget-and-stalled polls
	LastConfirmed uint64    `json:"last_confirmed"` // confirmed_flush_lsn high-water
	LastAdvance   time.Time `json:"last_advance"`   // when confirmed_flush_lsn last moved
}

type wdAction int

const (
	wdNone wdAction = iota
	wdWarn
	wdError
	wdDropBreach // sustained over-budget + not draining
	wdDropLost   // L1 invalidated the slot; drop the husk
)

// wdDecide is the pure per-poll decision: next state, action, human message.
// Kill rules: never on size alone, never while draining; only sustained
// (breachPolls) over-budget-and-stalled, or an already-lost slot.
func wdDecide(st wdState, obs slotObs, budget int64, maxIdle time.Duration, breachPolls int, now time.Time) (wdState, wdAction, string) {
	if !obs.exists {
		return wdState{}, wdNone, "no slot"
	}

	// ANY movement of confirmed_flush_lsn is evidence of a live consumer; a
	// REGRESSION means the slot (or the whole cluster) was recreated between
	// polls — re-baseline to the new position rather than comparing against a
	// stale high-water, which would read a healthy draining slot as stalled.
	advanced := obs.confirmed != st.LastConfirmed || st.LastAdvance.IsZero()
	if advanced {
		st.LastConfirmed = obs.confirmed
		st.LastAdvance = now
	}

	if obs.walStatus == "lost" {
		st.Breach = 0
		return st, wdDropLost, "wal_status=lost (source invalidated the slot; max_slot_wal_keep_size fired)"
	}

	if budget > 0 && obs.retained >= budget && !advanced {
		st.Breach++
		if st.Breach >= breachPolls {
			return st, wdDropBreach, fmt.Sprintf(
				"retained %d B >= budget %d B and not draining for %d polls", obs.retained, budget, st.Breach)
		}
		return st, wdError, fmt.Sprintf(
			"retained %d B >= budget %d B and not draining (%d/%d polls to drop)", obs.retained, budget, st.Breach, breachPolls)
	}
	st.Breach = 0

	switch {
	case obs.walStatus == "unreserved":
		// Under max_slot_wal_keep_size pressure — the checkpointer may invalidate soon.
		return st, wdError, "wal_status=unreserved (at risk of invalidation by max_slot_wal_keep_size)"
	case budget > 0 && obs.retained >= budget*8/10:
		return st, wdError, fmt.Sprintf("retained %d B >= 80%% of budget %d B", obs.retained, budget)
	case obs.retained > 0 && maxIdle > 0 && now.Sub(st.LastAdvance) >= maxIdle:
		return st, wdError, fmt.Sprintf(
			"slot holding %d B and has not confirmed for %s (walsender attached=%v)", obs.retained, now.Sub(st.LastAdvance).Round(time.Second), obs.active)
	case budget > 0 && obs.retained >= budget/2:
		return st, wdWarn, fmt.Sprintf("retained %d B >= 50%% of budget %d B", obs.retained, budget)
	}
	return st, wdNone, ""
}

// tick runs one poll: observe the slot, decide, act (log or drop). Returns the
// next state; on an observe failure it returns an error and the caller keeps
// the previous state for the next tick.
func (wd *cdcWatchdog) tick(ctx context.Context, pool *pgxpool.Pool, st wdState) (wdState, error) {
	obs, err := wd.observe(ctx, pool)
	if err != nil {
		return st, err
	}

	var action wdAction
	var msg string
	st, action, msg = wdDecide(st, obs, wd.budget, wd.maxIdle, cdcWatchdogBreachPolls, time.Now())
	attrs := []any{
		slog.String("slot", wd.slotName),
		slog.String("detail", msg),
		slog.Bool("active", obs.active),
		slog.String("wal_status", obs.walStatus),
		slog.Int64("retained_bytes", obs.retained),
		slog.Int64("budget_bytes", wd.budget),
		slog.Int("breach", st.Breach),
	}
	switch action {
	case wdWarn:
		wd.logger.Warn("cdc watchdog: slot over threshold", attrs...)
	case wdError:
		wd.logger.Error("cdc watchdog: slot unhealthy", attrs...)
	case wdDropBreach, wdDropLost:
		// Re-observe immediately before the irreversible action: the deciding
		// observation is up to a poll old, and a racing stager restart may have
		// just recreated or advanced the slot. Abort unless the predicate still
		// holds on fresh state (breach counting resumes on later polls).
		fresh, ferr := wd.observe(ctx, pool)
		if ferr != nil {
			return st, fmt.Errorf("pre-drop re-check: %w", ferr)
		}
		stillLost := fresh.exists && fresh.walStatus == "lost"
		stillBreach := fresh.exists && wd.budget > 0 && fresh.retained >= wd.budget && fresh.confirmed == obs.confirmed
		if !stillLost && !stillBreach {
			wd.logger.Warn("cdc watchdog: drop aborted — slot state changed on re-check", attrs...)
			return st, nil
		}
		wd.logger.Error("cdc watchdog: DROPPING SLOT", attrs...)
		if _, err := evictAndDropSlot(ctx, pool, wd.slotName); err != nil {
			return st, fmt.Errorf("drop slot: %w", err)
		}
		st = wdState{}
		wd.logger.Error("cdc watchdog: replication declared FAILED — slot dropped to protect the source; "+
			"the cdc-manager will STOP (no auto-re-seed) — re-seed with POST /lakehouse/cdc/start",
			slog.String("slot", wd.slotName))
	}
	return st, nil
}

// observe reads our slot's row from pg_replication_slots (exists=false if absent).
func (wd *cdcWatchdog) observe(ctx context.Context, pool *pgxpool.Pool) (slotObs, error) {
	rows, err := pool.Query(ctx, `
		SELECT active, coalesce(active_pid, 0), coalesce(wal_status, ''),
		       coalesce(pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn), 0)::bigint,
		       coalesce(confirmed_flush_lsn::text, '0/0')
		FROM pg_replication_slots WHERE slot_name = $1`, wd.slotName)
	if err != nil {
		return slotObs{}, err
	}
	defer rows.Close()
	if !rows.Next() {
		return slotObs{}, rows.Err()
	}
	var obs slotObs
	var confirmed string
	if err := rows.Scan(&obs.active, &obs.activePID, &obs.walStatus, &obs.retained, &confirmed); err != nil {
		return slotObs{}, err
	}
	obs.exists = true
	lsn, perr := pglogrepl.ParseLSN(confirmed)
	if perr != nil {
		// A zero confirmed would bias the kill decision; fail the poll instead.
		return slotObs{}, fmt.Errorf("parse confirmed_flush_lsn %q: %w", confirmed, perr)
	}
	obs.confirmed = uint64(lsn)
	return obs, nil
}
