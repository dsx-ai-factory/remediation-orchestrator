// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// mockFileSource is a test file source that returns data from an in-memory map
type mockFileSource struct {
	files map[string][]byte
}

func (m *mockFileSource) OpenFile(ctx context.Context, name string, internalID string) (io.ReadCloser, error) {
	if data, ok := m.files[name]; ok {
		return io.NopCloser(bytes.NewReader(data)), nil
	}
	return nil, io.EOF
}

// Ensure mockFileSource satisfies the FileSource interface
var _ scriptrt.FileSource = (*mockFileSource)(nil)

// createTestFile creates a scriptrt.File for testing
func createTestFile(t *testing.T, name string, data []byte, fileSource scriptrt.FileSource) *scriptrt.File {
	t.Helper()

	// Use unique source name per test to support parallel execution
	sourceName := fmt.Sprintf("screentest_results_test_%s", t.Name())

	// Register the file source so the file can be opened
	if fileSource != nil {
		scriptrt.RegisterFileSource(sourceName, fileSource)
		// Note: No cleanup available - scriptrt doesn't provide UnregisterFileSource
	}

	return &scriptrt.File{
		Name:                 name,
		FileSource:           sourceName,
		FileSourceInternalID: name,
		Size:                 int64(len(data)),
	}
}

