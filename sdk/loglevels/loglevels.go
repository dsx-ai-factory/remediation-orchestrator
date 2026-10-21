// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package loglevels provides a slog.Handler that overrides the emission
// floor by call-site source path or caller-function prefix. A matching
// function entry takes priority over path entries; unmatched functions fall
// back to path matching, then to the inner handler's level.
//
// Matching is substring with directory-boundary protection. An entry
// matches a file when it appears in the file path with `/` (or the start
// of the path) on its left and `/` (or end of path) on its right. When
// multiple entries match, the longest entry wins.
//
// Examples (assuming inner handler at slog.LevelInfo):
//
//   - "modules/ssh" -> "debug" emits Debug+ from ssh while
//     other modules stay at Info+.
//   - "modules/oci" -> "warn" silences Info from every oci
//     module.
//   - "modules/atlassian/jira" -> "debug" combined with
//     "modules/atlassian" -> "warn" gives Debug+ for jira
//     specifically and Warn+ for everything else under atlassian/.
//
// Function entries use prefix matching against fully-qualified runtime
// function names, with the longest matching prefix taking precedence.
//
// The level maps are mutable via SetLevels. Derived handlers from
// WithAttrs/WithGroup share one state, so path and function updates propagate
// to every derivation atomically.
package loglevels

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Levels contains path and function level overrides installed as one unit.
type Levels struct {
	Paths     map[string]slog.Level
	Functions map[string]slog.Level
}

// Handler is an slog.Handler that overrides the emission floor by call-site
// source path and caller-function prefix. Derived handlers share the level
// state and see updates on their next record.
type Handler struct {
	inner          slog.Handler
	state          *levelState             // shared across derived handlers
	pathNameFn     func(pc uintptr) string // resolves Record.PC -> source file path
	functionNameFn func(pc uintptr) string
}

// levelState keeps both override kinds in one atomically replaceable snapshot
// so a record never observes a partially applied configuration.
type levelState struct {
	snapshot atomic.Pointer[levelsSnapshot]
}

type levelsSnapshot struct {
	paths     *levelSnapshot
	functions *levelSnapshot
}

type levelSnapshot struct {
	levels map[string]slog.Level
	keys   []string // sorted by descending length (longest-match-first)
	cache  sync.Map // uintptr -> levelDecision
}

// levelDecision caches the lookup result for a PC so subsequent records
// from the same call site skip both runtime.Callers and the longest-match
// iteration.
type levelDecision struct {
	level slog.Level
	has   bool
}

// NewHandler wraps inner with path and function level overrides. Empty Levels
// turns the Handler into a passthrough; SetLevels can later install overrides
// without re-injecting the logger.
func NewHandler(inner slog.Handler, levels Levels) *Handler {
	state := &levelState{}
	state.snapshot.Store(newLevelsSnapshot(levels))
	return &Handler{
		inner:          inner,
		state:          state,
		pathNameFn:     defaultPathName,
		functionNameFn: defaultFunctionName,
	}
}

// SetLevels atomically replaces the active path and function overrides.
// Derived handlers share the same state and see both new rule sets on their
// next record. The previous snapshot's PC caches are discarded together.
func (h *Handler) SetLevels(levels Levels) {
	h.state.snapshot.Store(newLevelsSnapshot(levels))
}

func newLevelsSnapshot(levels Levels) *levelsSnapshot {
	return &levelsSnapshot{
		paths:     newLevelSnapshot(levels.Paths),
		functions: newLevelSnapshot(levels.Functions),
	}
}

func newLevelSnapshot(levels map[string]slog.Level) *levelSnapshot {
	copied := make(map[string]slog.Level, len(levels))
	keys := make([]string, 0, len(levels))
	for key, level := range levels {
		if strings.TrimSpace(key) == "" {
			continue
		}
		copied[key] = level
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		return len(keys[i]) > len(keys[j])
	})
	return &levelSnapshot{levels: copied, keys: keys}
}

// ParseLevels converts path and function config maps into the typed shape
// NewHandler and SetLevels expect. Valid level names are "debug", "info",
// "warn" (or "warning"), and "error", case-insensitive.
func ParseLevels(pathRaw, functionRaw map[string]string) (Levels, error) {
	paths, err := parseLevels(pathRaw)
	if err != nil {
		return Levels{}, fmt.Errorf("path_levels: %w", err)
	}
	functions, err := parseLevels(functionRaw)
	if err != nil {
		return Levels{}, fmt.Errorf("function_levels: %w", err)
	}
	return Levels{Paths: paths, Functions: functions}, nil
}

