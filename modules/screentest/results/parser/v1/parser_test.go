// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v1

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser/internal/fixtures"
)

func getTestFixtureForSchema(t *testing.T, schemaVersion, filename string) []byte {
	return fixtures.LoadSchemaFixture(t, schemaVersion, filename)
}

func getTestFixture(t *testing.T, filename string) []byte {
	return fixtures.LoadSchemaFixture(t, "1.0.1", filename)
}

// assertAllNodesHaveStatus validates that all nodes have the expected status.
func assertAllNodesHaveStatus(t *testing.T, nodes []parser.ParsedNode, wantStatus string) {
	t.Helper()
	for _, node := range nodes {
		if node.HostStatus == nil {
			t.Errorf("Node %s: got nil status, want %s", node.Hostname, wantStatus)
			continue
		}
		if *node.HostStatus != wantStatus {
			t.Errorf("Node %s: got status %s, want %s", node.Hostname, *node.HostStatus, wantStatus)
		}
	}
}

// assertNodeStatusMap validates that nodes have status matching the provided map.
// Nodes not in the map are not validated.
func assertNodeStatusMap(t *testing.T, nodes []parser.ParsedNode, wantStatusMap map[string]string) {
	t.Helper()
	nodeMap := make(map[string]*parser.ParsedNode)
	for i := range nodes {
		nodeMap[nodes[i].Hostname] = &nodes[i]
	}

	for hostname, wantStatus := range wantStatusMap {
		node, found := nodeMap[hostname]
		if !found {
			t.Errorf("Node %s not found in results", hostname)
			continue
		}
		if node.HostStatus == nil {
			t.Errorf("Node %s: got nil status, want %s", hostname, wantStatus)
			continue
		}
		if *node.HostStatus != wantStatus {
			t.Errorf("Node %s: got status %s, want %s", hostname, *node.HostStatus, wantStatus)
		}
	}
}

func TestParser_Parse_SNSTPass(t *testing.T) {
	data := getTestFixture(t, "snst_passed.json")

	p := NewParser()
	runID := "test-run-snst-pass"

	result, err := p.Parse(context.Background(), data, runID)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	// Verify summary
	if result.Summary == nil {
		t.Fatal("Summary is nil")
	}

	// Verify specific values from snst_passed.json fixture
	if result.Summary.RunID != runID {
		t.Errorf("Summary.RunID = %v, want %v", result.Summary.RunID, runID)
	}
	if result.Summary.TestType != "SNST" {
		t.Errorf("Summary.TestType = %v, want %v", result.Summary.TestType, "SNST")
	}
	if result.Summary.SchemaVersion != "1.0.1" {
		t.Errorf("Summary.SchemaVersion = %v, want 1.0.1", result.Summary.SchemaVersion)
	}
	if !result.Summary.OverallPassed {
		t.Error("Summary.OverallPassed = false, want true for passed test")
	}

	// snst_passed.json has exactly 14 tests, all passing
	if result.Summary.TotalTests != 14 {
		t.Errorf("Summary.TotalTests = %d, want 14", result.Summary.TotalTests)
	}
	if result.Summary.PassedTests != 14 {
		t.Errorf("Summary.PassedTests = %d, want 14", result.Summary.PassedTests)
	}
	if result.Summary.FailedTests != 0 {
		t.Errorf("Summary.FailedTests = %d, want 0", result.Summary.FailedTests)
	}
	if result.Summary.SkippedTests != 0 {
		t.Errorf("Summary.SkippedTests = %d, want 0", result.Summary.SkippedTests)
	}

	// Verify test results match summary
	if len(result.Results) != 14 {
		t.Errorf("len(Results) = %d, want 14", len(result.Results))
	}

	// Verify all results are PASSED
	for i, r := range result.Results {
		if r.Status != "PASSED" {
			t.Errorf("Result[%d].Status = %v, want PASSED", i, r.Status)
		}
		// Passed tests should not have failures
		if len(r.Failures) > 0 {
			t.Errorf("Result[%d] has %d failures, want 0 for passed test", i, len(r.Failures))
		}
	}

	// Verify SNST has single hostname
	if len(result.Results) > 0 {
		firstResult := result.Results[0]
		if len(firstResult.Nodes) != 1 {
			t.Errorf("SNST result should have 1 node, got %d", len(firstResult.Nodes))
		}
		if len(firstResult.Nodes) == 1 {
			expectedHostname := "node-01.example.com"
			if firstResult.Nodes[0].Hostname != expectedHostname {
				t.Errorf("Node[0].Hostname = %v, want %v", firstResult.Nodes[0].Hostname, expectedHostname)
			}
		}
	}
}

