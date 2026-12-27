// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package integration_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/moduleloader"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/recidivism"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm" // An optional dependency of recidivism.
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/mcpserver"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/staticurl"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/pgxstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantmanager"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

const (
	isolationHost   = "shared-gpu-node"
	isolationWindow = 7 * 24 * time.Hour
	callerBoth      = "reader-both"
	callerAlpha     = "reader-alpha"
)

var isolationTools = []string{"node_history", "node_history_batch", "recidivist_check", "recidivist_check_batch"}

type isolationTenant struct {
	name         string
	id           string
	uuid         uuid.UUID
	allowAlpha   bool
	threshold    int
	failureCount int
	exited       bool
	rows         []isolationRow
}

type isolationRow struct {
	id     int
	at     time.Time
	event  string
	class  string
	ticket string
}

func (tn *isolationTenant) config(datacenter string) string {
	config := fmt.Sprintf(`datacenter = %q
[modules.history]
[modules.recidivism]
time_window = %q
repeat_failures = %d
[rbac]
default_role = "no-access"
[[rbac.group_mappings]]
group = %q
role = "viewer"
`, datacenter, isolationWindow.String(), tn.threshold, callerBoth)
	if tn.allowAlpha {
		config += fmt.Sprintf("\n[[rbac.group_mappings]]\ngroup = %q\nrole = \"viewer\"\n", callerAlpha)
	}
	return config
}

func seedIsolationHistory(t *testing.T, pool *pgxpool.Pool, tn *isolationTenant, start time.Time) {
	t.Helper()
	for i := range tn.failureCount {
		tn.rows = append(tn.rows, isolationRow{
			at: start.Add(time.Duration(i) * time.Minute), event: history.ENTERED_BREAKFIX,
			class: tn.name + "-triage", ticket: fmt.Sprintf("%s-ticket-%d", tn.name, i+1),
		})
	}
	if tn.exited {
		tn.rows = append(tn.rows, isolationRow{at: start.Add(time.Duration(tn.failureCount) * time.Minute), event: history.EXITED_BREAKFIX})
	}
	for i := range tn.rows {
		row := &tn.rows[i]
		err := pool.QueryRow(t.Context(), `
			INSERT INTO node_history (tenant_uuid, hostname, workflow_id, run_id, occurred_at, event_type, tags)
			VALUES (@tenant, @host, @workflow, @run, @time, @event, @tags)
			RETURNING id`, pgx.NamedArgs{
			"tenant": tn.uuid, "host": isolationHost, "workflow": tn.name + "-workflow",
			"run": tn.name + "-run", "time": row.at, "event": row.event,
			"tags": map[string]string{"triage_class": row.class, "ticket": row.ticket},
		}).Scan(&row.id)
		if err != nil {
			t.Fatalf("seed %s history: %v", tn.name, err)
		}
	}
}

type isolationAuthenticator struct{}

func (isolationAuthenticator) Authenticate(r *http.Request) *token.Authentication {
	bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || (bearer != callerBoth && bearer != callerAlpha) {
		return nil
	}
	return &token.Authentication{Claims: isolationClaims(bearer), Mechanism: "test-bearer"}
}

func isolationClaims(caller string) *token.Claims {
	return &token.Claims{Email: caller + "@example.test", Groups: []string{caller}}
}

