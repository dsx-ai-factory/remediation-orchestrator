// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package loglevels

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// newInner returns a JSON handler at LevelInfo, mirroring the
// production base level. Tests that need to observe Debug emission rely
// on the gating Handler bypassing the inner Enabled check — exactly the
// production behavior.
func newInner(w io.Writer) slog.Handler {
	return slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})
}

func newDebugInner(w io.Writer) slog.Handler {
	return slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug})
}

func fixedFunctionName(name string) func(pc uintptr) string {
	return func(uintptr) string { return name }
}

// fixedPathName returns a resolver that always returns the same file path,
// decoupling Handler tests from the resolver's runtime path-extraction logic.
func fixedPathName(file string) func(pc uintptr) string {
	return func(_ uintptr) string { return file }
}

// newTestHandler is the test-only constructor that injects a controlled
// resolver. Production callers use NewHandler.
func newTestHandler(inner slog.Handler, pathLevels map[string]slog.Level, pathNameFn func(pc uintptr) string) *Handler {
	h := NewHandler(inner, Levels{Paths: pathLevels})
	h.pathNameFn = pathNameFn
	return h
}

func TestMatchesPath(t *testing.T) {
	tests := []struct {
		name  string
		file  string
		entry string
		want  bool
	}{
		{"module dir matches build path", "/build/runfiles/maestro/modules/ssh/exec.go", "modules/ssh", true},
		{"module dir matches relative path", "modules/ssh/exec.go", "modules/ssh", true},
		{"nested module exact", "modules/atlassian/jira/foo.go", "modules/atlassian/jira", true},
		{"nested module via parent", "modules/atlassian/jira/foo.go", "modules/atlassian", true},
		{"file-level entry", "cmd/maestro/main.go", "cmd/maestro/main.go", true},
		{"internal package", "internal/scriptrt/scriptrt.go", "internal/scriptrt", true},
		{"bare dir name matches anywhere", "modules/ssh/exec.go", "ssh", true},
		{"boundary guard right side", "modules/ssharable/foo.go", "ssh", false},
		{"boundary guard left side", "modules/foossh/bar.go", "ssh", false},
		{"no occurrence", "modules/forge/forge.go", "ssh", false},
		{"empty entry never matches", "modules/ssh/exec.go", "", false},
		{"empty file", "", "ssh", false},
		{"filename-only entry matches by suffix", "modules/ssh/exec.go", "exec.go", true},
		{"filename-only entry rejects substring tail", "modules/ssh/myexec.go", "exec.go", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := matchesPath(tt.file, tt.entry); got != tt.want {
				t.Errorf("matchesPath(%q, %q) = %v, want %v", tt.file, tt.entry, got, tt.want)
			}
		})
	}
}

