// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v2

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser/internal/fixtures"
)

func TestParser_Parse_SNSTPass(t *testing.T) {
	data := fixtures.LoadFixture(t, "validation/schemas/2.0.0/examples/snst/single_node_pass.json")

	p := NewParser()
	result, err := p.Parse(context.Background(), data, "test-run-snst-pass")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if result == nil {
		t.Fatal("Parse() returned nil result")
	}
	if result.Summary == nil {
		t.Fatal("Parse() returned nil Summary")
	}

	// Verify summary
	if result.Summary.RunID != "test-run-snst-pass" {
		t.Errorf("Summary.RunID = %v, want test-run-snst-pass", result.Summary.RunID)
	}
	if result.Summary.TestType != "SNST" {
		t.Errorf("Summary.TestType = %v, want SNST", result.Summary.TestType)
	}
	if result.Summary.SchemaVersion != "2.0.0" {
		t.Errorf("Summary.SchemaVersion = %v, want 2.0.0", result.Summary.SchemaVersion)
	}
	if !result.Summary.OverallPassed {
		t.Error("Summary.OverallPassed = false, want true for passed test")
	}
	if result.Summary.TotalTests != 14 {
		t.Errorf("Summary.TotalTests = %d, want 14", result.Summary.TotalTests)
	}
	if result.Summary.PassedTests != 14 {
		t.Errorf("Summary.PassedTests = %d, want 14", result.Summary.PassedTests)
	}
	if result.Summary.FailedTests != 0 {
		t.Errorf("Summary.FailedTests = %d, want 0", result.Summary.FailedTests)
	}

	// Verify test results exist
	if len(result.Results) == 0 {
		t.Error("Results is empty, want at least one test result")
	}

	// Verify all tests are passed
	for i, test := range result.Results {
		if test.Status != parser.StatusPassed {
			t.Errorf("Result[%d].Status = %v, want %s", i, test.Status, parser.StatusPassed)
		}
		if test.TestName == "" {
			t.Errorf("Result[%d].TestName is empty", i)
		}
		if test.ArtifactPath != "" {
			t.Errorf("Result[%d].ArtifactPath = %q, want empty (v2 has no per-test artifact paths)", i, test.ArtifactPath)
		}
		if len(test.Nodes) == 0 {
			t.Errorf("Result[%d].Nodes is empty, want at least one node", i)
		}
	}

	// fixture has 8 tests with metrics totaling 60 metrics across all tests
	var totalMetrics int
	for _, test := range result.Results {
		totalMetrics += len(test.Metrics)
	}
	if totalMetrics != 60 {
		t.Errorf("totalMetrics = %d, want 60", totalMetrics)
	}

	// Spot-check a known metric: nvssvt_dgemm has DGEMM Socket 1 in GFLOPS
	var dgemm *parser.ParsedTest
	for _, test := range result.Results {
		if test.TestName == "nvssvt_dgemm" {
			dgemm = test
			break
		}
	}
	if dgemm == nil {
		t.Fatal("test nvssvt_dgemm not found in results")
	}
	if len(dgemm.Metrics) == 0 {
		t.Fatal("nvssvt_dgemm has no metrics, want at least 1")
	}
	var dgemmMetric *parser.ParsedMetric
	for i := range dgemm.Metrics {
		if dgemm.Metrics[i].MetricName == "DGEMM Socket 1" {
			dgemmMetric = &dgemm.Metrics[i]
			break
		}
	}
	if dgemmMetric == nil {
		t.Fatal("metric DGEMM Socket 1 not found on nvssvt_dgemm")
	}
	if dgemmMetric.Unit == nil || *dgemmMetric.Unit != "GFLOPS" {
		t.Errorf("DGEMM Socket 1 Unit = %v, want GFLOPS", dgemmMetric.Unit)
	}
	if dgemmMetric.ValueType != "number" {
		t.Errorf("DGEMM Socket 1 ValueType = %q, want number", dgemmMetric.ValueType)
	}
	if dgemmMetric.Hostname != nil {
		t.Errorf("DGEMM Socket 1 Hostname = %v, want nil (test-level metric)", *dgemmMetric.Hostname)
	}
	// Synthetic value 90.5, absolute tolerance 25 from expected 100 → threshold [75, 125]
	if dgemmMetric.ThresholdMin == nil || *dgemmMetric.ThresholdMin != 75 {
		t.Errorf("DGEMM Socket 1 ThresholdMin = %v, want 75", dgemmMetric.ThresholdMin)
	}
	if dgemmMetric.ThresholdMax == nil || *dgemmMetric.ThresholdMax != 125 {
		t.Errorf("DGEMM Socket 1 ThresholdMax = %v, want 125", dgemmMetric.ThresholdMax)
	}
	if dgemmMetric.ValueDelta == nil || *dgemmMetric.ValueDelta != 15.5 {
		t.Errorf("DGEMM Socket 1 ValueDelta = %v, want 15.5", dgemmMetric.ValueDelta)
	}
	if dgemmMetric.ValueNumeric == nil || *dgemmMetric.ValueNumeric != 90.5 {
		t.Errorf("DGEMM Socket 1 ValueNumeric = %v, want 90.5", dgemmMetric.ValueNumeric)
	}
	if dgemmMetric.ExpectedValue == nil || *dgemmMetric.ExpectedValue != 100 {
		t.Errorf("DGEMM Socket 1 ExpectedValue = %v, want 100", dgemmMetric.ExpectedValue)
	}
	if dgemmMetric.Passed == nil || !*dgemmMetric.Passed {
		t.Errorf("DGEMM Socket 1 Passed = %v, want true", dgemmMetric.Passed)
	}
}