func verifyIsolationFixture(t *testing.T, pool *pgxpool.Pool, manager *tenantmanager.TenantManager, tenants ...*isolationTenant) {
	t.Helper()
	for _, tn := range tenants {
		info, err := manager.ResolveTenant(t.Context(), tn.uuid.String())
		if err != nil || info.Tenant.UUID != tn.uuid || info.Tenant.Status != tenantstore.TenantStatusActive {
			t.Fatalf("%s fixture tenant = %+v, %v", tn.name, info, err)
		}
		mapping := tenant.RoleMappingFromParsedConfig(info.ParsedConfig)
		for _, caller := range []string{callerBoth, callerAlpha} {
			wantRead := caller == callerBoth || tn.allowAlpha
			wantRole := rbac.RoleNoAccess.Name
			if wantRead {
				wantRole = rbac.RoleViewer.Name
			}
			role := mapping.ResolveRole(isolationClaims(caller))
			if read := role.Scopes[rbac.ScopeMCPRead]; role.Name != wantRole || read != wantRead {
				t.Fatalf("%s fixture role for %s = %q with mcp:read=%v, want %q with mcp:read=%v", tn.name, caller, role.Name, read, wantRole, wantRead)
			}
		}
		rows, err := pool.Query(t.Context(), `
			SELECT id, occurred_at, event_type::text, tags->>'triage_class', tags->>'ticket'
			FROM node_history WHERE tenant_uuid = @tenant AND hostname = @host
			ORDER BY occurred_at, id`, pgx.NamedArgs{"tenant": tn.uuid, "host": isolationHost})
		if err != nil {
			t.Fatalf("read fixture for %s: %v", tn.name, err)
		}
		stored, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (isolationRow, error) {
			var record isolationRow
			scanErr := row.Scan(&record.id, &record.at, &record.event, &record.class, &record.ticket)
			record.at = record.at.UTC()
			return record, scanErr
		})
		if err != nil || !slices.Equal(stored, tn.rows) {
			t.Fatalf("%s fixture rows = %+v, %v; want %+v", tn.name, stored, err, tn.rows)
		}
	}
}

type isolationServer struct {
	url           string
	protectedPool *pgxpool.Pool
}

func newIsolationServer(t *testing.T, pool *pgxpool.Pool, manager *tenantmanager.TenantManager) *isolationServer {
	t.Helper()
	logger := slogt.New(t)
	// Tenant selection uses the control pool so the module pool's acquisition
	// count measures only access to protected backends.
	store, cleanup, err := pgxstore.NewPGXStore(t.Context(), pool.Config().ConnString(), scriptrt.NewRuntime(logger), logger)
	if err != nil {
		t.Fatalf("open module store: %v", err)
	}
	t.Cleanup(cleanup)
	protectedPool := store.Pool()

	authorizer := authz.NewRBACAuthorizer()
	resolve, _ := moduleloader.NewDynamicTenantRouting(logger, manager, moduleloader.ModuleInfra{
		Infra: modules.Infra{
			Store: store, Pool: protectedPool, Logger: logger,
			TenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeForDynamicLoading(true)),
		},
		Authorizer: authorizer,
	})
	handler := router.WithTenantRouting(http.NewServeMux(), resolve)
	handler = authz.WithAuthorizer(authorizer, handler)
	handler = router.WithRequestContext(manager, nil, handler, staticurl.NoopProvider())
	httpServer := httptest.NewServer(auth.Middleware(isolationAuthenticator{})(handler))
	t.Cleanup(httpServer.Close)
	return &isolationServer{url: httpServer.URL + "/api/v1/mcp", protectedPool: protectedPool}
}

type isolationSelection struct {
	query  string
	header uuid.UUID
}

type isolationTransport struct {
	caller string
	header uuid.UUID
}

func (tr isolationTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+tr.caller)
	if tr.header != uuid.Nil {
		req.Header.Set(router.TenantHeader, tr.header.String())
	}
	return http.DefaultTransport.RoundTrip(req)
}