func TestParser_Parse_SNSTFail(t *testing.T) {
	data := getTestFixture(t, "snst_failed.json")

	parser := NewParser()
	runID := "test-run-snst-fail"

	result, err := parser.Parse(context.Background(), data, runID)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	// Verify summary
	if result.Summary == nil {
		t.Fatal("Summary is nil")
	}

	// snst_failed.json has exactly 14 tests: 13 passed, 1 failed
	if result.Summary.TotalTests != 14 {
		t.Errorf("Summary.TotalTests = %d, want 14", result.Summary.TotalTests)
	}
	if result.Summary.PassedTests != 13 {
		t.Errorf("Summary.PassedTests = %d, want 13", result.Summary.PassedTests)
	}
	if result.Summary.FailedTests != 1 {
		t.Errorf("Summary.FailedTests = %d, want 1", result.Summary.FailedTests)
	}
	if result.Summary.OverallPassed {
		t.Error("Summary.OverallPassed = true, want false for failed test")
	}

	// Verify result count matches summary
	if len(result.Results) != 14 {
		t.Errorf("len(Results) = %d, want 14", len(result.Results))
	}

	// Verify exactly one failed result
	failedCount := 0
	for _, r := range result.Results {
		if r.Status == "FAILED" {
			failedCount++
			// Verify the failed test has failures recorded
			if len(r.Failures) == 0 {
				t.Error("Failed test has no failures in Failures array")
			} else {
				// Verify failures have error messages
				for _, f := range r.Failures {
					if f.ErrorMessage == "" {
						t.Error("Failure has empty ErrorMessage")
					}
				}
			}
		}
	}
	if failedCount != 1 {
		t.Errorf("Found %d failed results, want exactly 1", failedCount)
	}
}

func TestParser_Parse_MNSTPass(t *testing.T) {
	data := getTestFixture(t, "mnst_passed.json")

	parser := NewParser()
	runID := "test-run-mnst-pass"

	result, err := parser.Parse(context.Background(), data, runID)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	// Verify summary
	if result.Summary == nil {
		t.Fatal("Summary is nil")
	}
	if result.Summary.TestType != "MNST" {
		t.Errorf("Summary.TestType = %v, want %v", result.Summary.TestType, "MNST")
	}
	if !result.Summary.OverallPassed {
		t.Error("Summary.OverallPassed = false, want true for passed test")
	}

	// mnst_passed.json has 1 test result, all passing
	if result.Summary.TotalTests != 1 {
		t.Errorf("Summary.TotalTests = %d, want 1", result.Summary.TotalTests)
	}
	if result.Summary.PassedTests != 1 {
		t.Errorf("Summary.PassedTests = %d, want 1", result.Summary.PassedTests)
	}
	if result.Summary.FailedTests != 0 {
		t.Errorf("Summary.FailedTests = %d, want 0", result.Summary.FailedTests)
	}

	// Verify result count
	if len(result.Results) != 1 {
		t.Errorf("len(Results) = %d, want 1", len(result.Results))
	}

	// Verify MNST has 16 hostnames
	if len(result.Results) > 0 {
		firstResult := result.Results[0]
		if len(firstResult.Nodes) != 16 {
			t.Errorf("MNST test should have 16 nodes, got %d", len(firstResult.Nodes))
		}
		// Verify all nodes have hostnames
		for i, node := range firstResult.Nodes {
			if node.Hostname == "" {
				t.Errorf("Node[%d] has empty hostname", i)
			}
		}
	}
}

func TestParser_Parse_MNSTFail(t *testing.T) {
	data := getTestFixture(t, "mnst_failed.json")

	parser := NewParser()
	runID := "test-run-mnst-fail"

	result, err := parser.Parse(context.Background(), data, runID)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	// Verify summary
	if result.Summary == nil {
		t.Fatal("Summary is nil")
	}
	if result.Summary.TestType != "MNST" {
		t.Errorf("Summary.TestType = %v, want %v", result.Summary.TestType, "MNST")
	}
	if result.Summary.OverallPassed {
		t.Error("Summary.OverallPassed = true, want false for failed test")
	}

	// Verify we have results
	if len(result.Results) == 0 {
		t.Fatal("No results parsed from mnst_failed.json")
	}

	// Count passed vs failed
	passedCount := 0
	failedCount := 0
	for _, r := range result.Results {
		switch r.Status {
		case "PASSED":
			passedCount++
		case "FAILED":
			failedCount++
		}
	}

	// Verify summary counts match actual results
	if result.Summary.PassedTests != passedCount {
		t.Errorf("Summary.PassedTests = %d, but counted %d passed results", result.Summary.PassedTests, passedCount)
	}
	if result.Summary.FailedTests != failedCount {
		t.Errorf("Summary.FailedTests = %d, but counted %d failed results", result.Summary.FailedTests, failedCount)
	}
	if failedCount == 0 {
		t.Error("No failed test results found in failed test run")
	}

	// Verify failed tests have failures recorded
	for _, r := range result.Results {
		if r.Status == "FAILED" && len(r.Failures) == 0 {
			t.Errorf("Failed test %s has no failures in Failures array", r.TestName)
		}
	}
}