func TestParseAndStoreResults(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)

	t.Run("TestParseAndStoreResultsActivity_Success", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "TRUNCATE screentest_test_failures, screentest_run_results_nodes, screentest_run_result_metrics, screentest_run_results, screentest_run_summaries, screentest_runs RESTART IDENTITY CASCADE")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		logger := slogt.New(t)

		// Create screentest_runs entry for FK constraint
		_, err = pool.Exec(t.Context(), `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name,
				node_selection, max_parallel_tests, requested_by)
			VALUES ($1, 'wf-act-001', 'activity-test-001', 'test.star', 'main', '{}'::jsonb, 1, 'test-user')
		`, tenant.DefaultTenantUUID)
		if err != nil {
			t.Fatalf("Failed to insert test run: %v", err)
		}

		store := NewStore(pool, nil)
		activities := NewActivities(store, logger, nil)

		// Create test data
		testData := createTestJSONData(t, "activity-test-001", true)

		// Create mock file source
		fileSource := &mockFileSource{
			files: map[string][]byte{
				"test-results.json": testData,
			},
		}
		testFile := createTestFile(t, "test-results.json", testData, fileSource)

		// Execute activity
		args := ParseAndStoreResultsArgs{
			ResultFile: testFile,
			RunID:      "activity-test-001",
		}

		result, err := activities.ParseAndStoreResultsActivity(t.Context(), args)
		if err != nil {
			t.Fatalf("ParseAndStoreResultsActivity() error = %v", err)
		}

		if result.SummaryID == 0 {
			t.Error("Expected non-zero SummaryID")
		}
		if result.IsOverallPassed != true {
			t.Errorf("Expected IsOverallPassed=true, got %v", result.IsOverallPassed)
		}
		if result.TotalTestCount != 2 {
			t.Errorf("Expected TotalTestCount=2, got %d", result.TotalTestCount)
		}
	})

	t.Run("TestParseAndStoreResultsActivity_MissingFile", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "TRUNCATE screentest_test_failures, screentest_run_results_nodes, screentest_run_result_metrics, screentest_run_results, screentest_run_summaries, screentest_runs RESTART IDENTITY CASCADE")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		logger := slogt.New(t)

		store := NewStore(pool, nil)
		activities := NewActivities(store, logger, nil)

		// Execute activity with nil file
		args := ParseAndStoreResultsArgs{
			ResultFile: nil, // Missing file
			RunID:      "test-run",
		}

		result, err := activities.ParseAndStoreResultsActivity(t.Context(), args)
		// Input validation errors should return non-retryable error
		if err == nil {
			t.Fatal("ParseAndStoreResultsActivity() should return error for nil file")
		}

		// Verify it's a non-retryable error
		var appErr *temporal.ApplicationError
		if !errors.As(err, &appErr) {
			t.Fatalf("Expected ApplicationError, got %T", err)
		}
		if appErr.Type() != "InvalidInput" {
			t.Errorf("Expected error type InvalidInput, got %s", appErr.Type())
		}
		if appErr.NonRetryable() != true {
			t.Error("Expected non-retryable error")
		}

		// Result should be nil when error is returned
		if result != nil {
			t.Errorf("Expected nil result when error is returned, got %+v", result)
		}
	})

	t.Run("TestParseAndStoreResultsActivity_MissingRunID", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "TRUNCATE screentest_test_failures, screentest_run_results_nodes, screentest_run_result_metrics, screentest_run_results, screentest_run_summaries, screentest_runs RESTART IDENTITY CASCADE")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		logger := slogt.New(t)

		store := NewStore(pool, nil)
		activities := NewActivities(store, logger, nil)

		// Create valid test data and file
		testData := []byte(`{"id": "test", "passed": true, "schema_version": "1.0.1", "date_time": 1234567890, "workflow": "test", "members": ["node-001"], "member_names": ["node-001"], "failed_members": [], "results": {}, "extended_results": {}}`)
		fileSource := &mockFileSource{files: map[string][]byte{"test.json": testData}}
		testFile := createTestFile(t, "test.json", testData, fileSource)

		// Execute activity with empty run_id
		args := ParseAndStoreResultsArgs{
			ResultFile: testFile,
			RunID:      "", // Empty run_id
		}

		result, err := activities.ParseAndStoreResultsActivity(t.Context(), args)
		// Input validation errors should return non-retryable error
		if err == nil {
			t.Fatal("ParseAndStoreResultsActivity() should return error for empty run_id")
		}

		// Verify it's a non-retryable error
		var appErr *temporal.ApplicationError
		if !errors.As(err, &appErr) {
			t.Fatalf("Expected ApplicationError, got %T", err)
		}
		if appErr.Type() != "InvalidInput" {
			t.Errorf("Expected error type InvalidInput, got %s", appErr.Type())
		}
		if appErr.NonRetryable() != true {
			t.Error("Expected non-retryable error")
		}

		// Result should be nil when error is returned
		if result != nil {
			t.Errorf("Expected nil result when error is returned, got %+v", result)
		}
	})

	t.Run("TestParseAndStoreResultsActivity_EmptyFile", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "TRUNCATE screentest_test_failures, screentest_run_results_nodes, screentest_run_result_metrics, screentest_run_results, screentest_run_summaries, screentest_runs RESTART IDENTITY CASCADE")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		logger := slogt.New(t)

		store := NewStore(pool, nil)
		activities := NewActivities(store, logger, nil)

		// Create mock file source with empty file
		fileSource := &mockFileSource{
			files: map[string][]byte{
				"empty.json": {}, // Empty file
			},
		}
		testFile := createTestFile(t, "empty.json", []byte{}, fileSource)

		// Execute activity with empty file
		args := ParseAndStoreResultsArgs{
			ResultFile: testFile,
			RunID:      "test-empty-file",
		}

		result, err := activities.ParseAndStoreResultsActivity(t.Context(), args)

		// Should return non-retryable error
		if err == nil {
			t.Fatal("ParseAndStoreResultsActivity() should return error for empty file")
		}

		// Verify it's a non-retryable ApplicationError
		var appErr *temporal.ApplicationError
		if !errors.As(err, &appErr) {
			t.Fatalf("Expected ApplicationError, got %T", err)
		}
		if appErr.Type() != "EmptyFile" {
			t.Errorf("Expected error type EmptyFile, got %s", appErr.Type())
		}
		if appErr.NonRetryable() != true {
			t.Error("Expected non-retryable error")
		}
		if !strings.Contains(appErr.Message(), "file is empty") {
			t.Errorf("Expected error message to mention empty file, got: %s", appErr.Message())
		}

		// Result should be nil when error is returned
		if result != nil {
			t.Errorf("Expected nil result when error is returned, got %+v", result)
		}
	})

	t.Run("TestParseAndStoreResultsActivity_OversizedFile", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "TRUNCATE screentest_test_failures, screentest_run_results_nodes, screentest_run_result_metrics, screentest_run_results, screentest_run_summaries, screentest_runs RESTART IDENTITY CASCADE")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		logger := slogt.New(t)

		store := NewStore(pool, nil)
		activities := NewActivities(store, logger, nil)

		// Create oversized data (100MB + 1 byte)
		oversizedData := make([]byte, 100*1024*1024+1)
		// Fill with some data so it's not all zeros
		for i := range oversizedData {
			oversizedData[i] = byte(i % 256)
		}

		// Create mock file source with oversized file
		fileSource := &mockFileSource{
			files: map[string][]byte{
				"oversized.json": oversizedData,
			},
		}
		testFile := createTestFile(t, "oversized.json", oversizedData, fileSource)

		// Execute activity with oversized file
		args := ParseAndStoreResultsArgs{
			ResultFile: testFile,
			RunID:      "test-oversized-file",
		}

		result, err := activities.ParseAndStoreResultsActivity(t.Context(), args)

		// Should return non-retryable error
		if err == nil {
			t.Fatal("ParseAndStoreResultsActivity() should return error for oversized file")
		}

		// Verify it's a non-retryable ApplicationError
		var appErr *temporal.ApplicationError
		if !errors.As(err, &appErr) {
			t.Fatalf("Expected ApplicationError, got %T", err)
		}
		if appErr.Type() != "FileTooLarge" {
			t.Errorf("Expected error type FileTooLarge, got %s", appErr.Type())
		}
		if appErr.NonRetryable() != true {
			t.Error("Expected non-retryable error")
		}
		if !strings.Contains(appErr.Message(), "file too large") && !strings.Contains(appErr.Message(), "maximum size") {
			t.Errorf("Expected error message to mention size limit, got: %s", appErr.Message())
		}

		// Result should be nil when error is returned
		if result != nil {
			t.Errorf("Expected nil result when error is returned, got %+v", result)
		}
	})

	t.Run("TestParseAndStoreResultsActivity_Idempotency", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "TRUNCATE screentest_test_failures, screentest_run_results_nodes, screentest_run_result_metrics, screentest_run_results, screentest_run_summaries, screentest_runs RESTART IDENTITY CASCADE")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		logger := slogt.New(t)

		// Create screentest_runs entry for FK constraint
		_, err = pool.Exec(t.Context(), `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name,
				node_selection, max_parallel_tests, requested_by)
			VALUES ($1, 'wf-idem-001', 'idempotency-test-001', 'test.star', 'main', '{}'::jsonb, 1, 'test-user')
		`, tenant.DefaultTenantUUID)
		if err != nil {
			t.Fatalf("Failed to insert test run: %v", err)
		}

		store := NewStore(pool, nil)
		activities := NewActivities(store, logger, nil)

		// Create test data
		testData := createTestJSONData(t, "idempotency-test-001", true)

		fileSource := &mockFileSource{
			files: map[string][]byte{
				"idem-test.json": testData,
			},
		}
		testFile := createTestFile(t, "idem-test.json", testData, fileSource)

		args := ParseAndStoreResultsArgs{
			ResultFile: testFile,
			RunID:      "idempotency-test-001",
		}

		// Execute activity first time
		result1, err := activities.ParseAndStoreResultsActivity(t.Context(), args)
		if err != nil {
			t.Fatalf("First call error = %v", err)
		}

		// Execute activity second time (idempotent replay)
		result2, err := activities.ParseAndStoreResultsActivity(t.Context(), args)
		if err != nil {
			t.Fatalf("Second call error = %v", err)
		}

		// Both calls should return the same summary ID (UPSERT)
		if result1.SummaryID != result2.SummaryID {
			t.Errorf("Expected same SummaryID, got %d vs %d", result1.SummaryID, result2.SummaryID)
		}

		// Verify only one record exists
		var count int
		err = pool.QueryRow(t.Context(), `SELECT COUNT(*) FROM screentest_run_summaries WHERE run_id = 'idempotency-test-001'`).Scan(&count)
		if err != nil {
			t.Fatalf("Count query failed: %v", err)
		}
		if count != 1 {
			t.Errorf("Expected 1 summary record, got %d", count)
		}
	})

	t.Run("TestParseAndStoreResultsActivity_FailedTests", func(t *testing.T) {
		_, err := pool.Exec(t.Context(), "TRUNCATE screentest_test_failures, screentest_run_results_nodes, screentest_run_result_metrics, screentest_run_results, screentest_run_summaries, screentest_runs RESTART IDENTITY CASCADE")
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}

		logger := slogt.New(t)

		// Create screentest_runs entry for FK constraint
		_, err = pool.Exec(t.Context(), `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name,
				node_selection, max_parallel_tests, requested_by)
			VALUES ($1, 'wf-fail-001', 'failed-test-001', 'test.star', 'main', '{}'::jsonb, 1, 'test-user')
		`, tenant.DefaultTenantUUID)
		if err != nil {
			t.Fatalf("Failed to insert test run: %v", err)
		}

		store := NewStore(pool, nil)
		activities := NewActivities(store, logger, nil)

		// Create test data with failures
		testData := createTestJSONData(t, "failed-test-001", false)

		fileSource := &mockFileSource{
			files: map[string][]byte{
				"failed-test.json": testData,
			},
		}
		testFile := createTestFile(t, "failed-test.json", testData, fileSource)

		args := ParseAndStoreResultsArgs{
			ResultFile: testFile,
			RunID:      "failed-test-001",
		}

		result, err := activities.ParseAndStoreResultsActivity(t.Context(), args)
		if err != nil {
			t.Fatalf("ParseAndStoreResultsActivity() error = %v", err)
		}

		// Verify failed test information
		if result.IsOverallPassed {
			t.Error("Expected IsOverallPassed=false for failed test")
		}

		// Check exact count (1 test should fail)
		if result.FailedTestCount != 1 {
			t.Errorf("Expected FailedTestCount=1, got %d", result.FailedTestCount)
		}

		// Check specific test name that failed
		if len(result.FailedTests) == 0 {
			t.Error("Expected FailedTests to be populated")
		} else {
			// Verify the specific test that should have failed (nccl_loopback)
			found := false
			for _, testName := range result.FailedTests {
				if testName == "nccl_loopback" {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("Expected 'nccl_loopback' in FailedTests, got %v", result.FailedTests)
			}
		}

		if len(result.FailedHostnames) == 0 {
			t.Error("Expected FailedHostnames to be populated")
		}
	})
}