func parseLevels(raw map[string]string) (map[string]slog.Level, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string]slog.Level, len(raw))
	for entry, name := range raw {
		if strings.TrimSpace(entry) == "" {
			return nil, fmt.Errorf("entry %q: key must not be blank", entry)
		}
		lvl, err := parseLevel(name)
		if err != nil {
			return nil, fmt.Errorf("entry %q: %w", entry, err)
		}
		out[entry] = lvl
	}
	return out, nil
}

func parseLevel(name string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("unknown level %q (want debug/info/warn/error)", name)
}

// Enabled defers to the inner handler when no overrides are configured;
// with overrides configured, returns true so the Record is built and
// reaches Handle, where Record.PC can be inspected. Overrides may lower
// the floor below the inner handler's, so a generic Enabled cannot
// decide without the call-site path or function.
func (h *Handler) Enabled(ctx context.Context, level slog.Level) bool {
	snap := h.state.snapshot.Load()
	if len(snap.paths.levels) == 0 && len(snap.functions.levels) == 0 {
		return h.inner.Enabled(ctx, level)
	}
	return true
}

// Handle gives a matching function rule priority over path rules. A matched
// override replaces the inner handler's floor; a record with no match
// delegates its level decision to the inner handler.
func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	snap := h.state.snapshot.Load()
	if len(snap.functions.levels) != 0 {
		decision := snap.functions.lookup(r.PC, h.functionNameFn, strings.HasPrefix)
		if decision.has {
			if r.Level < decision.level {
				return nil
			}
			return h.inner.Handle(ctx, r)
		}
	}

	if len(snap.paths.levels) != 0 {
		decision := snap.paths.lookup(r.PC, h.pathNameFn, matchesPath)
		if decision.has {
			if r.Level < decision.level {
				return nil
			}
			return h.inner.Handle(ctx, r)
		}
	}
	if !h.inner.Enabled(ctx, r.Level) {
		return nil
	}
	return h.inner.Handle(ctx, r)
}

// WithAttrs returns a derived Handler that shares the level state and callers.
func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &Handler{
		inner:          h.inner.WithAttrs(attrs),
		state:          h.state,
		pathNameFn:     h.pathNameFn,
		functionNameFn: h.functionNameFn,
	}
}

// WithGroup returns a derived Handler that shares the level state and callers.
func (h *Handler) WithGroup(name string) slog.Handler {
	return &Handler{
		inner:          h.inner.WithGroup(name),
		state:          h.state,
		pathNameFn:     h.pathNameFn,
		functionNameFn: h.functionNameFn,
	}
}

// lookup returns the level decision for a call site using the supplied name
// resolver and match strategy. Each configured override kind owns a separate
// snapshot, so its PC cache is scoped to that strategy.
func (s *levelSnapshot) lookup(
	pc uintptr,
	nameFn func(pc uintptr) string,
	matches func(name, key string) bool,
) levelDecision {
	if cached, ok := s.cache.Load(pc); ok {
		return cached.(levelDecision)
	}
	decision := levelDecision{}
	name := nameFn(pc)
	if name != "" {
		for _, k := range s.keys {
			if matches(name, k) {
				decision.has = true
				decision.level = s.levels[k]
				break
			}
		}
	}
	s.cache.Store(pc, decision)
	return decision
}

// defaultPathName resolves a Record.PC to its source file via runtime.
// Returns the empty string for a zero PC.
func defaultPathName(pc uintptr) string {
	if pc == 0 {
		return ""
	}
	f, _ := runtime.CallersFrames([]uintptr{pc}).Next()
	return f.File
}

func defaultFunctionName(pc uintptr) string {
	if pc == 0 {
		return ""
	}
	f, _ := runtime.CallersFrames([]uintptr{pc}).Next()
	return f.Function
}

// matchesPath reports whether entry appears in file as a complete path
// segment chain — i.e., surrounded by directory separators (or by the
// start/end of the path). This is the substring-with-boundary rule that
// prevents "ssh" from matching "ssharable" or "exec.go" from accidentally
// matching a file like "execfoo.go".
func matchesPath(file, entry string) bool {
	if entry == "" {
		return false
	}
	for {
		idx := strings.Index(file, entry)
		if idx < 0 {
			return false
		}
		leftOK := idx == 0 || file[idx-1] == '/'
		end := idx + len(entry)
		rightOK := end == len(file) || file[end] == '/'
		if leftOK && rightOK {
			return true
		}
		// Move past this hit and keep searching; the same entry may
		// appear later in the path with proper boundaries.
		file = file[idx+1:]
	}
}
