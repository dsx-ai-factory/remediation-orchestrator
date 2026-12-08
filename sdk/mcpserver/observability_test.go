// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/telemetry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// The log message and metric names are spelled out here rather than read from
// the package constants: dashboards and log queries depend on them, so a
// rename has to fail a test.
const (
	expectedToolCallLogMessage         = "mcp tool call"
	expectedToolCallsMetricName        = "maestro_mcp_tool_calls_total"
	expectedToolCallDurationMetricName = "maestro_mcp_tool_call_duration_seconds"
)

// recordingHandler captures slog records so tests can assert on the
// tool-call line. minLevel makes Enabled honest, so the disabled-level path
// is exercisable.
type recordingHandler struct {
	minLevel slog.Level
	mu       sync.Mutex
	records  []capturedRecord
}

type capturedRecord struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

func (h *recordingHandler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.minLevel }

func (h *recordingHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]string)
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, capturedRecord{level: r.Level, msg: r.Message, attrs: attrs})
	return nil
}

func (h *recordingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordingHandler) WithGroup(string) slog.Handler      { return h }

func (h *recordingHandler) all() []capturedRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]capturedRecord(nil), h.records...)
}

type fixedNodeHistoryAdapter struct {
	result NodeHistoryResult
	err    error
}

func (a fixedNodeHistoryAdapter) GetNodeHistory(context.Context, *NodeHistoryParams) (NodeHistoryResult, error) {
	return a.result, a.err
}

type testIdentity struct {
	email      string
	tenantID   string
	tenantUUID uuid.UUID
}

type toolCallPoint struct {
	attrs attribute.Set
	count uint64
}

type observedServer struct {
	handler http.Handler
	logs    *recordingHandler
	reader  *sdkmetric.ManualReader
}

func newObservedServer(t *testing.T, logs *recordingHandler, backends ...ServerOption) *observedServer {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("meter provider shutdown: %v", err)
		}
	})
	opts := slices.Concat(backends, []ServerOption{
		// The service wraps its provider the same way; the wrapper is what
		// adds the tenant attribute.
		WithMeterProvider(telemetry.WithContextAttributes(provider, tenantcontext.MetricAttributesFromContext)),
		WithLogger(slog.New(logs)),
	})
	return &observedServer{handler: mustStreamableHTTPHandler(t, opts...), logs: logs, reader: reader}
}

func (s *observedServer) post(t *testing.T, id testIdentity, body, sessionID string) *httptest.ResponseRecorder {
	t.Helper()
	req := mcpRequestAs(t, id.email, body, sessionID)
	if id.tenantID != "" {
		req = req.WithContext(tenant.NewContext(req.Context(), &tenant.TenantContext{
			TenantID:        id.tenantID,
			SelectedTenants: []uuid.UUID{id.tenantUUID},
		}))
	}
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, req)
	return rec
}

func (s *observedServer) initialize(t *testing.T, id testIdentity) string {
	t.Helper()
	rec := s.post(t, id, sessionGuardInitBody, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("initialize: status = %d, body = %s", rec.Code, rec.Body.String())
	}
	sessionID := rec.Header().Get(mcpSessionHeader)
	if sessionID == "" {
		t.Fatal("initialize returned no session ID")
	}
	return sessionID
}

func (s *observedServer) toolCallRecords() []capturedRecord {
	var out []capturedRecord
	for _, r := range s.logs.all() {
		if r.msg == expectedToolCallLogMessage {
			out = append(out, r)
		}
	}
	return out
}

func (s *observedServer) collect(t *testing.T) (calls, durations []toolCallPoint) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := s.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				if m.Name != expectedToolCallsMetricName {
					continue
				}
				for _, dp := range data.DataPoints {
					calls = append(calls, toolCallPoint{attrs: dp.Attributes, count: uint64(dp.Value)})
				}
			case metricdata.Histogram[float64]:
				if m.Name != expectedToolCallDurationMetricName {
					continue
				}
				for _, dp := range data.DataPoints {
					durations = append(durations, toolCallPoint{attrs: dp.Attributes, count: dp.Count})
				}
			}
		}
	}
	return calls, durations
}

