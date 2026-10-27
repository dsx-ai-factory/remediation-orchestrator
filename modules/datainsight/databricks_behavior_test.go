// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package datainsight

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
)

type snapshotRoundTripperFunc func(*http.Request) (*http.Response, error)

func (f snapshotRoundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

type snapshotLogCapture struct {
	next   slog.Handler
	output *strings.Builder
}

func (h snapshotLogCapture) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h snapshotLogCapture) Handle(ctx context.Context, record slog.Record) error {
	h.output.WriteString(record.Message)
	record.Attrs(func(attr slog.Attr) bool {
		fmt.Fprintf(h.output, " %s=%v", attr.Key, attr.Value.Any())
		return true
	})
	h.output.WriteByte('\n')
	return h.next.Handle(ctx, record)
}

func (h snapshotLogCapture) WithAttrs(attrs []slog.Attr) slog.Handler {
	return snapshotLogCapture{next: h.next.WithAttrs(attrs), output: h.output}
}

func (h snapshotLogCapture) WithGroup(name string) slog.Handler {
	return snapshotLogCapture{next: h.next.WithGroup(name), output: h.output}
}

func snapshotDatabricksConfig(serverURL string) databricksConfig {
	return databricksConfig{
		ZerobusEndpoint:       serverURL,
		DatabricksWorkspace:   serverURL,
		DatabricksWorkspaceID: "123456789",
		DatabricksCatalog:     "example_catalog",
		DatabricksSchema:      "example_schema",
		DatabricksClientID:    "example-client",
		DatabricksHTTPPath:    "/sql/1.0/warehouses/example-warehouse",
	}
}

