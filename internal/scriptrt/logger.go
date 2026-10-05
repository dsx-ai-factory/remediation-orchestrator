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

	"go.temporal.io/sdk/log"
)

type workflowSlogHandler struct {
	logger log.Logger
	attrs  []any
}

func NewWorkflowSlogHandler(logger log.Logger, attrs ...any) slog.Handler {
	return &workflowSlogHandler{
		logger: logger,
		attrs:  attrs,
	}
}

func (h *workflowSlogHandler) Enabled(ctx context.Context, level slog.Level) bool {
	switch level {
	case slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError:
		return true
	default:
		return false
	}
}

func (h *workflowSlogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	newAttrs := make([]any, 0)
	newAttrs = append(newAttrs, h.attrs...)
	for _, attr := range attrs {
		newAttrs = append(newAttrs, attr.Key, attr.Value)
	}
	return &workflowSlogHandler{
		logger: h.logger,
		attrs:  newAttrs,
	}
}

func (h *workflowSlogHandler) WithGroup(name string) slog.Handler {
	// NOT IMPLEMENTED
	return h
}

func (h *workflowSlogHandler) Handle(ctx context.Context, record slog.Record) error {
	attrs := make([]any, 0)
	attrs = append(attrs, h.attrs...)
	record.Attrs(func(attr slog.Attr) bool {
		attrs = append(attrs, attr.Key, attr.Value)
		return true
	})

	// Temporal's slogLogger.log recaptures the PC via runtime.Callers when
	// forwarding to its underlying slog.Handler. Without skipping the extra
	// frames this adapter and the outer slog.Logger introduce, the captured
	// PC would point at this file rather than at the user's call site —
	// breaking source-based handlers like internal/loglevels and AddSource
	// formatting. The 3 frames we skip past are:
	//   - this Handle method
	//   - the outer slog.Logger.log
	//   - the outer slog.Logger.<Level> entry point
	logger := log.Skip(h.logger, 3)

	switch record.Level {
	case slog.LevelDebug:
		logger.Debug(record.Message, attrs...)
	case slog.LevelInfo:
		logger.Info(record.Message, attrs...)
	case slog.LevelWarn:
		logger.Warn(record.Message, attrs...)
	case slog.LevelError:
		logger.Error(record.Message, attrs...)
	}
	return nil
}