func TestParser_Parse_SNSTFail(t *testing.T) {
	data := fixtures.LoadFixture(t, "validation/schemas/2.0.0/examples/snst/single_node_fail.json")

	p := NewParser()
	result, err := p.Parse(context.Background(), data, "test-run-snst-fail")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if result == nil {
		t.Fatal("Parse() returned nil result")
	}

	// Verify summary
	if result.Summary.TestType != "SNST" {
		t.Errorf("Summary.TestType = %v, want SNST", result.Summary.TestType)
	}
	if result.Summary.OverallPassed {
		t.Error("Summary.OverallPassed = true, want false for failed test")
	}
	if result.Summary.FailedTests <= 0 {
		t.Errorf("Summary.FailedTests = %d, want > 0", result.Summary.FailedTests)
	}

	// Verify failures are extracted
	hasFailures := false
	for _, test := range result.Results {
		if test.Status == parser.StatusFailed {
			if len(test.Failures) == 0 {
				t.Error("Failed test has no failures extracted")
			}
			hasFailures = true
		}
	}
	if !hasFailures {
		t.Error("No failed tests found, want at least one")
	}
}

func TestParser_Parse_MNSTPass(t *testing.T) {
	data := fixtures.LoadFixture(t, "validation/schemas/2.0.0/examples/mnst/multi_node_pass.json")

	p := NewParser()
	result, err := p.Parse(context.Background(), data, "test-run-mnst-pass")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if result.Summary.TestType != "MNST" {
		t.Errorf("Summary.TestType = %v, want MNST", result.Summary.TestType)
	}
	if !result.Summary.OverallPassed {
		t.Error("Summary.OverallPassed = false, want true")
	}
	if result.Summary.PassedTests <= 0 {
		t.Errorf("Summary.PassedTests = %d, want > 0", result.Summary.PassedTests)
	}

	// Verify multi-node participation
	for i, test := range result.Results {
		if test.Status == parser.StatusPassed {
			if len(test.Nodes) == 0 {
				t.Errorf("Result[%d] has no nodes, want at least one", i)
			}
		}
	}
}

func TestParser_Parse_MNSTFail(t *testing.T) {
	data := fixtures.LoadFixture(t, "validation/schemas/2.0.0/examples/mnst/multi_node_network_failure.json")

	p := NewParser()
	result, err := p.Parse(context.Background(), data, "test-run-mnst-fail")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if result.Summary.TestType != "MNST" {
		t.Errorf("Summary.TestType = %v, want MNST", result.Summary.TestType)
	}
	if result.Summary.OverallPassed {
		t.Error("Summary.OverallPassed = true, want false")
	}
	if result.Summary.FailedTests <= 0 {
		t.Errorf("Summary.FailedTests = %d, want > 0", result.Summary.FailedTests)
	}

	// Every per-host entry this producer emits is a pair descriptor or the collective marker,
	// so no test carries a usable breakdown and all of them resolve to the environment hosts.
	const environmentHosts = 18
	for _, test := range result.Results {
		if len(test.Nodes) != environmentHosts {
			t.Errorf("test %q nodes = %d, want %d", test.TestName, len(test.Nodes), environmentHosts)
		}
		for _, node := range test.Nodes {
			if strings.Contains(node.Hostname, "→") || node.Hostname == "*" {
				t.Errorf("test %q node hostname = %q, want a host of the environment", test.TestName, node.Hostname)
			}
		}
		if test.Status == parser.StatusFailed && len(test.Failures) == 0 {
			t.Errorf("test %q failed with no failures extracted", test.TestName)
		}
	}
}

func TestParser_Parse_MRSTFiltering(t *testing.T) {
	data := fixtures.LoadFixture(t, "validation/schemas/2.0.0/examples/mrst/multi_rack_with_filtering.json")

	p := NewParser()
	result, err := p.Parse(context.Background(), data, "test-run-mrst")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if result.Summary.TestType != "MRST" {
		t.Errorf("Summary.TestType = %v, want MRST", result.Summary.TestType)
	}

	if len(result.Results) == 0 {
		t.Error("Results is empty, want at least one test result")
	}

	// nil HostStatus maps to Unknown in DB — MRST nodes must always carry an explicit status.
	for i, test := range result.Results {
		if len(test.Nodes) == 0 {
			t.Errorf("Result[%d] has no nodes, want at least one", i)
			continue
		}
		for j, node := range test.Nodes {
			if node.HostStatus == nil {
				t.Errorf("Result[%d].Nodes[%d] HostStatus = nil, want %q", i, j, test.Status)
			} else if *node.HostStatus != test.Status {
				t.Errorf("Result[%d].Nodes[%d] HostStatus = %q, want %q", i, j, *node.HostStatus, test.Status)
			}
		}
	}
}

