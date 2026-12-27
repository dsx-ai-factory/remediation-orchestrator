// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/telemetry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// Dashboards and log queries depend on these exact strings.
const (
	expectedToolCallLogMessage         = "mcp tool call"
	expectedToolCallPanicLogMessage    = "mcp tool call panic"
	expectedToolCallsMetricName        = "remediation_orchestrator_mcp_tool_calls_total"
	expectedToolCallDurationMetricName = "remediation_orchestrator_mcp_tool_call_duration_seconds"
)

type recordingHandler struct {
	mu      sync.Mutex
	records []capturedRecord
	errs    []error
}

type capturedRecord struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

func (h *recordingHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *recordingHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]string)
	var encodeErr error
	r.Attrs(func(a slog.Attr) bool {
		text, err := attrText(a.Value)
		if err != nil {
			encodeErr = fmt.Errorf("encode log attribute %q: %w", a.Key, err)
			return false
		}
		attrs[a.Key] = text
		return true
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	if encodeErr != nil {
		h.errs = append(h.errs, encodeErr)
		return encodeErr
	}
	h.records = append(h.records, capturedRecord{level: r.Level, msg: r.Message, attrs: attrs})
	return nil
}

// attrText writes a value as the production JSON handler does: an error as its
// message and another object as JSON. With String, a nested pointer prints as
// an address and hides the data in it.
func attrText(v slog.Value) (string, error) {
	v = v.Resolve()
	if v.Kind() != slog.KindAny {
		return v.String(), nil
	}
	if err, ok := v.Any().(error); ok {
		if _, marshaler := err.(json.Marshaler); !marshaler {
			return err.Error(), nil
		}
	}
	encoded, err := json.Marshal(v.Any())
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func (h *recordingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordingHandler) WithGroup(string) slog.Handler      { return h }

// all fails the test on an encoding error, because slog discards the error
// that Handle returns.
func (h *recordingHandler) all(t *testing.T) []capturedRecord {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := errors.Join(h.errs...); err != nil {
		t.Fatal(err)
	}
	return append([]capturedRecord(nil), h.records...)
}

type fixedNodeHistoryAdapter struct {
	result NodeHistoryResult
	err    error
}

func (a fixedNodeHistoryAdapter) GetNodeHistory(context.Context, *NodeHistoryParams) (NodeHistoryResult, error) {
	return a.result, a.err
}

type panickingNodeHistoryAdapter struct{}

func (panickingNodeHistoryAdapter) GetNodeHistory(context.Context, *NodeHistoryParams) (NodeHistoryResult, error) {
	panic("node history panic")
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
		WithMeterProvider(telemetry.WithContextAttributes(provider, tenantcontext.MetricAttributesFromContext)),
		WithLogger(slog.New(logs)),
	})
	return &observedServer{handler: NewStreamableHTTPHandlerWithOptions(opts...), logs: logs, reader: reader}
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

func (s *observedServer) toolCallRecords(t *testing.T) []capturedRecord {
	t.Helper()
	var out []capturedRecord
	for _, r := range s.logs.all(t) {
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
	records := s.toolCallRecords(t)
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
			for _, logged := range server.logs.all(t) {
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
					if strings.Contains(kv.Value.String(), sentinel) {
						t.Errorf("metric attribute %s=%q contains call data", kv.Key, kv.Value.String())
					}
				}
			}
		})
	}
}

// The SDK runs tools with the context of the request that opened the session.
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

// The panic line carries the gateway request ID, so a request in the gateway
// access log leads to the panic and its stack.
func TestToolCallPanicLogsRequestID(t *testing.T) {
	const requestID = "gateway-request-7"
	server := newObservedServer(t, &recordingHandler{}, WithNodeHistoryAdapter(panickingNodeHistoryAdapter{}))
	sessionID := server.initialize(t, testIdentity{})

	req := mcpRequestAs(t, "", toolCallBody("node_history", `{"identifier":"node-001"}`), sessionID)
	req.Header.Set("X-Request-Id", requestID)
	rec := httptest.NewRecorder()
	server.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("tools/call: status = %d, body = %s", rec.Code, rec.Body.String())
	}

	server.requireSingleCall(t, "node_history", "error")
	var panics []capturedRecord
	for _, logged := range server.logs.all(t) {
		if logged.msg == expectedToolCallPanicLogMessage {
			panics = append(panics, logged)
		}
	}
	if len(panics) != 1 {
		t.Fatalf("panic log lines = %d, want 1", len(panics))
	}
	if got := panics[0].attrs["request_id"]; got != requestID {
		t.Errorf("request_id = %q, want %q", got, requestID)
	}
}