func (s *isolationServer) client(caller string, selection isolationSelection) (string, *http.Client) {
	endpoint := s.url
	if selection.query != "" {
		endpoint += "?" + url.Values{router.TenantQueryParam: {selection.query}}.Encode()
	}
	return endpoint, &http.Client{
		Transport:     isolationTransport{caller: caller, header: selection.header},
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (s *isolationServer) connect(t *testing.T, caller string, selection isolationSelection) *mcp.ClientSession {
	t.Helper()
	endpoint, httpClient := s.client(caller, selection)
	client := mcp.NewClient(&mcp.Implementation{Name: "tenant-isolation-test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: endpoint, HTTPClient: httpClient, DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatalf("initialize %s on %+v: %v", caller, selection, err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Errorf("close MCP session: %v", err)
		}
	})
	if session.ID() == "" {
		t.Fatal("initialize returned no session ID")
	}
	return session
}

func isolationToolParams(name string) *mcp.CallToolParams {
	args := map[string]any{"identifier_type": "hostname"}
	if strings.HasSuffix(name, "_batch") {
		args["identifiers"] = []string{isolationHost}
	} else {
		args["identifier"] = isolationHost
	}
	if strings.HasPrefix(name, "node_history") {
		args["include_tickets"], args["include_failure_details"] = true, true
	}
	return &mcp.CallToolParams{Name: name, Arguments: args}
}

func (s *isolationServer) call(t *testing.T, session *mcp.ClientSession, name string, out any) {
	t.Helper()
	before := s.protectedPool.Stat().AcquireCount()
	result, err := session.CallTool(t.Context(), isolationToolParams(name))
	if err != nil || result.IsError || len(result.Content) != 1 {
		t.Fatalf("%s = %+v, %v", name, result, err)
	}
	content, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("%s content = %T, want text", name, result.Content[0])
	}
	if err := json.Unmarshal([]byte(content.Text), out); err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
	if s.protectedPool.Stat().AcquireCount() == before {
		t.Errorf("%s did not reach the protected PostgreSQL pool", name)
	}
}

func checkIsolationHistory(t *testing.T, want *isolationTenant, got mcpserver.NodeHistoryResult) {
	t.Helper()
	state := "IN_BREAKFIX"
	if want.exited {
		state = "HEALTHY"
	}
	if got.HostName != isolationHost || got.CurrentState != state || got.Summary.TotalBreakfixEntries != want.failureCount ||
		got.Summary.IsRecidivist != (want.failureCount >= want.threshold) || len(got.Events) != len(want.rows) {
		t.Errorf("%s history identity/state/summary/events = %q/%q/%+v/%v", want.name, got.HostName, got.CurrentState, got.Summary, got.Events)
	}
	for i, event := range got.Events {
		if i >= len(want.rows) {
			break
		}
		row := want.rows[i]
		suffix := " - " + row.event
		if row.class != "" {
			suffix += ": " + row.class
		}
		if !strings.HasSuffix(event, suffix) {
			t.Errorf("%s event %d = %q, want suffix %q", want.name, i, event, suffix)
		}
	}
	if len(got.FailureDetails) != want.failureCount || len(got.RecentTickets) != want.failureCount {
		t.Fatalf("%s history failures/tickets = %d/%d, want %d of each", want.name, len(got.FailureDetails), len(got.RecentTickets), want.failureCount)
	}
	for i, row := range want.rows[:want.failureCount] {
		detail := got.FailureDetails[i]
		if detail.ID != row.id || detail.OccurredAt != row.at.Format(time.RFC3339) || detail.TriageClass != row.class ||
			detail.WorkflowID != want.name+"-workflow" || got.RecentTickets[i].ID != row.ticket {
			t.Errorf("%s failure %d = %+v, ticket %+v; want %+v", want.name, i, detail, got.RecentTickets[i], row)
		}
	}
}

func checkIsolationRecidivism(t *testing.T, want *isolationTenant, got mcpserver.RecidivistCheckResult) {
	t.Helper()
	if got.RecidivistID != isolationHost || got.RecidivistIDField != "hostname" ||
		got.IsRecidivist != (want.failureCount >= want.threshold) || got.TimeWindowDuration != isolationWindow.String() ||
		got.TotalFailureThreshold != want.threshold || got.FailureCount != want.failureCount || len(got.FailureHistory) != want.failureCount {
		t.Fatalf("%s recurrence = %+v, want %d failures and threshold %d for %s", want.name, got, want.failureCount, want.threshold, isolationHost)
	}
	for i, row := range want.rows[:want.failureCount] {
		expected := mcpserver.FailureHistoryEntry{Timestamp: row.at.Format(time.RFC3339), TriageClass: row.class}
		if got.FailureHistory[i] != expected {
			t.Errorf("%s recurrence failure %d = %+v, want %+v", want.name, i, got.FailureHistory[i], expected)
		}
	}
}

