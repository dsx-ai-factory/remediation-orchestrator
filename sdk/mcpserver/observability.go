// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

const (
	toolCallMeterName          = "maestro-mcpserver"
	toolCallsMetricName        = "maestro_mcp_tool_calls_total"
	toolCallDurationMetricName = "maestro_mcp_tool_call_duration_seconds"
	toolCallLogMessage         = "mcp tool call"

	// The SDK does not export its method-name constants.
	methodToolsCall = "tools/call"

	toolAttribute    = "tool"
	outcomeAttribute = "outcome"
	outcomeOK        = "ok"
	outcomeError     = "error"

	// unknownTool stands in for every name that is not registered. The client
	// chooses the name, so recording it as a metric attribute would let a
	// client create unbounded series.
	unknownTool = "unknown"

	anonymousCaller = "anonymous"

	maxRequestedToolBytes = 64
)

type toolCallObserver struct {
	tools    map[string]struct{}
	logger   *slog.Logger
	calls    metric.Int64Counter
	duration metric.Float64Histogram
}

// A metric that cannot be created must not stop the MCP endpoint from
// serving. Creation errors go to OpenTelemetry's error handler, as its own
// instrumentation does, and an instrument the provider did not return is
// replaced by a no-op one so that recording stays safe.
func newToolCallObserver(provider metric.MeterProvider, logger *slog.Logger, toolNames []string) *toolCallObserver {
	meter := provider.Meter(toolCallMeterName)
	calls, err := meter.Int64Counter(toolCallsMetricName,
		metric.WithDescription("MCP tool calls by tool and outcome"))
	if err != nil {
		otel.Handle(fmt.Errorf("create MCP tool calls metric: %w", err))
	}
	if calls == nil {
		calls = noop.Int64Counter{}
	}
	duration, err := meter.Float64Histogram(toolCallDurationMetricName,
		metric.WithDescription("MCP tool call duration including failed calls"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30))
	if err != nil {
		otel.Handle(fmt.Errorf("create MCP tool call duration metric: %w", err))
	}
	if duration == nil {
		duration = noop.Float64Histogram{}
	}
	tools := make(map[string]struct{}, len(toolNames))
	for _, name := range toolNames {
		tools[name] = struct{}{}
	}
	return &toolCallObserver{tools: tools, logger: logger, calls: calls, duration: duration}
}

// middleware has to be installed as a receiving middleware: that position
// wraps the SDK's tool lookup and argument validation, so unknown-tool and
// invalid-argument rejections are recorded too.
func (o *toolCallObserver) middleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method != methodToolsCall {
			return next(ctx, method, req)
		}
		tool, requested := o.toolLabel(req)
		start := time.Now()
		res, err := next(ctx, method, req)
		o.record(ctx, tool, requested, toolCallOutcome(res, err), time.Since(start))
		return res, err
	}
}

// toolLabel returns the requested name separately so that it can be logged
// without becoming a metric attribute.
func (o *toolCallObserver) toolLabel(req mcp.Request) (tool, requested string) {
	call, ok := req.(*mcp.CallToolRequest)
	if !ok || call.Params == nil {
		return unknownTool, ""
	}
	if _, registered := o.tools[call.Params.Name]; registered {
		return call.Params.Name, ""
	}
	return unknownTool, boundedToolName(call.Params.Name)
}

// toolCallOutcome reports a failure for both shapes the SDK uses: protocol
// failures such as an unknown tool or invalid arguments arrive as a Go error,
// while an ordinary error returned by a tool handler arrives as a result with
// IsError set. The pointer is nil-checked because a Result holding a typed
// nil pointer is not a nil interface.
func toolCallOutcome(res mcp.Result, err error) string {
	if err != nil {
		return outcomeError
	}
	if result, ok := res.(*mcp.CallToolResult); ok && result != nil && result.IsError {
		return outcomeError
	}
	return outcomeOK
}

// record never includes arguments, results or error text: SDK and handler
// error messages can embed argument values.
func (o *toolCallObserver) record(ctx context.Context, tool, requested, outcome string, elapsed time.Duration) {
	attrs := metric.WithAttributes(attribute.String(toolAttribute, tool), attribute.String(outcomeAttribute, outcome))
	o.calls.Add(ctx, 1, attrs)
	o.duration.Record(ctx, elapsed.Seconds(), attrs)

	// The default logger is resolved per call, as the session guard does, so
	// a default installed after construction is honored.
	logger := o.logger
	if logger == nil {
		logger = slog.Default()
	}
	level := slog.LevelInfo
	if outcome == outcomeError {
		level = slog.LevelWarn
	}
	if !logger.Enabled(ctx, level) {
		return
	}
	caller := callerFromContext(ctx)
	if caller == "" {
		caller = anonymousCaller
	}
	tenantID, tenantUUID := tenantIDsFromContext(ctx)
	logAttrs := []slog.Attr{
		slog.String("tool", tool),
		slog.String("caller", caller),
		slog.String("tenant_id", tenantID),
		slog.String("tenant_uuid", tenantUUID),
		slog.String("outcome", outcome),
		slog.Duration("duration", elapsed),
	}
	if requested != "" {
		logAttrs = append(logAttrs, slog.String("requested_tool", requested))
	}
	logger.LogAttrs(ctx, level, toolCallLogMessage, logAttrs...)
}

func boundedToolName(name string) string {
	if len(name) <= maxRequestedToolBytes {
		return name
	}
	// A byte cut can split a multi-byte character; drop the partial one.
	return strings.ToValidUTF8(name[:maxRequestedToolBytes], "")
}

func tenantIDsFromContext(ctx context.Context) (id, primaryUUID string) {
	tc := tenant.FromContext(ctx)
	if tc == nil {
		return "", ""
	}
	if u := tc.PrimaryTenantUUID(); u != nil {
		primaryUUID = u.String()
	}
	return tc.TenantID, primaryUUID
}