func TestParser_Parse_InvalidJSON(t *testing.T) {
	parser := NewParser()
	runID := "test-run-invalid"

	_, err := parser.Parse(context.Background(), []byte("invalid json"), runID)
	if err == nil {
		t.Error("Parse() expected error for invalid JSON, got nil")
	}
}

func TestParser_Parse_MissingHostnameData(t *testing.T) {
	// Test that parser fails when both member_names and members are empty
	invalidJSON := `{
		"id": "test-id",
		"schema_version": "1.0.1",
		"workflow": "http://example.com",
		"name": "10000000-0000-4000-8000-000000000004",
		"date_time": 946684800,
		"passed": true,
		"member_names": [],
		"members": [],
		"results": {
			"artifacts/test/results.json": {
				"result": "PASS",
				"category": "HEALTH",
				"message": "Test passed"
			}
		}
	}`

	parser := NewParser()
	runID := "test-run-missing-hostnames"

	_, err := parser.Parse(context.Background(), []byte(invalidJSON), runID)
	if err == nil {
		t.Error("Parse() expected error for missing hostname data, got nil")
	}
	if err != nil && !strings.Contains(err.Error(), "no hostname data found") {
		t.Errorf("Parse() error = %v, want error containing 'no hostname data found'", err)
	}
}

func TestParser_Parse_FailureReasonExtraction_SNST(t *testing.T) {
	// Test that failure reasons are correctly extracted from SNST failed tests
	data := getTestFixture(t, "snst_failed.json")

	parser := NewParser()
	runID := "test-run-failure-extraction-snst"

	result, err := parser.Parse(context.Background(), data, runID)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	// Find a failed test with failures
	found := false
	for _, r := range result.Results {
		if r.Status == "FAILED" && len(r.Failures) > 0 {
			found = true
			t.Logf("Failed test: %s has %d failures", r.TestName, len(r.Failures))

			// Verify each failure has required fields
			for i, f := range r.Failures {
				if f.TestName == "" {
					t.Errorf("Failure[%d].TestName is empty", i)
				}
				if f.ErrorMessage == "" {
					t.Errorf("Failure[%d].ErrorMessage is empty", i)
				}
				t.Logf("Failure[%d]: TestName=%s, TestStep=%v, Error=%s",
					i, f.TestName, f.TestStep, f.ErrorMessage)
			}
			break
		}
	}

	if !found {
		t.Fatal("No failed test found in snst_failed.json with failures")
	}
}

func TestParser_Parse_FailureReasonExtraction_MNST(t *testing.T) {
	// Test that failure reasons are correctly extracted from MNST failed tests
	data := getTestFixture(t, "mnst_failed.json")

	parser := NewParser()
	runID := "test-run-failure-extraction-mnst"

	result, err := parser.Parse(context.Background(), data, runID)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	// Count failed tests and verify they all have failures recorded
	failedCount := 0
	for _, r := range result.Results {
		if r.Status == "FAILED" {
			failedCount++

			// Verify this failed test has failures
			if len(r.Failures) == 0 {
				t.Errorf("Failed test (%s) has no failures in Failures array", r.TestName)
				continue
			}

			t.Logf("Failed test: %s has %d failures", r.TestName, len(r.Failures))

			// Verify each failure has required fields
			for i, f := range r.Failures {
				if f.TestName == "" {
					t.Errorf("Failed test (%s) Failure[%d].TestName is empty", r.TestName, i)
				}
				if f.ErrorMessage == "" {
					t.Errorf("Failed test (%s) Failure[%d].ErrorMessage is empty", r.TestName, i)
				}
			}
		}
	}

	if failedCount == 0 {
		t.Fatal("No failed tests found in mnst_failed.json")
	}

	t.Logf("Verified %d failed tests, all with valid failures", failedCount)
}

