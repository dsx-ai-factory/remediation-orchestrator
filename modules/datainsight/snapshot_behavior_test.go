// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package datainsight

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func snapshotBehaviorDatabricksConfig(serverURL string) databricksConfig {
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

func TestSnapshotSourceQueryContract(t *testing.T) {
	for _, test := range []struct {
		name      string
		table     string
		maxRows   int
		orderBy   string
		wantQuery string
	}{
		{
			name:      "unbounded without ordering",
			table:     "example_events",
			wantQuery: "SELECT * FROM public.example_events",
		},
		{
			name:      "ordered and limited",
			table:     "example_events",
			maxRows:   25,
			orderBy:   "created_at DESC",
			wantQuery: "SELECT * FROM public.example_events ORDER BY created_at DESC LIMIT 25",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := snapshotSourceQuery(test.table, test.maxRows, test.orderBy); got != test.wantQuery {
				t.Errorf("snapshotSourceQuery() = %q, want %q", got, test.wantQuery)
			}
		})
	}
}

func TestSnapshotTableQueryBatchingAndConversionContract(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	if _, err := pool.Exec(t.Context(), `
		CREATE TABLE public.snapshot_fixture (
			id BIGINT PRIMARY KEY,
			active BOOLEAN NOT NULL,
			observed_at TIMESTAMPTZ NOT NULL
		);
		INSERT INTO public.snapshot_fixture (id, active, observed_at)
		SELECT i, i % 2 = 0, TIMESTAMPTZ '2026-01-01 00:00:00+00' + i * INTERVAL '1 microsecond'
		FROM generate_series(1, 1002) AS i
	`); err != nil {
		t.Fatalf("create snapshot fixture: %v", err)
	}

	var mu sync.Mutex
	var operations []string
	var batches [][]map[string]interface{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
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
			var records []map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&records); err != nil {
				t.Errorf("decode ingest request: %v", err)
				return
			}
			operations = append(operations, "INGEST")
			batches = append(batches, records)
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()

	cfg := snapshotBehaviorDatabricksConfig(server.URL)
	manager, err := newSchemaManager(cfg, "example-pat", slogt.New(t))
	if err != nil {
		t.Fatalf("newSchemaManager() error = %v", err)
	}
	manager.knownColumns["snapshot_fixture"] = map[string]bool{"id": true, "active": true, "observed_at": true}
	client, err := newZerobusRESTClient(cfg, "example-secret", slogt.New(t))
	if err != nil {
		t.Fatalf("newZerobusRESTClient() error = %v", err)
	}
	client.tableTokens["snapshot_fixture"] = tokenEntry{token: "cached-token", expiry: farFutureForSnapshotTest()}
	mod := &Module{pool: pool, logger: slogt.New(t)}

	count, err := mod.snapshotTable(t.Context(), "snapshot_fixture", 1001, "id DESC", client, manager)
	if err != nil {
		t.Fatalf("snapshotTable() error = %v", err)
	}
	if count != 1001 {
		t.Fatalf("snapshotTable() count = %d, want 1001", count)
	}
	if !reflect.DeepEqual(operations, []string{"TRUNCATE TABLE `example_catalog`.`example_schema`.`snapshot_fixture`", "INGEST", "INGEST"}) {
		t.Errorf("operations = %v", operations)
	}
	if len(batches) != 2 || len(batches[0]) != 1000 || len(batches[1]) != 1 {
		t.Fatalf("batch sizes = %v, want [1000 1]", []int{len(batches[0]), len(batches[1])})
	}
	if batches[0][0]["id"] != float64(1002) || batches[1][0]["id"] != float64(2) {
		t.Errorf("ordered/limited IDs = first %v last %v, want 1002 and 2", batches[0][0]["id"], batches[1][0]["id"])
	}
	if _, ok := batches[0][0]["active"].(bool); !ok {
		t.Errorf("active value = %T(%v), want JSON boolean", batches[0][0]["active"], batches[0][0]["active"])
	}
	if _, ok := batches[0][0]["observed_at"].(float64); !ok {
		t.Errorf("observed_at value = %T(%v), want epoch-microsecond JSON number", batches[0][0]["observed_at"], batches[0][0]["observed_at"])
	}
}

