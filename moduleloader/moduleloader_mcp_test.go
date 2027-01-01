// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
)

const mcpInitializeBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"test","version":"0.0.0"}}}`

func mcpInitialize(t *testing.T, mux *http.ServeMux) (status int, sessionID string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", bytes.NewReader([]byte(mcpInitializeBody)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code, rec.Header().Get("Mcp-Session-Id")
}

// The wiring regression guard for per-tenant MCP: the tenant mux built from
// TOML must serve the MCP endpoint itself. If the RegisterRoutes call is ever
// dropped from BuildHTTPMuxFromTOML, MCP requests on multitenant instances
// have no tenant route and fall to 404, since main skips the static
// registration in dynamic mode.
func TestBuildHTTPMuxFromTOMLServesMCP(t *testing.T) {
	t.Parallel()

	result, err := BuildHTTPMuxFromTOML(slogt.New(t), ``, NoopModuleInfra())
	if err != nil {
		t.Fatalf("BuildHTTPMuxFromTOML() error = %v", err)
	}

	status, sessionID := mcpInitialize(t, result.Mux)
	if status != http.StatusOK {
		t.Fatalf("initialize status = %d, want 200", status)
	}
	if sessionID == "" {
		t.Fatal("initialize returned no MCP session ID")
	}
}

// Sessions are isolated per tenant by construction: each tenant mux owns its
// MCP handler, and the session table lives inside the handler. A session
// created on one tenant's handler must be unknown to another's, so a captured
// session ID cannot be replayed across tenants.
func TestBuildHTTPMuxFromTOMLMCPSessionsAreIsolatedPerMux(t *testing.T) {
	t.Parallel()

	logger := slogt.New(t)
	muxA, err := BuildHTTPMuxFromTOML(logger, ``, NoopModuleInfra())
	if err != nil {
		t.Fatalf("build tenant A mux: %v", err)
	}
	muxB, err := BuildHTTPMuxFromTOML(logger, ``, NoopModuleInfra())
	if err != nil {
		t.Fatalf("build tenant B mux: %v", err)
	}

	status, sessionA := mcpInitialize(t, muxA.Mux)
	if status != http.StatusOK || sessionA == "" {
		t.Fatalf("initialize on tenant A: status = %d, session = %q", status, sessionA)
	}

	body := `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Session-Id", sessionA)
	rec := httptest.NewRecorder()
	muxB.Mux.ServeHTTP(rec, req)

	// The SDK answers an unknown session with 404 "session not found". Pinning
	// both catches the wrong-reason pass where the MCP route was never
	// registered on mux B at all.
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "session not found") {
		t.Fatalf("tenant B on tenant A's session: status = %d, body = %q; want 404 session not found", rec.Code, rec.Body.String())
	}
}