func (s *observedServer) requireSingleCall(t *testing.T, wantTool, wantOutcome string) (capturedRecord, toolCallPoint) {
	t.Helper()
	records := s.toolCallRecords()
	if len(records) != 1 {
		t.Fatalf("tool-call log lines = %d, want 1: %+v", len(records), records)
	}
	rec := records[0]
	if rec.attrs["tool"] != wantTool || rec.attrs["outcome"] != wantOutcome {
		t.Errorf("log line tool=%q outcome=%q, want tool=%q outcome=%q",
			rec.attrs["tool"], rec.attrs["outcome"], wantTool, wantOutcome)
	}
	calls, durations := s.collect(t)
	if len(calls) != 1 || calls[0].count != 1 {
		t.Fatalf("counter data points = %+v, want one point with value 1", calls)
	}
	if len(durations) != 1 || durations[0].count != 1 {
		t.Fatalf("histogram data points = %+v, want one point with one sample", durations)
	}
	for _, p := range []toolCallPoint{calls[0], durations[0]} {
		if got := attrValue(p.attrs, "tool"); got != wantTool {
			t.Errorf("metric attribute tool = %q, want %q", got, wantTool)
		}
		if got := attrValue(p.attrs, "outcome"); got != wantOutcome {
			t.Errorf("metric attribute outcome = %q, want %q", got, wantOutcome)
		}
	}
	return rec, calls[0]
}

func attrValue(set attribute.Set, key string) string {
	v, ok := set.Value(attribute.Key(key))
	if !ok {
		return ""
	}
	return v.AsString()
}

func toolCallBody(name, arguments string) string {
	return `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":` + strconv.Quote(name) + `,"arguments":` + arguments + `}}`
}

func TestToolCallObservation(t *testing.T) {
	// The sentinel marks arguments, results and error text. None of them may
	// reach the log line or a metric attribute.
	const sentinel = "sentinel-7f3a"
	tests := []struct {
		name          string
		adapter       nodeHistoryAdapter
		tool          string
		arguments     string
		wantTool      string
		wantOutcome   string
		wantLevel     slog.Level
		wantRequested string
	}{
		{
			name:        "successful call",
			adapter:     fixedNodeHistoryAdapter{result: NodeHistoryResult{HostName: sentinel + "-result"}},
			tool:        "node_history",
			arguments:   `{"identifier":"` + sentinel + `-arg"}`,
			wantTool:    "node_history",
			wantOutcome: "ok",
			wantLevel:   slog.LevelInfo,
		},
		{
			name:        "handler error",
			adapter:     fixedNodeHistoryAdapter{err: errors.New(sentinel + "-error")},
			tool:        "node_history",
			arguments:   `{"identifier":"` + sentinel + `-arg"}`,
			wantTool:    "node_history",
			wantOutcome: "error",
			wantLevel:   slog.LevelWarn,
		},
		{
			name:          "unknown tool",
			adapter:       fixedNodeHistoryAdapter{},
			tool:          "no_such_tool",
			arguments:     `{"identifier":"` + sentinel + `-arg"}`,
			wantTool:      "unknown",
			wantOutcome:   "error",
			wantLevel:     slog.LevelWarn,
			wantRequested: "no_such_tool",
		},
		{
			name:        "arguments fail the input schema",
			adapter:     fixedNodeHistoryAdapter{},
			tool:        "node_history",
			arguments:   `{"identifier":"node-001","lookback_days":"` + sentinel + `-arg"}`,
			wantTool:    "node_history",
			wantOutcome: "error",
			wantLevel:   slog.LevelWarn,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newObservedServer(t, &recordingHandler{}, WithNodeHistoryAdapter(tt.adapter))
			sessionID := server.initialize(t, testIdentity{})

			server.post(t, testIdentity{}, toolCallBody(tt.tool, tt.arguments), sessionID)

			rec, _ := server.requireSingleCall(t, tt.wantTool, tt.wantOutcome)
			if rec.level != tt.wantLevel {
				t.Errorf("level = %v, want %v", rec.level, tt.wantLevel)
			}
			if got := rec.attrs["requested_tool"]; got != tt.wantRequested {
				t.Errorf("requested_tool = %q, want %q", got, tt.wantRequested)
			}
			if got := rec.attrs["caller"]; got != "anonymous" {
				t.Errorf("caller = %q, want anonymous for a request without claims", got)
			}
			if rec.attrs["tenant_id"] != "" || rec.attrs["tenant_uuid"] != "" {
				t.Errorf("tenant_id=%q tenant_uuid=%q, want both empty without a tenant",
					rec.attrs["tenant_id"], rec.attrs["tenant_uuid"])
			}
			if _, err := time.ParseDuration(rec.attrs["duration"]); err != nil {
				t.Errorf("duration = %q, want a duration: %v", rec.attrs["duration"], err)
			}
			for _, logged := range server.logs.all() {
				if strings.Contains(logged.msg, sentinel) {
					t.Errorf("log message %q contains call data", logged.msg)
				}
				for key, value := range logged.attrs {
					if strings.Contains(value, sentinel) {
						t.Errorf("log attribute %s=%q contains call data", key, value)
					}
				}
			}
			calls, durations := server.collect(t)
			for _, p := range slices.Concat(calls, durations) {
				for _, kv := range p.attrs.ToSlice() {
					if strings.Contains(kv.Value.Emit(), sentinel) {
						t.Errorf("metric attribute %s=%q contains call data", kv.Key, kv.Value.Emit())
					}
				}
			}
		})
	}
}