func TestCollectFailedTestsAndHostnames(t *testing.T) {
	pass := StatusPassed
	fail := StatusFailed
	skipped := StatusSkipped
	errored := StatusErrored

	tests := []struct {
		name      string
		result    *parser.ParsedResult
		wantTests []string
		wantHosts []string
	}{
		{
			name: "MNST failed test reports only failed hosts",
			result: &parser.ParsedResult{Results: []*parser.ParsedTest{{
				TestName: "nccl_loopback",
				Status:   StatusFailed,
				Nodes: []parser.ParsedNode{
					{Hostname: "node-001", HostStatus: &pass},
					{Hostname: "node-002", HostStatus: &fail},
					{Hostname: "node-003", HostStatus: &pass},
					{Hostname: "node-004", HostStatus: &fail},
				},
			}}},
			wantTests: []string{"nccl_loopback"},
			wantHosts: []string{"node-002", "node-004"},
		},
		{
			name: "skipped or nil-status hosts are excluded",
			result: &parser.ParsedResult{Results: []*parser.ParsedTest{{
				TestName: "healthcheck",
				Status:   StatusFailed,
				Nodes: []parser.ParsedNode{
					{Hostname: "node-a", HostStatus: &fail},
					{Hostname: "node-b", HostStatus: &skipped},
					{Hostname: "node-c", HostStatus: nil},
				},
			}}},
			wantTests: []string{"healthcheck"},
			wantHosts: []string{"node-a"},
		},
		{
			name: "host failing in two tests is reported once and tests are sorted",
			result: &parser.ParsedResult{Results: []*parser.ParsedTest{
				{TestName: "z_test", Status: StatusFailed, Nodes: []parser.ParsedNode{{Hostname: "node-x", HostStatus: &fail}}},
				{TestName: "a_test", Status: StatusFailed, Nodes: []parser.ParsedNode{{Hostname: "node-x", HostStatus: &fail}}},
			}},
			wantTests: []string{"a_test", "z_test"},
			wantHosts: []string{"node-x"},
		},
		{
			name: "repeated failed test name is reported once",
			result: &parser.ParsedResult{Results: []*parser.ParsedTest{
				{TestName: "multinccl", Status: StatusFailed, Nodes: []parser.ParsedNode{{Hostname: "n-07", HostStatus: &fail}}},
				{TestName: "multinccl", Status: StatusFailed},
				{TestName: "multinccl", Status: StatusFailed},
			}},
			wantTests: []string{"multinccl"},
			wantHosts: []string{"n-07"},
		},
		{
			name: "errored test with errored host contributes nothing",
			result: &parser.ParsedResult{Results: []*parser.ParsedTest{{
				TestName: "multinccl",
				Status:   StatusErrored,
				Nodes:    []parser.ParsedNode{{Hostname: "n-01", HostStatus: &errored}},
			}}},
			wantTests: []string{},
			wantHosts: []string{},
		},
		{
			name: "passing tests contribute no hostnames",
			result: &parser.ParsedResult{Results: []*parser.ParsedTest{{
				TestName: "noop",
				Status:   StatusPassed,
				Nodes:    []parser.ParsedNode{{Hostname: "node-001", HostStatus: &pass}},
			}}},
			wantTests: []string{},
			wantHosts: []string{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotTests, gotHosts := collectFailedTestsAndHostnames(tc.result)
			if !slices.Equal(gotTests, tc.wantTests) {
				t.Errorf("failed tests: got %v, want %v", gotTests, tc.wantTests)
			}
			if !slices.Equal(gotHosts, tc.wantHosts) {
				t.Errorf("failed hostnames: got %v, want %v", gotHosts, tc.wantHosts)
			}
		})
	}
}