func TestParseLevels(t *testing.T) {
	t.Run("nil inputs return empty levels", func(t *testing.T) {
		got, err := ParseLevels(nil, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Paths != nil || got.Functions != nil {
			t.Errorf("expected empty levels, got %+v", got)
		}
	})

	t.Run("parses path and function levels together", func(t *testing.T) {
		got, err := ParseLevels(
			map[string]string{
				"a": "debug",
				"b": "INFO",
				"c": "Warn",
			},
			map[string]string{
				"d": "warning",
				"e": "error",
			},
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantPaths := map[string]slog.Level{
			"a": slog.LevelDebug,
			"b": slog.LevelInfo,
			"c": slog.LevelWarn,
		}
		wantFunctions := map[string]slog.Level{
			"d": slog.LevelWarn,
			"e": slog.LevelError,
		}
		for k, v := range wantPaths {
			if got.Paths[k] != v {
				t.Errorf("path key %q: got %v, want %v", k, got.Paths[k], v)
			}
		}
		for k, v := range wantFunctions {
			if got.Functions[k] != v {
				t.Errorf("function key %q: got %v, want %v", k, got.Functions[k], v)
			}
		}
	})

	for _, tt := range []struct {
		name       string
		paths      map[string]string
		functions  map[string]string
		wantKind   string
		wantEntry  string
		wantReason string
	}{
		{
			name:       "invalid path level identifies path levels",
			paths:      map[string]string{"some/path": "loud"},
			wantKind:   "path_levels",
			wantEntry:  "some/path",
			wantReason: "loud",
		},
		{
			name:       "invalid function level identifies function levels",
			functions:  map[string]string{"example.com/sdk/": "loud"},
			wantKind:   "function_levels",
			wantEntry:  "example.com/sdk/",
			wantReason: "loud",
		},
		{
			name:       "empty path key identifies path levels",
			paths:      map[string]string{"": "info"},
			wantKind:   "path_levels",
			wantEntry:  `entry ""`,
			wantReason: "key must not be blank",
		},
		{
			name:       "whitespace function key identifies function levels",
			functions:  map[string]string{"   ": "info"},
			wantKind:   "function_levels",
			wantEntry:  `entry "   "`,
			wantReason: "key must not be blank",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseLevels(tt.paths, tt.functions)
			if err == nil {
				t.Fatal("expected error for invalid levels configuration")
			}
			if !strings.Contains(err.Error(), tt.wantKind) ||
				!strings.Contains(err.Error(), tt.wantEntry) ||
				!strings.Contains(err.Error(), tt.wantReason) {
				t.Errorf("error should identify category, entry, and reason; got %v", err)
			}
		})
	}
}

// TestHandler_NoOverridesIsPassthrough confirms that an empty levels map
// delegates entirely to the inner handler — both Enabled and the actual
// emission gate.
func TestHandler_NoOverridesIsPassthrough(t *testing.T) {
	var buf bytes.Buffer
	h := newTestHandler(newInner(&buf), nil, fixedPathName("anywhere/foo.go"))
	logger := slog.New(h)

	logger.Debug("dropped-by-inner") // inner is at Info, no override
	logger.Info("emitted")
	out := buf.String()
	if strings.Contains(out, "dropped-by-inner") {
		t.Errorf("Debug should be suppressed by inner handler when no overrides exist; output: %s", out)
	}
	if !strings.Contains(out, "emitted") {
		t.Errorf("Info should pass through when no overrides exist; output: %s", out)
	}
}

func TestHandler_SetLevelsBlankKeysRemainPassthrough(t *testing.T) {
	for _, tt := range []struct {
		name   string
		levels Levels
	}{
		{
			name:   "whitespace path key",
			levels: Levels{Paths: map[string]slog.Level{"   ": slog.LevelDebug}},
		},
		{
			name:   "empty function key",
			levels: Levels{Functions: map[string]slog.Level{"": slog.LevelDebug}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := NewHandler(newInner(io.Discard), Levels{})
			h.SetLevels(tt.levels)

			if h.Enabled(context.Background(), slog.LevelDebug) {
				t.Error("blank keys should leave the handler at the inner Info level")
			}
		})
	}
}

func TestHandler_FunctionPrefixOverride(t *testing.T) {
	tests := []struct {
		name           string
		level          slog.Level
		functionName   string
		pathLevels     map[string]slog.Level
		functionLevels map[string]slog.Level
		wantLog        bool
	}{
		{
			name:           "Temporal SDK debug is suppressed",
			level:          slog.LevelDebug,
			functionName:   "go.temporal.io/sdk/internal.pollTask",
			functionLevels: map[string]slog.Level{"go.temporal.io/sdk/": slog.LevelInfo},
			wantLog:        false,
		},
		{
			name:           "Temporal SDK info is emitted",
			level:          slog.LevelInfo,
			functionName:   "go.temporal.io/sdk/internal.pollTask",
			functionLevels: map[string]slog.Level{"go.temporal.io/sdk/": slog.LevelInfo},
			wantLog:        true,
		},
		{
			name:           "application debug is emitted",
			level:          slog.LevelDebug,
			functionName:   "github.com/dsx-ai-factory/remediation-orchestrator/modules/ssh.run",
			functionLevels: map[string]slog.Level{"go.temporal.io/sdk/": slog.LevelInfo},
			wantLog:        true,
		},
		{
			name:           "path override cannot enable Temporal SDK debug",
			level:          slog.LevelDebug,
			functionName:   "go.temporal.io/sdk/internal.pollTask",
			pathLevels:     map[string]slog.Level{"modules/ssh": slog.LevelDebug},
			functionLevels: map[string]slog.Level{"go.temporal.io/sdk/": slog.LevelInfo},
			wantLog:        false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			h := newTestHandler(newDebugInner(&buf), tt.pathLevels, fixedPathName("modules/ssh/ssh.go"))
			h.functionNameFn = fixedFunctionName(tt.functionName)
			h.SetLevels(Levels{Paths: tt.pathLevels, Functions: tt.functionLevels})
			logger := slog.New(h)

			switch tt.level {
			case slog.LevelDebug:
				logger.Debug(tt.name)
			case slog.LevelInfo:
				logger.Info(tt.name)
			}

			if got := strings.Contains(buf.String(), tt.name); got != tt.wantLog {
				t.Errorf("log emitted = %t, want %t; output: %s", got, tt.wantLog, buf.String())
			}
		})
	}
}

