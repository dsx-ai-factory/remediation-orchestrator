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

// cdc_seed_ckpt.go — per-table / per-chunk seed checkpoints, so a mid-seed
// activity restart RESUMES instead of re-seeding every table from row 0.
//
// Motivation: the seed runs as one activity that seeds every table
// sequentially, so without checkpoints ANY mid-seed worker restart (deploy,
// image roll, pod eviction) throws away all completed work and re-seeds
// every table from row 0. On large databases a seed whose duration exceeds
// the deploy interval can be interrupted on every attempt and never
// complete; checkpoints bound the cost of an interruption to about one
// chunk.
//
// State lives in the RUN namespace of the CDC store (the same per-run
// changeLog the stager/applier use), under its own key prefix:
//
//	seed/<table>.done  — the table's seed finished (written after the final flush)
//	seed/<table>.hwm   — last durably-flushed keyset boundary + rows so far
//	                     (written after EACH chunk flush; ~one tiny PUT per chunk)
//
// Run-namespaced on purpose: a fresh run gets a fresh runID namespace (so it
// starts with no checkpoints by construction) and superseded-run GC
// (gcSupersededRuns / deleteRun) cleans checkpoints up with everything else.
// The keys are disjoint from the txn/ scheme and the applier's "hwm" object.
//
// FAIL-OPEN, always: checkpoints are a RESUME OPTIMIZATION only. Correctness
// still rests entirely on the dedup views absorbing duplicate seed rows —
// exactly as it does for today's whole-activity re-run. Missing, unreadable,
// corrupt, version-mismatched, or key-shape-mismatched checkpoint state — and
// any checkpoint WRITE failure — degrades to the current behavior (re-seed
// the table from row 0) and must never fail the seed. That is also why the
// hwm is only ever written AFTER stream.Flush() returns for the chunk: a
// boundary that is not durably in Zerobus must not be resumable past.

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

const (
	// seedCkptPrefix namespaces the seed checkpoints inside the run's
	// changeLog, disjoint from txnKeyPrefix ("txn/") and the applier's "hwm".
	seedCkptPrefix = "seed/"
	// seedCkptVersion guards the hwm blob format; a reader seeing another
	// version discards the checkpoint (fail-open) rather than misparse it.
	seedCkptVersion = 1
)

func seedDoneKey(table string) string { return seedCkptPrefix + table + ".done" }
func seedHWMKey(table string) string  { return seedCkptPrefix + table + ".hwm" }

// seedTableHWM is the per-table chunk high-water mark: the last keyset
// boundary whose chunk was durably flushed to Zerobus, plus rows-so-far
// (informational, for logs/totals on resume).
type seedTableHWM struct {
	Version int               `json:"version"`
	KeyCols []string          `json:"key_cols"` // must match the plan's key on resume
	Cursor  []seedCursorValue `json:"cursor"`   // one entry per key column
	Rows    int               `json:"rows"`     // rows flushed so far
}

// seedDoneMarker is the .done blob's content — existence is the signal, the
// body is for humans debugging a run.
type seedDoneMarker struct {
	Rows        int    `json:"rows"`
	CompletedAt string `json:"completed_at"`
}

// seedCursorValue is one keyset-cursor component in a type-tagged text form
// that round-trips the Go values pgx hands back for key columns. The decoded
// value is passed straight back as a query arg to the same keyset predicate
// the in-memory resume already uses — identical comparison semantics.
type seedCursorValue struct {
	T string `json:"t"` // "i" int, "f" float, "s" string, "b" bool, "t" time, "u" uuid, "y" bytes
	V string `json:"v"`
}