func TestSnapshotTableNewTableThenReplacementCycleContract(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	if _, err := pool.Exec(t.Context(), `
		CREATE TABLE public.new_table_cycle_fixture (
			id BIGINT PRIMARY KEY,
			label TEXT NOT NULL
		);
		INSERT INTO public.new_table_cycle_fixture (id, label) VALUES (1, 'first')
	`); err != nil {
		t.Fatalf("create new-table cycle fixture: %v", err)
	}

	var operations []string
	var ingestBodies []string
	var ingestAuthorizations []string
	tokenRequests := 0
	destinationExists := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oidc/v1/token":
			tokenRequests++
			operations = append(operations, fmt.Sprintf("TOKEN %d", tokenRequests))
			fmt.Fprintf(w, `{"access_token":"cycle-token-%d","expires_in":3600}`, tokenRequests)
		case "/api/2.0/sql/statements":
			var request sqlStatementRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode SQL request: %v", err)
				return
			}
			operations = append(operations, request.Statement)
			if strings.HasPrefix(request.Statement, "DESCRIBE TABLE") {
				if !destinationExists {
					fmt.Fprint(w, `{"status":{"state":"FAILED","error":{"message":"table not found"}}}`)
					return
				}
				fmt.Fprint(w, `{"status":{"state":"SUCCEEDED"},"result":{"data_array":[["id"],["label"]]}}`)
				return
			}
			if strings.HasPrefix(request.Statement, "CREATE TABLE") {
				destinationExists = true
			}
			fmt.Fprint(w, `{"status":{"state":"SUCCEEDED"}}`)
		default:
			ingestAuthorizations = append(ingestAuthorizations, r.Header.Get("Authorization"))
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read ingest body: %v", err)
				return
			}
			operations = append(operations, "INGEST")
			ingestBodies = append(ingestBodies, string(body))
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()

	cfg := snapshotBehaviorDatabricksConfig(server.URL)
	mod := &Module{pool: pool, logger: slogt.New(t)}
	for cycle := 1; cycle <= 2; cycle++ {
		manager, err := newSchemaManager(cfg, "example-pat", slogt.New(t))
		if err != nil {
			t.Fatalf("newSchemaManager() cycle %d error = %v", cycle, err)
		}
		client, err := newZerobusRESTClient(cfg, "example-secret", slogt.New(t))
		if err != nil {
			t.Fatalf("newZerobusRESTClient() cycle %d error = %v", cycle, err)
		}
		_, err = mod.snapshotTable(t.Context(), "new_table_cycle_fixture", 10, "", client, manager)
		if err != nil {
			t.Fatalf("snapshotTable() cycle %d error = %v", cycle, err)
		}
	}

	wantOperations := []string{
		"DESCRIBE TABLE `example_catalog`.`example_schema`.`new_table_cycle_fixture`",
		"CREATE SCHEMA IF NOT EXISTS `example_catalog`.`example_schema`",
		"GRANT USE CATALOG ON CATALOG `example_catalog` TO `example-client`",
		"GRANT USE SCHEMA ON SCHEMA `example_catalog`.`example_schema` TO `example-client`",
		"CREATE TABLE IF NOT EXISTS `example_catalog`.`example_schema`.`new_table_cycle_fixture` (`id` BIGINT, `label` STRING)",
		"GRANT MODIFY, SELECT ON TABLE `example_catalog`.`example_schema`.`new_table_cycle_fixture` TO `example-client`",
		"TOKEN 1",
		"INGEST",
		"DESCRIBE TABLE `example_catalog`.`example_schema`.`new_table_cycle_fixture`",
		"TRUNCATE TABLE `example_catalog`.`example_schema`.`new_table_cycle_fixture`",
		"TOKEN 2",
		"INGEST",
	}
	if !reflect.DeepEqual(operations, wantOperations) {
		t.Errorf("two-cycle operations =\n%q\nwant\n%q", operations, wantOperations)
	}
	wantBodies := []string{`[{"id":1,"label":"first"}]`, `[{"id":1,"label":"first"}]`}
	if !reflect.DeepEqual(ingestBodies, wantBodies) {
		t.Errorf("two-cycle ingest bodies = %v, want %v", ingestBodies, wantBodies)
	}
	wantAuthorizations := []string{"Bearer cycle-token-1", "Bearer cycle-token-2"}
	if !reflect.DeepEqual(ingestAuthorizations, wantAuthorizations) {
		t.Errorf("two-cycle ingest authorizations = %v, want %v", ingestAuthorizations, wantAuthorizations)
	}
}