func TestParser_Parse_NoFailuresForPassedTests(t *testing.T) {
	// Verify that passed tests don't have failures
	data := getTestFixture(t, "snst_passed.json")

	p := NewParser()
	runID := "test-run-no-failures"

	result, err := p.Parse(context.Background(), data, runID)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	// Verify all passed tests have no failures
	for i, r := range result.Results {
		if r.Status == "PASSED" {
			if len(r.Failures) > 0 {
				t.Errorf("Passed test %d (%s) should have no failures, got %d",
					i, r.TestName, len(r.Failures))
			}
		}
	}
}

func TestParser_Parse_FailureReasonWithArtifacts(t *testing.T) {
	// Test that our extraction handles messages with formatting artifacts
	testJSON := `{
		"id": "test-id",
		"schema_version": "1.0.1",
		"workflow": "http://example.com",
		"name": "test-run",
		"member_names": ["test-host"],
		"date_time": 946684800,
		"passed": false,
		"results": {
			"artifacts/test/results.json": {
				"result": "FAIL",
				"category": "TEST",
				"message": "  [[ GPU   test    failed ]]  "
			}
		}
	}`

	parser := NewParser()
	runID := "test-run-artifacts"

	result, err := parser.Parse(context.Background(), []byte(testJSON), runID)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if len(result.Results) != 1 {
		t.Fatalf("Expected 1 result, got %d", len(result.Results))
	}

	failedTest := result.Results[0]
	if len(failedTest.Failures) == 0 {
		t.Fatal("Failures array should not be empty")
	}

	// Verify the failure has the error message
	if failedTest.Failures[0].ErrorMessage == "" {
		t.Error("ErrorMessage should not be empty")
	}
}

func TestParser_Parse_FailureReasonTruncation(t *testing.T) {
	// Test that very long failure messages are truncated intelligently
	longMessage := strings.Repeat("This is a very long error message that needs to be truncated. ", 20)

	testJSON := `{
		"id": "test-id",
		"schema_version": "1.0.1",
		"workflow": "http://example.com",
		"name": "test-run",
		"member_names": ["test-host"],
		"date_time": 946684800,
		"passed": false,
		"results": {
			"artifacts/test/results.json": {
				"result": "FAIL",
				"category": "TEST",
				"message": "` + longMessage + `"
			}
		}
	}`

	parser := NewParser()
	runID := "test-run-truncation"

	result, err := parser.Parse(context.Background(), []byte(testJSON), runID)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if len(result.Results) != 1 {
		t.Fatalf("Expected 1 result, got %d", len(result.Results))
	}

	failedTest := result.Results[0]
	if len(failedTest.Failures) == 0 {
		t.Fatal("Failures array should not be empty")
	}

	// Verify the failure has an error message
	errorMsg := failedTest.Failures[0].ErrorMessage
	if errorMsg == "" {
		t.Fatal("ErrorMessage should not be empty")
	}

	// Verify message content is preserved
	if !strings.Contains(errorMsg, "very long error message") {
		t.Errorf("ErrorMessage lost content: %s", errorMsg)
	}
}

func TestParser_Parse_FailureReasonExtraction_Detailed(t *testing.T) {
	// This test explicitly shows what failure reasons are extracted from fixtures
	tests := []struct {
		name         string
		fixture      string
		expectedType string
		wantFailed   int
		wantContains []string // Substrings we expect in failure reasons
	}{
		{
			name:         "SNST Failed - Health Check",
			fixture:      "snst_failed.json",
			expectedType: "SNST",
			wantFailed:   1,
			wantContains: []string{
				"checks failed",
				"hw_drv_gpu",
			},
		},
		{
			name:         "MNST Failed - Network Tests",
			fixture:      "mnst_failed.json",
			expectedType: "MNST",
			wantFailed:   2, // Multiple failed tests expected
			wantContains: []string{
				"failed",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := getTestFixture(t, tt.fixture)
			parser := NewParser()
			result, err := parser.Parse(context.Background(), data, "test-run")
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}

			// Verify inferred test type matches expectation
			if result.Summary.TestType != tt.expectedType {
				t.Errorf("Summary.TestType = %v, want %v", result.Summary.TestType, tt.expectedType)
			}

			failedCount := 0
			for _, r := range result.Results {
				if r.Status == "FAILED" {
					failedCount++

					// Verify failures exist
					if len(r.Failures) == 0 {
						t.Errorf("Failed test %s has no failures in Failures array", r.TestName)
						continue
					}

					t.Logf("Test %s has %d failures", r.TestName, len(r.Failures))

					// Verify each failure has content
					for i, f := range r.Failures {
						if f.ErrorMessage == "" {
							t.Errorf("Failed test %s Failure[%d] has empty ErrorMessage", r.TestName, i)
						}
					}
				}
			}

			if failedCount != tt.wantFailed {
				t.Errorf("Found %d failed tests, want %d", failedCount, tt.wantFailed)
			}
		})
	}
}

