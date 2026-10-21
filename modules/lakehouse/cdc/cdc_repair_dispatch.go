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

// cdc_repair_dispatch.go — the repair seed's dispatcher: what bootstrapSeed
// (cdc_control.go) runs instead of the plain table loop when the manifest
// carries repair_pending. It lists the epoch's seed markers once
// (fail-closed), decides each table's mode from the xid window and the plan
// (cdc_repair.go), runs the incremental read (cdc_repair_seed.go) or the
// bootstrap's own full read, and falls back to the full read when an
// incremental pass exhausts its snapshot restarts. Moved from
// cdc_repair_control.go unchanged.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
)

// --- repair seed -----------------------------------------------------------------

// repairSeed is what bootstrapSeed (cdc_control.go) runs instead of
// seeder.runAll when the manifest carries repair_pending: COPIED from runAll,
// with ONE difference — each table is read in the mode planRepairSeed
// decided, incrementally (cdc_repair_seed.go) or with the existing seedTable
// in full, neither truncating anything. It fails closed without the
// change-log (runAll seeds without checkpoints then): the xid watermark lives
// there, and seeding without it would quietly re-read every table in full.
// A table whose incremental pass is abandoned after the bounded snapshot
// restarts (seedRestartsExhaustedError) is read in full with the existing
// seedTable — the terminal rung of the pass's range ladder, so the seed
// always completes — after a fallback marker is written, so a retry of this
// activity goes straight to the full read (markFallback). Returns the
// per-table modes for the manifest, fallbacks reported as their own value.
func (c *cdcController) repairSeed(ctx context.Context, sd *seeder, roPool *pgxpool.Pool, consistent uint64, plans []*tablePlan, m *cdcManifest) (map[string]string, error) {
	if sd.ckpt == nil {
		return nil, fmt.Errorf("change-log unavailable — a repair seed needs the run's xid watermark; retrying")
	}
	// One listing, fail-closed (seedMarkers): the attempt fails rather than
	// reading tables whose markers are unknown; the markers survive for the
	// next attempt.
	done, fallback, err := sd.ckpt.seedMarkers(ctx)
	if err != nil {
		return nil, fmt.Errorf("repair seed: %w — failing the attempt rather than reading tables whose markers are unknown", err)
	}
	modes, window, err := c.planRepairSeed(ctx, sd.ckpt.cl, m, plans)
	if err != nil {
		return nil, err
	}
	budget, err := queryChunkBudget(ctx, roPool)
	if err != nil {
		return nil, err
	}
	sd.logger.Info("seed chunk budget", slog.Duration("budget", budget))
	todo := seedPlansToRun(plans, done)
	if skipped := len(plans) - len(todo); skipped > 0 {
		sd.logger.Info("repair seed: resuming — skipping tables already seeded in this epoch",
			slog.Int("skipped", skipped), slog.Int("remaining", len(todo)))
	}
	total := 0
	for _, p := range todo {
		var n int
		switch modes[p.srcTable] = repairSeedMode(modes[p.srcTable], fallback[p.srcTable]); modes[p.srcTable] {
		case seedModeIncremental:
			n, err = sd.seedTableIncremental(ctx, roPool, consistent, budget, p, window)
			var exhausted *seedRestartsExhaustedError
			if errors.As(err, &exhausted) {
				if merr := sd.ckpt.markFallback(ctx, p.srcTable, exhausted.losses, exhausted.cause.Error()); merr != nil {
					return nil, merr
				}
				modes[p.srcTable] = seedModeFullFallback
				sd.logger.Warn("repair seed: incremental pass abandoned — reading the table in full (short per-range transactions; its rows outrank the partial pass's)",
					slog.String("table", p.srcTable), slog.Int("snapshot_losses", exhausted.losses), slog.Any("last_cause", exhausted.cause))
				n, err = sd.seedTable(ctx, roPool, consistent, budget, p)
			}
		case seedModeFullFallback:
			sd.logger.Warn("repair seed: resuming the full read of a table whose incremental pass an earlier attempt abandoned",
				slog.String("table", p.srcTable))
			n, err = sd.seedTable(ctx, roPool, consistent, budget, p)
		default:
			n, err = sd.seedTable(ctx, roPool, consistent, budget, p)
		}
		if err != nil {
			return nil, fmt.Errorf("seed %s (%s): %w", p.srcTable, modes[p.srcTable], err)
		}
		total += n
	}
	sd.logger.Info("repair seed complete (all tables)", slog.Int("tables", len(plans)), slog.Int("rows", total), slog.Uint64("C", consistent))
	return seedModeNames(modes), nil
}

// planRepairSeed decides the repair seed's per-table modes and its xid window
// from the watermark the watchdog left in the run namespace and the cluster's
// current xid counter (repairWindow). Without a usable window every table is
// read in full; so are the tables the repair's prepare step created and the
// ones that are not plain heaps. c.pool must be the source (primary) pool.
func (c *cdcController) planRepairSeed(ctx context.Context, cl changeLog, m *cdcManifest, plans []*tablePlan) (map[string]seedMode, xidWindow, error) {
	wm, err := readXidWatermark(ctx, cl)
	if err != nil {
		return nil, xidWindow{}, fmt.Errorf("read xid watermark: %w", err)
	}
	next8, err := queryNextXid8(ctx, c.pool)
	if err != nil {
		return nil, xidWindow{}, fmt.Errorf("query next xid: %w", err)
	}
	window, why := repairWindow(wm, next8)
	if !window.valid() {
		c.logger.Warn("CDC repair seed: no usable xid window — every table is re-seeded in full",
			slog.String("run_id", m.RunID), slog.String("reason", why))
	}
	forceFull := make(map[string]bool, len(m.FullTables))
	for _, t := range m.FullTables {
		forceFull[t] = true
	}
	tables := make([]string, len(plans))
	for i, p := range plans {
		tables[i] = p.srcTable
	}
	nonPlain, err := queryNonPlainTables(ctx, c.pool, tables)
	if err != nil {
		return nil, xidWindow{}, err
	}
	for t := range nonPlain {
		forceFull[t] = true
	}
	modes := repairModes(plans, window.valid(), forceFull)
	c.logger.Warn("CDC repair seed: table modes decided",
		slog.String("run_id", m.RunID), slog.Int("epoch", m.Epoch), slog.Bool("xid_window", window.valid()),
		slog.Uint64("xid_lo", uint64(window.Lo)), slog.Int("non_plain_tables", len(nonPlain)),
		slog.String("modes", repairModesSummary(seedModeNames(modes))))
	return modes, window, nil
}
