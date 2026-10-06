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
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
)

// mcpSessionHeader is the Streamable HTTP session header: the server mints it
// on initialize and clients echo it on every follow-up.
const mcpSessionHeader = "Mcp-Session-Id"

// sessionGuard binds each MCP session to the identity that initialized it and
// rejects follow-ups from a different caller.
//
// The SDK ships this exact check (streamable.go compares the session's userID
// against auth.TokenInfo), but its context key is unexported and the only
// setter is auth.RequireBearerToken. That setter rejects any request without
// an Authorization bearer header, which would lock out Remediation Orchestrator's session
// cookie and Teleport callers, and for bearer callers it re-verifies the token
// with the SDK's own verifier instead of the orchestrator's auth providers. So the
// SDK's check cannot be fed and this guard carries the binding instead.
// Tenant isolation needs no entry here: each tenant's handler owns its own
// session table, so a cross-tenant replay already fails as an unknown session.
type sessionGuard struct {
	next http.Handler
	// now is injectable for expiry tests.
	now func() time.Time

	mu     sync.Mutex
	owners map[string]sessionOwner
}

type sessionOwner struct {
	caller  string
	expires time.Time
	// inflight counts the owner's requests currently inside the SDK handler.
	// The idle clock is paused while it is non-zero.
	inflight int
}

// sessionOwnerTTL is the idle bound on ownership records and is also the
// SDK's SessionTimeout (see server.go). The SDK pauses its idle timer while a
// POST is in flight and restarts it when the last one ends; the guard's clock
// pauses and restarts on the same events (for every method, which only makes
// it longer), so with one shared constant a binding can never lapse before
// the session it guards. A binding that outlives a dead session only denies,
// and the sweep in bind drops it.
const sessionOwnerTTL = time.Hour

func newSessionGuard(next http.Handler) *sessionGuard {
	return &sessionGuard{next: next, now: time.Now, owners: make(map[string]sessionOwner)}
}

// callerIdentity names the caller for session binding, in the same order the
// audit log resolves identity: email, then subject, then the application
// client ID for service tokens. Empty means an unauthenticated deployment
// (allow-all), where every caller matches every session by design.
func callerIdentity(r *http.Request) string {
	claims := token.ClaimsFromContext(r.Context())
	if claims == nil {
		return ""
	}
	if claims.Email != "" {
		return claims.Email
	}
	if claims.Subject != "" {
		return claims.Subject
	}
	return claims.ClientID()
}

func (g *sessionGuard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	caller := callerIdentity(r)
	sid := r.Header.Get(mcpSessionHeader)
	requestHadSession := sid != ""
	held := false

	if sid != "" {
		now := g.now()
		g.mu.Lock()
		owner, bound := g.owners[sid]
		if bound && owner.inflight == 0 && now.After(owner.expires) {
			delete(g.owners, sid)
			bound = false
		}
		// Ownership is decided before any unbind, so a rejected DELETE cannot
		// strip a live session's binding.
		if bound && owner.caller != caller {
			g.mu.Unlock()
			slog.Warn("rejected MCP session replay by a different caller",
				"caller", caller, "session_prefix", sessionPrefix(sid), "method", r.Method)
			http.Error(w, "MCP session belongs to a different caller", http.StatusForbidden)
			return
		}
		if bound {
			// Hold the binding while the request is inside the SDK; release
			// restarts the idle clock once it leaves.
			owner.inflight++
			g.owners[sid] = owner
			held = true
		}
		g.mu.Unlock()
	}

	if held && r.Method == http.MethodDelete {
		// The binding has to outlive the DELETE until the SDK has closed the
		// session. Unbinding first opens a window where a replay of the same
		// ID passes the guard as an unknown session and reaches a session the
		// SDK still considers live. A failed DELETE leaves the binding in
		// place. DELETE never mints a session, so the bind step below is
		// skipped.
		sw := &statusWriter{ResponseWriter: w}
		g.next.ServeHTTP(sw, r)
		g.release(sid, caller, sw.succeeded())
		return
	}

	g.next.ServeHTTP(w, r)
	if held {
		g.release(sid, caller, false)
	}

	// The SDK sets the session header only on the initialize response, always
	// with a freshly minted ID. Header() is the live response header map, so
	// reading it after the handler returns sees what was written. Binding only
	// when the request carried no session (the initialize shape) also keeps a
	// spec-permitted header echo on other responses, DELETE especially, from
	// re-binding a session the SDK just terminated.
	if sid := w.Header().Get(mcpSessionHeader); sid != "" && !requestHadSession {
		now := g.now()
		g.mu.Lock()
		if _, bound := g.owners[sid]; !bound {
			g.evictExpiredLocked(now)
			g.owners[sid] = sessionOwner{caller: caller, expires: now.Add(sessionOwnerTTL)}
		}
		g.mu.Unlock()
	}
}

// sessionPrefix trims a session ID for logging, enough to correlate without
// writing a replayable credential into the logs.
func sessionPrefix(sid string) string {
	if len(sid) <= 8 {
		return sid
	}
	return sid[:8]
}

// release marks one of the owner's requests as finished. The idle clock
// restarts only when no request is in flight, matching the SDK's endPOST.
// unbind drops the record instead, for a DELETE the SDK confirmed.
func (g *sessionGuard) release(sid, caller string, unbind bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	owner, bound := g.owners[sid]
	if !bound || owner.caller != caller {
		return
	}
	if unbind {
		delete(g.owners, sid)
		return
	}
	if owner.inflight > 0 {
		owner.inflight--
	}
	if owner.inflight == 0 {
		owner.expires = g.now().Add(sessionOwnerTTL)
	}
	g.owners[sid] = owner
}

// evictExpiredLocked drops stale ownership records. Called only when a new
// session is minted, which bounds the map by active sessions plus whatever
// expired since the last initialize. Caller must hold g.mu.
func (g *sessionGuard) evictExpiredLocked(now time.Time) {
	for sid, owner := range g.owners {
		if owner.inflight == 0 && now.After(owner.expires) {
			delete(g.owners, sid)
		}
	}
}

// statusWriter records the status the inner handler wrote. It wraps DELETE
// responses only, which never stream, so it does not need to forward
// http.Flusher the way a wrapper on the SSE paths would.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

// succeeded reports whether the inner handler answered 2xx. A handler that
// wrote nothing is treated as 200, matching net/http.
func (s *statusWriter) succeeded() bool {
	return s.status == 0 || (s.status >= 200 && s.status < 300)
}