// A tool registered without being recorded would be served normally and
// counted as unknown, so every advertised name has to come back as itself.
func TestToolCallObservationRecordsEveryAdvertisedTool(t *testing.T) {
	server := newObservedServer(t, &recordingHandler{},
		WithRecidivismChecker(&mockRecidivismChecker{}),
		WithNodeHistoryAdapter(mockNodeHistoryAdapter{}),
	)
	sessionID := server.initialize(t, testIdentity{})

	for _, name := range expectedMCPToolNames {
		server.post(t, testIdentity{}, toolCallBody(name, `{}`), sessionID)
	}

	var got []string
	for _, rec := range server.toolCallRecords() {
		got = append(got, rec.attrs["tool"])
	}
	if !slices.Equal(got, expectedMCPToolNames) {
		t.Errorf("recorded tools = %v, want %v", got, expectedMCPToolNames)
	}
}

// The SDK runs a tool with the context of the session's initialize request,
// so a follow-up that selects another tenant is still reported under the
// session's caller and tenant.
func TestToolCallReportsSessionIdentity(t *testing.T) {
	server := newObservedServer(t, &recordingHandler{}, WithNodeHistoryAdapter(mockNodeHistoryAdapter{}))
	owner := testIdentity{email: "owner@example.com", tenantID: "tenant-a", tenantUUID: uuid.New()}
	sessionID := server.initialize(t, owner)

	followUp := testIdentity{email: owner.email, tenantID: "tenant-b", tenantUUID: uuid.New()}
	server.post(t, followUp, toolCallBody("node_history", `{"identifier":"node-001"}`), sessionID)

	rec, point := server.requireSingleCall(t, "node_history", "ok")
	if got := rec.attrs["caller"]; got != owner.email {
		t.Errorf("caller = %q, want %q", got, owner.email)
	}
	if got := rec.attrs["tenant_id"]; got != owner.tenantID {
		t.Errorf("tenant_id = %q, want %q", got, owner.tenantID)
	}
	if got := rec.attrs["tenant_uuid"]; got != owner.tenantUUID.String() {
		t.Errorf("tenant_uuid = %q, want %q", got, owner.tenantUUID.String())
	}
	if got := attrValue(point.attrs, "tenant"); got != owner.tenantID {
		t.Errorf("metric attribute tenant = %q, want %q", got, owner.tenantID)
	}
}