func TestParser_Parse_WLSTPass(t *testing.T) {
	data := fixtures.LoadFixture(t, "validation/schemas/2.0.0/examples/wlst/workload_pass.json")

	p := NewParser()
	result, err := p.Parse(context.Background(), data, "test-run-wlst-pass")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if result == nil {
		t.Fatal("Parse() returned nil result")
	}
	if result.Summary == nil {
		t.Fatal("Parse() returned nil Summary")
	}

	// Verify summary
	if result.Summary.RunID != "test-run-wlst-pass" {
		t.Errorf("Summary.RunID = %v, want test-run-wlst-pass", result.Summary.RunID)
	}
	if result.Summary.TestType != "WLST" {
		t.Errorf("Summary.TestType = %v, want WLST", result.Summary.TestType)
	}
	if result.Summary.SchemaVersion != "2.0.0" {
		t.Errorf("Summary.SchemaVersion = %v, want 2.0.0", result.Summary.SchemaVersion)
	}
	if !result.Summary.OverallPassed {
		t.Error("Summary.OverallPassed = false, want true for passed test")
	}
	if result.Summary.TotalTests != 3 {
		t.Errorf("Summary.TotalTests = %d, want 3", result.Summary.TotalTests)
	}
	if result.Summary.PassedTests != 3 {
		t.Errorf("Summary.PassedTests = %d, want 3", result.Summary.PassedTests)
	}
	if result.Summary.FailedTests != 0 {
		t.Errorf("Summary.FailedTests = %d, want 0", result.Summary.FailedTests)
	}

	// Verify results array
	if len(result.Results) != 3 {
		t.Fatalf("len(Results) = %d, want 3", len(result.Results))
	}

	// Verify each test has expected fields
	expectedTests := map[string]string{
		"Node_Scheduling_Validation": parser.StatusPassed,
		"Multi-Node_NCCL":            parser.StatusPassed,
		"NodeGroupValidator":         parser.StatusPassed,
	}

	for _, test := range result.Results {
		if test.TestName == "" {
			t.Error("Test has empty TestName")
		}
		if test.Status == "" {
			t.Errorf("Test %s has empty Status", test.TestName)
		}
		if expectedStatus, ok := expectedTests[test.TestName]; ok {
			if test.Status != expectedStatus {
				t.Errorf("Test %s has Status = %s, want %s", test.TestName, test.Status, expectedStatus)
			}
		}
		// nil HostStatus maps to Unknown in DB — WLST nodes must always carry an explicit status.
		for j, node := range test.Nodes {
			if node.HostStatus == nil {
				t.Errorf("Test %s Nodes[%d].HostStatus = nil, want %q", test.TestName, j, test.Status)
			} else if *node.HostStatus != test.Status {
				t.Errorf("Test %s Nodes[%d].HostStatus = %q, want %q", test.TestName, j, *node.HostStatus, test.Status)
			}
		}
	}
}

func TestParser_Parse_WLSTFail(t *testing.T) {
	data := fixtures.LoadFixture(t, "validation/schemas/2.0.0/examples/wlst/workload_fail.json")

	p := NewParser()
	result, err := p.Parse(context.Background(), data, "test-run-wlst-fail")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if result == nil {
		t.Fatal("Parse() returned nil result")
	}
	if result.Summary == nil {
		t.Fatal("Parse() returned nil Summary")
	}

	// Verify summary
	if result.Summary.RunID != "test-run-wlst-fail" {
		t.Errorf("Summary.RunID = %v, want test-run-wlst-fail", result.Summary.RunID)
	}
	if result.Summary.TestType != "WLST" {
		t.Errorf("Summary.TestType = %v, want WLST", result.Summary.TestType)
	}
	if result.Summary.SchemaVersion != "2.0.0" {
		t.Errorf("Summary.SchemaVersion = %v, want 2.0.0", result.Summary.SchemaVersion)
	}
	if result.Summary.OverallPassed {
		t.Error("Summary.OverallPassed = true, want false for failed test")
	}
	if result.Summary.TotalTests != 3 {
		t.Errorf("Summary.TotalTests = %d, want 3", result.Summary.TotalTests)
	}
	if result.Summary.PassedTests != 1 {
		t.Errorf("Summary.PassedTests = %d, want 1", result.Summary.PassedTests)
	}
	if result.Summary.FailedTests != 2 {
		t.Errorf("Summary.FailedTests = %d, want 2", result.Summary.FailedTests)
	}

	// Verify results array
	if len(result.Results) != 3 {
		t.Fatalf("len(Results) = %d, want 3", len(result.Results))
	}

	// Verify each test has expected status
	expectedTests := map[string]string{
		"Node_Scheduling_Validation": parser.StatusPassed,
		"Multi-Node_NCCL":            parser.StatusFailed,
		"NodeGroupValidator":         parser.StatusFailed,
	}

	for _, test := range result.Results {
		if test.TestName == "" {
			t.Error("Test has empty TestName")
		}
		if test.Status == "" {
			t.Errorf("Test %s has empty Status", test.TestName)
		}
		if expectedStatus, ok := expectedTests[test.TestName]; ok {
			if test.Status != expectedStatus {
				t.Errorf("Test %s has Status = %s, want %s", test.TestName, test.Status, expectedStatus)
			}
		}
		// nil HostStatus maps to Unknown in DB — WLST nodes must always carry an explicit status.
		for j, node := range test.Nodes {
			if node.HostStatus == nil {
				t.Errorf("Test %s Nodes[%d].HostStatus = nil, want %q", test.TestName, j, test.Status)
			} else if *node.HostStatus != test.Status {
				t.Errorf("Test %s Nodes[%d].HostStatus = %q, want %q", test.TestName, j, *node.HostStatus, test.Status)
			}
		}
	}

	// Verify that Multi-Node_NCCL has a failure message
	for _, test := range result.Results {
		if test.TestName == "Multi-Node_NCCL" && len(test.Failures) == 0 {
			t.Error("Multi-Node_NCCL test should have failure information")
		}
	}
}