// createTestJSONData creates realistic test JSON for activities testing
func createTestJSONData(t *testing.T, runID string, passed bool) []byte {
	t.Helper()

	// Use fixed time for deterministic tests
	fixedTime := time.Date(2025, 1, 15, 12, 0, 0, 0, time.UTC)

	passedResult := "PASS"
	failedResult := "FAIL"
	result1Status := passedResult
	result2Status := passedResult

	if !passed {
		result2Status = failedResult
	}

	// Use single node for SNST inference
	// Use a deterministic UUID for testing
	testID := "550e8400-e29b-41d4-a716-446655440000"

	data := map[string]interface{}{
		"id":             testID,
		"name":           runID,
		"schema_version": "1.0.2",
		"workflow":       "https://temporal.example.com/workflow/123",
		"members":        []string{"node-001"},
		"member_names":   []string{"node-001"},
		"failed_members": []string{},
		"passed":         passed,
		"date_time":      fixedTime.Unix(),
		"results": map[string]interface{}{
			"artifacts/logs-healthcheck/results.json": map[string]interface{}{
				"result":   result1Status,
				"category": "validation",
				"message":  "healthcheck completed",
				"wfrun": map[string]interface{}{
					"name":    "healthcheck",
					"image":   "docker://nvcr.io/nvidia/test:latest",
					"version": "v1.0.0",
					"start":   fixedTime.Add(-2 * time.Minute).Format(time.RFC3339),
					"end":     fixedTime.Add(-1 * time.Minute).Format(time.RFC3339),
					"command": "/opt/bin/wrappers/healthcheck",
					"timings": []map[string]interface{}{
						{"name": "exec", "duration": "1m0s"},
					},
				},
			},
			"artifacts/logs-nccl/results.json": map[string]interface{}{
				"result":   result2Status,
				"category": "validation",
				"message": func() string {
					if passed {
						return "NCCL test passed"
					}
					return "NCCL bandwidth below threshold"
				}(),
				"wfrun": map[string]interface{}{
					"name":    "nccl",
					"image":   "docker://nvcr.io/nvidia/test:latest",
					"version": "v1.0.0",
					"start":   fixedTime.Add(-3 * time.Minute).Format(time.RFC3339),
					"end":     fixedTime.Add(-2 * time.Minute).Format(time.RFC3339),
					"command": "/opt/screen_test/screen.py --test nccl_loopback",
					"timings": []map[string]interface{}{
						{"name": "exec", "duration": "1m0s"},
					},
				},
			},
		},
		"extended_results": map[string]interface{}{},
	}

	if !passed {
		data["failed_members"] = []string{"node-001"}
	}

	jsonData, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("Failed to marshal test data: %v", err)
	}

	return jsonData
}