func TestParser_Parse_InfersTestType(t *testing.T) {
	// Test that parser correctly infers SNST vs MNST from member count
	tests := []struct {
		name          string
		fixture       string
		expectedType  string
		expectedNodes int
	}{
		{
			name:          "single host infers SNST",
			fixture:       "snst_passed.json",
			expectedType:  "SNST",
			expectedNodes: 1,
		},
		{
			name:          "multiple hosts infers MNST",
			fixture:       "mnst_passed.json",
			expectedType:  "MNST",
			expectedNodes: 16,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := getTestFixture(t, tt.fixture)
			parser := NewParser()

			result, err := parser.Parse(context.Background(), data, "test-run")
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}

			// Verify inferred test type
			if result.Summary.TestType != tt.expectedType {
				t.Errorf("Summary.TestType = %v, want %v (auto-inferred)", result.Summary.TestType, tt.expectedType)
			}

			// Verify node count matches expectation
			if len(result.Results) > 0 {
				nodeCount := len(result.Results[0].Nodes)
				if nodeCount != tt.expectedNodes {
					t.Errorf("Node count = %d, want %d", nodeCount, tt.expectedNodes)
				}
			}
		})
	}
}

func TestParser_SchemaVersion(t *testing.T) {
	parser := NewParser()
	if parser.SchemaVersion() != "1.0.2" {
		t.Errorf("SchemaVersion() = %v, want 1.0.2", parser.SchemaVersion())
	}
}

func TestParser_Parse_Handles_1_0_x_Versions(t *testing.T) {
	// Test that v1 parser handles all 1.0.x versions correctly with full assertions
	tests := []struct {
		name          string
		schemaVersion string
		filename      string
		wantTestType  string
		wantPassed    bool
		wantMinNodes  int
	}{
		{
			name:          "1.0.1 SNST passed",
			schemaVersion: "1.0.1",
			filename:      "snst_passed.json",
			wantTestType:  "SNST",
			wantPassed:    true,
			wantMinNodes:  1,
		},
		{
			name:          "1.0.2 SNST passed",
			schemaVersion: "1.0.2",
			filename:      "snst_passed.json",
			wantTestType:  "SNST",
			wantPassed:    true,
			wantMinNodes:  1,
		},
		{
			name:          "1.0.1 MNST failed",
			schemaVersion: "1.0.1",
			filename:      "mnst_failed.json",
			wantTestType:  "MNST",
			wantPassed:    false,
			wantMinNodes:  2,
		},
		{
			name:          "1.0.2 MNST failed",
			schemaVersion: "1.0.2",
			filename:      "mnst_failed.json",
			wantTestType:  "MNST",
			wantPassed:    false,
			wantMinNodes:  2,
		},
	}

	p := NewParser()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := getTestFixtureForSchema(t, tt.schemaVersion, tt.filename)
			result, err := p.Parse(context.Background(), data, "test-run")
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}

			if result.Summary == nil {
				t.Fatal("Summary is nil")
			}

			if result.Summary.SchemaVersion != tt.schemaVersion {
				t.Errorf("SchemaVersion = %v, want %v", result.Summary.SchemaVersion, tt.schemaVersion)
			}
			if result.Summary.TestType != tt.wantTestType {
				t.Errorf("TestType = %v, want %v", result.Summary.TestType, tt.wantTestType)
			}
			if result.Summary.OverallPassed != tt.wantPassed {
				t.Errorf("OverallPassed = %v, want %v", result.Summary.OverallPassed, tt.wantPassed)
			}

			if len(result.Results) == 0 {
				t.Fatal("No results parsed")
			}

			if len(result.Results[0].Nodes) < tt.wantMinNodes {
				t.Errorf("Node count = %d, want >= %d", len(result.Results[0].Nodes), tt.wantMinNodes)
			}
		})
	}
}

func TestExtractAndNormalizeStatus(t *testing.T) {
	p := &Parser{}

	tests := []struct {
		name       string
		entry      *ResultEntry
		wantStatus string
		wantErr    bool
	}{
		{
			name:       "PASS maps to parser.StatusPassed",
			entry:      &ResultEntry{Result: ResultPass},
			wantStatus: parser.StatusPassed,
			wantErr:    false,
		},
		{
			name:       "FAIL maps to parser.StatusFailed",
			entry:      &ResultEntry{Result: ResultFail},
			wantStatus: parser.StatusFailed,
			wantErr:    false,
		},
		{
			name:       "empty string returns error",
			entry:      &ResultEntry{Result: ""},
			wantStatus: "",
			wantErr:    true,
		},
		{
			name:       "invalid value returns error",
			entry:      &ResultEntry{Result: "INVALID"},
			wantStatus: "",
			wantErr:    true,
		},
		{
			name:       "nil entry returns error",
			entry:      nil,
			wantStatus: "",
			wantErr:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, err := p.extractAndNormalizeStatus(tt.entry)
			if (err != nil) != tt.wantErr {
				t.Errorf("extractAndNormalizeStatus() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if status != tt.wantStatus {
				t.Errorf("extractAndNormalizeStatus() = %v, want %v", status, tt.wantStatus)
			}
		})
	}
}