func TestParser_Parse_InvalidSchemaVersion(t *testing.T) {
	data := []byte(`{
		"schema_version": "1.0.1",
		"test_id": "test-123",
		"cluster_id": "cluster-1",
		"test_type": "SNST",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "node1"}]},
		"results": {"tests": []}
	}`)

	p := NewParser()
	_, err := p.Parse(context.Background(), data, "test-run")

	if err == nil {
		t.Fatal("Parse() error = nil, want error for invalid schema version")
	}
	if !strings.Contains(err.Error(), "expected schema_version 2.x") {
		t.Errorf("Parse() error = %v, want error containing 'expected schema_version 2.x'", err)
	}
}

func TestParser_Parse_SchemaVersion210(t *testing.T) {
	// Verify that 2.1.0 is accepted (parser should accept all 2.x)
	data := []byte(`{
		"schema_version": "2.1.0",
		"test_id": "test-210",
		"cluster_id": "cluster-1",
		"test_type": "SNST",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "node1"}]},
		"results": {
			"tests": [
				{
					"test_name": "test1",
					"status": "PASS"
				}
			]
		}
	}`)

	p := NewParser()
	result, err := p.Parse(context.Background(), data, "test-run-201")
	if err != nil {
		t.Fatalf("Parse() error = %v, want nil (2.1.0 should be accepted)", err)
	}

	if result.Summary.SchemaVersion != "2.1.0" {
		t.Errorf("Summary.SchemaVersion = %v, want 2.1.0", result.Summary.SchemaVersion)
	}
}

