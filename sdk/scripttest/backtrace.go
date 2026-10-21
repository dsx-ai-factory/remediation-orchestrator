// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scripttest

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
)

// backtraces keeps the Starlark backtraces the runtime logs when a script
// fails, by error message, so a failed call can show where its scripts failed.
type backtraces struct {
	mu      sync.Mutex
	byError map[string][]string
}

func (b *backtraces) handler(next slog.Handler) slog.Handler {
	return &backtraceHandler{Handler: next, traces: b}
}

// annotate adds the backtraces of every failure err reports, once each.
func (b *backtraces) annotate(err error) error {
	if err == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var traces []string
	for message, logged := range b.byError {
		if strings.Contains(err.Error(), message) {
			traces = append(traces, logged...)
			delete(b.byError, message)
		}
	}
	if len(traces) == 0 {
		return err
	}
	slices.Sort(traces)
	return fmt.Errorf("%w\n%s", err, strings.Join(slices.Compact(traces), "\n"))
}

type backtraceHandler struct {
	slog.Handler
	traces *backtraces
}

func (h *backtraceHandler) Handle(ctx context.Context, record slog.Record) error {
	var message, trace string
	record.Attrs(func(attr slog.Attr) bool {
		switch attr.Key {
		case "error":
			message = attr.Value.String()
		case "stack_trace":
			trace = attr.Value.String()
		}
		return true
	})
	if message != "" && trace != "" {
		h.traces.mu.Lock()
		h.traces.byError[message] = append(h.traces.byError[message], trace)
		h.traces.mu.Unlock()
	}
	return h.Handler.Handle(ctx, record)
}

func (h *backtraceHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &backtraceHandler{Handler: h.Handler.WithAttrs(attrs), traces: h.traces}
}

func (h *backtraceHandler) WithGroup(name string) slog.Handler {
	return &backtraceHandler{Handler: h.Handler.WithGroup(name), traces: h.traces}
}
