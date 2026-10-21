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

// cdc_repair_ckpt.go — the seed checkpointer's repair additions: a block-range
// progress record for the incremental read (cdc_repair_seed.go) and clearing
// a namespace's checkpoints when a repair starts the next seed epoch. Both
// are methods on *seedCheckpointer with the same key scheme as
// cdc_seed_ckpt.go; the progress writes keep its fail-open contract, while
// the pass and fallback markers and the repair's marker listing (seedMarkers)
// are strict, each for the reason given at its definition. The block record
// is its own blob type with
// the keyset hwm's JSON keys plus the pass number, so main's loadHWM rejects
// it by key shape (["ctid"] is never a plan's key) and loadBlockHWM rejects a
// keyset cursor the same way.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

// seedBlockCursorCol marks a block-range checkpoint in the same hwm object
// the keyset seed uses, so neither path resumes from the other's cursor.
const seedBlockCursorCol = "ctid"

// seedBlockHWM is the block-range progress blob: the keyset hwm's shape
// (version, key_cols, cursor, rows) with KeyCols fixed to [ctid] and the pass
// number added.
type seedBlockHWM struct {
	Version int               `json:"version"`
	KeyCols []string          `json:"key_cols"`
	Cursor  []seedCursorValue `json:"cursor"`
	Rows    int               `json:"rows"`
	Pass    int               `json:"pass,omitempty"` // incremental read passes made over the table so far
}

// loadBlockHWM reports how far a previous incremental attempt got (next
// block, rows flushed) and the pass number it was on. The progress is
// informational: a table pass always starts from block 0 under one snapshot,
// so it is never resumed under another; the pass number lets the next read
// stamp its rows above the previous read's.
func (s *seedCheckpointer) loadBlockHWM(ctx context.Context, table string) (next int64, rows, pass int, ok bool) {
	if s == nil {
		return 0, 0, 0, false
	}
	data, err := s.cl.Read(ctx, seedHWMKey(table))
	if err != nil {
		if !errors.Is(err, errChangeLogKeyNotFound) {
			s.logger.Warn("seed checkpoint: block hwm read failed — previous progress unknown",
				slog.String("table", table), slog.Any("err", err))
		}
		return 0, 0, 0, false
	}
	var hwm seedBlockHWM
	if jerr := json.Unmarshal(data, &hwm); jerr != nil || hwm.Version != seedCkptVersion ||
		len(hwm.KeyCols) != 1 || hwm.KeyCols[0] != seedBlockCursorCol || len(hwm.Cursor) != 1 || hwm.Cursor[0].T != "i" {
		return 0, 0, 0, false
	}
	nb, perr := strconv.ParseInt(hwm.Cursor[0].V, 10, 64)
	if perr != nil || nb < 0 {
		return 0, 0, 0, false
	}
	return nb, hwm.Rows, hwm.Pass, true
}

// saveBlockHWM records a flushed block boundary of an incremental read. Like
// saveHWM it is called only after the range's flush returned, and a failed
// write is a warning: the next attempt re-reads the table from block 0 anyway.
func (s *seedCheckpointer) saveBlockHWM(ctx context.Context, table string, next int64, rows, pass int) {
	if s == nil {
		return
	}
	data, err := json.Marshal(seedBlockHWM{
		Version: seedCkptVersion, KeyCols: []string{seedBlockCursorCol},
		Cursor: []seedCursorValue{{T: "i", V: strconv.FormatInt(next, 10)}}, Rows: rows, Pass: pass,
	})
	if err == nil {
		err = s.cl.Put(ctx, seedHWMKey(table), data)
	}
	if err != nil {
		s.logger.Warn("seed checkpoint: block hwm write failed (progress report only)",
			slog.String("table", table), slog.Any("err", err))
	}
}

