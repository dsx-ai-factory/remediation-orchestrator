// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptrt

import (
	"context"
	"log/slog"
	"runtime"
	"strings"
	"testing"

	"go.temporal.io/sdk/log"
)

// pcCapturingHandler records the PC of every record it receives. Used to
// observe what file:line a downstream handler would see after the record
// flows through the workflowSlogHandler -> Temporal slogLogger chain.
type pcCapturingHandler struct {
	lastPC uintptr
}

func (h *pcCapturingHandler) Enabled(_ context.Context, _ slog.Level) bool { return true }

func (h *pcCapturingHandler) Handle(_ context.Context, r slog.Record) error {
	h.lastPC = r.PC
	return nil
}

func (h *pcCapturingHandler) WithAttrs(_ []slog.Attr) slog.Handler { return h }

func (h *pcCapturingHandler) WithGroup(_ string) slog.Handler { return h }

// TestWorkflowSlogHandler_PreservesUserCallSitePC pins the fix for the
// PC-loss bug: when a Starlark module's *slog.Logger emits at any level,
// the PC seen by the underlying slog.Handler (after Temporal's slogLogger
// recapture) must resolve to the user's call site, not to logger.go.
//
// Without log.Skip(h.logger, 3) in workflowSlogHandler.Handle, Temporal's
// runtime.Callers would land on this adapter and break source-based
// gating (internal/loglevels) plus AddSource output.
func TestWorkflowSlogHandler_PreservesUserCallSitePC(t *testing.T) {
	for _, lvl := range []slog.Level{slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError} {
		t.Run(lvl.String(), func(t *testing.T) {
			spy := &pcCapturingHandler{}
			downstreamSlog := slog.New(spy)
			temporal := log.NewStructuredLogger(downstreamSlog)
			user := slog.New(NewWorkflowSlogHandler(temporal))

			// All four entry points must land the PC on this file, not on
			// logger.go. We dispatch by level rather than using a single
			// LogAttrs call to exercise the same code path real callers
			// take from inside Starlark modules.
			switch lvl {
			case slog.LevelDebug:
				user.Debug("from user")
			case slog.LevelInfo:
				user.Info("from user")
			case slog.LevelWarn:
				user.Warn("from user")
			case slog.LevelError:
				user.Error("from user")
			}

			if spy.lastPC == 0 {
				t.Fatalf("downstream handler never saw a record")
			}
			f, _ := runtime.CallersFrames([]uintptr{spy.lastPC}).Next()
			if strings.HasSuffix(f.File, "logger.go") {
				t.Errorf("PC resolved to adapter (%s); user call site was lost", f.File)
			}
			if !strings.HasSuffix(f.File, "logger_test.go") {
				t.Errorf("PC should resolve to logger_test.go, got %s", f.File)
			}
		})
	}
}