func TestParser_Parse_CollectivePerHostFallsThroughToEnvironment(t *testing.T) {
	// Tier 1 falls through when no per-host entry names an environment host; see extractNodes.
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "test-collective",
		"test_type": "MNST",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 2, "hosts_tested": 2},
		"environment": {"hosts": [{"hostname": "node1"}, {"hostname": "node2"}]},
		"results": {
			"tests": [{
				"test_name": "multinode_network_nvl",
				"status": "PASS",
				"per_host_results": [
					{"hostname": "*", "status": "PASS"}
				]
			}]
		}
	}`)

	p := NewParser()
	result, err := p.Parse(context.Background(), data, "test-run-collective")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(result.Results) != 1 {
		t.Fatalf("Parse() tests = %d, want 1", len(result.Results))
	}
	nodes := result.Results[0].Nodes
	if len(nodes) != 2 {
		t.Fatalf("nodes = %d, want 2 (the environment hosts); got %+v", len(nodes), nodes)
	}
	for _, n := range nodes {
		if n.Hostname == "*" {
			t.Errorf(`"*" is a collective marker, not a hostname; got %+v`, nodes)
		}
		if n.HostStatus == nil || *n.HostStatus != parser.StatusPassed {
			t.Errorf("node %q status = %v, want PASSED", n.Hostname, n.HostStatus)
		}
	}
}

func TestParser_Parse_ExtensionsPassthrough(t *testing.T) {
	extensions := `{"healthcheck": {"host": "node1", "checks": [{"name": "gpu_inventory", "status": "pass"}]}}`
	data := []byte(fmt.Sprintf(`{
		"schema_version": "2.0.0",
		"test_id": "test-ext",
		"test_type": "SNST",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "node1"}]},
		"results": {"tests": [{"test_name": "test1", "status": "PASS"}]},
		"extensions": %s
	}`, extensions))

	p := NewParser()
	result, err := p.Parse(context.Background(), data, "test-run-ext")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	var got, want any
	if err := json.Unmarshal(result.Summary.Extensions, &got); err != nil {
		t.Fatalf("Summary.Extensions is not valid JSON (%q): %v", result.Summary.Extensions, err)
	}
	if err := json.Unmarshal([]byte(extensions), &want); err != nil {
		t.Fatalf("failed to unmarshal expected extensions: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Summary.Extensions = %s, want %s", result.Summary.Extensions, extensions)
	}
}

func TestParser_Parse_ExtensionsAbsentOrNull(t *testing.T) {
	tests := []struct {
		name            string
		extensionsField string
	}{
		{name: "absent", extensionsField: ""},
		{name: "null", extensionsField: `"extensions": null,`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := []byte(fmt.Sprintf(`{
				"schema_version": "2.0.0",
				"test_id": "test-no-ext",
				"test_type": "SNST",
				"timestamp": "2025-01-15T10:00:00Z",
				%s
				"result_summary": {"overall_status": "PASS"},
				"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
				"environment": {"hosts": [{"hostname": "node1"}]},
				"results": {"tests": [{"test_name": "test1", "status": "PASS"}]}
			}`, tt.extensionsField))

			p := NewParser()
			result, err := p.Parse(context.Background(), data, "test-run-no-ext")
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			if result.Summary.Extensions != nil {
				t.Errorf("Summary.Extensions = %q, want nil", result.Summary.Extensions)
			}
		})
	}
}

func TestParser_Parse_InvalidJSON(t *testing.T) {
	data := []byte(`{invalid json}`)

	p := NewParser()
	_, err := p.Parse(context.Background(), data, "test-run")

	if err == nil {
		t.Fatal("Parse() error = nil, want error for invalid JSON")
	}
	if !strings.Contains(err.Error(), "failed to unmarshal JSON") {
		t.Errorf("Parse() error = %v, want error containing 'failed to unmarshal JSON'", err)
	}
}

func TestParser_Parse_SkippedTests(t *testing.T) {
	// Test that SKIPPED status is properly counted
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "test-skip-123",
		"cluster_id": "cluster-1",
		"test_type": "SNST",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "node1"}]},
		"results": {
			"tests": [
				{
					"test_name": "test1",
					"status": "PASS"
				},
				{
					"test_name": "test2",
					"status": "SKIPPED",
					"message": "Test skipped due to condition"
				}
			]
		}
	}`)

	p := NewParser()
	result, err := p.Parse(context.Background(), data, "test-run-skip")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if result.Summary.TotalTests != 2 {
		t.Errorf("Summary.TotalTests = %d, want 2", result.Summary.TotalTests)
	}
	if result.Summary.PassedTests != 1 {
		t.Errorf("Summary.PassedTests = %d, want 1", result.Summary.PassedTests)
	}
	if result.Summary.FailedTests != 0 {
		t.Errorf("Summary.FailedTests = %d, want 0", result.Summary.FailedTests)
	}
	if result.Summary.SkippedTests != 1 {
		t.Errorf("Summary.SkippedTests = %d, want 1", result.Summary.SkippedTests)
	}

	// Verify skipped test has proper status
	var skippedTest *parser.ParsedTest
	for _, test := range result.Results {
		if test.TestName == "test2" {
			skippedTest = test
			break
		}
	}
	if skippedTest == nil {
		t.Fatal("Failed to find skipped test")
	}
	if skippedTest.Status != parser.StatusSkipped {
		t.Errorf("Skipped test Status = %v, want %v", skippedTest.Status, parser.StatusSkipped)
	}
}

func TestParser_Parse_EmptyTimestamp(t *testing.T) {
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "test-123",
		"cluster_id": "cluster-1",
		"test_type": "SNST",
		"timestamp": "",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "node1"}]},
		"results": {"tests": [{"test_name": "test1", "status": "PASS"}]}
	}`)

	p := NewParser()
	_, err := p.Parse(context.Background(), data, "test-run")
	if err == nil {
		t.Fatal("Parse() expected error for empty timestamp, got nil")
	}
	if !strings.Contains(err.Error(), "timestamp") {
		t.Errorf("Parse() error = %v, want error containing 'timestamp'", err)
	}
}

func TestParser_Parse_EmptyOverallStatus(t *testing.T) {
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "test-123",
		"cluster_id": "cluster-1",
		"test_type": "SNST",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": ""},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "node1"}]},
		"results": {"tests": [{"test_name": "test1", "status": "PASS"}]}
	}`)

	p := NewParser()
	_, err := p.Parse(context.Background(), data, "test-run")
	if err == nil {
		t.Fatal("Parse() expected error for empty overall_status, got nil")
	}
	if !strings.Contains(err.Error(), "overall_status") {
		t.Errorf("Parse() error = %v, want error containing 'overall_status'", err)
	}
}

func TestParser_Parse_ZeroHosts(t *testing.T) {
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "test-123",
		"cluster_id": "cluster-1",
		"test_type": "SNST",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 0, "hosts_tested": 0},
		"environment": {"hosts": []},
		"results": {"tests": [{"test_name": "test1", "status": "PASS"}]}
	}`)

	p := NewParser()
	_, err := p.Parse(context.Background(), data, "test-run")
	if err == nil {
		t.Fatal("Parse() expected error for zero hosts, got nil")
	}
	if !strings.Contains(err.Error(), "no hosts") {
		t.Errorf("Parse() error = %v, want error containing 'no hosts'", err)
	}
}

func TestParser_Parse_ZeroTests(t *testing.T) {
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "test-123",
		"cluster_id": "cluster-1",
		"test_type": "SNST",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "node1"}]},
		"results": {"tests": []}
	}`)

	p := NewParser()
	_, err := p.Parse(context.Background(), data, "test-run")
	if err == nil {
		t.Fatal("Parse() expected error for zero tests, got nil")
	}
	if !strings.Contains(err.Error(), "no tests") {
		t.Errorf("Parse() error = %v, want error containing 'no tests'", err)
	}
}