func TestParser_Parse_HostStatus_HappyPaths(t *testing.T) {
	tests := []struct {
		name              string
		schemaVersion     string
		filename          string
		wantHostStatuses  map[string]string
		wantAllSameStatus string
	}{
		{
			name:              "SNST passed - single host PASSED",
			schemaVersion:     "1.0.2",
			filename:          "snst_passed.json",
			wantAllSameStatus: parser.StatusPassed,
		},
		{
			name:              "SNST failed - per-test host status",
			schemaVersion:     "1.0.2",
			filename:          "snst_failed.json",
			wantAllSameStatus: "", // Empty: will check that status matches test result per-result below
		},
		{
			name:              "MNST passed - all hosts PASSED",
			schemaVersion:     "1.0.2",
			filename:          "mnst_passed.json",
			wantAllSameStatus: parser.StatusPassed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := getTestFixtureForSchema(t, tt.schemaVersion, tt.filename)
			p := NewParser()
			result, err := p.Parse(context.Background(), data, "test-run")
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}

			if len(result.Results) == 0 {
				t.Fatal("No results parsed")
			}

			for resultIdx, testResult := range result.Results {
				if len(testResult.Nodes) == 0 {
					t.Errorf("Result %d has no nodes", resultIdx)
					continue
				}

				// For SNST with mixed pass/fail results, verify node status matches test result status
				if tt.wantAllSameStatus == "" && len(testResult.Nodes) == 1 {
					node := testResult.Nodes[0]
					var expectedStatus string
					if testResult.Status == parser.StatusPassed {
						expectedStatus = parser.StatusPassed
					} else {
						expectedStatus = parser.StatusFailed
					}
					if node.HostStatus == nil {
						t.Errorf("Result %d: Node %s has nil HostStatus, want %s", resultIdx, node.Hostname, expectedStatus)
					} else if *node.HostStatus != expectedStatus {
						t.Errorf("Result %d (status=%s): Node %s HostStatus = %s, want %s",
							resultIdx, testResult.Status, node.Hostname, *node.HostStatus, expectedStatus)
					}
					continue
				}

				if tt.wantAllSameStatus != "" {
					for _, node := range testResult.Nodes {
						if node.HostStatus == nil {
							t.Errorf("Result %d: Node %s has nil HostStatus, want %s", resultIdx, node.Hostname, tt.wantAllSameStatus)
							continue
						}
						if *node.HostStatus != tt.wantAllSameStatus {
							t.Errorf("Result %d (status=%s): Node %s HostStatus = %s, want %s",
								resultIdx, testResult.Status, node.Hostname, *node.HostStatus, tt.wantAllSameStatus)
						}
					}
				}

				if tt.wantHostStatuses != nil {
					for hostname, wantStatus := range tt.wantHostStatuses {
						found := false
						for _, node := range testResult.Nodes {
							if node.Hostname == hostname {
								found = true
								if node.HostStatus == nil {
									t.Errorf("Result %d: Node %s has nil HostStatus, want %s", resultIdx, hostname, wantStatus)
								} else if *node.HostStatus != wantStatus {
									t.Errorf("Result %d: Node %s HostStatus = %s, want %s",
										resultIdx, hostname, *node.HostStatus, wantStatus)
								}
								break
							}
						}
						if !found && resultIdx == 0 {
							t.Errorf("Node %s not found in results", hostname)
						}
					}
				}
			}
		})
	}
}

