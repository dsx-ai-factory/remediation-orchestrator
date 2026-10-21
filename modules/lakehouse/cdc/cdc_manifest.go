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

// cdc_manifest.go — the run manifest (what makes a restart resumable) and the
// controller's lazily-built state store. The manifest is written AT slot
// creation (early attach) and read by every workflow probe; slotResumable is
// the paired source-side check.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

// store returns the controller's CDC state store, constructed once (the s3
// backend holds an S3 client worth reusing across the per-second manifest
// re-checks). Controllers are single-goroutine (one per activity/handler).
func (c *cdcController) store(ctx context.Context) (cdcStore, error) {
	if c.st == nil {
		cs, err := newCDCStore(ctx, c.mc)
		if err != nil {
			return nil, err
		}
		c.st = cs
	}
	return c.st, nil
}

// close releases the controller's cached store client (cdcStore.close) —
// controllers are per-activity constructs under the dynamic module loader,
// so activity wrappers defer this (review afa7e757).
func (c *cdcController) close() {
	if c.st != nil {
		_ = c.st.close()
		c.st = nil
	}
}

func (c *cdcController) manifest(ctx context.Context) (*cdcManifest, error) {
	cs, err := c.store(ctx)
	if err != nil {
		return nil, err
	}
	return readManifest(ctx, cs)
}

func (c *cdcController) saveManifest(ctx context.Context, m *cdcManifest) error {
	cs, err := c.store(ctx)
	if err != nil {
		return err
	}
	return writeManifest(ctx, cs, m)
}

func (c *cdcController) removeManifest(ctx context.Context) error {
	cs, err := c.store(ctx)
	if err != nil {
		return err
	}
	return cs.deleteState(ctx, cdcManifestFile)
}

const cdcManifestFile = "cdc_manifest.json"

// cdcManifest persists the coordinates of a bootstrapped run. It is written AT
// SLOT CREATION (early attach: the stager/applier workflows attach as soon as
// it exists, while the seed still runs), and SeedComplete flips true when the
// seed activity finishes. The cdc-manager resumes an incomplete seed (it is
// idempotent under the dedup views), retrying with backoff indefinitely —
// and createSlotAndRecord deletes any stale manifest before recreating the
// slot.
type cdcManifest struct {
	RunID         string `json:"run_id"`
	ConsistentLSN string `json:"consistent_lsn"` // the consistent point C (= the slot's ConsistentPoint, set at creation); seed stamps at C, applier floors at C, RO-replay gate waits for the replica to reach C
	SlotName      string `json:"slot_name"`
	SystemID      string `json:"system_id"`       // source cluster identity (informational)
	SlotCreatedAt string `json:"slot_created_at"` // informational (humans debug with clocks, the invariant uses LSNs)
	SavedAt       string `json:"saved_at"`
	SeedComplete  bool   `json:"seed_complete"`

	// Repair bookkeeping (cdc_repair.go) — zero for every run that was never repaired in place.
	ApplierFloorLSN string            `json:"applier_floor_lsn,omitempty"` // the run's FIRST C: the applier floors here, not at a repair's new C
	Epoch           int               `json:"epoch,omitempty"`             // repairs of this run; part of the stager and seed-complete fences
	RepairPending   bool              `json:"repair_pending,omitempty"`    // a repair's seed is owed (set with the new slot, cleared when it completes)
	FullTables      []string          `json:"full_tables,omitempty"`       // raw tables the repair created: read in full by the repair seed
	LastRepairModes map[string]string `json:"last_repair_modes,omitempty"` // how the last repair read each table
}

// readManifest returns nil (no error) when no manifest exists. Durability is
// the store's contract (an atomic PUT on the S3 store) — the
// manifest is the resume marker; a torn/empty blob must never be visible.
func readManifest(ctx context.Context, cs cdcStore) (*cdcManifest, error) {
	data, err := cs.readState(ctx, cdcManifestFile)
	if err != nil || data == nil {
		return nil, err
	}
	var m cdcManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse %s in %s: %w", cdcManifestFile, cs.where(), err)
	}
	return &m, nil
}

func writeManifest(ctx context.Context, cs cdcStore, m *cdcManifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return cs.writeState(ctx, cdcManifestFile, data)
}

// slotResumable checks whether the configured slot can be attached to: it must
// exist, not be invalidated, and have no other consumer attached. A definitive
// "no" comes back as (false, reason, nil); a transient query failure comes back
// as an error so the caller can abort rather than mistake it for slot-gone.
func (c *cdcController) slotResumable(ctx context.Context, slot string) (bool, string, error) {
	for attempt := 0; ; attempt++ {
		var active bool
		var walStatus string
		err := c.pool.QueryRow(ctx,
			"SELECT active, coalesce(wal_status,'') FROM pg_replication_slots WHERE slot_name=$1", slot).
			Scan(&active, &walStatus)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return false, "slot does not exist", nil
		case err != nil:
			return false, "", fmt.Errorf("query pg_replication_slots: %w", err)
		}
		if walStatus == "lost" {
			return false, "wal_status=lost (invalidated; WAL gone — re-seed required)", nil
		}
		if !active {
			return true, "", nil
		}
		// active right after a crash is usually the previous process's walsender
		// not reaped yet. Give it a short grace before declaring the slot busy —
		// a premature fresh fallback would drop it and force a full re-seed.
		if attempt >= 3 {
			return false, "slot has an active consumer (walsender still attached)", nil
		}
		c.logger.Info("CDC resume check: slot still active; waiting for walsender to detach",
			slog.Int("attempt", attempt+1))
		select {
		case <-ctx.Done():
			return false, "", ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}
