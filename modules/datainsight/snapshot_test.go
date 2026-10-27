// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package datainsight

import (
	"testing"
)

func TestValidOrderBy(t *testing.T) {
	tests := []struct {
		name  string
		input string
		valid bool
	}{
		{"valid col only", "fact_id", true},
		{"valid col + DESC", "fact_id DESC", true},
		{"valid col + asc (lower)", "id asc", true},
		{"invalid with semicolon", "id; DROP TABLE", false},
		{"invalid with function", "lower(foo)", false},
		{"invalid with comment escape", "id DESC; --", false},
		{"invalid with space in col", "updated at", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := validOrderBy.MatchString(tt.input)
			if got != tt.valid {
				t.Errorf("validOrderBy.MatchString(%q) = %v, want %v", tt.input, got, tt.valid)
			}
		})
	}
}

func TestValidTableName(t *testing.T) {
	tests := []struct {
		name  string
		input string
		valid bool
	}{
		{"simple name", "slurm_nodes", true},
		{"underscore prefix", "_private", true},
		{"with numbers", "table123", true},
		{"single char", "a", true},
		{"underscore only", "_", true},
		{"empty string", "", false},
		{"starts with number", "123table", false},
		{"uppercase", "SlurmNodes", false},
		{"mixed case", "slurm_Nodes", false},
		{"hyphen", "slurm-nodes", false},
		{"dot", "public.slurm_nodes", false},
		{"space", "slurm nodes", false},
		{"semicolon injection", ";DROP TABLE foo", false},
		{"quote injection", "foo' OR '1'='1", false},
		{"backtick", "`table`", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := validTableName.MatchString(tt.input)
			if got != tt.valid {
				t.Errorf("validTableName.MatchString(%q) = %v, want %v", tt.input, got, tt.valid)
			}
		})
	}
}

func TestExtractWarehouseID(t *testing.T) {
	tests := []struct {
		name     string
		httpPath string
		want     string
	}{
		{"standard path", "/sql/1.0/warehouses/0000000000000001", "0000000000000001"},
		{"no leading slash", "sql/1.0/warehouses/abc123", "abc123"},
		{"trailing slash", "/sql/1.0/warehouses/abc123/", "abc123"},
		{"just id", "abc123", "abc123"},
		{"empty", "", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractWarehouseID(tt.httpPath)
			if got != tt.want {
				t.Errorf("extractWarehouseID(%q) = %q, want %q", tt.httpPath, got, tt.want)
			}
		})
	}
}

func TestMergeRecordKeys(t *testing.T) {
	records := []map[string]interface{}{
		{"a": "1", "b": "2"},
		{"b": "3", "c": "4"},
		{"d": "5"},
	}
	merged := mergeRecordKeys(records)

	expectedKeys := []string{"a", "b", "c", "d"}
	for _, k := range expectedKeys {
		if _, ok := merged[k]; !ok {
			t.Errorf("mergeRecordKeys: missing key %q", k)
		}
	}
	if len(merged) != 4 {
		t.Errorf("mergeRecordKeys: got %d keys, want 4", len(merged))
	}
}

func TestSortedKeys(t *testing.T) {
	m := map[string]interface{}{
		"zebra":  1,
		"apple":  2,
		"mango":  3,
		"banana": 4,
	}
	keys := sortedKeys(m)

	expected := []string{"apple", "banana", "mango", "zebra"}
	if len(keys) != len(expected) {
		t.Fatalf("sortedKeys: got %d keys, want %d", len(keys), len(expected))
	}
	for i, k := range keys {
		if k != expected[i] {
			t.Errorf("sortedKeys[%d] = %q, want %q", i, k, expected[i])
		}
	}
}

func TestDatabricksConfigFromModule(t *testing.T) {
	mod := &Module{
		cfg: &ModuleConfig{
			ZerobusEndpoint:       "https://zerobus.example.com",
			DatabricksWorkspace:   "https://databricks.example.com",
			DatabricksWorkspaceID: "12345",
			DatabricksCatalog:     "my-catalog",
			DatabricksSchema:      "my-schema",
			DatabricksClientID:    "client-id",
			DatabricksHTTPPath:    "/sql/1.0/warehouses/abc123",
		},
	}

	cfg := mod.databricksConfigFromModule()

	if cfg.ZerobusEndpoint != "https://zerobus.example.com" {
		t.Errorf("ZerobusEndpoint = %q", cfg.ZerobusEndpoint)
	}
	if cfg.DatabricksCatalog != "my-catalog" {
		t.Errorf("DatabricksCatalog = %q", cfg.DatabricksCatalog)
	}
	if cfg.DatabricksSchema != "my-schema" {
		t.Errorf("DatabricksSchema = %q", cfg.DatabricksSchema)
	}
	if cfg.DatabricksHTTPPath != "/sql/1.0/warehouses/abc123" {
		t.Errorf("DatabricksHTTPPath = %q", cfg.DatabricksHTTPPath)
	}
}

func TestNewZerobusRESTClient_Validation(t *testing.T) {
	validCfg := databricksConfig{
		ZerobusEndpoint:       "https://zerobus.example.com",
		DatabricksWorkspace:   "https://databricks.example.com",
		DatabricksWorkspaceID: "12345",
		DatabricksClientID:    "client-id",
	}

	tests := []struct {
		name         string
		cfg          databricksConfig
		clientSecret string
		wantErr      bool
	}{
		{"valid", validCfg, "secret", false},
		{"missing zerobus", databricksConfig{DatabricksWorkspace: "x", DatabricksWorkspaceID: "x", DatabricksClientID: "x"}, "secret", true},
		{"missing workspace", databricksConfig{ZerobusEndpoint: "x", DatabricksWorkspaceID: "x", DatabricksClientID: "x"}, "secret", true},
		{"missing workspace id", databricksConfig{ZerobusEndpoint: "x", DatabricksWorkspace: "x", DatabricksClientID: "x"}, "secret", true},
		{"missing client id", databricksConfig{ZerobusEndpoint: "x", DatabricksWorkspace: "x", DatabricksWorkspaceID: "x"}, "secret", true},
		{"missing client secret", validCfg, "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newZerobusRESTClient(tt.cfg, tt.clientSecret, nil)
			if (err != nil) != tt.wantErr {
				t.Errorf("newZerobusRESTClient() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestNewSchemaManager_Validation(t *testing.T) {
	validCfg := databricksConfig{
		DatabricksHTTPPath: "/sql/1.0/warehouses/abc123",
	}

	tests := []struct {
		name    string
		cfg     databricksConfig
		pat     string
		wantErr bool
	}{
		{"valid", validCfg, "pat-token", false},
		{"missing pat", validCfg, "", true},
		{"missing http path", databricksConfig{}, "pat-token", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newSchemaManager(tt.cfg, tt.pat, nil)
			if (err != nil) != tt.wantErr {
				t.Errorf("newSchemaManager() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
