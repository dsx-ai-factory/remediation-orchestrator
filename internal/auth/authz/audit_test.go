// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package authz

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

// recordingHandler captures slog records so tests can assert on level and
// attributes of audit lines. minLevel makes Enabled honest so the hot-path
// skip in auditRequest is exercisable; newRecordingHandler defaults it to
// Debug (capture everything).
type recordingHandler struct {
	minLevel slog.Level
	mu       sync.Mutex
	records  []capturedRecord
}

func newRecordingHandler() *recordingHandler {
	return &recordingHandler{minLevel: slog.LevelDebug}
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

func auditTestRequest(t *testing.T, withClaims, withTenant bool, tenantUUID uuid.UUID) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/screen-test/runs", nil)
	ctx := req.Context()
	if withClaims {
		ctx = token.ContextWithAuthentication(ctx, &token.Authentication{
			Claims:    &token.Claims{Subject: "sub-abc", Email: "user@example.com", Groups: []string{"g1"}},
			Mechanism: "Teleport",
		})
	}
	if withTenant {
		ctx = tenant.NewContext(ctx, &tenant.TenantContext{
			TenantID:        "tenant-a",
			SelectedTenants: []uuid.UUID{tenantUUID},
		})
	}
	return req.WithContext(ctx)
}

func TestAuditRequestAllowLogsIdentityTenantAndScope(t *testing.T) {
	h := newRecordingHandler()
	tenantUUID := uuid.New()
	req := auditTestRequest(t, true, true, tenantUUID)

	auditRequest(slog.New(h), req, "screentest:view", true, nil)

	records := h.all()
	if len(records) != 1 {
		t.Fatalf("records = %d, want 1", len(records))
	}
	rec := records[0]
	if rec.level != slog.LevelInfo {
		t.Errorf("level = %v, want Info", rec.level)
	}
	want := map[string]string{
		"caller":      "user@example.com",
		"subject":     "sub-abc",
		"mechanism":   "Teleport",
		"tenant_id":   "tenant-a",
		"tenant_uuid": tenantUUID.String(),
		"scope":       "screentest:view",
		"method":      http.MethodGet,
		"path":        "/screen-test/runs",
		"outcome":     "allow",
	}
	for k, v := range want {
		if rec.attrs[k] != v {
			t.Errorf("attr %q = %q, want %q", k, rec.attrs[k], v)
		}
	}
	if _, ok := rec.attrs["reason"]; ok {
		t.Errorf("allow line carries a deny reason: %v", rec.attrs)
	}
}

func TestAuditRequestDenyLogsWarnWithReason(t *testing.T) {
	for _, tc := range []struct {
		name       string
		err        error
		wantReason string
	}{
		{name: "forbidden", err: &ForbiddenError{Scope: "screentest:manage"}, wantReason: "forbidden"},
		{name: "unauthorized", err: &UnauthorizedError{Reason: "missing claims"}, wantReason: "unauthorized"},
		{name: "other error", err: errors.New("mapping lookup failed"), wantReason: "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRecordingHandler()
			req := auditTestRequest(t, true, true, uuid.New())

			auditRequest(slog.New(h), req, "screentest:manage", true, tc.err)

			records := h.all()
			if len(records) != 1 {
				t.Fatalf("records = %d, want 1", len(records))
			}
			rec := records[0]
			if rec.level != slog.LevelWarn {
				t.Errorf("level = %v, want Warn", rec.level)
			}
			if rec.attrs["outcome"] != "deny" {
				t.Errorf("outcome = %q, want deny", rec.attrs["outcome"])
			}
			if rec.attrs["reason"] != tc.wantReason {
				t.Errorf("reason = %q, want %q", rec.attrs["reason"], tc.wantReason)
			}
		})
	}
}

