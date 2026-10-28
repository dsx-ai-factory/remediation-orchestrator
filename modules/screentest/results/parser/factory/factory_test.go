// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser/internal/fixtures"
)

func TestDetectSchemaVersion(t *testing.T) {
	tests := []struct {
		name        string
		jsonData    string
		wantVersion string
		wantErr     bool
		wantMissing bool
	}{
		{
			name:        "schema version 1.0.2 near beginning",
			jsonData:    `{"id": "test", "schema_version": "1.0.2", "name": "test"}`,
			wantVersion: "1.0.2",
			wantErr:     false,
		},
		{
			name:        "schema version 1.0.1 at beginning",
			jsonData:    `{"schema_version": "1.0.1", "id": "test"}`,
			wantVersion: "1.0.1",
			wantErr:     false,
		},
		{
			name:        "schema version 1.0.0",
			jsonData:    `{"id": "test", "schema_version": "1.0.0"}`,
			wantVersion: "1.0.0",
			wantErr:     false,
		},
		{
			name: "schema_version at end of file",
			jsonData: `{
				"id": "test-id",
				"name": "test-run",
				"members": ["host1", "host2"],
				"member_names": ["host1", "host2"],
				"failed_members": [],
				"date_time": 1234567890,
				"passed": true,
				"workflow": "http://example.com",
				"results": {"artifacts/test": {"result": "PASS", "category": "HEALTH", "message": "ok"}},
				"extended_results": {},
				"schema_version": "1.0.2"
			}`,
			wantVersion: "1.0.2",
			wantErr:     false,
		},
		{
			name:        "missing schema_version returns error",
			jsonData:    `{"id": "test", "passed": true, "name": "test"}`,
			wantErr:     true,
			wantMissing: true,
		},
		{
			name:     "empty data",
			jsonData: ``,
			wantErr:  true,
		},
		{
			name:     "invalid JSON",
			jsonData: `{invalid`,
			wantErr:  true,
		},
		{
			name:     "not a JSON object",
			jsonData: `["array"]`,
			wantErr:  true,
		},
		{
			name:     "schema_version is not a string",
			jsonData: `{"id": "test", "schema_version": 1.0}`,
			wantErr:  true,
		},
		{
			name:     "schema_version is not a valid semver - leading zeros",
			jsonData: `{"id": "test", "schema_version": "01.0.0"}`,
			wantErr:  true,
		},
		{
			name:     "schema_version is not a valid semver - text",
			jsonData: `{"id": "test", "schema_version": "latest"}`,
			wantErr:  true,
		},
		{
			name:     "schema_version is not a valid semver - invalid format",
			jsonData: `{"id": "test", "schema_version": "1.0.0.0"}`,
			wantErr:  true,
		},
		{
			name:        "schema_version with prerelease is valid",
			jsonData:    `{"id": "test", "schema_version": "2.0.0-beta.1"}`,
			wantVersion: "2.0.0-beta.1",
			wantErr:     false,
		},
		{
			name:     "schema_version is not a valid semver - prefixed with v",
			jsonData: `{"id": "test", "schema_version": "v1.0.0"}`,
			wantErr:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			version, err := detectSchemaVersion([]byte(tt.jsonData))
			if (err != nil) != tt.wantErr {
				t.Errorf("detectSchemaVersion() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if tt.wantMissing && !errors.Is(err, ErrMissingSchemaVersion) {
				t.Errorf("detectSchemaVersion() error = %v, want ErrMissingSchemaVersion", err)
			}
			if version != tt.wantVersion {
				t.Errorf("detectSchemaVersion() = %v, want %v", version, tt.wantVersion)
			}
		})
	}
}

