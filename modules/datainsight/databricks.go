// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package datainsight

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// databricksConfig holds the Databricks/Zerobus connection parameters.
// Used by both zerobusRESTClient and schemaManager.
type databricksConfig struct {
	ZerobusEndpoint       string
	DatabricksWorkspace   string
	DatabricksWorkspaceID string
	DatabricksCatalog     string
	DatabricksSchema      string
	DatabricksClientID    string
	DatabricksHTTPPath    string
}

func (mod *Module) databricksConfigFromModule() databricksConfig {
	return databricksConfig{
		ZerobusEndpoint:       mod.cfg.ZerobusEndpoint,
		DatabricksWorkspace:   mod.cfg.DatabricksWorkspace,
		DatabricksWorkspaceID: mod.cfg.DatabricksWorkspaceID,
		DatabricksCatalog:     mod.cfg.DatabricksCatalog,
		DatabricksSchema:      mod.cfg.DatabricksSchema,
		DatabricksClientID:    mod.cfg.DatabricksClientID,
		DatabricksHTTPPath:    mod.cfg.DatabricksHTTPPath,
	}
}

// ---------------------------------------------------------------------------
// Zerobus REST client — ingests records to Databricks Delta tables
// ---------------------------------------------------------------------------

type tokenEntry struct {
	token  string
	expiry time.Time
}

type zerobusRESTClient struct {
	cfg          databricksConfig
	clientSecret string
	logger       *slog.Logger
	client       *http.Client

	mu          sync.Mutex
	tableTokens map[string]tokenEntry
}

func newZerobusRESTClient(cfg databricksConfig, clientSecret string, logger *slog.Logger) (*zerobusRESTClient, error) {
	if cfg.ZerobusEndpoint == "" {
		return nil, fmt.Errorf("zerobus_endpoint is required")
	}
	if cfg.DatabricksWorkspace == "" {
		return nil, fmt.Errorf("databricks_workspace_url is required")
	}
	if cfg.DatabricksWorkspaceID == "" {
		return nil, fmt.Errorf("databricks_workspace_id is required")
	}
	if cfg.DatabricksClientID == "" || clientSecret == "" {
		return nil, fmt.Errorf("databricks_client_id and databricks_client_secret are required")
	}

	return &zerobusRESTClient{
		cfg:          cfg,
		clientSecret: clientSecret,
		logger:       logger,
		client:       &http.Client{Timeout: 30 * time.Second},
		tableTokens:  make(map[string]tokenEntry),
	}, nil
}

func (z *zerobusRESTClient) fetchToken(ctx context.Context, table string) (string, error) {
	// Check cache under lock
	z.mu.Lock()
	if entry, ok := z.tableTokens[table]; ok && time.Now().Before(entry.expiry) {
		z.mu.Unlock()
		return entry.token, nil
	}
	z.mu.Unlock()

	// Fetch new token without holding the lock (HTTP call may be slow)
	catalog := z.cfg.DatabricksCatalog
	schema := z.cfg.DatabricksSchema
	fullTable := fmt.Sprintf("%s.%s.%s", catalog, schema, table)

	authDetailsBytes, err := json.Marshal([]map[string]interface{}{
		{"type": "unity_catalog_privileges", "privileges": []string{"USE CATALOG"}, "object_type": "CATALOG", "object_full_path": catalog},
		{"type": "unity_catalog_privileges", "privileges": []string{"USE SCHEMA"}, "object_type": "SCHEMA", "object_full_path": catalog + "." + schema},
		{"type": "unity_catalog_privileges", "privileges": []string{"SELECT", "MODIFY"}, "object_type": "TABLE", "object_full_path": fullTable},
	})
	if err != nil {
		return "", fmt.Errorf("marshal auth details: %w", err)
	}
	authDetails := string(authDetailsBytes)

	tokenURL := strings.TrimRight(z.cfg.DatabricksWorkspace, "/") + "/oidc/v1/token"
	form := url.Values{
		"grant_type":            {"client_credentials"},
		"scope":                 {"all-apis"},
		"resource":              {fmt.Sprintf("api://databricks/workspaces/%s/zerobusDirectWriteApi", z.cfg.DatabricksWorkspaceID)},
		"authorization_details": {authDetails},
	}

	req, err := http.NewRequestWithContext(ctx, "POST", tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("creating token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(z.cfg.DatabricksClientID, z.clientSecret)

	resp, err := z.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("token request failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token request returned %d: %s", resp.StatusCode, string(body))
	}

	var tokenResp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tokenResp); err != nil {
		return "", fmt.Errorf("parsing token response: %w", err)
	}
	if tokenResp.AccessToken == "" {
		return "", fmt.Errorf("empty access_token in response: %s", string(body))
	}

	expiry := time.Now().Add(50 * time.Minute)
	if tokenResp.ExpiresIn > 0 {
		bufferSec := tokenResp.ExpiresIn - 300
		if bufferSec < 10 {
			bufferSec = 10
		}
		expiry = time.Now().Add(time.Duration(bufferSec) * time.Second)
	}

	// Update cache under lock
	z.mu.Lock()
	z.tableTokens[table] = tokenEntry{token: tokenResp.AccessToken, expiry: expiry}
	z.mu.Unlock()
	z.logger.Info("fetched OAuth token", "table", table, "expires_in", tokenResp.ExpiresIn)

	return tokenResp.AccessToken, nil
}