func TestParser_Parse_EmptyTestName(t *testing.T) {
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "test-123",
		"cluster_id": "cluster-1",
		"test_type": "SNST",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "node1"}]},
		"results": {"tests": [{"test_name": "", "status": "PASS"}]}
	}`)

	p := NewParser()
	_, err := p.Parse(context.Background(), data, "test-run")
	if err == nil {
		t.Fatal("Parse() expected error for empty test_name, got nil")
	}
	if !strings.Contains(err.Error(), "test_name") {
		t.Errorf("Parse() error = %v, want error containing 'test_name'", err)
	}
}

func TestParser_Parse_EmptyTestStatus(t *testing.T) {
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "test-123",
		"cluster_id": "cluster-1",
		"test_type": "SNST",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "node1"}]},
		"results": {"tests": [{"test_name": "test1", "status": ""}]}
	}`)

	p := NewParser()
	_, err := p.Parse(context.Background(), data, "test-run")
	if err == nil {
		t.Fatal("Parse() expected error for empty test status, got nil")
	}
	if !strings.Contains(err.Error(), "status") {
		t.Errorf("Parse() error = %v, want error containing 'status'", err)
	}
}

func TestParser_Parse_EmptyPerHostStatus(t *testing.T) {
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "test-123",
		"cluster_id": "cluster-1",
		"test_type": "MNST",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 2, "hosts_tested": 2},
		"environment": {"hosts": [{"hostname": "node1"}, {"hostname": "node2"}]},
		"results": {
			"tests": [{
				"test_name": "test1",
				"status": "FAIL",
				"per_host_results": [
					{"hostname": "node1", "status": "PASS"},
					{"hostname": "node2", "status": ""}
				]
			}]
		}
	}`)

	p := NewParser()
	_, err := p.Parse(context.Background(), data, "test-run")
	if err == nil {
		t.Fatal("Parse() expected error for empty per-host status, got nil")
	}
	if !strings.Contains(err.Error(), "status") {
		t.Errorf("Parse() error = %v, want error containing 'status'", err)
	}
}

func TestParser_Parse_EmptyHostnameInPerHostResults(t *testing.T) {
	// Empty hostname in per_host_results is rejected at validation — a node without an identity
	// cannot be meaningfully stored or correlated with environment.hosts.
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "test-123",
		"cluster_id": "cluster-1",
		"test_type": "MNST",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": "FAIL"},
		"execution_summary": {"hosts_targeted": 2, "hosts_tested": 2},
		"environment": {"hosts": [{"hostname": "node1"}, {"hostname": "node2"}]},
		"results": {
			"tests": [{
				"test_name": "test1",
				"status": "FAIL",
				"per_host_results": [
					{"hostname": "", "status": "FAIL", "message": "bad host"},
					{"hostname": "node2", "status": "FAIL", "message": "real failure"}
				]
			}]
		}
	}`)

	p := NewParser()
	_, err := p.Parse(context.Background(), data, "test-run")
	if err == nil {
		t.Fatal("Parse() expected error for empty per-host hostname, got nil")
	}
	if !strings.Contains(err.Error(), "hostname") {
		t.Errorf("Parse() error = %v, want error mentioning 'hostname'", err)
	}
}

func TestParser_Parse_InvalidTestType(t *testing.T) {
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "test-123",
		"cluster_id": "cluster-1",
		"test_type": "INVALID_TYPE",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "node1"}]},
		"results": {"tests": [{"test_name": "test1", "status": "PASS"}]}
	}`)

	p := NewParser()
	_, err := p.Parse(context.Background(), data, "test-run")
	if err == nil {
		t.Fatal("Parse() expected error for invalid test_type, got nil")
	}
	if !strings.Contains(err.Error(), "invalid test_type") {
		t.Errorf("Parse() error = %v, want error containing 'invalid test_type'", err)
	}
	if !strings.Contains(err.Error(), "INVALID_TYPE") {
		t.Errorf("Parse() error = %v, want error containing 'INVALID_TYPE'", err)
	}
}

func TestParse_DeeplyNestedSubtests(t *testing.T) {
	// Test 3+ levels of subtest nesting
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "test-nested-123",
		"cluster_id": "cluster-1",
		"test_type": "SNST",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "node1"}]},
		"results": {
			"tests": [{
				"test_name": "level1",
				"status": "PASS",
				"subtests": [{
					"test_name": "level2",
					"status": "PASS",
					"subtests": [{
						"test_name": "level3",
						"status": "PASS",
						"subtests": [{
							"test_name": "level4",
							"status": "PASS"
						}]
					}]
				}]
			}]
		}
	}`)

	p := NewParser()
	result, err := p.Parse(context.Background(), data, "test-run-nested")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	// All subtests should be flattened into separate ParsedTest entries
	if len(result.Results) != 4 {
		t.Errorf("Results count = %d, want 4 (all nested tests flattened)", len(result.Results))
	}

	// Verify all test names are present
	testNames := make(map[string]bool)
	for _, test := range result.Results {
		testNames[test.TestName] = true
	}

	expectedNames := []string{"level1", "level2", "level3", "level4"}
	for _, name := range expectedNames {
		if !testNames[name] {
			t.Errorf("Missing test name %q in results", name)
		}
	}

	// Verify all are passed
	for _, test := range result.Results {
		if test.Status != parser.StatusPassed {
			t.Errorf("Test %q status = %v, want %v", test.TestName, test.Status, parser.StatusPassed)
		}
	}
}