func TestGetParserForVersion(t *testing.T) {
	tests := []struct {
		name               string
		version            string
		wantErr            bool
		wantErrUnsupported bool // true if error should be ErrUnsupportedVersion
	}{
		{name: "1.0.0 supported", version: "1.0.0", wantErr: false, wantErrUnsupported: false},
		{name: "1.0.1 supported", version: "1.0.1", wantErr: false, wantErrUnsupported: false},
		{name: "1.0.2 supported", version: "1.0.2", wantErr: false, wantErrUnsupported: false},
		{name: "1.0.99 supported (future 1.0.x)", version: "1.0.99", wantErr: false, wantErrUnsupported: false},
		{name: "2.0.0 supported", version: "2.0.0", wantErr: false, wantErrUnsupported: false},
		{name: "2.1.0 supported", version: "2.1.0", wantErr: false, wantErrUnsupported: false},
		{name: "2.0.99 supported (future 2.0.x)", version: "2.0.99", wantErr: false, wantErrUnsupported: false},
		{name: "empty version", version: "", wantErr: true, wantErrUnsupported: false},
		{name: "3.0.0 supported", version: "3.0.0", wantErr: false, wantErrUnsupported: false},
		{name: "99.0.0 unsupported", version: "99.0.0", wantErr: true, wantErrUnsupported: true},
		{name: "invalid version", version: "invalid", wantErr: true, wantErrUnsupported: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := getParserForVersion(tt.version)
			if (err != nil) != tt.wantErr {
				t.Errorf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErrUnsupported && !errors.Is(err, ErrUnsupportedVersion) {
				t.Errorf("expected ErrUnsupportedVersion, got %v", err)
			}
			if !tt.wantErrUnsupported && errors.Is(err, ErrUnsupportedVersion) {
				t.Errorf("unexpected ErrUnsupportedVersion for version %q", tt.version)
			}
			if !tt.wantErr && p == nil {
				t.Error("returned nil parser without error")
			}
			if tt.wantErr && p != nil {
				t.Error("returned non-nil parser with error")
			}
		})
	}
}

func TestParse_Integration(t *testing.T) {
	// Synthetic inputs retain each schema version's required fields.
	ctx := context.Background()

	tests := []struct {
		schemaDir   string
		filename    string
		wantVersion string
	}{
		{"1.0.1", "mnst_failed.json", "1.0.1"},
		{"1.0.1", "mnst_passed.json", "1.0.1"},
		{"1.0.1", "snst_failed.json", "1.0.1"},
		{"1.0.1", "snst_passed.json", "1.0.1"},
		{"1.0.2", "mnst_failed.json", "1.0.2"},
		{"1.0.2", "mnst_passed.json", "1.0.2"},
		{"1.0.2", "snst_failed.json", "1.0.2"},
		{"1.0.2", "snst_passed.json", "1.0.2"},
		{"2.0.0", "mnst/multi_node_network_failure.json", "2.0.0"},
		{"2.0.0", "mnst/multi_node_pass.json", "2.0.0"},
		{"2.0.0", "mrst/multi_rack_with_filtering.json", "2.0.0"},
		{"2.0.0", "snst/single_node_fail.json", "2.0.0"},
		{"2.0.0", "snst/single_node_pass.json", "2.0.0"},
		{"2.0.0", "wlst/workload_fail.json", "2.0.0"},
		{"2.0.0", "wlst/workload_pass.json", "2.0.0"},
		{"2.1.0", "mnst/multi_node_network_failure.json", "2.1.0"},
		{"2.1.0", "mrst/multi_rack_with_filtering.json", "2.1.0"},
		{"2.1.0", "snst/single_node_fail.json", "2.1.0"},
		{"2.1.0", "wlst/workload_fail.json", "2.1.0"},
		{"2.1.0", "wlst/workload_pass.json", "2.1.0"},
		{"2.1.0", "mnst/multi_node_pass.json", "2.1.0"},
		{"2.1.0", "snst/single_node_pass.json", "2.1.0"},
	}

	for _, tt := range tests {
		t.Run(tt.schemaDir+"_"+tt.filename, func(t *testing.T) {
			data := fixtures.LoadSchemaFixture(t, tt.schemaDir, tt.filename)
			result, err := Parse(ctx, data, "test-run")
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			if result.Summary.SchemaVersion != tt.wantVersion {
				t.Errorf("SchemaVersion = %v, want %v", result.Summary.SchemaVersion, tt.wantVersion)
			}
		})
	}
}

func TestParse_InputValidation(t *testing.T) {
	ctx := context.Background()
	validData := []byte(`{"id": "550e8400-e29b-41d4-a716-446655440000", "schema_version": "1.0.1", "workflow": "http://example.com", "name": "test", "member_names": ["host1"], "date_time": 1234567890, "passed": true, "results": {"artifacts/test": {"result": "PASS", "category": "HEALTH", "message": "ok"}}}`)

	tests := []struct {
		name    string
		ctx     context.Context
		data    []byte
		runID   string
		wantErr bool
	}{
		{
			name:    "valid inputs",
			ctx:     ctx,
			data:    validData,
			runID:   "test-run",
			wantErr: false,
		},
		{
			name:    "empty data",
			ctx:     ctx,
			data:    []byte{},
			runID:   "test-run",
			wantErr: true,
		},
		{
			name:    "nil data",
			ctx:     ctx,
			data:    nil,
			runID:   "test-run",
			wantErr: true,
		},
		{
			name:    "empty runID",
			ctx:     ctx,
			data:    validData,
			runID:   "",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := Parse(tt.ctx, tt.data, tt.runID)
			if (err != nil) != tt.wantErr {
				t.Errorf("Parse() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr && err != nil {
				var pe *ParseError
				if errors.As(err, &pe) {
					t.Errorf("expected plain error, got *ParseError with stage %q", pe.Stage)
				}
			}
			if !tt.wantErr && result == nil {
				t.Error("Parse() returned nil result without error")
			}
		})
	}
}