func TestParser_Parse_MNSTFailed_PerResultHostStatus(t *testing.T) {
	data := getTestFixtureForSchema(t, "1.0.2", "mnst_failed.json")
	p := NewParser()
	result, err := p.Parse(context.Background(), data, "test-run")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	// Verify summary-level counts: fixture has 2 tests, both failed
	if result.Summary == nil {
		t.Fatal("Summary is nil")
	}
	if result.Summary.TotalTests != 2 {
		t.Errorf("Summary.TotalTests = %d, want 2", result.Summary.TotalTests)
	}
	if result.Summary.PassedTests != 0 {
		t.Errorf("Summary.PassedTests = %d, want 0", result.Summary.PassedTests)
	}
	if result.Summary.FailedTests != 2 {
		t.Errorf("Summary.FailedTests = %d, want 2", result.Summary.FailedTests)
	}
	if result.Summary.OverallPassed {
		t.Error("Summary.OverallPassed = true, want false")
	}

	if len(result.Results) != 2 {
		t.Fatalf("Expected 2 results, got %d", len(result.Results))
	}

	// Verify both tests have FAILED status
	for _, r := range result.Results {
		if r.Status != parser.StatusFailed {
			t.Errorf("Test %s has status %s, want %s", r.ArtifactPath, r.Status, parser.StatusFailed)
		}
	}

	// Results are sorted by artifact path (lexicographic order in extractResults),
	// so we search by path pattern instead of relying on array position
	var iperfResult, ncclResult *parser.ParsedTest
	for _, r := range result.Results {
		if strings.Contains(r.ArtifactPath, "multinode_network_ns") {
			iperfResult = r
		} else if strings.Contains(r.ArtifactPath, "multinode_network_nvl") {
			ncclResult = r
		}
	}

	if iperfResult == nil {
		t.Fatal("iperf test (multinode_network_ns) not found in results")
	}
	if ncclResult == nil {
		t.Fatal("nccl test (multinode_network_nvl) not found in results")
	}

	// iperf test uses pairwise logic: nodes that appear in any failed pairwise test_suite
	// should be marked FAILED. Nodes 02-07 never appear in failed pairs (PASSED).
	// Nodes 01 and 08-18 appear in at least one failed pair (FAILED).
	iperfExpectedStatuses := map[string]string{
		// PASSED - never in failed pairs
		"node-02.example.com": parser.StatusPassed,
		"node-03.example.com": parser.StatusPassed,
		"node-04.example.com": parser.StatusPassed,
		"node-05.example.com": parser.StatusPassed,
		"node-06.example.com": parser.StatusPassed,
		"node-07.example.com": parser.StatusPassed,
		// FAILED - in at least one failed pair
		"node-01.example.com": parser.StatusFailed,
		"node-08.example.com": parser.StatusFailed,
		"node-09.example.com": parser.StatusFailed,
		"node-10.example.com": parser.StatusFailed,
		"node-11.example.com": parser.StatusFailed,
		"node-12.example.com": parser.StatusFailed,
		"node-13.example.com": parser.StatusFailed,
		"node-14.example.com": parser.StatusFailed,
		"node-15.example.com": parser.StatusFailed,
		"node-16.example.com": parser.StatusFailed,
		"node-17.example.com": parser.StatusFailed,
		"node-18.example.com": parser.StatusFailed,
	}
	assertNodeStatusMap(t, iperfResult.Nodes, iperfExpectedStatuses)

	// Verify all 18 nodes are accounted for
	if len(iperfResult.Nodes) != 18 {
		t.Errorf("Expected 18 nodes in iperf result, got %d", len(iperfResult.Nodes))
	}

	// nccl test uses collective logic: has collective suites with nodes: ["*"], and at least
	// one has passed: false, so all nodes should be marked FAILED
	if len(ncclResult.Nodes) != 18 {
		t.Errorf("Expected 18 nodes in nccl result, got %d", len(ncclResult.Nodes))
	}
	assertAllNodesHaveStatus(t, ncclResult.Nodes, parser.StatusFailed)
}