func TestHandler_FunctionLevelOverridesPathLevel(t *testing.T) {
	var buf bytes.Buffer
	h := newTestHandler(
		newDebugInner(&buf),
		map[string]slog.Level{"modules/ssh": slog.LevelInfo},
		fixedPathName("modules/ssh/ssh.go"),
	)
	h.functionNameFn = fixedFunctionName("github.com/dsx-ai-factory/remediation-orchestrator/modules/ssh.run")
	h.SetLevels(Levels{
		Paths:     map[string]slog.Level{"modules/ssh": slog.LevelInfo},
		Functions: map[string]slog.Level{"github.com/dsx-ai-factory/remediation-orchestrator/modules/ssh.": slog.LevelDebug},
	})
	logger := slog.New(h)

	logger.Debug("function-debug")

	if !strings.Contains(buf.String(), "function-debug") {
		t.Errorf("function Debug override should take priority over path Info; output: %s", buf.String())
	}
}

func TestHandler_FunctionLevelOverride(t *testing.T) {
	var buf bytes.Buffer
	h := newTestHandler(newDebugInner(&buf), nil, fixedPathName("modules/ssh/ssh.go"))
	h.functionNameFn = fixedFunctionName("example.com/sdk/internal.pollTask")
	h.SetLevels(Levels{Functions: map[string]slog.Level{"example.com/sdk/": slog.LevelInfo}})
	logger := slog.New(h)

	logger.Debug("sdk-debug")
	logger.Info("sdk-info")

	if strings.Contains(buf.String(), "sdk-debug") {
		t.Errorf("Debug should be suppressed by function-level override; output: %s", buf.String())
	}
	if !strings.Contains(buf.String(), "sdk-info") {
		t.Errorf("Info should emit at the function-level floor; output: %s", buf.String())
	}
}

func TestHandler_UnmatchedFunctionRespectsInnerLevel(t *testing.T) {
	var buf bytes.Buffer
	h := newTestHandler(newInner(&buf), nil, fixedPathName("modules/ssh/ssh.go"))
	h.functionNameFn = fixedFunctionName("github.com/dsx-ai-factory/remediation-orchestrator/modules/ssh.run")
	h.SetLevels(Levels{Functions: map[string]slog.Level{"example.com/sdk/": slog.LevelInfo}})
	logger := slog.New(h)

	logger.Debug("application-debug")

	if strings.Contains(buf.String(), "application-debug") {
		t.Errorf("unmatched function should defer to the inner handler; output: %s", buf.String())
	}
}