func TestZerobusClientRequestAndTokenCacheContract(t *testing.T) {
	type observedTokenRequest struct {
		form   url.Values
		user   string
		secret string
	}
	var tokenRequests []observedTokenRequest
	var ingestPaths []string
	var ingestBodies []string
	var ingestAuthorizations []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/oidc/v1/token":
			if r.Method != http.MethodPost {
				t.Errorf("token method = %s, want POST", r.Method)
			}
			if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
				t.Errorf("token content type = %q", r.Header.Get("Content-Type"))
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read token request: %v", err)
				return
			}
			form, err := url.ParseQuery(string(body))
			if err != nil {
				t.Errorf("parse token form: %v", err)
				return
			}
			user, secret, _ := r.BasicAuth()
			tokenRequests = append(tokenRequests, observedTokenRequest{form: form, user: user, secret: secret})
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"access_token":"token-%d","expires_in":3600}`, len(tokenRequests))
		case strings.HasPrefix(r.URL.Path, "/zerobus/v1/tables/"):
			if r.Method != http.MethodPost {
				t.Errorf("ingest method = %s, want POST", r.Method)
			}
			if r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("ingest content type = %q", r.Header.Get("Content-Type"))
			}
			if r.Header.Get("Authorization") == "" {
				t.Error("ingest Authorization header is empty")
			}
			ingestAuthorizations = append(ingestAuthorizations, r.Header.Get("Authorization"))
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read ingest request: %v", err)
				return
			}
			ingestPaths = append(ingestPaths, r.URL.EscapedPath())
			ingestBodies = append(ingestBodies, string(body))
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client, err := newZerobusRESTClient(snapshotDatabricksConfig(server.URL), "example-secret", slogt.New(t))
	if err != nil {
		t.Fatalf("newZerobusRESTClient() error = %v", err)
	}
	for _, call := range []struct {
		table   string
		records []map[string]interface{}
	}{
		{table: "events", records: []map[string]interface{}{{"id": int64(1), "active": true}}},
		{table: "events", records: []map[string]interface{}{{"id": int64(2), "active": false}}},
		{table: "devices", records: []map[string]interface{}{{"id": int64(3)}}},
	} {
		if err := client.IngestBatch(t.Context(), call.table, call.records); err != nil {
			t.Fatalf("IngestBatch(%q) error = %v", call.table, err)
		}
	}

	if len(tokenRequests) != 2 {
		t.Fatalf("token request count = %d, want 2 (one per table)", len(tokenRequests))
	}
	for i, request := range tokenRequests {
		if request.user != "example-client" || request.secret != "example-secret" {
			t.Errorf("token request %d Basic auth = %q/%q", i, request.user, request.secret)
		}
		if request.form.Get("grant_type") != "client_credentials" || request.form.Get("scope") != "all-apis" {
			t.Errorf("token request %d form = %v", i, request.form)
		}
		if request.form.Get("resource") != "api://databricks/workspaces/123456789/zerobusDirectWriteApi" {
			t.Errorf("token request %d resource = %q", i, request.form.Get("resource"))
		}
		var authDetails []map[string]interface{}
		if err := json.Unmarshal([]byte(request.form.Get("authorization_details")), &authDetails); err != nil {
			t.Fatalf("token request %d authorization_details: %v", i, err)
		}
		wantTable := "events"
		if i == 1 {
			wantTable = "devices"
		}
		wantAuthDetails := []map[string]interface{}{
			{
				"type":             "unity_catalog_privileges",
				"privileges":       []interface{}{"USE CATALOG"},
				"object_type":      "CATALOG",
				"object_full_path": "example_catalog",
			},
			{
				"type":             "unity_catalog_privileges",
				"privileges":       []interface{}{"USE SCHEMA"},
				"object_type":      "SCHEMA",
				"object_full_path": "example_catalog.example_schema",
			},
			{
				"type":             "unity_catalog_privileges",
				"privileges":       []interface{}{"SELECT", "MODIFY"},
				"object_type":      "TABLE",
				"object_full_path": "example_catalog.example_schema." + wantTable,
			},
		}
		if !reflect.DeepEqual(authDetails, wantAuthDetails) {
			t.Errorf("token request %d authorization_details = %#v, want %#v", i, authDetails, wantAuthDetails)
		}
	}
	wantPaths := []string{
		"/zerobus/v1/tables/example_catalog.example_schema.events/insert",
		"/zerobus/v1/tables/example_catalog.example_schema.events/insert",
		"/zerobus/v1/tables/example_catalog.example_schema.devices/insert",
	}
	if !reflect.DeepEqual(ingestPaths, wantPaths) {
		t.Errorf("ingest paths = %v, want %v", ingestPaths, wantPaths)
	}
	if !reflect.DeepEqual(ingestBodies, []string{`[{"active":true,"id":1}]`, `[{"active":false,"id":2}]`, `[{"id":3}]`}) {
		t.Errorf("ingest bodies = %v", ingestBodies)
	}
	if want := []string{"Bearer token-1", "Bearer token-1", "Bearer token-2"}; !reflect.DeepEqual(ingestAuthorizations, want) {
		t.Errorf("ingest Authorization sequence = %v, want %v", ingestAuthorizations, want)
	}
}

func TestZerobusClientEvictsRejectedTableToken(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			tokenRequests := 0
			ingestRequests := 0
			var ingestAuthorizations []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oidc/v1/token":
					tokenRequests++
					fmt.Fprintf(w, `{"access_token":"token-%d","expires_in":3600}`, tokenRequests)
				default:
					ingestRequests++
					ingestAuthorizations = append(ingestAuthorizations, r.Header.Get("Authorization"))
					if ingestRequests == 1 {
						http.Error(w, "authorization rejected", status)
						return
					}
					w.WriteHeader(http.StatusOK)
				}
			}))
			defer server.Close()

			client, err := newZerobusRESTClient(snapshotDatabricksConfig(server.URL), "example-secret", slogt.New(t))
			if err != nil {
				t.Fatalf("newZerobusRESTClient() error = %v", err)
			}
			client.tableTokens["devices"] = tokenEntry{token: "device-cached-token", expiry: time.Now().Add(time.Hour)}
			err = client.IngestBatch(t.Context(), "events", []map[string]interface{}{{"id": 1}})
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("ingest returned %d for example_catalog.example_schema.events", status)) {
				t.Fatalf("first IngestBatch() error = %v", err)
			}
			if entry, ok := client.tableTokens["devices"]; !ok || entry.token != "device-cached-token" {
				t.Fatalf("unrelated table token after rejection = %#v, present %t", entry, ok)
			}
			if err := client.IngestBatch(t.Context(), "devices", []map[string]interface{}{{"id": 2}}); err != nil {
				t.Fatalf("devices IngestBatch() error = %v", err)
			}
			if err := client.IngestBatch(t.Context(), "events", []map[string]interface{}{{"id": 3}}); err != nil {
				t.Fatalf("second events IngestBatch() error = %v", err)
			}
			if tokenRequests != 2 {
				t.Errorf("token requests = %d, want 2 after eviction", tokenRequests)
			}
			wantAuthorizations := []string{"Bearer token-1", "Bearer device-cached-token", "Bearer token-2"}
			if !reflect.DeepEqual(ingestAuthorizations, wantAuthorizations) {
				t.Errorf("ingest Authorization sequence = %v, want %v", ingestAuthorizations, wantAuthorizations)
			}
		})
	}
}

func TestSchemaManagerRequestAndCreateOrderingContract(t *testing.T) {
	var statements []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/2.0/sql/statements" || r.Method != http.MethodPost {
			t.Errorf("SQL request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer example-pat" {
			t.Errorf("SQL Authorization = %q", r.Header.Get("Authorization"))
		}
		var request sqlStatementRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode SQL request: %v", err)
			return
		}
		if request.WarehouseID != "example-warehouse" || request.WaitTimeout != "30s" {
			t.Errorf("SQL request = %#v", request)
		}
		statements = append(statements, request.Statement)
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(request.Statement, "DESCRIBE TABLE") {
			fmt.Fprint(w, `{"status":{"state":"FAILED","error":{"message":"table not found"}}}`)
			return
		}
		fmt.Fprint(w, `{"status":{"state":"SUCCEEDED"}}`)
	}))
	defer server.Close()

	manager, err := newSchemaManager(snapshotDatabricksConfig(server.URL), "example-pat", slogt.New(t))
	if err != nil {
		t.Fatalf("newSchemaManager() error = %v", err)
	}
	created, err := manager.ensureTableAndColumns(t.Context(), "events", map[string]interface{}{"id": int64(1), "active": true}, map[string]string{"id": "bigint", "active": "boolean"})
	if err != nil {
		t.Fatalf("ensureTableAndColumns() error = %v", err)
	}
	if !created {
		t.Error("ensureTableAndColumns() created = false, want true after DESCRIBE failure")
	}
	want := []string{
		"DESCRIBE TABLE `example_catalog`.`example_schema`.`events`",
		"CREATE SCHEMA IF NOT EXISTS `example_catalog`.`example_schema`",
		"GRANT USE CATALOG ON CATALOG `example_catalog` TO `example-client`",
		"GRANT USE SCHEMA ON SCHEMA `example_catalog`.`example_schema` TO `example-client`",
		"CREATE TABLE IF NOT EXISTS `example_catalog`.`example_schema`.`events` (`active` BOOLEAN, `id` BIGINT)",
		"GRANT MODIFY, SELECT ON TABLE `example_catalog`.`example_schema`.`events` TO `example-client`",
	}
	if !reflect.DeepEqual(statements, want) {
		t.Errorf("SQL statement order =\n%q\nwant\n%q", statements, want)
	}
}

func TestSchemaManagerConcurrentAddClassificationPreservesDiagnostic(t *testing.T) {
	for _, test := range []struct {
		name    string
		message string
		wantErr bool
	}{
		{
			name:    "concurrent add",
			message: "column already exists after concurrent update",
		},
		{
			name:    "different SQL failure",
			message: "column add permission denied; vendor reference=alter-789",
			wantErr: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"status":{"state":"FAILED","error":{"message":%q}}}`, test.message)
			}))
			defer server.Close()

			manager, err := newSchemaManager(snapshotDatabricksConfig(server.URL), "example-pat", slogt.New(t))
			if err != nil {
				t.Fatalf("newSchemaManager() error = %v", err)
			}
			manager.knownColumns["events"] = map[string]bool{"id": true}

			created, err := manager.ensureTableAndColumns(
				t.Context(),
				"events",
				map[string]interface{}{"id": int64(1), "label": "example"},
				map[string]string{"id": "bigint", "label": "text"},
			)
			if created {
				t.Error("ensureTableAndColumns() created = true, want false for ALTER")
			}
			if test.wantErr && err == nil {
				t.Fatal("ensureTableAndColumns() error = nil, want non-race SQL failure")
			}
			if !test.wantErr && err != nil {
				t.Fatalf("ensureTableAndColumns() error = %v, want concurrent add suppressed", err)
			}
			if test.wantErr && !strings.Contains(err.Error(), test.message) {
				t.Fatalf("ensureTableAndColumns() error = %q, want response diagnostic %q", err, test.message)
			}
		})
	}
}