func TestParser_Parse_SubtestDepthLimitExceeded(t *testing.T) {
	// Build a JSON payload with maxSubtestDepth+2 nesting levels to trigger the depth guard.
	// Each level wraps the previous in a subtests array.
	innermost := `{"test_name": "deepest", "status": "PASS"}`
	nested := innermost
	for i := 0; i < maxSubtestDepth+1; i++ {
		nested = fmt.Sprintf(`{"test_name": "level%d", "status": "PASS", "subtests": [%s]}`, i, nested)
	}
	data := []byte(fmt.Sprintf(`{
		"schema_version": "2.0.0",
		"test_id": "test-deep-123",
		"cluster_id": "cluster-1",
		"test_type": "SNST",
		"timestamp": "2025-01-15T10:00:00Z",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "node1"}]},
		"results": {"tests": [%s]}
	}`, nested))

	p := NewParser()
	_, err := p.Parse(context.Background(), data, "test-run-deep")
	if err == nil {
		t.Fatal("Parse() expected error for depth-exceeded nesting, got nil")
	}
	if !strings.Contains(err.Error(), "nesting exceeds maximum depth") {
		t.Errorf("Parse() error = %v, want error containing 'nesting exceeds maximum depth'", err)
	}
}

func TestParser_Parse_OccurredAt(t *testing.T) {
	// Test with end_time: metrics should get the test's end_time.
	// Test without end_time: metrics should fall back to root timestamp.
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "test-occurred-at",
		"cluster_id": "cluster-1",
		"test_type": "SNST",
		"timestamp": "2025-06-01T10:00:00Z",
		"result_summary": {"overall_status": "PASS"},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "node1"}]},
		"results": {"tests": [
			{
				"test_name": "with_end_time",
				"status": "PASS",
				"end_time": "2025-06-01T10:05:00Z",
				"metrics": [{"name": "m1", "value": 1.0, "unit": "x"}]
			},
			{
				"test_name": "without_end_time",
				"status": "PASS",
				"metrics": [{"name": "m2", "value": 2.0, "unit": "x"}]
			}
		]}
	}`)

	p := NewParser()
	result, err := p.Parse(context.Background(), data, "run-occurred-at")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	rootTimestamp, _ := parseTimestamp("2025-06-01T10:00:00Z")
	endTimestamp, _ := parseTimestamp("2025-06-01T10:05:00Z")

	for _, test := range result.Results {
		if len(test.Metrics) != 1 {
			t.Fatalf("test %q: metric count = %d, want 1", test.TestName, len(test.Metrics))
		}
		m := test.Metrics[0]
		if m.OccurredAt == nil {
			t.Fatalf("test %q: OccurredAt is nil, want non-nil", test.TestName)
		}
		switch test.TestName {
		case "with_end_time":
			if !m.OccurredAt.Equal(endTimestamp) {
				t.Errorf("test %q: OccurredAt = %v, want %v (end_time)", test.TestName, *m.OccurredAt, endTimestamp)
			}
		case "without_end_time":
			if !m.OccurredAt.Equal(rootTimestamp) {
				t.Errorf("test %q: OccurredAt = %v, want %v (root timestamp fallback)", test.TestName, *m.OccurredAt, rootTimestamp)
			}
		}
	}
}

func TestParser_Parse_PerTestArtifactIDs(t *testing.T) {
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "t",
		"cluster_id": "c",
		"test_type": "WLST",
		"timestamp": "2026-01-23T01:00:00Z",
		"result_summary": {"overall_status": "PASS", "should_retry": false, "hosts_passed": 1, "hosts_failed": 0, "hosts_excluded": 0},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "h1"}]},
		"artifacts": [
			{"id": "a-1", "name": "log1.txt", "location": "/tmp/log1.txt"},
			{"id": "a-2", "name": "log2.txt", "location": "/tmp/log2.txt"}
		],
		"results": {"tests": [
			{"test_name": "T1", "status": "PASS", "artifact_ids": ["a-1", "a-2"]}
		]}
	}`)

	p := NewParser()
	got, err := p.Parse(context.Background(), data, "run-1")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(got.Results) != 1 {
		t.Fatalf("Results count = %d, want 1", len(got.Results))
	}
	want := []string{"a-1", "a-2"}
	if !reflect.DeepEqual(got.Results[0].ArtifactIDs, want) {
		t.Errorf("Results[0].ArtifactIDs = %v, want %v", got.Results[0].ArtifactIDs, want)
	}
	if len(got.Artifacts) != 2 {
		t.Errorf("run-level Artifacts count = %d, want 2", len(got.Artifacts))
	}
}