// encodeSeedCursor encodes a chunk boundary (the raw pgx Values() of the key
// columns). ok=false when any component's type has no stable text round-trip
// (e.g. numeric keys, timestamp infinity) — the caller then simply does not
// checkpoint that table (fail-open; such tables re-seed from 0 on retry).
func encodeSeedCursor(vals []any) ([]seedCursorValue, bool) {
	out := make([]seedCursorValue, len(vals))
	for i, v := range vals {
		switch x := v.(type) {
		case int16:
			out[i] = seedCursorValue{T: "i", V: strconv.FormatInt(int64(x), 10)}
		case int32:
			out[i] = seedCursorValue{T: "i", V: strconv.FormatInt(int64(x), 10)}
		case int64:
			out[i] = seedCursorValue{T: "i", V: strconv.FormatInt(x, 10)}
		case float32:
			out[i] = seedCursorValue{T: "f", V: strconv.FormatFloat(float64(x), 'g', -1, 32)}
		case float64:
			out[i] = seedCursorValue{T: "f", V: strconv.FormatFloat(x, 'g', -1, 64)}
		case bool:
			out[i] = seedCursorValue{T: "b", V: strconv.FormatBool(x)}
		case string:
			out[i] = seedCursorValue{T: "s", V: x}
		case time.Time:
			// RFC3339Nano preserves the instant exactly; timestamptz/timestamp/
			// date comparisons are instant-based, so the resumed predicate
			// matches what the in-memory cursor would have compared.
			out[i] = seedCursorValue{T: "t", V: x.Format(time.RFC3339Nano)}
		case [16]byte: // uuid
			out[i] = seedCursorValue{T: "u", V: formatSeedUUID(x)}
		case []byte:
			out[i] = seedCursorValue{T: "y", V: base64.StdEncoding.EncodeToString(x)}
		default:
			return nil, false
		}
	}
	return out, true
}

// decodeSeedCursor is encodeSeedCursor's inverse; ok=false on any
// unparseable component (fail-open: the checkpoint is discarded).
func decodeSeedCursor(cur []seedCursorValue) ([]any, bool) {
	out := make([]any, len(cur))
	for i, c := range cur {
		switch c.T {
		case "i":
			n, err := strconv.ParseInt(c.V, 10, 64)
			if err != nil {
				return nil, false
			}
			out[i] = n
		case "f":
			f, err := strconv.ParseFloat(c.V, 64)
			if err != nil {
				return nil, false
			}
			out[i] = f
		case "b":
			b, err := strconv.ParseBool(c.V)
			if err != nil {
				return nil, false
			}
			out[i] = b
		case "s":
			out[i] = c.V
		case "t":
			ts, err := time.Parse(time.RFC3339Nano, c.V)
			if err != nil {
				return nil, false
			}
			out[i] = ts
		case "u":
			u, ok := parseSeedUUID(c.V)
			if !ok {
				return nil, false
			}
			out[i] = u
		case "y":
			b, err := base64.StdEncoding.DecodeString(c.V)
			if err != nil {
				return nil, false
			}
			out[i] = b
		default:
			return nil, false
		}
	}
	return out, true
}

func formatSeedUUID(u [16]byte) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}

func parseSeedUUID(s string) ([16]byte, bool) {
	var u [16]byte
	s = strings.ReplaceAll(s, "-", "")
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 16 {
		return u, false
	}
	copy(u[:], b)
	return u, true
}

// seedCheckpointer reads/writes the seed checkpoints in one run's changeLog.
// A nil *seedCheckpointer is valid and disables checkpointing entirely (every
// method no-ops) — the seeder never has to care whether checkpoints exist.
type seedCheckpointer struct {
	cl     changeLog
	logger *slog.Logger
}

func newSeedCheckpointer(cl changeLog, logger *slog.Logger) *seedCheckpointer {
	return &seedCheckpointer{cl: cl, logger: logger}
}

// doneTables lists the tables whose seed already completed in this run.
// Fail-open: a store/list failure returns nil (re-seed everything) with a
// warning, never an error.
func (s *seedCheckpointer) doneTables(ctx context.Context) map[string]bool {
	if s == nil {
		return nil
	}
	keys, err := s.cl.List(ctx, seedCkptPrefix)
	if err != nil {
		s.logger.Warn("seed checkpoint: list failed — resuming nothing (full re-seed)", slog.Any("err", err))
		return nil
	}
	done := make(map[string]bool)
	for _, k := range keys {
		base, found := strings.CutPrefix(k, seedCkptPrefix)
		if !found || !strings.HasSuffix(base, ".done") {
			continue
		}
		if table := strings.TrimSuffix(base, ".done"); table != "" {
			done[table] = true
		}
	}
	return done
}