// TestHandler_OverrideLowersFloor enables Debug for a specific path even
// though the inner handler would otherwise filter it.
func TestHandler_OverrideLowersFloor(t *testing.T) {
	var buf bytes.Buffer
	h := newTestHandler(
		newInner(&buf),
		map[string]slog.Level{"modules/ssh": slog.LevelDebug},
		fixedPathName("modules/ssh/exec.go"),
	)
	logger := slog.New(h)

	logger.Debug("ssh-debug")
	if !strings.Contains(buf.String(), "ssh-debug") {
		t.Errorf("Debug should emit when path is overridden to LevelDebug; output: %s", buf.String())
	}
}

// TestHandler_OverrideRaisesFloor silences Info from a chatty path while
// other paths continue at the inner handler's level.
func TestHandler_OverrideRaisesFloor(t *testing.T) {
	var buf bytes.Buffer
	h := newTestHandler(
		newInner(&buf),
		map[string]slog.Level{"modules/oci": slog.LevelWarn},
		fixedPathName("modules/oci/foo.go"),
	)
	logger := slog.New(h)

	logger.Info("info-from-oci")
	if strings.Contains(buf.String(), "info-from-oci") {
		t.Errorf("Info should be suppressed when oci floor is Warn; output: %s", buf.String())
	}
	logger.Warn("warn-from-oci")
	if !strings.Contains(buf.String(), "warn-from-oci") {
		t.Errorf("Warn should still emit at the configured floor; output: %s", buf.String())
	}
}

// TestHandler_UnmatchedPathRespectsInnerLevel verifies that paths without
// an override defer to the inner handler's Enabled — they neither benefit
// from a lower floor elsewhere nor get silenced by a higher floor elsewhere.
func TestHandler_UnmatchedPathRespectsInnerLevel(t *testing.T) {
	var buf bytes.Buffer
	h := newTestHandler(
		newInner(&buf),
		map[string]slog.Level{"modules/ssh": slog.LevelDebug},
		fixedPathName("modules/forge/forge.go"),
	)
	logger := slog.New(h)

	logger.Debug("forge-debug-dropped")
	if strings.Contains(buf.String(), "forge-debug-dropped") {
		t.Errorf("Debug should still be filtered by inner handler for unmatched paths; output: %s", buf.String())
	}
	logger.Info("forge-info-emitted")
	if !strings.Contains(buf.String(), "forge-info-emitted") {
		t.Errorf("Info should emit for unmatched paths via inner handler; output: %s", buf.String())
	}
}

// TestHandler_LongestMatchWins covers the case where two entries match
// the same file. The more specific (longer) path's level applies.
func TestHandler_LongestMatchWins(t *testing.T) {
	var buf bytes.Buffer
	h := newTestHandler(
		newInner(&buf),
		map[string]slog.Level{
			"modules/atlassian":      slog.LevelWarn,  // grouping dir: silence Info+
			"modules/atlassian/jira": slog.LevelDebug, // jira specifically: Debug+
		},
		fixedPathName("modules/atlassian/jira/foo.go"),
	)
	logger := slog.New(h)

	logger.Debug("jira-debug-emitted")
	if !strings.Contains(buf.String(), "jira-debug-emitted") {
		t.Errorf("longer 'atlassian/jira' entry should win over shorter 'atlassian'; output: %s", buf.String())
	}
}

// TestHandler_WithAttrsPreservesGating confirms WithAttrs-derived handlers
// see the same path-level overrides as the root handler.
func TestHandler_WithAttrsPreservesGating(t *testing.T) {
	var buf bytes.Buffer
	h := newTestHandler(
		newInner(&buf),
		map[string]slog.Level{"modules/ssh": slog.LevelDebug},
		fixedPathName("modules/ssh/exec.go"),
	)
	logger := slog.New(h).With("k", "v")

	logger.Debug("after-with-attrs")
	if !strings.Contains(buf.String(), "after-with-attrs") {
		t.Errorf("WithAttrs derived handler should still apply the path override; output: %s", buf.String())
	}
}