// markPassStarted records, BEFORE any row of the pass is emitted, that pass
// number `pass` is in use for the table (a block record at block 0): a retry
// after a crash derives pass+1 from it (loadBlockHWM → prevPass+1) and can
// never stamp a second snapshot's rows with the same pass, which would make
// two reads of a key tie in the views. Unlike the progress writes it is
// strict — a failed write fails the attempt — because the pass number is
// what the ordering guarantee rests on.
func (s *seedCheckpointer) markPassStarted(ctx context.Context, table string, pass int) error {
	if s == nil {
		return nil
	}
	data, err := json.Marshal(seedBlockHWM{
		Version: seedCkptVersion, KeyCols: []string{seedBlockCursorCol},
		Cursor: []seedCursorValue{{T: "i", V: "0"}}, Rows: 0, Pass: pass,
	})
	if err == nil {
		err = s.cl.Put(ctx, seedHWMKey(table), data)
	}
	if err != nil {
		return fmt.Errorf("record seed pass %d of %s before reading: %w", pass, table, err)
	}
	return nil
}

// seedFallbackKey marks a table whose incremental pass was abandoned and that
// is read in full instead (seed/<table>.fallback).
func seedFallbackKey(table string) string { return seedCkptPrefix + table + ".fallback" }

// seedFallbackMarker is the .fallback blob's content — existence is the
// signal, the fields explain it.
type seedFallbackMarker struct {
	Losses int    `json:"losses"` // how many times the pass's snapshot became unusable
	Cause  string `json:"cause"`  // the last restart's reason
	At     string `json:"at"`
}

// markFallback records, BEFORE the first row of the full read, that the
// table's incremental pass was abandoned and the table is read in full: a
// retry of the seed activity must go straight to the full read. It cannot
// resume the incremental pass — the full read keeps its keyset progress under
// the same hwm key, which loadBlockHWM rejects, so another incremental attempt
// would start at pass 0 and stamp rows with an ordering tuple already used.
// Strict like markPassStarted; cleared with every other marker at the next
// repair's begin step.
func (s *seedCheckpointer) markFallback(ctx context.Context, table string, losses int, cause string) error {
	if s == nil {
		return nil
	}
	data, err := json.Marshal(seedFallbackMarker{Losses: losses, Cause: cause, At: time.Now().UTC().Format(time.RFC3339)})
	if err == nil {
		err = s.cl.Put(ctx, seedFallbackKey(table), data)
	}
	if err != nil {
		return fmt.Errorf("record full-read fallback of %s: %w", table, err)
	}
	return nil
}

// seedMarkers reads the run namespace's seed markers ONCE and returns the
// tables marked done and the tables marked for a full-read fallback. Unlike
// doneTables (fail-open, which is right for the bootstrap: its worst case is
// a re-seed) a listing failure is returned, not hidden. The repair dispatcher
// must not run on an unknown marker state: without the done set it would
// re-read finished tables, and without the fallback set a table whose full
// read already began would start another incremental pass at pass 0 — the
// hwm key then holds the full read's keyset cursor, not a block record, so
// nothing raises the pass number — and stamp rows with an ordering tuple the
// abandoned pass already used. The attempt fails instead; the markers stay
// for the next one.
func (s *seedCheckpointer) seedMarkers(ctx context.Context) (done, fallback map[string]bool, err error) {
	if s == nil {
		return nil, nil, nil
	}
	keys, err := s.cl.List(ctx, seedCkptPrefix)
	if err != nil {
		return nil, nil, fmt.Errorf("list seed markers under %s: %w", seedCkptPrefix, err)
	}
	done, fallback = make(map[string]bool), make(map[string]bool)
	for _, k := range keys {
		base, found := strings.CutPrefix(k, seedCkptPrefix)
		if !found {
			continue
		}
		switch {
		case strings.HasSuffix(base, ".done"):
			if table := strings.TrimSuffix(base, ".done"); table != "" {
				done[table] = true
			}
		case strings.HasSuffix(base, ".fallback"):
			if table := strings.TrimSuffix(base, ".fallback"); table != "" {
				fallback[table] = true
			}
		}
	}
	return done, fallback, nil
}

// clear removes every seed checkpoint in the run namespace. A repair starts a
// new seed epoch in the same namespace; the previous epoch's done markers must
// not make it skip tables.
func (s *seedCheckpointer) clear(ctx context.Context) error {
	if s == nil {
		return nil
	}
	keys, err := s.cl.List(ctx, seedCkptPrefix)
	if err != nil {
		return err
	}
	for _, k := range keys {
		if derr := s.cl.Delete(ctx, k); derr != nil {
			return fmt.Errorf("delete %s: %w", k, derr)
		}
	}
	return nil
}