func TestAuditRequestAnonymousWithoutClaimsOrTenant(t *testing.T) {
	h := newRecordingHandler()
	req := auditTestRequest(t, false, false, uuid.Nil)

	auditRequest(slog.New(h), req, "mcp:read", true, &UnauthorizedError{Reason: "missing claims"})

	records := h.all()
	if len(records) != 1 {
		t.Fatalf("records = %d, want 1", len(records))
	}
	rec := records[0]
	if rec.attrs["caller"] != "anonymous" {
		t.Errorf("caller = %q, want anonymous", rec.attrs["caller"])
	}
	if rec.attrs["tenant_id"] != "" || rec.attrs["tenant_uuid"] != "" {
		t.Errorf("tenant attrs = %q/%q, want empty", rec.attrs["tenant_id"], rec.attrs["tenant_uuid"])
	}
	if rec.attrs["mechanism"] != "" {
		t.Errorf("mechanism = %q, want empty", rec.attrs["mechanism"])
	}
}

// Allows on an allow-all deployment drop to Debug: every request is an allow
// there, so the lines carry no decision signal at production verbosity.
func TestAuditRequestUnenforcedAllowLogsDebug(t *testing.T) {
	h := newRecordingHandler()
	req := auditTestRequest(t, true, true, uuid.New())

	auditRequest(slog.New(h), req, "screentest:view", false, nil)

	records := h.all()
	if len(records) != 1 {
		t.Fatalf("records = %d, want 1", len(records))
	}
	if records[0].level != slog.LevelDebug {
		t.Errorf("level = %v, want Debug", records[0].level)
	}
}

// The hot-path skip must never swallow denials: an unenforced allow with
// Debug disabled emits nothing, while a deny on the same logger still logs.
func TestAuditRequestSkipsUnenforcedAllowWhenDebugDisabled(t *testing.T) {
	h := &recordingHandler{minLevel: slog.LevelInfo}
	req := auditTestRequest(t, true, true, uuid.New())

	auditRequest(slog.New(h), req, "screentest:view", false, nil)
	if got := len(h.all()); got != 0 {
		t.Fatalf("records = %d, want 0 (allow below verbosity must skip)", got)
	}

	auditRequest(slog.New(h), req, "screentest:view", false, &ForbiddenError{Scope: "screentest:view"})
	if got := len(h.all()); got != 1 {
		t.Fatalf("records = %d, want 1 (denials must survive the skip)", got)
	}
}

func TestAuditCallerFallsBackToSubject(t *testing.T) {
	ctx := token.ContextWithClaims(context.Background(), &token.Claims{Subject: "sub-123"})
	if got := auditCaller(ctx); got != "sub-123" {
		t.Errorf("caller = %q, want sub-123", got)
	}
	ctx = token.ContextWithClaims(context.Background(), &token.Claims{})
	if got := auditCaller(ctx); got != "anonymous" {
		t.Errorf("caller = %q, want anonymous", got)
	}
}

// Backend failures carry the error itself; typed authz errors are fully
// described by their reason and must not.
func TestAuditRequestBackendErrorCarriesError(t *testing.T) {
	h := newRecordingHandler()
	req := auditTestRequest(t, true, true, uuid.New())

	auditRequest(slog.New(h), req, "screentest:view", true, errors.New("mapping lookup failed"))
	auditRequest(slog.New(h), req, "screentest:view", true, &ForbiddenError{Scope: "screentest:view"})

	records := h.all()
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2", len(records))
	}
	if got := records[0].attrs["error"]; got != "mapping lookup failed" {
		t.Errorf("backend error attr = %q, want the error text", got)
	}
	if _, ok := records[1].attrs["error"]; ok {
		t.Errorf("forbidden line carries an error attr: %v", records[1].attrs)
	}
}

func TestAuditErrorTextTruncatesLongErrors(t *testing.T) {
	long := errors.New(strings.Repeat("x", maxAuditErrorLen+100))
	got := auditErrorText(long)
	if len(got) != maxAuditErrorLen+len(" (truncated)") {
		t.Errorf("len = %d, want capped at %d plus marker", len(got), maxAuditErrorLen)
	}
	if !strings.HasSuffix(got, " (truncated)") {
		t.Errorf("truncated text missing marker: %q", got[len(got)-30:])
	}
	short := errors.New("mapping lookup failed")
	if got := auditErrorText(short); got != "mapping lookup failed" {
		t.Errorf("short error altered: %q", got)
	}
}