// TestHandler_WithGroupPreservesGating confirms WithGroup-derived handlers
// see the same path-level overrides as the root handler.
func TestHandler_WithGroupPreservesGating(t *testing.T) {
	var buf bytes.Buffer
	h := newTestHandler(
		newInner(&buf),
		map[string]slog.Level{"modules/ssh": slog.LevelDebug},
		fixedPathName("modules/ssh/exec.go"),
	)
	logger := slog.New(h).WithGroup("g")

	logger.Debug("after-with-group")
	if !strings.Contains(buf.String(), "after-with-group") {
		t.Errorf("WithGroup derived handler should still apply the path override; output: %s", buf.String())
	}
}

// TestHandler_PCCacheReusesDecision confirms repeated calls from the same
// source line invoke the resolver and iterate the keys at most once.
func TestHandler_PCCacheReusesDecision(t *testing.T) {
	var resolveCount atomic.Int64
	h := newTestHandler(
		newInner(io.Discard),
		map[string]slog.Level{"modules/ssh": slog.LevelDebug},
		func(_ uintptr) string {
			resolveCount.Add(1)
			return "modules/ssh/exec.go"
		},
	)
	logger := slog.New(h)

	for range 5 {
		logger.Debug("repeated") // same call site -> same PC
	}
	if got := resolveCount.Load(); got != 1 {
		t.Errorf("expected resolver called once across repeated calls from same call site, got %d", got)
	}
}