func TestIngestBatchTruncatesBeforeSingleIngestAttempt(t *testing.T) {
	var operations []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/2.0/sql/statements":
			var request sqlStatementRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode SQL request: %v", err)
				return
			}
			operations = append(operations, request.Statement)
			fmt.Fprint(w, `{"status":{"state":"SUCCEEDED"}}`)
		default:
			operations = append(operations, "INGEST")
			http.Error(w, "temporary downstream failure", http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()

	cfg := snapshotDatabricksConfig(server.URL)
	manager, err := newSchemaManager(cfg, "example-pat", slogt.New(t))
	if err != nil {
		t.Fatalf("newSchemaManager() error = %v", err)
	}
	manager.knownColumns["events"] = map[string]bool{"id": true}
	client, err := newZerobusRESTClient(cfg, "example-secret", slogt.New(t))
	if err != nil {
		t.Fatalf("newZerobusRESTClient() error = %v", err)
	}
	client.tableTokens["events"] = tokenEntry{token: "cached-token", expiry: time.Now().Add(time.Hour)}

	truncated := false
	err = (&Module{logger: slogt.New(t)}).ingestBatch(t.Context(), manager, client, "events", []map[string]interface{}{{"id": int64(1)}}, map[string]string{"id": "bigint"}, &truncated)
	if err == nil || !strings.Contains(err.Error(), "ingest events: ingest returned 503 for example_catalog.example_schema.events") {
		t.Fatalf("ingestBatch() error = %v", err)
	}
	want := []string{"TRUNCATE TABLE `example_catalog`.`example_schema`.`events`", "INGEST"}
	if !reflect.DeepEqual(operations, want) {
		t.Errorf("operations = %v, want %v", operations, want)
	}
}

