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

// cdc_repair_record.go — the stopped-run record (cdc_stopped_run.json in the
// state store root). The manager's stop-on-slot-loss path keeps today's
// semantics — slot dropped, manifest REMOVED, manager completes — so a plain
// POST /start still bootstraps fresh and the footprint workflows still run
// against a stopped pipeline. What makes the stopped run repairable later is
// this record, written just before the manifest is removed (and only when
// cdc_repair_enabled is set): the run id (whose change-log namespace, with
// the staged segments and the xid watermark, survives until a fresh
// bootstrap's superseded-run GC removes it), the epoch to continue from, the
// run's first consistent point as the applier floor, the slot name and
// source identity to refuse a changed configuration, and the stop time.
//
// Lifetime: written by the self-stop; read by POST /lakehouse/cdc/repair and
// the repair's begin step; removed once the begin step has written the new
// manifest for the run (the manifest then refuses further repairs), or when
// the begin step finds it stale (its run namespace is gone). The repair
// cleanup rewrites it when it undoes a begin that got as far as the manifest.

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const cdcStoppedRunFile = "cdc_stopped_run.json"

type cdcStoppedRun struct {
	RunID           string `json:"run_id"`
	Epoch           int    `json:"epoch"`             // the stopped run's epoch; a repair writes epoch+1
	ApplierFloorLSN string `json:"applier_floor_lsn"` // the run's FIRST C (segments staged before the loss lie above it)
	SlotName        string `json:"slot_name"`
	SystemID        string `json:"system_id"`              // pg_control_system(): names the CLUSTER
	Database        string `json:"database,omitempty"`     // current_database(): the database within it
	DatabaseOID     uint32 `json:"database_oid,omitempty"` // its oid (a dropped-and-recreated database of the same name is a different source)
	StoppedAt       string `json:"stopped_at"`
	// PreviousSeedChecked is set once the begin step has compared the plan
	// against the previous epoch's done markers (recordTablesWithoutPreviousSeed)
	// — the markers are cleared right after, so a retry must not repeat the
	// check against an empty namespace and send every table to a full read.
	PreviousSeedChecked bool `json:"previous_seed_checked,omitempty"`
	// FullTables are raw Delta tables the repair's prepare step found missing,
	// recorded here BEFORE they are created so a crash between the CREATE and
	// the manifest write cannot turn them into incremental reads (which would
	// never deliver their rows from before the watermark).
	FullTables []string `json:"full_tables,omitempty"`
}

// stoppedRunFromManifest derives the record from the run's last manifest.
// The floor falls back to C for manifests written before repairs existed.
func stoppedRunFromManifest(m *cdcManifest, now time.Time) *cdcStoppedRun {
	return &cdcStoppedRun{
		RunID:           m.RunID,
		Epoch:           m.Epoch,
		ApplierFloorLSN: m.applierFloor(),
		SlotName:        m.SlotName,
		SystemID:        m.SystemID,
		StoppedAt:       now.UTC().Format(time.RFC3339),
		FullTables:      m.FullTables,
	}
}

// sourceIdentity is what a stopped run is bound to on the PostgreSQL side:
// the cluster (system identifier) and the database within it. The system
// identifier alone would accept another database of the same cluster, whose
// identically named tables would then be read incrementally from the
// wrong watermark.
type sourceIdentity struct {
	SystemID    string
	Database    string
	DatabaseOID uint32
}

// querySourceIdentity reads the identity through an ordinary connection.
func querySourceIdentity(ctx context.Context, pool *pgxpool.Pool) (sourceIdentity, error) {
	var id sourceIdentity
	if err := pool.QueryRow(ctx, `
		SELECT system_identifier::text, current_database(),
		       (SELECT oid FROM pg_database WHERE datname = current_database())
		FROM pg_control_system()`).Scan(&id.SystemID, &id.Database, &id.DatabaseOID); err != nil {
		return id, fmt.Errorf("read source identity: %w", err)
	}
	return id, nil
}