func TestParser_Parse_InlineTestArtifactsMerged(t *testing.T) {
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "t",
		"cluster_id": "c",
		"test_type": "WLST",
		"timestamp": "2026-01-23T01:00:00Z",
		"result_summary": {"overall_status": "PASS", "should_retry": false, "hosts_passed": 1, "hosts_failed": 0, "hosts_excluded": 0},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "h1"}]},
		"artifacts": [
			{"id": "top-1", "name": "top.txt", "location": "/tmp/top.txt"}
		],
		"results": {"tests": [
			{"test_name": "T1", "status": "PASS", "artifact_ids": ["top-1"],
			 "artifacts": [
				{"id": "inline-1", "name": "inline.log", "type": "log", "location": "/tmp/inline.log"}
			 ]}
		]}
	}`)

	p := NewParser()
	got, err := p.Parse(context.Background(), data, "run-1")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(got.Artifacts) != 2 {
		t.Fatalf("merged Artifacts = %d, want 2 (top-1 + inline-1)", len(got.Artifacts))
	}
	ids := []string{got.Artifacts[0].ArtifactID, got.Artifacts[1].ArtifactID}
	sort.Strings(ids)
	if !reflect.DeepEqual(ids, []string{"inline-1", "top-1"}) {
		t.Errorf("merged artifact IDs = %v, want [inline-1 top-1]", ids)
	}
	if !reflect.DeepEqual(got.Results[0].ArtifactIDs, []string{"top-1", "inline-1"}) {
		t.Errorf("ParsedTest.ArtifactIDs = %v, want [top-1 inline-1]", got.Results[0].ArtifactIDs)
	}
}

func TestParser_Parse_DuplicateArtifactIDsDeduped(t *testing.T) {
	// Same UUID appears in artifact_ids and inline artifacts, plus a
	// repeated entry inside artifact_ids itself. Downstream storage would
	// otherwise duplicate the result ID in screentest_run_artifacts.result_ids.
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "t",
		"cluster_id": "c",
		"test_type": "WLST",
		"timestamp": "2026-01-23T01:00:00Z",
		"result_summary": {"overall_status": "PASS", "should_retry": false, "hosts_passed": 1, "hosts_failed": 0, "hosts_excluded": 0},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "h1"}]},
		"artifacts": [
			{"id": "a-1", "name": "x", "location": "/x"}
		],
		"results": {"tests": [
			{"test_name": "T1", "status": "PASS",
			 "artifact_ids": ["a-1", "a-1"],
			 "artifacts": [
				{"id": "a-1", "name": "x", "type": "log"}
			 ]}
		]}
	}`)

	got, err := NewParser().Parse(context.Background(), data, "run-1")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if !reflect.DeepEqual(got.Results[0].ArtifactIDs, []string{"a-1"}) {
		t.Errorf("ParsedTest.ArtifactIDs = %v, want [a-1]", got.Results[0].ArtifactIDs)
	}
	if len(got.Artifacts) != 1 {
		t.Errorf("run-level Artifacts = %d, want 1", len(got.Artifacts))
	}
}

func TestParser_Parse_UnknownArtifactIDErrors(t *testing.T) {
	// Two distinct unknown refs across two tests; the parser should report
	// both in its error rather than returning on the first one.
	data := []byte(`{
		"schema_version": "2.0.0",
		"test_id": "t",
		"cluster_id": "c",
		"test_type": "WLST",
		"timestamp": "2026-01-23T01:00:00Z",
		"result_summary": {"overall_status": "PASS", "should_retry": false, "hosts_passed": 2, "hosts_failed": 0, "hosts_excluded": 0},
		"execution_summary": {"hosts_targeted": 1, "hosts_tested": 1},
		"environment": {"hosts": [{"hostname": "h1"}]},
		"artifacts": [{"id": "a-1", "name": "x", "location": "/x"}],
		"results": {"tests": [
			{"test_name": "T1", "status": "PASS", "artifact_ids": ["a-1", "ghost"]},
			{"test_name": "T2", "status": "PASS", "artifact_ids": ["phantom"]}
		]}
	}`)

	_, err := NewParser().Parse(context.Background(), data, "run-1")
	if err == nil {
		t.Fatal("Parse() error = nil, want error for unknown artifact_ids")
	}
	for _, want := range []string{"ghost", "phantom"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Parse() error = %v, want error mentioning %q", err, want)
		}
	}
}

func TestParser_Parse_SNSTFixture_NoArtifactLinkage(t *testing.T) {
	data := fixtures.LoadFixture(t, "validation/schemas/2.0.0/examples/snst/single_node_pass.json")

	got, err := NewParser().Parse(context.Background(), data, "run-snst")
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(got.Artifacts) != 0 {
		t.Errorf("SNST run-level Artifacts = %d, want 0", len(got.Artifacts))
	}
	for _, r := range got.Results {
		if len(r.ArtifactIDs) != 0 {
			t.Errorf("SNST test %q ArtifactIDs = %v, want empty", r.TestName, r.ArtifactIDs)
		}
	}
}