func (s *isolationServer) checkTools(t *testing.T, session *mcp.ClientSession, want *isolationTenant) {
	t.Helper()
	var historyResult mcpserver.NodeHistoryResult
	s.call(t, session, "node_history", &historyResult)
	checkIsolationHistory(t, want, historyResult)

	var historyBatch mcpserver.NodeHistoryBatchResult
	s.call(t, session, "node_history_batch", &historyBatch)
	if len(historyBatch.Errors) != 0 || len(historyBatch.Results) != 1 || historyBatch.Results[0].Identifier != isolationHost {
		t.Fatalf("%s history batch = %+v", want.name, historyBatch)
	}
	checkIsolationHistory(t, want, historyBatch.Results[0].Data)

	var recidivism mcpserver.RecidivistCheckResult
	s.call(t, session, "recidivist_check", &recidivism)
	checkIsolationRecidivism(t, want, recidivism)

	var recidivismBatch mcpserver.RecidivistCheckBatchResult
	s.call(t, session, "recidivist_check_batch", &recidivismBatch)
	if len(recidivismBatch.Results) != 1 {
		t.Fatalf("%s recurrence batch = %+v", want.name, recidivismBatch)
	}
	checkIsolationRecidivism(t, want, recidivismBatch.Results[isolationHost])
}

type isolationRefusal struct {
	status int
	body   string
}

var (
	isolationRBACDenied    = isolationRefusal{status: http.StatusForbidden}
	isolationOtherOwner    = isolationRefusal{status: http.StatusForbidden, body: "MCP session belongs to a different caller\n"}
	isolationNoSuchSession = isolationRefusal{status: http.StatusNotFound, body: "session not found\n"}
)

func (s *isolationServer) refuse(t *testing.T, caller string, selection isolationSelection, session *mcp.ClientSession, method string, params any, want isolationRefusal) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 900, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	endpoint, client := s.client(caller, selection)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if session != nil {
		req.Header.Set("Mcp-Session-Id", session.ID())
		req.Header.Set("Mcp-Protocol-Version", session.InitializeResult().ProtocolVersion)
	}
	before := s.protectedPool.Stat().AcquireCount()
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	defer resp.Body.Close()
	result, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	acquisitions := s.protectedPool.Stat().AcquireCount() - before
	if resp.StatusCode != want.status || resp.Header.Get("Mcp-Session-Id") != "" || acquisitions != 0 {
		t.Errorf("%s: status %d, session header %q, protected pool acquisitions %d; want status %d, no session and no acquisitions",
			method, resp.StatusCode, resp.Header.Get("Mcp-Session-Id"), acquisitions, want.status)
	}
	if want == isolationRBACDenied {
		var got map[string]string
		if err := json.Unmarshal(result, &got); err != nil || !maps.Equal(got, map[string]string{"error": "forbidden", "scope": rbac.ScopeMCPRead}) {
			t.Errorf("%s: got %q, want only the MCP scope refusal", method, result)
		}
	} else if string(result) != want.body {
		t.Errorf("%s: got %q, want %q", method, result, want.body)
	}
}

func (s *isolationServer) refuseTools(t *testing.T, caller string, selection isolationSelection, session *mcp.ClientSession, want isolationRefusal) {
	t.Helper()
	for _, name := range isolationTools {
		t.Run(name, func(t *testing.T) {
			s.refuse(t, caller, selection, session, "tools/call", isolationToolParams(name), want)
		})
	}
	s.refuse(t, caller, selection, session, "tools/list", map[string]any{}, want)
}