func TestSnapshotTableExistingTableEvolutionBeforeReplacementContract(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	if _, err := pool.Exec(t.Context(), `
		CREATE TABLE public.evolving_table_fixture (
			id BIGINT PRIMARY KEY,
			label TEXT NOT NULL
		);
		INSERT INTO public.evolving_table_fixture (id, label) VALUES (1, 'evolved')
	`); err != nil {
		t.Fatalf("create evolving-table fixture: %v", err)
	}

	var operations []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oidc/v1/token":
			operations = append(operations, "TOKEN")
			fmt.Fprint(w, `{"access_token":"evolution-token","expires_in":3600}`)
		case "/api/2.0/sql/statements":
			var request sqlStatementRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode SQL request: %v", err)
				return
			}
			operations = append(operations, request.Statement)
			if strings.HasPrefix(request.Statement, "DESCRIBE TABLE") {
				fmt.Fprint(w, `{"status":{"state":"SUCCEEDED"},"result":{"data_array":[["id"]]}}`)
				return
			}
			fmt.Fprint(w, `{"status":{"state":"SUCCEEDED"}}`)
		default:
			if got := r.Header.Get("Authorization"); got != "Bearer evolution-token" {
				t.Errorf("ingest Authorization = %q, want %q", got, "Bearer evolution-token")
			}
			operations = append(operations, "INGEST")
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()

	cfg := snapshotBehaviorDatabricksConfig(server.URL)
	manager, err := newSchemaManager(cfg, "example-pat", slogt.New(t))
	if err != nil {
		t.Fatalf("newSchemaManager() error = %v", err)
	}
	client, err := newZerobusRESTClient(cfg, "example-secret", slogt.New(t))
	if err != nil {
		t.Fatalf("newZerobusRESTClient() error = %v", err)
	}
	_, err = (&Module{pool: pool, logger: slogt.New(t)}).snapshotTable(t.Context(), "evolving_table_fixture", 10, "", client, manager)
	if err != nil {
		t.Fatalf("snapshotTable() error = %v", err)
	}
	wantOperations := []string{
		"DESCRIBE TABLE `example_catalog`.`example_schema`.`evolving_table_fixture`",
		"ALTER TABLE `example_catalog`.`example_schema`.`evolving_table_fixture` ADD COLUMN `label` STRING",
		"TRUNCATE TABLE `example_catalog`.`example_schema`.`evolving_table_fixture`",
		"TOKEN",
		"INGEST",
	}
	if !reflect.DeepEqual(operations, wantOperations) {
		t.Errorf("evolution operations =\n%q\nwant\n%q", operations, wantOperations)
	}
}

func TestSnapshotTableEmptySourceDoesNotTouchDestination(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	if _, err := pool.Exec(t.Context(), `CREATE TABLE public.empty_snapshot_fixture (id BIGINT PRIMARY KEY)`); err != nil {
		t.Fatalf("create empty snapshot fixture: %v", err)
	}

	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		http.Error(w, "unexpected external request", http.StatusInternalServerError)
	}))
	defer server.Close()
	cfg := snapshotBehaviorDatabricksConfig(server.URL)
	manager, err := newSchemaManager(cfg, "example-pat", slogt.New(t))
	if err != nil {
		t.Fatalf("newSchemaManager() error = %v", err)
	}
	client, err := newZerobusRESTClient(cfg, "example-secret", slogt.New(t))
	if err != nil {
		t.Fatalf("newZerobusRESTClient() error = %v", err)
	}

	_, err = (&Module{pool: pool, logger: slogt.New(t)}).snapshotTable(t.Context(), "empty_snapshot_fixture", 10, "", client, manager)
	if err != nil {
		t.Fatalf("snapshotTable() error = %v", err)
	}
	if requests != 0 {
		t.Errorf("empty snapshot made %d external requests, want 0", requests)
	}
}