// Other methods pass through the middleware untouched, and tools/call params
// that fail to decode never reach it. Neither leaves a line or a measurement.
func TestToolCallObservationIgnoresOtherRequests(t *testing.T) {
	tests := []struct {
		name         string
		body         string
		wantRPCError bool
	}{
		{name: "other method", body: sessionGuardListBody},
		{
			name:         "tools/call params do not decode",
			body:         `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":42}}`,
			wantRPCError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newObservedServer(t, &recordingHandler{}, WithNodeHistoryAdapter(mockNodeHistoryAdapter{}))
			sessionID := server.initialize(t, testIdentity{})

			rec := server.post(t, testIdentity{}, tt.body, sessionID)

			if tt.wantRPCError {
				respBody, err := parseStreamableHTTPResponse(rec.Body.Bytes())
				if err != nil {
					t.Fatalf("parse response: %v (status %d)", err, rec.Code)
				}
				var raw map[string]json.RawMessage
				if err := json.Unmarshal(respBody, &raw); err != nil {
					t.Fatalf("decode response: %v", err)
				}
				if _, ok := raw["error"]; !ok {
					t.Errorf("response has no JSON-RPC error: %s", respBody)
				}
			}
			if got := server.toolCallRecords(); len(got) != 0 {
				t.Errorf("tool-call log lines = %+v, want none", got)
			}
			calls, durations := server.collect(t)
			if len(calls) != 0 || len(durations) != 0 {
				t.Errorf("data points: calls=%+v durations=%+v, want none", calls, durations)
			}
		})
	}
}

func TestToolCallMetricsRecordedWhenLogLevelDisabled(t *testing.T) {
	server := newObservedServer(t, &recordingHandler{minLevel: slog.LevelWarn}, WithNodeHistoryAdapter(mockNodeHistoryAdapter{}))
	sessionID := server.initialize(t, testIdentity{})

	server.post(t, testIdentity{}, toolCallBody("node_history", `{"identifier":"node-001"}`), sessionID)

	if got := server.logs.all(); len(got) != 0 {
		t.Errorf("log records = %+v, want none below Warn", got)
	}
	calls, durations := server.collect(t)
	if len(calls) != 1 || len(durations) != 1 {
		t.Errorf("data points: calls=%d durations=%d, want 1 and 1", len(calls), len(durations))
	}
}

func TestBoundedToolName(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "short name is unchanged", in: "node_history", want: "node_history"},
		{name: "long name is cut at the byte cap", in: strings.Repeat("a", 100), want: strings.Repeat("a", 64)},
		{name: "a split multi-byte character is dropped", in: strings.Repeat("a", 63) + "é", want: strings.Repeat("a", 63)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := boundedToolName(tt.in); got != tt.want {
				t.Errorf("boundedToolName() = %q, want %q", got, tt.want)
			}
		})
	}
}

type failingMeterProvider struct{ noop.MeterProvider }

func (failingMeterProvider) Meter(string, ...metric.MeterOption) metric.Meter { return failingMeter{} }

type failingMeter struct{ noop.Meter }

func (failingMeter) Int64Counter(string, ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	return nil, errors.New("instrument rejected")
}

func TestNewStreamableHTTPHandlerWithOptionsReturnsMetricCreationError(t *testing.T) {
	handler, err := NewStreamableHTTPHandlerWithOptions(WithMeterProvider(failingMeterProvider{}))
	if err == nil {
		t.Fatalf("NewStreamableHTTPHandlerWithOptions() = %v, nil; want a metric creation error", handler)
	}
}