// fillSourceIdentity stores the live identity in a record about to be
// written. Best-effort at write time — the stop must proceed whether or not
// the identity could be read — but not optional for the repair: a record
// without it is refused by checkSourceIdentity (POST /lakehouse/cdc/start
// bootstraps fresh), which is why the warning names the consequence. The
// restore paths (recoverPendingManifestWithoutSlot, the cleanup's record
// rebuild) fill it the same way; the refusal is the backstop behind them.
func fillSourceIdentity(ctx context.Context, pool *pgxpool.Pool, rec *cdcStoppedRun, logger *slog.Logger) {
	if pool == nil {
		return
	}
	id, err := querySourceIdentity(ctx, pool)
	if err != nil {
		logger.Warn("CDC: stopped-run record written without the source's database identity — /repair will refuse it (POST /lakehouse/cdc/start bootstraps fresh)", slog.Any("err", err))
		return
	}
	if rec.SystemID == "" {
		rec.SystemID = id.SystemID
	}
	rec.Database, rec.DatabaseOID = id.Database, id.DatabaseOID
}

// checkSourceIdentity refuses a repair whose source is not the stopped run's:
// another cluster, another database of the same cluster — or a record that
// cannot prove the database at all. The record is written best-effort at the
// self-stop, so the identity can be missing (the source was unreachable when
// the run stopped); such a record is refused rather than compared partially,
// because a repair binds the new slot's stream to the old run's segments and
// watermark, and that is only sound when the database is known to be the
// same. The record and its identity fields ship together, so there is no
// older record shape to accept.
func checkSourceIdentity(rec *cdcStoppedRun, id sourceIdentity) error {
	if rec.SystemID != "" && id.SystemID != rec.SystemID {
		return repairRefused(fmt.Sprintf("stopped run %s streamed from cluster %s but the source is now cluster %s — its watermark and segments mean nothing here; POST /lakehouse/cdc/start bootstraps fresh", rec.RunID, rec.SystemID, id.SystemID))
	}
	if rec.Database == "" || rec.DatabaseOID == 0 {
		return repairRefused(fmt.Sprintf("stopped-run record of run %s carries no database identity — the identity could not be read when the run stopped; POST /lakehouse/cdc/start bootstraps fresh", rec.RunID))
	}
	if id.Database != rec.Database || id.DatabaseOID != rec.DatabaseOID {
		return repairRefused(fmt.Sprintf("stopped run %s streamed from database %q (oid %d) but the source is now database %q (oid %d) of the same cluster — a different database is a fresh pipeline; POST /lakehouse/cdc/start bootstraps fresh", rec.RunID, rec.Database, rec.DatabaseOID, id.Database, id.DatabaseOID))
	}
	return nil
}

// readStoppedRun returns nil (no error) when no record exists.
func readStoppedRun(ctx context.Context, cs cdcStore) (*cdcStoppedRun, error) {
	data, err := cs.readState(ctx, cdcStoppedRunFile)
	if err != nil || data == nil {
		return nil, err
	}
	var r cdcStoppedRun
	if jerr := json.Unmarshal(data, &r); jerr != nil {
		return nil, fmt.Errorf("parse %s in %s: %w", cdcStoppedRunFile, cs.where(), jerr)
	}
	return &r, nil
}

func writeStoppedRun(ctx context.Context, cs cdcStore, r *cdcStoppedRun) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return cs.writeState(ctx, cdcStoppedRunFile, data)
}

func removeStoppedRun(ctx context.Context, cs cdcStore) error {
	return cs.deleteState(ctx, cdcStoppedRunFile)
}

// recordStoppedRun is the self-stop hook (dropSlotAndManifest, after the slot
// is confirmed gone and before the manifest is removed): it writes the
// stopped-run record from the current manifest. Best-effort by design — the
// stop itself must proceed exactly as before whether or not the record could
// be written; a failure only means the run cannot be repaired in place and
// is logged as such.
func (c *cdcController) recordStoppedRun(ctx context.Context, srcPool *pgxpool.Pool) {
	m, err := c.manifest(ctx)
	if err == nil && m == nil {
		return // nothing stopped that could be repaired
	}
	if err == nil {
		cs, serr := c.store(ctx)
		if serr != nil {
			err = serr
		} else {
			rec := stoppedRunFromManifest(m, time.Now())
			fillSourceIdentity(ctx, srcPool, rec, c.logger) // the source is still reachable: the slot was just dropped there
			err = writeStoppedRun(ctx, cs, rec)
		}
	}
	if err != nil {
		c.logger.Error("CDC: stopped-run record NOT written — this run cannot be repaired in place (POST /lakehouse/cdc/start re-seeds)", slog.Any("err", err))
		return
	}
	c.logger.Warn("CDC: stopped-run record written — POST /lakehouse/cdc/repair repairs the run in place; a plain POST /start bootstraps fresh and discards it",
		slog.String("run_id", m.RunID), slog.Int("epoch", m.Epoch), slog.String("applier_floor", m.applierFloor()))
}