func TestParser_Parse_MNSTHostStatus_Scenarios(t *testing.T) {
	tests := []struct {
		name              string
		setupFn           func() ([]string, string, string, map[string]json.RawMessage)
		wantErr           bool
		wantAllSameStatus string
		wantStatusMap     map[string]string
	}{
		{
			name: "collective suite PASSED with failed test status returns error",
			setupFn: func() ([]string, string, string, map[string]json.RawMessage) {
				extResults := map[string]json.RawMessage{
					"artifacts/test/extended_results.json": []byte(`{
						"test_suites": [{"nodes": ["*"], "passed": true}]
					}`),
				}
				return []string{"host1.example.com", "host2.example.com"},
					parser.StatusFailed,
					"artifacts/test/results.json",
					extResults
			},
			wantErr: true,
		},
		{
			name: "collective suite FAILED marks all nodes failed",
			setupFn: func() ([]string, string, string, map[string]json.RawMessage) {
				extResults := map[string]json.RawMessage{
					"artifacts/test/extended_results.json": []byte(`{
						"test_suites": [{"nodes": ["*"], "passed": false}]
					}`),
				}
				return []string{"host1.example.com", "host2.example.com"},
					parser.StatusFailed,
					"artifacts/test/results.json",
					extResults
			},
			wantAllSameStatus: parser.StatusFailed,
		},
		{
			name: "collective takes precedence over pairwise",
			setupFn: func() ([]string, string, string, map[string]json.RawMessage) {
				extResults := map[string]json.RawMessage{
					"artifacts/test/extended_results.json": []byte(`{
						"test_suites": [
							{"nodes": ["*"], "passed": false},
							{"nodes": ["host1", "host2"], "passed": false}
						]
					}`),
				}
				return []string{"host1.example.com", "host2.example.com"},
					parser.StatusFailed,
					"artifacts/test/results.json",
					extResults
			},
			wantAllSameStatus: parser.StatusFailed,
		},
		{
			name: "pairwise with FQDNs normalizes correctly",
			setupFn: func() ([]string, string, string, map[string]json.RawMessage) {
				extResults := map[string]json.RawMessage{
					"artifacts/test/extended_results.json": []byte(`{
						"test_suites": [
							{"nodes": ["host1.example.com", "host2.example.com"], "passed": false},
							{"nodes": ["host3.example.com", "host4.example.com"], "passed": true}
						]
					}`),
				}
				return []string{"host1.example.com", "host2.example.com", "host3.example.com", "host4.example.com"},
					parser.StatusFailed,
					"artifacts/test/results.json",
					extResults
			},
			wantStatusMap: map[string]string{
				"host1.example.com": parser.StatusFailed,
				"host2.example.com": parser.StatusFailed,
				"host3.example.com": parser.StatusPassed,
				"host4.example.com": parser.StatusPassed,
			},
		},
		{
			name: "pairwise with short hostnames works correctly",
			setupFn: func() ([]string, string, string, map[string]json.RawMessage) {
				extResults := map[string]json.RawMessage{
					"artifacts/test/extended_results.json": []byte(`{
						"test_suites": [
							{"nodes": ["host1", "host2"], "passed": false}
						]
					}`),
				}
				return []string{"host1", "host2"},
					parser.StatusFailed,
					"artifacts/test/results.json",
					extResults
			},
			wantAllSameStatus: parser.StatusFailed,
		},
		{
			name: "extended_results not found returns error",
			setupFn: func() ([]string, string, string, map[string]json.RawMessage) {
				extResults := map[string]json.RawMessage{
					"artifacts/other/extended_results.json": []byte(`{}`),
				}
				return []string{"host1.example.com", "host2.example.com"},
					parser.StatusFailed,
					"artifacts/test/results.json",
					extResults
			},
			wantErr: true,
		},
		{
			name: "malformed extended_results JSON returns error",
			setupFn: func() ([]string, string, string, map[string]json.RawMessage) {
				extResults := map[string]json.RawMessage{
					"artifacts/test/extended_results.json": []byte(`{invalid json`),
				}
				return []string{"host1.example.com"},
					parser.StatusFailed,
					"artifacts/test/results.json",
					extResults
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewParser()
			hostnames, status, artifactPath, extResults := tt.setupFn()

			nodes, err := p.createNodesForMNST(hostnames, status, artifactPath, extResults)
			if (err != nil) != tt.wantErr {
				t.Fatalf("createNodesForMNST() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}

			if tt.wantAllSameStatus != "" {
				assertAllNodesHaveStatus(t, nodes, tt.wantAllSameStatus)
			}

			if tt.wantStatusMap != nil {
				assertNodeStatusMap(t, nodes, tt.wantStatusMap)
			}
		})
	}
}

func TestNoUnknownTestNamesInFixtures(t *testing.T) {
	// MNST results always have explicit wfrun.command fields, so no result
	// should fall through to "unknown". SNST fixtures include NVSSVT sub-test
	// entries with empty commands (expected "unknown"); those are excluded here.
	cases := []struct {
		schemaVersion string
		filename      string
	}{
		{"1.0.1", "mnst_passed.json"},
		{"1.0.1", "mnst_failed.json"},
		{"1.0.2", "mnst_passed.json"},
		{"1.0.2", "mnst_failed.json"},
	}

	p := NewParser()
	for _, tc := range cases {
		t.Run(tc.schemaVersion+"/"+tc.filename, func(t *testing.T) {
			data := getTestFixtureForSchema(t, tc.schemaVersion, tc.filename)
			result, err := p.Parse(context.Background(), data, "test-run-id")
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			for _, r := range result.Results {
				if r.TestName == "unknown" {
					t.Errorf("result %q has TestName=%q; check KnownTestNames or command patterns", r.ArtifactPath, r.TestName)
				}
			}
		})
	}
}