func TestOAuthFailureDiagnosticPreservesResponse(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{
			name:   "rejected request",
			status: http.StatusBadRequest,
			body:   "vendor OAuth request rejected; reference=oauth-123",
			want:   "token request returned 400: vendor OAuth request rejected; reference=oauth-123",
		},
		{
			name:   "empty access token",
			status: http.StatusOK,
			body:   `{"access_token":"","error":"vendor token response omitted access_token","reference":"oauth-456"}`,
			want:   `empty access_token in response: {"access_token":"","error":"vendor token response omitted access_token","reference":"oauth-456"}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				fmt.Fprint(w, test.body)
			}))
			defer server.Close()
			client, err := newZerobusRESTClient(snapshotDatabricksConfig(server.URL), "example-secret", slogt.New(t))
			if err != nil {
				t.Fatalf("newZerobusRESTClient() error = %v", err)
			}
			_, err = client.fetchToken(t.Context(), "events")
			if err == nil || err.Error() != test.want {
				t.Fatalf("fetchToken() error = %q, want %q", err, test.want)
			}
		})
	}
}

func TestIngestFailureDiagnosticPreservesResponseAndEvictsToken(t *testing.T) {
	body := "vendor ingest request rejected; reference=ingest-123"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, body)
	}))
	defer server.Close()
	client, err := newZerobusRESTClient(snapshotDatabricksConfig(server.URL), "example-secret", slogt.New(t))
	if err != nil {
		t.Fatalf("newZerobusRESTClient() error = %v", err)
	}
	client.tableTokens["events"] = tokenEntry{token: "example-token", expiry: time.Now().Add(time.Hour)}

	err = client.IngestBatch(t.Context(), "events", []map[string]interface{}{{"id": 1}})
	want := "ingest returned 401 for example_catalog.example_schema.events: " + body
	if err == nil || err.Error() != want {
		t.Fatalf("IngestBatch() error = %q, want %q", err, want)
	}
	if _, ok := client.tableTokens["events"]; ok {
		t.Error("rejected table token remained cached")
	}
}

func TestSQLFailureDiagnosticPreservesResponseInErrorsAndLogs(t *testing.T) {
	for _, test := range []struct {
		name       string
		status     int
		response   string
		want       string
		loadColumn bool
	}{
		{
			name:     "HTTP status",
			status:   http.StatusTooManyRequests,
			response: "vendor SQL service throttled request; reference=sql-123",
			want:     "SQL API returned 429: vendor SQL service throttled request; reference=sql-123",
		},
		{
			name:       "SQL failed state and snapshot log",
			status:     http.StatusOK,
			response:   `{"status":{"state":"FAILED","error":{"message":"vendor statement rejected; reference=sql-456"}}}`,
			want:       "SQL failed: vendor statement rejected; reference=sql-456",
			loadColumn: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				fmt.Fprint(w, test.response)
			}))
			defer server.Close()
			var logs strings.Builder
			baseLogger := slogt.New(t)
			logger := slog.New(snapshotLogCapture{next: baseLogger.Handler(), output: &logs})
			manager, err := newSchemaManager(snapshotDatabricksConfig(server.URL), "dapi0123456789abcdefghijklmnopqrstuvwxyz", logger)
			if err != nil {
				t.Fatalf("newSchemaManager() error = %v", err)
			}

			_, err = manager.executeSQL(t.Context(), "SELECT 1")
			if err == nil || err.Error() != test.want {
				t.Fatalf("executeSQL() error = %q, want %q", err, test.want)
			}
			if test.loadColumn {
				manager.loadExistingColumns(t.Context(), "events")
				gotLogs := logs.String()
				if !strings.Contains(gotLogs, "table=events") || !strings.Contains(gotLogs, "vendor statement rejected; reference=sql-456") {
					t.Errorf("snapshot log lost table or response diagnostic: %s", gotLogs)
				}
			}
		})
	}
}

func TestExternalTransportErrorsRemainWrapped(t *testing.T) {
	transportErr := errors.New("controlled transport failure")
	failingClient := &http.Client{Transport: snapshotRoundTripperFunc(func(*http.Request) (*http.Response, error) {
		return nil, transportErr
	})}

	zerobus, err := newZerobusRESTClient(snapshotDatabricksConfig("https://example.test"), "example-secret", slogt.New(t))
	if err != nil {
		t.Fatalf("newZerobusRESTClient() error = %v", err)
	}
	zerobus.client = failingClient
	_, err = zerobus.fetchToken(t.Context(), "events")
	if !errors.Is(err, transportErr) || !strings.Contains(err.Error(), "token request failed") {
		t.Errorf("fetchToken() error = %v, want wrapped transport error", err)
	}

	zerobus.tableTokens["events"] = tokenEntry{token: "cached-token", expiry: time.Now().Add(time.Hour)}
	err = zerobus.IngestBatch(t.Context(), "events", []map[string]interface{}{{"id": 1}})
	if !errors.Is(err, transportErr) || !strings.Contains(err.Error(), "ingest request failed") {
		t.Errorf("IngestBatch() error = %v, want wrapped transport error", err)
	}

	manager, err := newSchemaManager(snapshotDatabricksConfig("https://example.test"), "example-pat", slogt.New(t))
	if err != nil {
		t.Fatalf("newSchemaManager() error = %v", err)
	}
	manager.client = failingClient
	_, err = manager.executeSQL(t.Context(), "SELECT 1")
	if !errors.Is(err, transportErr) || !strings.Contains(err.Error(), "SQL API request failed") {
		t.Errorf("executeSQL() error = %v, want wrapped transport error", err)
	}
}
