// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mcpserver

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
)

func mcpRequestAs(t *testing.T, email, body, sessionID string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if sessionID != "" {
		req.Header.Set(mcpSessionHeader, sessionID)
	}
	if email != "" {
		req = req.WithContext(token.ContextWithClaims(req.Context(), &token.Claims{Email: email}))
	}
	return req
}

const (
	sessionGuardInitBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"test","version":"0.0.0"}}}`
	sessionGuardListBody = `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`
)

// A session belongs to the identity that initialized it: another caller
// replaying the session ID is rejected before the SDK sees the request, while
// the owner keeps using it.
func TestSessionGuardBindsSessionToCaller(t *testing.T) {
	handler := NewStreamableHTTPHandler()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, mcpRequestAs(t, "owner@example.com", sessionGuardInitBody, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("initialize: status = %d, body = %s", rec.Code, rec.Body.String())
	}
	sessionID := rec.Header().Get(mcpSessionHeader)
	if sessionID == "" {
		t.Fatal("initialize returned no session ID")
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, mcpRequestAs(t, "intruder@example.com", sessionGuardListBody, sessionID))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("different caller replaying the session: status = %d, want 403", rec.Code)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, mcpRequestAs(t, "owner@example.com", sessionGuardListBody, sessionID))
	if rec.Code != http.StatusOK {
		t.Fatalf("owner reusing own session: status = %d, want 200, body = %s", rec.Code, rec.Body.String())
	}
}

// An unknown session ID passes through to the SDK, which rejects it itself;
// the guard only vetoes sessions it has bound to a different caller.
func TestSessionGuardPassesUnknownSessionsThrough(t *testing.T) {
	handler := NewStreamableHTTPHandler()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, mcpRequestAs(t, "someone@example.com", sessionGuardListBody, "never-minted"))
	if rec.Code == http.StatusForbidden {
		t.Fatalf("unknown session got the guard's 403; the SDK owns unknown-session rejection (got %d)", rec.Code)
	}
	if rec.Code == http.StatusOK {
		t.Fatalf("unknown session accepted (status 200)")
	}
}

// A non-owner DELETE must be rejected before it can unbind: the wipe-then-
// check ordering would let an attacker strip a live session's binding with
// one rejected request and take the session over with the next.
func TestSessionGuardRejectsNonOwnerDelete(t *testing.T) {
	handler := NewStreamableHTTPHandler()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, mcpRequestAs(t, "owner@example.com", sessionGuardInitBody, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("initialize: status = %d", rec.Code)
	}
	sessionID := rec.Header().Get(mcpSessionHeader)

	del := httptest.NewRequest(http.MethodDelete, "/api/v1/mcp", nil)
	del.Header.Set(mcpSessionHeader, sessionID)
	del = del.WithContext(token.ContextWithClaims(del.Context(), &token.Claims{Email: "intruder@example.com"}))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, del)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-owner DELETE: status = %d, want 403", rec.Code)
	}

	// The binding survives the rejected DELETE: the intruder still cannot use
	// the session.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, mcpRequestAs(t, "intruder@example.com", sessionGuardListBody, sessionID))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("intruder after rejected DELETE: status = %d, want 403 (binding was wiped)", rec.Code)
	}

	// The owner still owns it.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, mcpRequestAs(t, "owner@example.com", sessionGuardListBody, sessionID))
	if rec.Code != http.StatusOK {
		t.Fatalf("owner after rejected DELETE: status = %d, want 200", rec.Code)
	}
}

// mintingHandler is a stub inner handler for clock-controlled guard tests: it
// mints a fixed session ID on "init" bodies and answers 200 otherwise. With
// echoSessions it also reflects the request's session header into the
// response, modeling the spec-permitted echo the real SDK does not do.
type mintingHandler struct {
	sessionID    string
	echoSessions bool
}

func (h mintingHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if strings.Contains(string(body), `"initialize"`) {
		w.Header().Set(mcpSessionHeader, h.sessionID)
	}
	if h.echoSessions {
		if sid := r.Header.Get(mcpSessionHeader); sid != "" {
			w.Header().Set(mcpSessionHeader, sid)
		}
	}
	w.WriteHeader(http.StatusOK)
}

// A DELETE terminates the session; a response that echoes the session header
// (spec-permitted, though our SDK only sets it on initialize) must not
// re-bind the dead session as a zombie owned by whoever sent the DELETE.
func TestSessionGuardDoesNotRebindAfterDelete(t *testing.T) {
	guard := newSessionGuard(mintingHandler{sessionID: "sess-del", echoSessions: true})

	rec := httptest.NewRecorder()
	guard.ServeHTTP(rec, mcpRequestAs(t, "owner@example.com", sessionGuardInitBody, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("initialize: status = %d", rec.Code)
	}

	del := httptest.NewRequest(http.MethodDelete, "/api/v1/mcp", nil)
	del.Header.Set(mcpSessionHeader, "sess-del")
	del = del.WithContext(token.ContextWithClaims(del.Context(), &token.Claims{Email: "owner@example.com"}))
	rec = httptest.NewRecorder()
	guard.ServeHTTP(rec, del)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner DELETE: status = %d", rec.Code)
	}

	// If the echoed header re-bound the session, this different caller would
	// hit the guard's 403 instead of passing through to the inner handler.
	rec = httptest.NewRecorder()
	guard.ServeHTTP(rec, mcpRequestAs(t, "someone-else@example.com", sessionGuardListBody, "sess-del"))
	if rec.Code == http.StatusForbidden {
		t.Fatal("binding re-created from the DELETE response echo; dead session left owned")
	}
}

// The binding's expiry is idle-based and slides with use, mirroring the SDK's
// session timeout: a session in continuous use stays bound past the absolute
// TTL, and only an idle session loses its binding.
func TestSessionGuardSlidesExpiryOnActiveSession(t *testing.T) {
	guard := newSessionGuard(mintingHandler{sessionID: "sess-slide"})
	now := time.Now()
	guard.now = func() time.Time { return now }

	send := func(email, body, sid string) int {
		rec := httptest.NewRecorder()
		guard.ServeHTTP(rec, mcpRequestAs(t, email, body, sid))
		return rec.Code
	}

	if got := send("owner@example.com", sessionGuardInitBody, ""); got != http.StatusOK {
		t.Fatalf("initialize: status = %d", got)
	}

	// 40 minutes later the owner is still active; the expiry slides.
	now = now.Add(40 * time.Minute)
	if got := send("owner@example.com", sessionGuardListBody, "sess-slide"); got != http.StatusOK {
		t.Fatalf("owner at +40m: status = %d", got)
	}

	// 80 minutes after initialize (past the absolute TTL, inside the slid
	// one): the binding must still guard the session.
	now = now.Add(40 * time.Minute)
	if got := send("intruder@example.com", sessionGuardListBody, "sess-slide"); got != http.StatusForbidden {
		t.Fatalf("intruder at +80m on an active session: status = %d, want 403 (binding expired early)", got)
	}

	// A fully idle session does lose its binding after the TTL.
	now = now.Add(2 * time.Hour)
	if got := send("intruder@example.com", sessionGuardListBody, "sess-slide"); got == http.StatusForbidden {
		t.Fatalf("idle-expired binding still enforced; expiry never fires")
	}
}

// terminatingHandler models the SDK mid-termination. While it is still handling
// the owner's DELETE it replays the session as a different caller through the
// guard and records the answer, then finishes with the configured status.
type terminatingHandler struct {
	t          *testing.T
	guard      *sessionGuard
	sessionID  string
	deleteCode int
	duringCode int
}

func (h *terminatingHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if strings.Contains(string(body), `"initialize"`) {
		w.Header().Set(mcpSessionHeader, h.sessionID)
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.Method == http.MethodDelete {
		rec := httptest.NewRecorder()
		h.guard.ServeHTTP(rec, mcpRequestAs(h.t, "intruder@example.com", sessionGuardListBody, h.sessionID))
		h.duringCode = rec.Code
		w.WriteHeader(h.deleteCode)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func ownerDelete(t *testing.T, sessionID string) *http.Request {
	t.Helper()
	del := httptest.NewRequest(http.MethodDelete, "/api/v1/mcp", nil)
	del.Header.Set(mcpSessionHeader, sessionID)
	return del.WithContext(token.ContextWithClaims(del.Context(), &token.Claims{Email: "owner@example.com"}))
}

// The binding must hold until the SDK has confirmed termination: unbinding
// before forwarding the DELETE leaves a window in which a replay of the same
// ID passes the guard as unknown and reaches a still-live session.
func TestSessionGuardUnbindsOnlyAfterDeleteSucceeds(t *testing.T) {
	inner := &terminatingHandler{t: t, sessionID: "sess-term", deleteCode: http.StatusNoContent}
	guard := newSessionGuard(inner)
	inner.guard = guard

	rec := httptest.NewRecorder()
	guard.ServeHTTP(rec, mcpRequestAs(t, "owner@example.com", sessionGuardInitBody, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("initialize: status = %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	guard.ServeHTTP(rec, ownerDelete(t, "sess-term"))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("owner DELETE: status = %d, want 204", rec.Code)
	}
	if inner.duringCode != http.StatusForbidden {
		t.Fatalf("replay while the SDK was still terminating: status = %d, want 403 (binding dropped too early)", inner.duringCode)
	}

	// Termination confirmed: the binding is gone and the ID is just an
	// unknown session for the SDK to reject.
	rec = httptest.NewRecorder()
	guard.ServeHTTP(rec, mcpRequestAs(t, "intruder@example.com", sessionGuardListBody, "sess-term"))
	if rec.Code == http.StatusForbidden {
		t.Fatal("binding survived a successful DELETE")
	}
}

// A DELETE the SDK refuses leaves the session live, so the binding stays.
func TestSessionGuardKeepsBindingWhenDeleteFails(t *testing.T) {
	inner := &terminatingHandler{t: t, sessionID: "sess-keep", deleteCode: http.StatusInternalServerError}
	guard := newSessionGuard(inner)
	inner.guard = guard

	rec := httptest.NewRecorder()
	guard.ServeHTTP(rec, mcpRequestAs(t, "owner@example.com", sessionGuardInitBody, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("initialize: status = %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	guard.ServeHTTP(rec, ownerDelete(t, "sess-keep"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("failed DELETE: status = %d, want 500 passed through", rec.Code)
	}

	rec = httptest.NewRecorder()
	guard.ServeHTTP(rec, mcpRequestAs(t, "intruder@example.com", sessionGuardListBody, "sess-keep"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("intruder after failed DELETE: status = %d, want 403", rec.Code)
	}
	rec = httptest.NewRecorder()
	guard.ServeHTTP(rec, mcpRequestAs(t, "owner@example.com", sessionGuardListBody, "sess-keep"))
	if rec.Code != http.StatusOK {
		t.Fatalf("owner after failed DELETE: status = %d, want 200", rec.Code)
	}
}

// slowHandler models a long-running tool call: while the owner's POST is in
// flight it advances the fake clock past the TTL and replays the session as a
// different caller through the guard, recording the answer.
type slowHandler struct {
	t          *testing.T
	guard      *sessionGuard
	sessionID  string
	clock      *time.Time
	advance    time.Duration
	duringCode int
}

func (h *slowHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if strings.Contains(string(body), `"initialize"`) {
		w.Header().Set(mcpSessionHeader, h.sessionID)
		w.WriteHeader(http.StatusOK)
		return
	}
	if h.advance > 0 {
		*h.clock = h.clock.Add(h.advance)
		h.advance = 0
		rec := httptest.NewRecorder()
		h.guard.ServeHTTP(rec, mcpRequestAs(h.t, "intruder@example.com", sessionGuardListBody, h.sessionID))
		h.duringCode = rec.Code
	}
	w.WriteHeader(http.StatusOK)
}

// The SDK pauses its idle timer while a POST is in flight and restarts it when
// the POST ends, so a tool call longer than the TTL leaves the session live.
// The binding must hold through that call and its clock must restart when the
// call ends, or a replay during or right after a long call would pass the
// guard as an unknown session and reach the live session.
func TestSessionGuardHoldsBindingThroughLongRequest(t *testing.T) {
	now := time.Now()
	inner := &slowHandler{t: t, sessionID: "sess-long", clock: &now, advance: sessionOwnerTTL + time.Minute}
	guard := newSessionGuard(inner)
	guard.now = func() time.Time { return now }
	inner.guard = guard

	send := func(email, body string) int {
		rec := httptest.NewRecorder()
		guard.ServeHTTP(rec, mcpRequestAs(t, email, body, "sess-long"))
		return rec.Code
	}

	rec := httptest.NewRecorder()
	guard.ServeHTTP(rec, mcpRequestAs(t, "owner@example.com", sessionGuardInitBody, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("initialize: status = %d", rec.Code)
	}

	// The owner's call runs past the TTL; the replay during it must be denied.
	if got := send("owner@example.com", sessionGuardListBody); got != http.StatusOK {
		t.Fatalf("owner long call: status = %d", got)
	}
	if inner.duringCode != http.StatusForbidden {
		t.Fatalf("replay during a long call: status = %d, want 403 (binding expired while the SDK still held the session)", inner.duringCode)
	}

	// The clock restarted when the call ended, so the binding holds for a
	// full TTL from then, as the SDK's session does.
	now = now.Add(sessionOwnerTTL - time.Minute)
	if got := send("intruder@example.com", sessionGuardListBody); got != http.StatusForbidden {
		t.Fatalf("replay just before the restarted TTL: status = %d, want 403", got)
	}
	if got := send("owner@example.com", sessionGuardListBody); got != http.StatusOK {
		t.Fatalf("owner just before the restarted TTL: status = %d", got)
	}

	// Fully idle past the TTL: the binding lapses along with the session.
	now = now.Add(sessionOwnerTTL + time.Minute)
	if got := send("intruder@example.com", sessionGuardListBody); got == http.StatusForbidden {
		t.Fatal("idle-expired binding still enforced")
	}
}
