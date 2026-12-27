// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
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
	toolCallMeterName          = "remediation-orchestrator-mcp-server"
	toolCallsMetricName        = "remediation_orchestrator_mcp_tool_calls_total"
	toolCallDurationMetricName = "remediation_orchestrator_mcp_tool_call_duration_seconds"
	toolCallLogMessage         = "mcp tool call"
	toolCallPanicLogMessage    = "mcp tool call panic"

	methodToolsCall = "tools/call"

	requestIDHeader = "X-Request-Id"

	toolAttribute    = "tool"
	outcomeAttribute = "outcome"
	outcomeOK        = "ok"
	outcomeError     = "error"

	// Unknown names share a label to limit the number of metric series.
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

// Tool calls must still work if the meter provider cannot create an instrument.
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

func (o *toolCallObserver) middleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method != methodToolsCall {
			return next(ctx, method, req)
		}
		tool, requested := o.toolLabel(req)
		start := time.Now()
		res, err := o.callToolAndRecover(ctx, next, tool, req)
		o.record(ctx, tool, requested, toolCallOutcome(res, err), time.Since(start))
		return res, err
	}
}

// The SDK runs tool handlers in its own goroutine and does not recover panics,
// so a panic in one handler would stop the server for all tenants.
func (o *toolCallObserver) callToolAndRecover(ctx context.Context, next mcp.MethodHandler, tool string, req mcp.Request) (res mcp.Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			o.log().ErrorContext(ctx, toolCallPanicLogMessage, "tool", tool, "request_id", gatewayRequestID(req), "panic", r, "stack", string(debug.Stack()))
			result := &mcp.CallToolResult{}
			result.SetError(errors.New("internal error"))
			res, err = result, nil
		}
	}()
	return next(ctx, methodToolsCall, req)
}

// The SDK runs a tool call with the context of the request that started the
// session, so an ID for this call must come from its own headers. A gateway
// such as Envoy can set X-Request-Id and write it to its access log.
func gatewayRequestID(req mcp.Request) string {
	extra := req.GetExtra()
	if extra == nil {
		return ""
	}
	return extra.Header.Get(requestIDHeader)
}

func (o *toolCallObserver) log() *slog.Logger {
	if o.logger == nil {
		return slog.Default()
	}
	return o.logger
}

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

// The SDK returns protocol errors directly and marks tool failures with IsError.
func toolCallOutcome(res mcp.Result, err error) string {
	if err != nil {
		return outcomeError
	}
	if result, ok := res.(*mcp.CallToolResult); ok && result != nil && result.IsError {
		return outcomeError
	}
	return outcomeOK
}

// Omit arguments, results, and error text because they can contain sensitive data.
func (o *toolCallObserver) record(ctx context.Context, tool, requested, outcome string, elapsed time.Duration) {
	attrs := metric.WithAttributes(attribute.String(toolAttribute, tool), attribute.String(outcomeAttribute, outcome))
	o.calls.Add(ctx, 1, attrs)
	o.duration.Record(ctx, elapsed.Seconds(), attrs)

	logger := o.log()
	level := slog.LevelInfo
	if outcome == outcomeError {
		level = slog.LevelWarn
	}
	if !logger.Enabled(ctx, level) {
		return
	}
	caller := callerIdentity(ctx)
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
	// The byte limit can split a UTF-8 character.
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