// IngestBatch sends a batch of JSON records to a single table via the
// Zerobus REST API: POST {endpoint}/zerobus/v1/tables/{fullTable}/insert
func (z *zerobusRESTClient) IngestBatch(ctx context.Context, table string, records []map[string]interface{}) error {
	token, err := z.fetchToken(ctx, table)
	if err != nil {
		return fmt.Errorf("auth: %w", err)
	}

	fullTable := fmt.Sprintf("%s.%s.%s", z.cfg.DatabricksCatalog, z.cfg.DatabricksSchema, table)
	endpoint := strings.TrimRight(z.cfg.ZerobusEndpoint, "/")
	ingestURL := fmt.Sprintf("%s/zerobus/v1/tables/%s/insert", endpoint, url.PathEscape(fullTable))

	body, err := json.Marshal(records)
	if err != nil {
		return fmt.Errorf("marshal records: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, "POST", ingestURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("creating ingest request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := z.client.Do(req)
	if err != nil {
		return fmt.Errorf("ingest request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			z.mu.Lock()
			delete(z.tableTokens, table)
			z.mu.Unlock()
		}
		return fmt.Errorf("ingest returned %d for %s: %s", resp.StatusCode, fullTable, string(respBody))
	}

	return nil
}

// ---------------------------------------------------------------------------
// Schema manager — auto-create tables and columns in Databricks
// ---------------------------------------------------------------------------

type schemaManager struct {
	cfg               databricksConfig
	pat               string
	logger            *slog.Logger
	client            *http.Client
	knownColumns      map[string]map[string]bool
	schemaInitialized bool
	warehouseID       string
}

func newSchemaManager(cfg databricksConfig, pat string, logger *slog.Logger) (*schemaManager, error) {
	if pat == "" {
		return nil, fmt.Errorf("databricks_pat is required for auto-DDL")
	}
	warehouseID := extractWarehouseID(cfg.DatabricksHTTPPath)
	if warehouseID == "" {
		return nil, fmt.Errorf("cannot extract warehouse ID from databricks_http_path: %q", cfg.DatabricksHTTPPath)
	}
	return &schemaManager{
		cfg:          cfg,
		pat:          pat,
		logger:       logger,
		client:       &http.Client{Timeout: 60 * time.Second},
		knownColumns: make(map[string]map[string]bool),
		warehouseID:  warehouseID,
	}, nil
}

func extractWarehouseID(httpPath string) string {
	parts := strings.Split(strings.TrimRight(httpPath, "/"), "/")
	if len(parts) > 0 {
		return parts[len(parts)-1]
	}
	return ""
}

type sqlStatementRequest struct {
	WarehouseID string `json:"warehouse_id"`
	Statement   string `json:"statement"`
	WaitTimeout string `json:"wait_timeout"`
}

type sqlStatementResponse struct {
	StatementID string `json:"statement_id"`
	Status      struct {
		State string `json:"state"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error,omitempty"`
	} `json:"status"`
	Manifest *struct {
		Schema struct {
			Columns []struct {
				Name string `json:"name"`
			} `json:"columns"`
		} `json:"schema"`
	} `json:"manifest,omitempty"`
	Result *struct {
		DataArray [][]interface{} `json:"data_array"`
	} `json:"result,omitempty"`
}

func (sm *schemaManager) executeSQL(ctx context.Context, statement string) (*sqlStatementResponse, error) {
	reqBody, err := json.Marshal(sqlStatementRequest{
		WarehouseID: sm.warehouseID,
		Statement:   statement,
		WaitTimeout: "30s",
	})
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	apiURL := strings.TrimRight(sm.cfg.DatabricksWorkspace, "/") + "/api/2.0/sql/statements"
	req, err := http.NewRequestWithContext(ctx, "POST", apiURL, bytes.NewReader(reqBody))
	if err != nil {
		return nil, fmt.Errorf("creating SQL request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+sm.pat)

	resp, err := sm.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("SQL API request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("SQL API returned %d: %s", resp.StatusCode, string(respBody))
	}

	var result sqlStatementResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("parsing SQL response: %w", err)
	}
	if result.Status.State == "FAILED" {
		errMsg := "unknown error"
		if result.Status.Error != nil {
			errMsg = result.Status.Error.Message
		}
		return nil, fmt.Errorf("SQL failed: %s", errMsg)
	}

	return &result, nil
}

func (sm *schemaManager) fullTableName(table string) string {
	return fmt.Sprintf("`%s`.`%s`.`%s`", sm.cfg.DatabricksCatalog, sm.cfg.DatabricksSchema, table)
}

func (sm *schemaManager) ensureSchemaAndGrants(ctx context.Context) error {
	if sm.schemaInitialized {
		return nil
	}
	catalog := sm.cfg.DatabricksCatalog
	schema := sm.cfg.DatabricksSchema
	clientID := sm.cfg.DatabricksClientID

	if _, err := sm.executeSQL(ctx, fmt.Sprintf("CREATE SCHEMA IF NOT EXISTS `%s`.`%s`", catalog, schema)); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}
	sm.logger.Info("ensured schema exists", "catalog", catalog, "schema", schema)

	if _, err := sm.executeSQL(ctx, fmt.Sprintf("GRANT USE CATALOG ON CATALOG `%s` TO `%s`", catalog, clientID)); err != nil {
		return fmt.Errorf("grant use catalog: %w", err)
	}
	if _, err := sm.executeSQL(ctx, fmt.Sprintf("GRANT USE SCHEMA ON SCHEMA `%s`.`%s` TO `%s`", catalog, schema, clientID)); err != nil {
		return fmt.Errorf("grant use schema: %w", err)
	}
	sm.logger.Info("granted USE CATALOG + USE SCHEMA to SP", "client_id", clientID)

	sm.schemaInitialized = true
	return nil
}

func (sm *schemaManager) loadExistingColumns(ctx context.Context, table string) {
	resp, err := sm.executeSQL(ctx, fmt.Sprintf("DESCRIBE TABLE %s", sm.fullTableName(table)))
	if err != nil {
		// Treat "unable to describe" as "table doesn't exist yet" so the
		// caller takes the CREATE TABLE path. Real transient failures
		// (auth, network) are hard to distinguish from a missing table here;
		// log so the root cause surfaces when the subsequent CREATE also fails.
		sm.logger.Warn("describe table failed; treating as non-existent", "table", table, "error", err)
		sm.knownColumns[table] = make(map[string]bool)
		return
	}

	cols := make(map[string]bool)
	if resp.Result != nil {
		for _, row := range resp.Result.DataArray {
			if len(row) > 0 {
				colName, ok := row[0].(string)
				if ok && !strings.HasPrefix(colName, "#") {
					cols[colName] = true
				}
			}
		}
	}
	sm.knownColumns[table] = cols
	sm.logger.Info("loaded existing columns", "table", table, "count", len(cols))
}

// columnType returns the Delta SQL type for a column. Falls back to STRING if
// the column's PG type is unknown (e.g. lakehouse_config_tables, synthetic cols).
func (sm *schemaManager) columnType(col string, colTypes map[string]string) string {
	if pgType, ok := colTypes[col]; ok {
		return pgTypeToDeltaType(pgType)
	}
	return "STRING"
}

// ensureTableAndColumns ensures the Delta table exists with columns matching
// record. Returns newlyCreated=true if this call ran CREATE TABLE; callers
// skip TRUNCATE then to dodge a Delta error on truncating empty tables.
func (sm *schemaManager) ensureTableAndColumns(ctx context.Context, table string, record map[string]interface{}, colTypes map[string]string) (bool, error) {
	if _, ok := sm.knownColumns[table]; !ok {
		sm.loadExistingColumns(ctx, table)
	}

	known := sm.knownColumns[table]

	if len(known) == 0 {
		if err := sm.ensureSchemaAndGrants(ctx); err != nil {
			return false, err
		}

		var colDefs []string
		newCols := make(map[string]bool)
		for _, col := range sortedKeys(record) {
			colDefs = append(colDefs, fmt.Sprintf("`%s` %s", col, sm.columnType(col, colTypes)))
			newCols[col] = true
		}

		ddl := fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (%s)", sm.fullTableName(table), strings.Join(colDefs, ", "))
		sm.logger.Info("creating table", "table", table, "columns", len(colDefs))
		if _, err := sm.executeSQL(ctx, ddl); err != nil {
			return false, fmt.Errorf("create table %s: %w", table, err)
		}
		sm.knownColumns[table] = newCols

		grant := fmt.Sprintf("GRANT MODIFY, SELECT ON TABLE %s TO `%s`", sm.fullTableName(table), sm.cfg.DatabricksClientID)
		if _, err := sm.executeSQL(ctx, grant); err != nil {
			sm.logger.Warn("grant on new table failed", "table", table, "error", err)
		} else {
			sm.logger.Info("granted MODIFY, SELECT on table to SP", "table", table)
		}
		return true, nil
	}

	var newCols []string
	for col := range record {
		if !known[col] {
			newCols = append(newCols, col)
		}
	}
	if len(newCols) > 0 {
		sort.Strings(newCols)
		for _, col := range newCols {
			alter := fmt.Sprintf("ALTER TABLE %s ADD COLUMN `%s` %s", sm.fullTableName(table), col, sm.columnType(col, colTypes))
			sm.logger.Info("adding column", "table", table, "column", col)
			_, err := sm.executeSQL(ctx, alter)
			if err != nil {
				if strings.Contains(strings.ToLower(err.Error()), "already exists") {
					continue
				}
				return false, fmt.Errorf("alter table %s add column %s: %w", table, col, err)
			}
			known[col] = true
		}
	}
	return false, nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func mergeRecordKeys(records []map[string]interface{}) map[string]interface{} {
	merged := make(map[string]interface{})
	for _, r := range records {
		for k, v := range r {
			merged[k] = v
		}
	}
	return merged
}

func sortedKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