func TestHandler_FunctionLevelCacheSharedByDerivedHandlers(t *testing.T) {
	var calls atomic.Int64
	h := newTestHandler(newDebugInner(io.Discard), nil, fixedPathName("modules/ssh/ssh.go"))
	h.functionNameFn = func(uintptr) string {
		calls.Add(1)
		return "go.temporal.io/sdk/internal.pollTask"
	}
	h.SetLevels(Levels{Functions: map[string]slog.Level{"go.temporal.io/sdk/": slog.LevelInfo}})
	derived := h.WithAttrs([]slog.Attr{slog.String("key", "value")}).WithGroup("group")
	record := slog.NewRecord(time.Time{}, slog.LevelDebug, "sdk debug", 1)

	if err := h.Handle(context.Background(), record); err != nil {
		t.Fatalf("root Handle() error = %v", err)
	}
	if err := derived.Handle(context.Background(), record); err != nil {
		t.Fatalf("derived Handle() error = %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("caller resolutions = %d, want 1", got)
	}
}

// TestDefaultPathName_ZeroPC is a defensive check; slog should always
// populate Record.PC, but the resolver must not panic if it is zero.
func TestDefaultPathName_ZeroPC(t *testing.T) {
	if got := defaultPathName(0); got != "" {
		t.Errorf("defaultPathName(0) = %q, want empty", got)
	}
}

// TestHandler_SetLevelsActivatesGatingOnExistingLogger pins the load-bearing
// property that lets us hand out the Handler before config is parsed:
// a logger captured before SetLevels picks up the new overrides on its
// next record. This is what removes the need for an external swappable
// wrapper in main.go.
func TestHandler_SetLevelsActivatesGatingOnExistingLogger(t *testing.T) {
	var buf bytes.Buffer
	h := newTestHandler(newInner(&buf), nil, fixedPathName("modules/ssh/exec.go"))
	logger := slog.New(h)

	// Before SetLevels: passthrough; inner is at LevelInfo so Debug drops.
	logger.Debug("pre-set")
	if strings.Contains(buf.String(), "pre-set") {
		t.Fatalf("Debug should be suppressed by inner before SetLevels; output: %s", buf.String())
	}

	h.SetLevels(Levels{Paths: map[string]slog.Level{"modules/ssh": slog.LevelDebug}})

	logger.Debug("post-set")
	if !strings.Contains(buf.String(), "post-set") {
		t.Errorf("Debug should emit after SetLevels lowers ssh floor; output: %s", buf.String())
	}
}

// TestHandler_SetLevelsPropagatesToDerivedHandlers verifies that
// WithAttrs/WithGroup derivations share the level state, so SetLevels
// on the root affects every previously-derived logger.
func TestHandler_SetLevelsPropagatesToDerivedHandlers(t *testing.T) {
	var buf bytes.Buffer
	h := newTestHandler(newInner(&buf), nil, fixedPathName("modules/ssh/exec.go"))
	derivedWithAttrs := slog.New(h).With("k", "v")
	derivedWithGroup := slog.New(h).WithGroup("g")

	h.SetLevels(Levels{Paths: map[string]slog.Level{"modules/ssh": slog.LevelDebug}})

	derivedWithAttrs.Debug("from-with-attrs")
	derivedWithGroup.Debug("from-with-group")
	out := buf.String()
	if !strings.Contains(out, "from-with-attrs") {
		t.Errorf("WithAttrs-derived logger should see SetLevels propagation; output: %s", out)
	}
	if !strings.Contains(out, "from-with-group") {
		t.Errorf("WithGroup-derived logger should see SetLevels propagation; output: %s", out)
	}
}

// TestHandler_SetLevelsRevertsToPassthrough confirms empty Levels is
// a clean tear-down to the passthrough state. This matters because the
// production install path always has *some* prior state when SetLevels
// runs.
func TestHandler_SetLevelsRevertsToPassthrough(t *testing.T) {
	var buf bytes.Buffer
	h := newTestHandler(
		newInner(&buf),
		map[string]slog.Level{"modules/ssh": slog.LevelDebug},
		fixedPathName("modules/ssh/exec.go"),
	)
	logger := slog.New(h)

	logger.Debug("with-override") // emits
	if !strings.Contains(buf.String(), "with-override") {
		t.Fatalf("setup: Debug should emit with override; output: %s", buf.String())
	}

	h.SetLevels(Levels{})
	buf.Reset()
	logger.Debug("after-revert") // inner at Info -> drop
	if strings.Contains(buf.String(), "after-revert") {
		t.Errorf("Debug should be suppressed by inner after clearing levels; output: %s", buf.String())
	}
}

func TestHandler_SetLevelsReplacesPathAndFunctionLevelsTogether(t *testing.T) {
	var buf bytes.Buffer
	h := newTestHandler(newDebugInner(&buf), nil, fixedPathName("modules/ssh/exec.go"))
	h.functionNameFn = fixedFunctionName("go.temporal.io/sdk/internal.pollTask")
	logger := slog.New(h)

	h.SetLevels(Levels{
		Functions: map[string]slog.Level{"go.temporal.io/sdk/": slog.LevelInfo},
	})
	logger.Debug("blocked-by-function")
	if strings.Contains(buf.String(), "blocked-by-function") {
		t.Fatalf("function override should suppress Debug; output: %s", buf.String())
	}

	h.SetLevels(Levels{
		Paths: map[string]slog.Level{"modules/ssh": slog.LevelDebug},
	})
	logger.Debug("enabled-by-path")
	if !strings.Contains(buf.String(), "enabled-by-path") {
		t.Errorf("one SetLevels call should replace both override kinds; output: %s", buf.String())
	}
}

// TestHandler_SetLevelsInvalidatesPCCache makes sure cached lookups from
// the previous snapshot don't carry over. Without per-snapshot cache
// scoping, a PC's "no override matched" decision would survive
// SetLevels and silently mask the new map.
func TestHandler_SetLevelsInvalidatesPCCache(t *testing.T) {
	var buf bytes.Buffer
	h := newTestHandler(newInner(&buf), nil, fixedPathName("modules/ssh/exec.go"))
	logger := slog.New(h)

	// Prime the previous snapshot's cache with a "no-match" decision.
	logger.Debug("prime")

	h.SetLevels(Levels{Paths: map[string]slog.Level{"modules/ssh": slog.LevelDebug}})

	logger.Debug("after-set")
	if !strings.Contains(buf.String(), "after-set") {
		t.Errorf("Debug should emit after SetLevels; stale cache may have suppressed it. Output: %s", buf.String())
	}
}