// The middleware emits the audit line on both outcomes. Swaps the default
// logger, so this test must not run in parallel.
func TestRequireEmitsAuditLine(t *testing.T) {
	h := newRecordingHandler()
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(prev) })

	tenantUUID := uuid.New()

	allowed := RequireFunc(&staticAuthorizer{}, "screentest:view", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	allowed(httptest.NewRecorder(), auditTestRequest(t, true, true, tenantUUID))

	denied := RequireFunc(&staticAuthorizer{err: &ForbiddenError{Scope: "screentest:view"}}, "screentest:view", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	denied(httptest.NewRecorder(), auditTestRequest(t, true, true, tenantUUID))

	records := h.all()
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2 (one per decision)", len(records))
	}
	if records[0].attrs["outcome"] != "allow" || records[1].attrs["outcome"] != "deny" {
		t.Errorf("outcomes = %q, %q; want allow, deny", records[0].attrs["outcome"], records[1].attrs["outcome"])
	}
	if records[0].attrs["tenant_uuid"] != tenantUUID.String() {
		t.Errorf("tenant_uuid = %q, want %q", records[0].attrs["tenant_uuid"], tenantUUID.String())
	}
}

func TestAuditRequestRecordsClient(t *testing.T) {
	for _, tc := range []struct {
		name, userAgent, wantClient string
	}{
		{name: "maestro mcp server", userAgent: "mcp-maestro/0.1.0", wantClient: "mcp-maestro"},
		{name: "maestro mcp server, any later version", userAgent: "mcp-maestro/2.0.0-beta", wantClient: "mcp-maestro"},
		{name: "maestroctl", userAgent: "maestroctl/v0.1.0", wantClient: "maestroctl"},
		{name: "browser", userAgent: "Mozilla/5.0 (Macintosh) AppleWebKit/537.36 Chrome/128.0 Safari/537.36", wantClient: "browser"},
		{name: "curl", userAgent: "curl/8.7.1", wantClient: "curl"},
		{name: "node fetch default", userAgent: "node", wantClient: "node"},
		{name: "python requests", userAgent: "python-requests/2.32.0", wantClient: "python"},
		{name: "go http client", userAgent: "Go-http-client/1.1", wantClient: "go"},
		{name: "unknown program", userAgent: "SomethingElse/1.0", wantClient: "other"},
		{name: "no user agent", userAgent: "", wantClient: "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRecordingHandler()
			req := auditTestRequest(t, true, false, uuid.Nil)
			if tc.userAgent != "" {
				req.Header.Set("User-Agent", tc.userAgent)
			}

			auditRequest(slog.New(h), req, "screentest:view", true, nil)

			records := h.all()
			if len(records) != 1 {
				t.Fatalf("records = %d, want 1", len(records))
			}
			if got := records[0].attrs["client"]; got != tc.wantClient {
				t.Errorf("client = %q, want %q", got, tc.wantClient)
			}
			if got := records[0].attrs["user_agent"]; got != tc.userAgent {
				t.Errorf("user_agent = %q, want %q", got, tc.userAgent)
			}
		})
	}
}

func TestAuditRequestTruncatesLongUserAgent(t *testing.T) {
	h := newRecordingHandler()
	req := auditTestRequest(t, true, false, uuid.Nil)
	req.Header.Set("User-Agent", strings.Repeat("x", 2*maxAuditUserAgentLen))

	auditRequest(slog.New(h), req, "screentest:view", true, nil)

	records := h.all()
	if len(records) != 1 {
		t.Fatalf("records = %d, want 1", len(records))
	}
	got := records[0].attrs["user_agent"]
	if !strings.HasSuffix(got, " (truncated)") || len(got) != maxAuditUserAgentLen+len(" (truncated)") {
		t.Errorf("user_agent = %d bytes ending %q, want %d bytes ending in (truncated)", len(got), got[max(0, len(got)-12):], maxAuditUserAgentLen+len(" (truncated)"))
	}
	if records[0].attrs["client"] != "other" {
		t.Errorf("client = %q, want other", records[0].attrs["client"])
	}
}