func TestMCPTenantIsolationWithRBAC(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := tenantstore.NewPgxTenantStore(pool)
	manager := tenantmanager.NewTenantManager(store, tenantmanager.WithDynamicUIBuilder())

	bravo := &isolationTenant{name: "bravo", id: "tenant-bravo", uuid: uuid.New(), threshold: 3, failureCount: 1, exited: true}
	// Looking up alpha's text ID as a UUID would load bravo's recidivism config.
	alpha := &isolationTenant{name: "alpha", id: bravo.uuid.String(), uuid: uuid.New(), allowAlpha: true, threshold: 2, failureCount: 2}
	deflt := &isolationTenant{name: "default", id: tenant.DefaultTenantID, uuid: tenant.DefaultTenantUUID, threshold: 4, failureCount: 3}
	cold := &isolationTenant{name: "cold", id: "tenant-cold", uuid: uuid.New(), threshold: 3}
	now := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	for i, tn := range []*isolationTenant{alpha, bravo, deflt, cold} {
		datacenter := "dc-" + tn.name
		if tn == cold {
			// Role parsing succeeds. Building the HTTP mux fails if it tries to resolve this placeholder.
			datacenter = "{file:" + filepath.Join(t.TempDir(), "missing") + "}"
		}
		if err := store.UpsertDefaultTenant(t.Context(), tn.uuid, tn.id, tn.config(datacenter)); err != nil {
			t.Fatalf("create %s: %v", tn.name, err)
		}
		seedIsolationHistory(t, pool, tn, now.Add(time.Duration(i)*time.Second))
	}
	verifyIsolationFixture(t, pool, manager, alpha, bravo, deflt, cold)
	server := newIsolationServer(t, pool, manager)
	alphaSelection := isolationSelection{query: alpha.uuid.String()}
	bravoSelection := isolationSelection{header: bravo.uuid}
	coldSelection := isolationSelection{query: cold.id}
	initialize := &mcp.InitializeParams{
		ProtocolVersion: "2025-06-18",
		ClientInfo:      &mcp.Implementation{Name: "denial-test", Version: "1"},
		Capabilities:    &mcp.ClientCapabilities{},
	}

	for _, tc := range []struct {
		name      string
		selection isolationSelection
		want      *isolationTenant
	}{
		{"query selects alpha over bravo header", isolationSelection{query: alpha.uuid.String(), header: bravo.uuid}, alpha},
		{"header selects bravo over default", bravoSelection, bravo},
		{"no selector uses default", isolationSelection{}, deflt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server.checkTools(t, server.connect(t, callerBoth, tc.selection), tc.want)
		})
	}

	t.Run("alpha-only access", func(t *testing.T) {
		server.checkTools(t, server.connect(t, callerAlpha, alphaSelection), alpha)
		for _, tc := range []struct {
			name      string
			selection isolationSelection
		}{
			{"bravo by header", bravoSelection},
			{"bravo UUID in query beats alpha header", isolationSelection{query: alpha.id, header: alpha.uuid}},
			{"default", isolationSelection{}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				server.refuse(t, callerAlpha, tc.selection, nil, "initialize", initialize, isolationRBACDenied)
				server.refuseTools(t, callerAlpha, tc.selection, nil, isolationRBACDenied)
			})
		}
	})

	t.Run("session replay", func(t *testing.T) {
		owner := server.connect(t, callerBoth, alphaSelection)
		// Warm bravo so the replay exercises its own MCP handler.
		server.connect(t, callerBoth, bravoSelection)
		for _, tc := range []struct {
			name      string
			caller    string
			selection isolationSelection
			want      isolationRefusal
		}{
			{"other tenant", callerBoth, bravoSelection, isolationNoSuchSession},
			{"other caller", callerAlpha, alphaSelection, isolationOtherOwner},
			{"cold tenant", callerBoth, coldSelection, isolationNoSuchSession},
			{"cold tenant without access", callerAlpha, coldSelection, isolationRBACDenied},
		} {
			t.Run(tc.name, func(t *testing.T) {
				server.refuseTools(t, tc.caller, tc.selection, owner, tc.want)
			})
		}
		// This proves that the cold tenant's mux would fail to build if attempted.
		server.refuse(t, callerBoth, coldSelection, nil, "initialize", initialize,
			isolationRefusal{status: http.StatusInternalServerError, body: "tenant route unavailable\n"})
		server.checkTools(t, owner, alpha)
	})
}