// markDone records a table's seed as complete (written strictly AFTER the
// table's final flush returned) and drops its now-obsolete hwm. Best-effort:
// a failed write only costs a re-seed of this table on a later retry.
func (s *seedCheckpointer) markDone(ctx context.Context, table string, rows int) {
	if s == nil {
		return
	}
	data, err := json.Marshal(seedDoneMarker{Rows: rows, CompletedAt: time.Now().UTC().Format(time.RFC3339)})
	if err == nil {
		err = s.cl.Put(ctx, seedDoneKey(table), data)
	}
	if err != nil {
		s.logger.Warn("seed checkpoint: done-marker write failed (table will re-seed on a retry)",
			slog.String("table", table), slog.Any("err", err))
		return
	}
	_ = s.cl.Delete(ctx, seedHWMKey(table)) // idempotent tidy-up; the done marker supersedes it
}

// loadHWM returns the resume cursor for an in-progress table: the last
// durably-flushed keyset boundary and rows-so-far. ok=false — with a warning,
// never an error — for missing/corrupt/mismatched state (fail-open: the
// caller re-seeds the table from row 0, exactly today's behavior).
func (s *seedCheckpointer) loadHWM(ctx context.Context, p *tablePlan) (cursor []any, rows int, ok bool) {
	if s == nil {
		return nil, 0, false
	}
	data, err := s.cl.Read(ctx, seedHWMKey(p.srcTable))
	if err != nil {
		// Absent = fresh table (the common case) — quiet. Anything else is a
		// transient store failure: warn and re-seed rather than fail the seed.
		if !errors.Is(err, errChangeLogKeyNotFound) {
			s.logger.Warn("seed checkpoint: hwm read failed — re-seeding table from row 0",
				slog.String("table", p.srcTable), slog.Any("err", err))
		}
		return nil, 0, false
	}
	var hwm seedTableHWM
	if jerr := json.Unmarshal(data, &hwm); jerr != nil {
		s.logger.Warn("seed checkpoint: hwm unparseable — re-seeding table from row 0",
			slog.String("table", p.srcTable), slog.Any("err", jerr))
		return nil, 0, false
	}
	// The cursor is only meaningful against the SAME key shape it was cut on:
	// a version bump or a changed key (table re-planned differently) discards it.
	if hwm.Version != seedCkptVersion || !seedKeyColsEqual(hwm.KeyCols, p.keyCols) || len(hwm.Cursor) != len(p.keyCols) {
		s.logger.Warn("seed checkpoint: hwm version/key mismatch — re-seeding table from row 0",
			slog.String("table", p.srcTable), slog.Int("version", hwm.Version), slog.Any("hwm_key", hwm.KeyCols), slog.Any("plan_key", p.keyCols))
		return nil, 0, false
	}
	cur, cok := decodeSeedCursor(hwm.Cursor)
	if !cok {
		s.logger.Warn("seed checkpoint: hwm cursor undecodable — re-seeding table from row 0",
			slog.String("table", p.srcTable))
		return nil, 0, false
	}
	return cur, hwm.Rows, true
}

// saveHWM persists the chunk boundary. MUST only be called after the chunk's
// stream.Flush() returned — the hwm may never point past data that is not
// durably in Zerobus. Best-effort: encode/write failures are warned and
// skipped (the table just resumes from an earlier boundary, or row 0).
func (s *seedCheckpointer) saveHWM(ctx context.Context, p *tablePlan, boundary []any, rows int) {
	if s == nil {
		return
	}
	cur, ok := encodeSeedCursor(boundary)
	if !ok {
		// Unsupported key component type (e.g. numeric). Once per chunk is
		// noisy but visible; the table still seeds correctly, just without resume.
		s.logger.Warn("seed checkpoint: key type not checkpointable — table will not resume mid-seed",
			slog.String("table", p.srcTable), slog.Any("key", p.keyCols))
		return
	}
	data, err := json.Marshal(seedTableHWM{Version: seedCkptVersion, KeyCols: p.keyCols, Cursor: cur, Rows: rows})
	if err == nil {
		err = s.cl.Put(ctx, seedHWMKey(p.srcTable), data)
	}
	if err != nil {
		s.logger.Warn("seed checkpoint: hwm write failed (resume will restart from an earlier boundary)",
			slog.String("table", p.srcTable), slog.Any("err", err))
	}
}

func seedKeyColsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// seedPlansToRun filters out plans whose table already has a done marker.
func seedPlansToRun(plans []*tablePlan, done map[string]bool) []*tablePlan {
	if len(done) == 0 {
		return plans
	}
	out := make([]*tablePlan, 0, len(plans))
	for _, p := range plans {
		if !done[p.srcTable] {
			out = append(out, p)
		}
	}
	return out
}