func TestParse_UnsupportedVersion(t *testing.T) {
	ctx := context.Background()

	// Version 99.0.0 has no schema, so validation fails before parser selection.
	unsupportedData := []byte(`{
		"schema_version": "99.0.0",
		"id": "550e8400-e29b-41d4-a716-446655440000",
		"name": "test"
	}`)

	result, err := Parse(ctx, unsupportedData, "test-run")
	if err == nil {
		t.Fatal("expected error for unsupported version, got nil")
	}
	if result != nil {
		t.Error("expected nil result for unsupported version")
	}
	var pe *ParseError
	if !errors.As(err, &pe) {
		t.Fatalf("expected *ParseError, got %T: %v", err, err)
	}
	if pe.Stage != StageSchemaValidation {
		t.Errorf("Stage = %q, want %q", pe.Stage, StageSchemaValidation)
	}
	if !strings.Contains(err.Error(), "99.0.0") {
		t.Errorf("expected error to mention version 99.0.0, got: %v", err)
	}
}

func TestParse_V3Fixture(t *testing.T) {
	data := fixtures.LoadSchemaFixture(t, "3.0.0", "results/veracity_snst.json")

	result, err := Parse(context.Background(), data, "run-1")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if result.Summary.TestType != "SNST" {
		t.Errorf("Summary.TestType = %q, want SNST", result.Summary.TestType)
	}
	if len(result.Results) != 3 {
		t.Errorf("len(Results) = %d, want 3", len(result.Results))
	}
}

func TestParse_InvalidData_FailsValidation(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name            string
		data            string
		wantErr         string
		wantErrContains string // Specific field or validation that should be mentioned in error
		wantStage       string // Expected ParseError.Stage constant
	}{
		{
			name:      "invalid JSON triggers version_detection failure",
			data:      `not json`,
			wantErr:   "failed to detect schema version",
			wantStage: StageVersionDetection,
		},
		{
			name: "missing required id field",
			data: `{
				"schema_version": "1.0.1",
				"workflow": "http://example.com",
				"name": "test",
				"date_time": 1234567890,
				"passed": true,
				"results": {}
			}`,
			wantErr:         "schema validation failed",
			wantErrContains: "id", // Error should mention the missing id field
			wantStage:       StageSchemaValidation,
		},
		{
			name: "invalid result enum value",
			data: `{
				"id": "550e8400-e29b-41d4-a716-446655440000",
				"schema_version": "1.0.1",
				"workflow": "http://example.com",
				"name": "test",
				"date_time": 1234567890,
				"passed": true,
				"results": {
					"artifacts/test": {
						"result": "INVALID",
						"category": "HEALTH",
						"message": "ok"
					}
				}
			}`,
			wantErr:         "schema validation failed",
			wantErrContains: "result", // Error should mention the result field with invalid enum
			wantStage:       StageSchemaValidation,
		},
		{
			name: "wrong type for passed field",
			data: `{
				"id": "550e8400-e29b-41d4-a716-446655440000",
				"schema_version": "1.0.1",
				"workflow": "http://example.com",
				"name": "test",
				"date_time": 1234567890,
				"passed": "yes",
				"results": {}
			}`,
			wantErr:         "schema validation failed",
			wantErrContains: "passed", // Error should mention the passed field with wrong type
			wantStage:       StageSchemaValidation,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse(ctx, []byte(tt.data), "test-run-123")
			if err == nil {
				t.Fatal("Parse() should fail for invalid data")
			}
			if tt.wantErr != "" && !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Expected error containing %q, got: %v", tt.wantErr, err)
			}
			// Verify the error mentions the specific field we're testing
			if tt.wantErrContains != "" && !strings.Contains(err.Error(), tt.wantErrContains) {
				t.Errorf("Expected error to mention %q, got: %v", tt.wantErrContains, err)
			}
			var pe *ParseError
			if !errors.As(err, &pe) {
				t.Fatalf("expected *ParseError, got %T: %v", err, err)
			}
			if tt.wantStage != "" && pe.Stage != tt.wantStage {
				t.Errorf("Stage = %q, want %q", pe.Stage, tt.wantStage)
			}
		})
	}
}