func TestLakehouseSyncSuppressesPerTableFailureAndContinues(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	if _, err := pool.Exec(t.Context(), `
		CREATE TABLE public.continuation_fixture (id BIGINT PRIMARY KEY);
		INSERT INTO public.continuation_fixture (id) VALUES (1), (2)
	`); err != nil {
		t.Fatalf("create continuation fixture: %v", err)
	}

	var mu sync.Mutex
	var ingestedIDs []float64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/oidc/v1/token":
			fmt.Fprint(w, `{"access_token":"snapshot-token","expires_in":3600}`)
		case "/api/2.0/sql/statements":
			var request sqlStatementRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode SQL request: %v", err)
				return
			}
			if strings.HasPrefix(request.Statement, "DESCRIBE TABLE") {
				fmt.Fprint(w, `{"status":{"state":"SUCCEEDED"},"result":{"data_array":[["id"]]}}`)
				return
			}
			fmt.Fprint(w, `{"status":{"state":"SUCCEEDED"}}`)
		default:
			var records []map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&records); err != nil {
				t.Errorf("decode ingest request: %v", err)
				return
			}
			for _, record := range records {
				ingestedIDs = append(ingestedIDs, record["id"].(float64))
			}
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()

	cfg := snapshotBehaviorDatabricksConfig(server.URL)
	mod := &Module{
		pool:   pool,
		logger: slogt.New(t),
		cfg: &ModuleConfig{
			ZerobusEndpoint:        cfg.ZerobusEndpoint,
			DatabricksWorkspace:    cfg.DatabricksWorkspace,
			DatabricksWorkspaceID:  cfg.DatabricksWorkspaceID,
			DatabricksCatalog:      cfg.DatabricksCatalog,
			DatabricksSchema:       cfg.DatabricksSchema,
			DatabricksClientID:     cfg.DatabricksClientID,
			DatabricksClientSecret: "example-secret",
			DatabricksHTTPPath:     cfg.DatabricksHTTPPath,
			DatabricksPAT:          "example-pat",
			SnapshotTargets: []SnapshotTarget{
				{Table: "missing_snapshot_fixture", MaxRows: 1},
				{Table: "continuation_fixture", MaxRows: 2, OrderBy: "id DESC"},
			},
		},
	}
	if _, err := mod.lakehouseSyncActivity(t.Context(), lakehouseSyncArgs{}); err != nil {
		t.Fatalf("lakehouseSyncActivity() error = %v", err)
	}
	if len(ingestedIDs) != 2 {
		t.Fatalf("later-table ingested row count = %d, want 2", len(ingestedIDs))
	}
	if ingestedIDs[0] != 2 || ingestedIDs[1] != 1 {
		t.Errorf("later-table ingested IDs = %v, want [2 1]", ingestedIDs)
	}
}

func TestConfiguredSnapshotLimitBoundary(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	if _, err := pool.Exec(t.Context(), `
		CREATE TABLE public.limit_fixture (id BIGINT PRIMARY KEY);
		INSERT INTO public.limit_fixture SELECT generate_series(1, 10001)
	`); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name  string
		limit int
		want  int
	}{
		{name: "omitted or zero defaults", limit: 0, want: 10000},
		{name: "negative is unlimited", limit: -1, want: 10001},
		{name: "positive bounds rows", limit: 3, want: 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			var mu sync.Mutex
			rows := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch r.URL.Path {
				case "/oidc/v1/token":
					fmt.Fprint(w, `{"access_token":"example-token","expires_in":3600}`)
				case "/api/2.0/sql/statements":
					fmt.Fprint(w, `{"status":{"state":"SUCCEEDED"},"result":{"data_array":[["id"]]}}`)
				default:
					var records []map[string]interface{}
					if err := json.NewDecoder(r.Body).Decode(&records); err != nil {
						t.Errorf("decode snapshot batch: %v", err)
						return
					}
					rows += len(records)
					fmt.Fprint(w, `{}`)
				}
			}))
			defer server.Close()
			mod := &Module{pool: pool, logger: slogt.New(t), cfg: &ModuleConfig{
				ZerobusEndpoint:        server.URL,
				DatabricksWorkspace:    server.URL,
				DatabricksWorkspaceID:  "123456789",
				DatabricksCatalog:      "example_catalog",
				DatabricksSchema:       "example_schema",
				DatabricksClientID:     "example-client",
				DatabricksClientSecret: "example-secret",
				DatabricksHTTPPath:     "/example-warehouse",
				DatabricksPAT:          "example-pat",
				SnapshotTargets:        []SnapshotTarget{{Table: "limit_fixture", MaxRows: test.limit, OrderBy: "id ASC"}},
			}}
			if _, err := mod.lakehouseSyncActivity(t.Context(), lakehouseSyncArgs{}); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if rows != test.want {
				t.Errorf("ingested %d rows, want %d", rows, test.want)
			}
		})
	}
}

func farFutureForSnapshotTest() time.Time {
	return time.Now().Add(time.Hour)
}
