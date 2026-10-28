// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v2

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
)

func TestNormalizeStatus(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"PASS maps to PASSED", StatusPass, parser.StatusPassed},
		{"FAIL maps to FAILED", StatusFail, parser.StatusFailed},
		{"ERROR maps to FAILED", StatusError, parser.StatusFailed},
		{"TIMEOUT maps to FAILED", StatusTimeout, parser.StatusFailed},
		{"ABORTED maps to FAILED", StatusAborted, parser.StatusFailed},
		{"SKIPPED maps to SKIPPED", StatusSkipped, parser.StatusSkipped},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := normalizeStatus(tt.input)
			if err != nil {
				t.Errorf("normalizeStatus(%q) unexpected error: %v", tt.input, err)
				return
			}
			if got != tt.want {
				t.Errorf("normalizeStatus(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}

	// Test error cases
	errorTests := []struct {
		name  string
		input string
	}{
		{"unknown status returns error", "UNKNOWN_STATUS"},
		{"empty status returns error", ""},
	}

	for _, tt := range errorTests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := normalizeStatus(tt.input)
			if err == nil {
				t.Errorf("normalizeStatus(%q) expected error, got nil", tt.input)
			}
			if !strings.Contains(err.Error(), tt.input) && tt.input != "" {
				t.Errorf("error should mention status value, got: %v", err)
			}
		})
	}
}

func TestParseTimestamp(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{"RFC3339", "2025-01-15T10:00:00Z", false},
		{"RFC3339 with timezone", "2025-01-15T10:00:00-08:00", false},
		{"RFC3339Nano", "2025-01-15T10:00:00.123456789Z", false},
		{"ISO 8601 basic", "2025-01-15T10:00:00", false},
		{"malformed", "not-a-timestamp", true},
		{"empty", "", true},
		{"partial", "2025-01-15", false}, // dateparse handles this
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseTimestamp(tt.input)
			if (err != nil) != tt.wantErr {
				t.Errorf("parseTimestamp(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
				return
			}
			if !tt.wantErr && got.IsZero() {
				t.Errorf("parseTimestamp(%q) returned zero time", tt.input)
			}
		})
	}
}

func TestExtractHostnames(t *testing.T) {
	tests := []struct {
		name  string
		input *RawResult
		want  []string
	}{
		{
			"single host",
			&RawResult{Environment: Environment{Hosts: []Host{{Hostname: "node1"}}}},
			[]string{"node1"},
		},
		{
			"multiple hosts",
			&RawResult{Environment: Environment{Hosts: []Host{{Hostname: "node1"}, {Hostname: "node2"}}}},
			[]string{"node1", "node2"},
		},
		{
			"no hosts",
			&RawResult{Environment: Environment{Hosts: []Host{}}},
			[]string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := extractHostnames(tt.input)
			if err != nil {
				t.Fatalf("extractHostnames() error = %v", err)
			}
			if len(got) != len(tt.want) {
				t.Errorf("extractHostnames() count = %d, want %d", len(got), len(tt.want))
				return
			}
			for i, hostname := range got {
				if hostname != tt.want[i] {
					t.Errorf("extractHostnames()[%d] = %v, want %v", i, hostname, tt.want[i])
				}
			}
		})
	}
}

func TestExtractHostnames_ErrorCases(t *testing.T) {
	if _, err := extractHostnames(nil); err == nil {
		t.Error("expected error for nil input, got nil")
	}
}

func TestValidateTestType(t *testing.T) {
	tests := []struct {
		name     string
		testType string
		want     string
		wantErr  bool
	}{
		{"SNST valid", "SNST", "SNST", false},
		{"MNST valid", "MNST", "MNST", false},
		{"MRST valid", "MRST", "MRST", false},
		{"WLST valid", "WLST", "WLST", false},
		{"invalid type", "INVALID", "", true},
		{"empty", "", "", true},
		{"lowercase", "snst", "", true},
		{"unknown", "NEWTYPE", "", true},
		{"UNKNOWN is v3-only", "UNKNOWN", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := &RawResult{TestType: tt.testType}
			got, err := validateTestType(raw)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateTestType() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if got != tt.want {
				t.Errorf("validateTestType() = %v, want %v", got, tt.want)
			}
			if tt.wantErr && err != nil && !strings.Contains(err.Error(), "invalid test_type") {
				t.Errorf("validateTestType() error = %v, want error containing 'invalid test_type'", err)
			}
			if tt.wantErr && err != nil && !strings.HasSuffix(err.Error(), "must be one of: SNST, MNST, MRST, WLST") {
				t.Errorf("validateTestType() error = %v, want it to list exactly the four v2 types", err)
			}
		})
	}
}

func TestExtractFailures_ErrorObjectFirst(t *testing.T) {
	// Error object takes precedence
	msg := "error message"
	details := "error details"
	test := &TestResult{
		TestName: "test1",
		Error: &testError{
			Category: "HARDWARE",
			Message:  msg,
			Details:  &details,
		},
		Message: strPtr("this should be ignored"),
	}

	failures, err := extractFailures(test)
	if err != nil {
		t.Fatalf("extractFailures() error = %v", err)
	}
	if len(failures) != 1 {
		t.Fatalf("extractFailures() count = %d, want 1", len(failures))
	}

	if failures[0].TestName != "test1" {
		t.Errorf("failure TestName = %v, want test1", failures[0].TestName)
	}
	if failures[0].TestStep != nil {
		t.Errorf("failure TestStep = %v, want nil", *failures[0].TestStep)
	}
	expected := msg + ": " + details
	if failures[0].ErrorMessage != expected {
		t.Errorf("failure ErrorMessage = %v, want %v", failures[0].ErrorMessage, expected)
	}
}

func TestExtractFailures_PerHostWhenNoError(t *testing.T) {
	// Per-host failures when no error object
	msg := "host failure message"
	test := &TestResult{
		TestName: "test1",
		PerHostResults: []PerHostResult{
			{Hostname: "node1", Status: "FAIL", Message: &msg},
			{Hostname: "node2", Status: "PASS"},
		},
		Message: strPtr("this should be ignored"),
	}

	failures, err := extractFailures(test)
	if err != nil {
		t.Fatalf("extractFailures() error = %v", err)
	}
	if len(failures) != 1 {
		t.Fatalf("extractFailures() count = %d, want 1", len(failures))
	}

	if failures[0].TestName != "test1" {
		t.Errorf("failure TestName = %v, want test1", failures[0].TestName)
	}
	if failures[0].TestStep == nil || *failures[0].TestStep != "host_node1" {
		t.Errorf("failure TestStep = %v, want host_node1", failures[0].TestStep)
	}
	if failures[0].ErrorMessage != msg {
		t.Errorf("failure ErrorMessage = %v, want %v", failures[0].ErrorMessage, msg)
	}
}

func TestExtractFailures_MessageFallback(t *testing.T) {
	// Message fallback when no error object or per-host failures
	msg := "test failed message"
	test := &TestResult{
		TestName: "test1",
		Message:  &msg,
	}

	failures, err := extractFailures(test)
	if err != nil {
		t.Fatalf("extractFailures() error = %v", err)
	}
	if len(failures) != 1 {
		t.Fatalf("extractFailures() count = %d, want 1", len(failures))
	}

	if failures[0].TestName != "test1" {
		t.Errorf("failure TestName = %v, want test1", failures[0].TestName)
	}
	if failures[0].TestStep != nil {
		t.Errorf("failure TestStep = %v, want nil", *failures[0].TestStep)
	}
	if failures[0].ErrorMessage != msg {
		t.Errorf("failure ErrorMessage = %v, want %v", failures[0].ErrorMessage, msg)
	}
}

func TestExtractFailures_EmptyHostnameSkipped(t *testing.T) {
	// Empty hostname in per-host failures is silently skipped — the entry is partial
	// (no addressable host) but should not block the entire result from being stored.
	msg := "failure"
	test := &TestResult{
		TestName: "test1",
		PerHostResults: []PerHostResult{
			{Hostname: "", Status: "FAIL", Message: &msg},
			{Hostname: "node1", Status: "FAIL", Message: &msg},
		},
	}

	failures, err := extractFailures(test)
	if err != nil {
		t.Fatalf("extractFailures() error = %v", err)
	}
	if len(failures) != 1 {
		t.Fatalf("extractFailures() count = %d, want 1 (empty hostname skipped)", len(failures))
	}
	if *failures[0].TestStep != "host_node1" {
		t.Errorf("failure TestStep = %v, want host_node1", *failures[0].TestStep)
	}
}

func TestExtractFailures_AlwaysVisibleWithReason(t *testing.T) {
	// A FAILED test must always yield exactly one visible failure with a non-blank
	// error_message. When the producer gives no message, the reported status (and
	// category, when present) stands in so the TIMEOUT-style subtype survives.
	details := "disk full"
	cases := []struct {
		name       string
		test       *TestResult
		wantMsg    string   // exact ErrorMessage; when "", wantSubstr is checked instead
		wantSubstr []string // ErrorMessage must contain each entry
	}{
		{
			name:       "no error object, host, or message keeps the status visible",
			test:       &TestResult{TestName: "Multi-Node_NCCL", Status: "TIMEOUT"},
			wantSubstr: []string{"TIMEOUT"},
		},
		{
			name:       "empty error message surfaces the producer category",
			test:       &TestResult{TestName: "test1", Status: "FAIL", Error: &testError{Category: "HARDWARE", Message: ""}},
			wantSubstr: []string{"HARDWARE"},
		},
		{
			name:    "empty message with details carries details verbatim, no leading separator",
			test:    &TestResult{TestName: "test1", Status: "FAIL", Error: &testError{Message: "", Details: &details}},
			wantMsg: details,
		},
		{
			// A per-host failure with an explicit empty message must keep the host's
			// own status (TIMEOUT), not the test-level status (FAIL): the subtype
			// lives per host.
			name: "per-host empty message keeps the host status, not the test status",
			test: &TestResult{
				TestName: "Multi-Node_NCCL", Status: "FAIL",
				PerHostResults: []PerHostResult{{Hostname: "node-9", Status: "TIMEOUT", Message: strPtr("")}},
			},
			wantSubstr: []string{"TIMEOUT"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			failures, err := extractFailures(tc.test)
			if err != nil {
				t.Fatalf("extractFailures() error = %v", err)
			}
			if len(failures) != 1 {
				t.Fatalf("extractFailures() count = %d, want 1 (a FAILED test must be visible)", len(failures))
			}
			got := failures[0].ErrorMessage
			if strings.TrimSpace(got) == "" {
				t.Fatalf("ErrorMessage is empty, want a non-blank reason")
			}
			if tc.wantMsg != "" && got != tc.wantMsg {
				t.Errorf("ErrorMessage = %q, want %q", got, tc.wantMsg)
			}
			for _, sub := range tc.wantSubstr {
				if !strings.Contains(got, sub) {
					t.Errorf("ErrorMessage = %q, want it to contain %q", got, sub)
				}
			}
		})
	}
}

func TestExtractFailures_CombinedSources(t *testing.T) {
	errorMsg := "global error"
	errorDetails := "detailed error info"
	hostMsg := "host-specific failure"
	test := &TestResult{
		TestName: "test1",
		Error: &testError{
			Category: "HARDWARE",
			Message:  errorMsg,
			Details:  &errorDetails,
		},
		PerHostResults: []PerHostResult{
			{Hostname: "node1", Status: "FAIL", Message: &hostMsg},
			{Hostname: "node2", Status: "FAIL", Message: &hostMsg},
		},
	}

	failures, err := extractFailures(test)
	if err != nil {
		t.Fatalf("extractFailures() error = %v", err)
	}
	if len(failures) != 3 {
		t.Fatalf("extractFailures() count = %d, want 3 (1 error + 2 hosts)", len(failures))
	}

	if failures[0].ErrorMessage != "global error: detailed error info" {
		t.Errorf("failures[0] (error object) = %q, want error with details", failures[0].ErrorMessage)
	}
	if failures[0].TestStep != nil {
		t.Errorf("failures[0].TestStep = %v, want nil for error object", *failures[0].TestStep)
	}

	if *failures[1].TestStep != "host_node1" {
		t.Errorf("failures[1].TestStep = %v, want host_node1", *failures[1].TestStep)
	}
	if failures[1].ErrorMessage != hostMsg {
		t.Errorf("failures[1].ErrorMessage = %q, want %q", failures[1].ErrorMessage, hostMsg)
	}

	if *failures[2].TestStep != "host_node2" {
		t.Errorf("failures[2].TestStep = %v, want host_node2", *failures[2].TestStep)
	}
}

func TestExtractNodes_PerHostResults(t *testing.T) {
	// With per-host results, should use those with statuses
	test := &TestResult{
		PerHostResults: []PerHostResult{
			{Hostname: "node1", Status: "PASS"},
			{Hostname: "node2", Status: "FAIL"},
		},
	}

	nodes, err := extractNodes(test, nil, []string{"node1", "node2"})
	if err != nil {
		t.Fatalf("extractNodes() error = %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("extractNodes() count = %d, want 2", len(nodes))
	}

	if nodes[0].Hostname != "node1" {
		t.Errorf("nodes[0].Hostname = %v, want node1", nodes[0].Hostname)
	}
	if nodes[0].HostStatus == nil || *nodes[0].HostStatus != parser.StatusPassed {
		t.Errorf("nodes[0].HostStatus = %v, want PASSED", nodes[0].HostStatus)
	}

	if nodes[1].Hostname != "node2" {
		t.Errorf("nodes[1].Hostname = %v, want node2", nodes[1].Hostname)
	}
	if nodes[1].HostStatus == nil || *nodes[1].HostStatus != parser.StatusFailed {
		t.Errorf("nodes[1].HostStatus = %v, want FAILED", nodes[1].HostStatus)
	}
}

func TestExtractNodes_DefaultHostnames(t *testing.T) {
	// MRST/WLST omit per_host_results; test-level status must propagate to all nodes.
	tests := []struct {
		name       string
		status     string
		wantStatus string
	}{
		{"PASS", StatusPass, parser.StatusPassed},
		{"FAIL", StatusFail, parser.StatusFailed},
		{"SKIPPED", StatusSkipped, parser.StatusSkipped},
		{"ERROR maps to FAILED", StatusError, parser.StatusFailed},
		{"TIMEOUT maps to FAILED", StatusTimeout, parser.StatusFailed},
		{"ABORTED maps to FAILED", StatusAborted, parser.StatusFailed},
	}

	hostnames := []string{"node1", "node2", "node3"}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			test := &TestResult{
				Status:         tt.status,
				PerHostResults: []PerHostResult{},
			}
			nodes, err := extractNodes(test, nil, hostnames)
			if err != nil {
				t.Fatalf("extractNodes() error = %v", err)
			}
			if len(nodes) != len(hostnames) {
				t.Fatalf("extractNodes() count = %d, want %d", len(nodes), len(hostnames))
			}
			for i, node := range nodes {
				if node.Hostname != hostnames[i] {
					t.Errorf("nodes[%d].Hostname = %q, want %q", i, node.Hostname, hostnames[i])
				}
				if node.HostStatus == nil {
					t.Errorf("nodes[%d].HostStatus = nil, want %q", i, tt.wantStatus)
				} else if *node.HostStatus != tt.wantStatus {
					t.Errorf("nodes[%d].HostStatus = %q, want %q", i, *node.HostStatus, tt.wantStatus)
				}
			}
		})
	}
}

func TestExtractNodes_DefaultHostnames_InvalidStatus(t *testing.T) {
	test := &TestResult{
		Status:         "INVALID",
		PerHostResults: []PerHostResult{},
	}
	_, err := extractNodes(test, nil, []string{"node1"})
	if err == nil {
		t.Fatal("extractNodes() expected error for invalid test status, got nil")
	}
}

func TestExtractNodes_DefaultHostnames_Empty(t *testing.T) {
	// Zero hosts is rejected by validateRawResult before extractNodes is reached;
	// this documents the expected no-error, zero-length return if that invariant relaxes.
	test := &TestResult{Status: StatusPass, PerHostResults: []PerHostResult{}}
	nodes, err := extractNodes(test, nil, []string{})
	if err != nil {
		t.Fatalf("extractNodes() error = %v", err)
	}
	if len(nodes) != 0 {
		t.Errorf("extractNodes() count = %d, want 0", len(nodes))
	}
}

func TestExtractNodes_RunLevelHostResults(t *testing.T) {
	// Run-level host_results with explicit per-node statuses (Tier 2).
	// All nodes in environment.hosts appear in runHostResults — each gets its own status.
	test := &TestResult{Status: StatusPass}
	runHostResults := []PerHostResult{
		{Hostname: "node1", Status: StatusPass},
		{Hostname: "node2", Status: StatusSkipped},
		{Hostname: "node3", Status: StatusFail},
	}
	hostnames := []string{"node1", "node2", "node3"}

	nodes, err := extractNodes(test, runHostResults, hostnames)
	if err != nil {
		t.Fatalf("extractNodes() error = %v", err)
	}
	if len(nodes) != 3 {
		t.Fatalf("extractNodes() count = %d, want 3", len(nodes))
	}

	want := []string{parser.StatusPassed, parser.StatusSkipped, parser.StatusFailed}
	for i, node := range nodes {
		if node.Hostname != hostnames[i] {
			t.Errorf("nodes[%d].Hostname = %q, want %q", i, node.Hostname, hostnames[i])
		}
		if node.HostStatus == nil {
			t.Errorf("nodes[%d].HostStatus = nil, want %q", i, want[i])
		} else if *node.HostStatus != want[i] {
			t.Errorf("nodes[%d].HostStatus = %q, want %q", i, *node.HostStatus, want[i])
		}
	}
}

func TestExtractNodes_RunLevelHostResults_UnlistedInheritTestStatus(t *testing.T) {
	// When a node in environment.hosts is absent from runHostResults, it inherits the
	// test-level status. This covers MRST runs where host_results only lists exceptions
	// (excluded/filtered nodes) and the remaining hosts passed normally.
	test := &TestResult{Status: StatusPass}
	runHostResults := []PerHostResult{
		{Hostname: "node2", Status: StatusSkipped}, // explicitly excluded
	}
	hostnames := []string{"node1", "node2", "node3"}

	nodes, err := extractNodes(test, runHostResults, hostnames)
	if err != nil {
		t.Fatalf("extractNodes() error = %v", err)
	}
	if len(nodes) != 3 {
		t.Fatalf("extractNodes() count = %d, want 3", len(nodes))
	}

	// node1 and node3 are not in runHostResults — they inherit the test-level PASS.
	// node2 is listed as SKIPPED.
	wantStatuses := map[string]string{
		"node1": parser.StatusPassed,
		"node2": parser.StatusSkipped,
		"node3": parser.StatusPassed,
	}
	for _, node := range nodes {
		want := wantStatuses[node.Hostname]
		if node.HostStatus == nil {
			t.Errorf("node %q HostStatus = nil, want %q", node.Hostname, want)
		} else if *node.HostStatus != want {
			t.Errorf("node %q HostStatus = %q, want %q", node.Hostname, *node.HostStatus, want)
		}
	}
}

func TestExtractNodes_RunLevelHostResults_IgnoresHostsNotInEnvironment(t *testing.T) {
	// Nodes in runHostResults but absent from environment.hosts are not included in output.
	// Excluded hosts were pre-filtered before the environment was established.
	test := &TestResult{Status: StatusPass}
	runHostResults := []PerHostResult{
		{Hostname: "node1", Status: StatusPass},
		{Hostname: "filtered-out", Status: StatusSkipped}, // not in environment.hosts
	}
	hostnames := []string{"node1"} // environment only knows about node1

	nodes, err := extractNodes(test, runHostResults, hostnames)
	if err != nil {
		t.Fatalf("extractNodes() error = %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("extractNodes() count = %d, want 1 (filtered-out not in environment)", len(nodes))
	}
	if nodes[0].Hostname != "node1" {
		t.Errorf("nodes[0].Hostname = %q, want node1", nodes[0].Hostname)
	}
}

func TestExtractNodes_RunLevelHostResults_InvalidStatus(t *testing.T) {
	test := &TestResult{Status: StatusPass}
	runHostResults := []PerHostResult{
		{Hostname: "node1", Status: "INVALID"},
	}
	_, err := extractNodes(test, runHostResults, []string{"node1"})
	if err == nil {
		t.Fatal("extractNodes() expected error for invalid run-level host status, got nil")
	}
}

func TestExtractNodes_RunLevelHostResults_InvalidTestStatus(t *testing.T) {
	// Tier 2 normalizes test.Status for unlisted hosts — an invalid test-level status must fail even
	// when runHostResults is non-empty (so the code enters Tier 2 rather than falling to Tier 3).
	test := &TestResult{Status: "INVALID"}
	runHostResults := []PerHostResult{
		{Hostname: "node1", Status: StatusPass},
	}
	// node2 is not in runHostResults and would inherit test.Status — which is invalid.
	_, err := extractNodes(test, runHostResults, []string{"node1", "node2"})
	if err == nil {
		t.Fatal("extractNodes() expected error for invalid test-level status in Tier 2, got nil")
	}
}

func strPtr(s string) *string {
	return &s
}

func f64Ptr(f float64) *float64 {
	return &f
}

func boolPtr(b bool) *bool {
	return &b
}

func rawJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func TestParseMetricValue(t *testing.T) {
	tests := []struct {
		name          string
		input         json.RawMessage
		wantText      string
		wantNumeric   *float64
		wantType      string
		wantErr       bool
		wantErrSubstr string
	}{
		{"integer", rawJSON(100), "100", f64Ptr(100), "number", false, ""},
		{"float", rawJSON(42.5), "42.5", f64Ptr(42.5), "number", false, ""},
		{"negative", rawJSON(-3.2), "-3.2", f64Ptr(-3.2), "number", false, ""},
		{"zero", rawJSON(0), "0", f64Ptr(0), "number", false, ""},
		{"bool true", rawJSON(true), "true", f64Ptr(1.0), "boolean", false, ""},
		{"bool false", rawJSON(false), "false", f64Ptr(0.0), "boolean", false, ""},
		{"string", rawJSON("fast"), "fast", nil, "string", false, ""},
		{"empty string", rawJSON(""), "", nil, "string", false, ""},
		{"null", json.RawMessage("null"), "", nil, "", true, "unsupported metric value type"},
		{"object", json.RawMessage("{}"), "", nil, "", true, "unsupported metric value type"},
		{"array", json.RawMessage("[]"), "", nil, "", true, "unsupported metric value type"},
		{"missing", json.RawMessage(""), "", nil, "", true, "metric value is missing"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseMetricValue(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseMetricValue() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				if tt.wantErrSubstr != "" && !strings.Contains(err.Error(), tt.wantErrSubstr) {
					t.Errorf("parseMetricValue() error = %q, want containing %q", err.Error(), tt.wantErrSubstr)
				}
				return
			}
			if got.text != tt.wantText {
				t.Errorf("parseMetricValue() text = %q, want %q", got.text, tt.wantText)
			}
			if got.valueType != tt.wantType {
				t.Errorf("parseMetricValue() valueType = %q, want %q", got.valueType, tt.wantType)
			}
			if tt.wantNumeric == nil && got.numeric != nil {
				t.Errorf("parseMetricValue() numeric = %v, want nil", *got.numeric)
			}
			if tt.wantNumeric != nil {
				if got.numeric == nil {
					t.Fatalf("parseMetricValue() numeric = nil, want %v", *tt.wantNumeric)
				}
				if *got.numeric != *tt.wantNumeric {
					t.Errorf("parseMetricValue() numeric = %v, want %v", *got.numeric, *tt.wantNumeric)
				}
			}
		})
	}
}

func TestNormalizeThresholds(t *testing.T) {
	tests := []struct {
		name          string
		input         *rawPassCriteria
		wantMin       *float64
		wantMax       *float64
		wantErr       bool
		wantErrSubstr string
	}{
		{
			"nil criteria",
			nil,
			nil, nil, false, "",
		},
		{
			"min and max only",
			&rawPassCriteria{Min: f64Ptr(100), Max: f64Ptr(500)},
			f64Ptr(100), f64Ptr(500), false, "",
		},
		{
			"min only",
			&rawPassCriteria{Min: f64Ptr(100)},
			f64Ptr(100), nil, false, "",
		},
		{
			"max only",
			&rawPassCriteria{Max: f64Ptr(500)},
			nil, f64Ptr(500), false, "",
		},
		{
			"percentage tolerance",
			&rawPassCriteria{Expected: f64Ptr(300), Tolerance: f64Ptr(10), ToleranceType: strPtr("percentage")},
			f64Ptr(270), f64Ptr(330), false, "",
		},
		{
			"absolute tolerance",
			&rawPassCriteria{Expected: f64Ptr(300), Tolerance: f64Ptr(50), ToleranceType: strPtr("absolute")},
			f64Ptr(250), f64Ptr(350), false, "",
		},
		{
			"percentage tolerance with zero expected",
			&rawPassCriteria{Expected: f64Ptr(0), Tolerance: f64Ptr(10), ToleranceType: strPtr("percentage")},
			f64Ptr(0), f64Ptr(0), false, "",
		},
		{
			// direct bounds are tighter — intersection favours direct
			"min/max tighter than tolerance",
			&rawPassCriteria{Min: f64Ptr(280), Max: f64Ptr(320), Expected: f64Ptr(300), Tolerance: f64Ptr(10), ToleranceType: strPtr("percentage")},
			f64Ptr(280), f64Ptr(320), false, "",
		},
		{
			// tolerance is tighter — intersection favours derived
			"tolerance tighter than min/max",
			&rawPassCriteria{Min: f64Ptr(100), Max: f64Ptr(500), Expected: f64Ptr(300), Tolerance: f64Ptr(10), ToleranceType: strPtr("percentage")},
			f64Ptr(270), f64Ptr(330), false, "",
		},
		{
			// min only + tolerance: intersection on min side only
			"min only with percentage tolerance",
			&rawPassCriteria{Min: f64Ptr(100), Expected: f64Ptr(300), Tolerance: f64Ptr(10), ToleranceType: strPtr("percentage")},
			f64Ptr(270), f64Ptr(330), false, "",
		},
		// Partial tolerance combinations: schema 2.0.0 makes all pass_criteria fields
		// independently optional, so subsets are valid — no threshold is derived.
		{
			"expected without tolerance",
			&rawPassCriteria{Expected: f64Ptr(300)},
			nil, nil, false, "",
		},
		{
			"tolerance without expected",
			&rawPassCriteria{Tolerance: f64Ptr(10)},
			nil, nil, false, "",
		},
		{
			"tolerance without tolerance_type",
			&rawPassCriteria{Expected: f64Ptr(300), Tolerance: f64Ptr(10)},
			nil, nil, false, "",
		},
		{
			// exact pattern used by nvssvt_fio metrics in the SNST fixtures
			"expected and tolerance_type without tolerance",
			&rawPassCriteria{Expected: f64Ptr(3000), ToleranceType: strPtr("percentage")},
			nil, nil, false, "",
		},
		{
			"tolerance_type without expected or tolerance",
			&rawPassCriteria{ToleranceType: strPtr("absolute")},
			nil, nil, false, "",
		},
		{
			"tolerance and tolerance_type without expected",
			&rawPassCriteria{Tolerance: f64Ptr(10), ToleranceType: strPtr("percentage")},
			nil, nil, false, "",
		},
		// Direct min/max must survive alongside a partial tolerance triple.
		{
			"min with partial tolerance — min applies",
			&rawPassCriteria{Min: f64Ptr(100), Expected: f64Ptr(300)},
			f64Ptr(100), nil, false, "",
		},
		{
			"max with partial tolerance — max applies",
			&rawPassCriteria{Max: f64Ptr(400), Expected: f64Ptr(3000), ToleranceType: strPtr("percentage")},
			nil, f64Ptr(400), false, "",
		},
		{
			"min and max with partial tolerance — both apply",
			&rawPassCriteria{Min: f64Ptr(100), Max: f64Ptr(400), Expected: f64Ptr(300)},
			f64Ptr(100), f64Ptr(400), false, "",
		},
		{
			"unknown tolerance_type",
			&rawPassCriteria{Expected: f64Ptr(300), Tolerance: f64Ptr(10), ToleranceType: strPtr("relative")},
			nil, nil, true, "unknown tolerance_type",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotMin, gotMax, err := normalizeThresholds(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("normalizeThresholds() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				if tt.wantErrSubstr != "" && !strings.Contains(err.Error(), tt.wantErrSubstr) {
					t.Errorf("normalizeThresholds() error = %q, want containing %q", err.Error(), tt.wantErrSubstr)
				}
				return
			}
			if tt.wantMin == nil && gotMin != nil {
				t.Errorf("normalizeThresholds() thresholdMin = %v, want nil", *gotMin)
			}
			if tt.wantMin != nil {
				if gotMin == nil {
					t.Fatalf("normalizeThresholds() thresholdMin = nil, want %v", *tt.wantMin)
				}
				if *gotMin != *tt.wantMin {
					t.Errorf("normalizeThresholds() thresholdMin = %v, want %v", *gotMin, *tt.wantMin)
				}
			}
			if tt.wantMax == nil && gotMax != nil {
				t.Errorf("normalizeThresholds() thresholdMax = %v, want nil", *gotMax)
			}
			if tt.wantMax != nil {
				if gotMax == nil {
					t.Fatalf("normalizeThresholds() thresholdMax = nil, want %v", *tt.wantMax)
				}
				if *gotMax != *tt.wantMax {
					t.Errorf("normalizeThresholds() thresholdMax = %v, want %v", *gotMax, *tt.wantMax)
				}
			}
		})
	}
}

func TestExtractMetrics_TestLevel(t *testing.T) {
	delta := 1.5
	test := &TestResult{
		TestName: "bandwidth_test",
		Metrics: []rawMetric{
			{
				Name:       "bandwidth",
				Value:      rawJSON(450.5),
				Unit:       "GB/s",
				ValueDelta: &delta,
				PassCriteria: &rawPassCriteria{
					Min: f64Ptr(400),
					Max: f64Ptr(500),
				},
			},
		},
	}

	metrics, err := extractMetrics(test)
	if err != nil {
		t.Fatalf("extractMetrics() error = %v", err)
	}
	if len(metrics) != 1 {
		t.Fatalf("extractMetrics() count = %d, want 1", len(metrics))
	}

	m := metrics[0]
	if m.Hostname != nil {
		t.Errorf("Hostname = %v, want nil for test-level metric", *m.Hostname)
	}
	if m.MetricName != "bandwidth" {
		t.Errorf("MetricName = %q, want %q", m.MetricName, "bandwidth")
	}
	if m.ValueText != "450.5" {
		t.Errorf("ValueText = %q, want %q", m.ValueText, "450.5")
	}
	if m.ValueType != "number" {
		t.Errorf("ValueType = %q, want %q", m.ValueType, "number")
	}
	if m.Unit == nil || *m.Unit != "GB/s" {
		t.Errorf("Unit = %v, want \"GB/s\"", m.Unit)
	}
	if m.ValueDelta == nil || *m.ValueDelta != 1.5 {
		t.Errorf("ValueDelta = %v, want 1.5", m.ValueDelta)
	}
	if m.ExpectedValue != nil {
		t.Errorf("ExpectedValue = %v, want nil (no pass_criteria.expected)", *m.ExpectedValue)
	}
	if m.Passed == nil || !*m.Passed {
		t.Errorf("Passed = %v, want true (450.5 within [400, 500])", m.Passed)
	}
}

func TestExtractMetrics_TestLevel_ExpectedValue(t *testing.T) {
	test := &TestResult{
		TestName: "bandwidth_test",
		Metrics: []rawMetric{
			{
				Name:  "bandwidth",
				Value: rawJSON(450.5),
				Unit:  "GB/s",
				PassCriteria: &rawPassCriteria{
					Expected: f64Ptr(425),
					Min:      f64Ptr(400),
					Max:      f64Ptr(500),
				},
			},
		},
	}

	metrics, err := extractMetrics(test)
	if err != nil {
		t.Fatalf("extractMetrics() error = %v", err)
	}
	if len(metrics) != 1 {
		t.Fatalf("extractMetrics() count = %d, want 1", len(metrics))
	}

	m := metrics[0]
	if m.ExpectedValue == nil {
		t.Fatalf("ExpectedValue = nil, want 425")
	}
	if *m.ExpectedValue != 425 {
		t.Errorf("ExpectedValue = %v, want 425", *m.ExpectedValue)
	}
}

func TestExtractMetrics_PerHost(t *testing.T) {
	test := &TestResult{
		TestName: "nccl_test",
		PerHostResults: []PerHostResult{
			{
				Hostname: "node1",
				Status:   "PASS",
				Metrics: []rawMetric{
					{Name: "latency", Value: rawJSON(5.2), Unit: "ms"},
				},
			},
			{
				Hostname: "node2",
				Status:   "PASS",
				Metrics: []rawMetric{
					{Name: "latency", Value: rawJSON(5.8), Unit: "ms"},
				},
			},
		},
	}

	metrics, err := extractMetrics(test)
	if err != nil {
		t.Fatalf("extractMetrics() error = %v", err)
	}
	if len(metrics) != 2 {
		t.Fatalf("extractMetrics() count = %d, want 2 (one per host)", len(metrics))
	}

	if metrics[0].Hostname == nil || *metrics[0].Hostname != "node1" {
		t.Errorf("metrics[0].Hostname = %v, want node1", metrics[0].Hostname)
	}
	if metrics[1].Hostname == nil || *metrics[1].Hostname != "node2" {
		t.Errorf("metrics[1].Hostname = %v, want node2", metrics[1].Hostname)
	}
}

func TestExtractMetrics_Combined(t *testing.T) {
	test := &TestResult{
		TestName: "test",
		Metrics: []rawMetric{
			{Name: "summary_metric", Value: rawJSON(1.0), Unit: "TFLOPS"},
		},
		PerHostResults: []PerHostResult{
			{
				Hostname: "node1",
				Status:   "PASS",
				Metrics:  []rawMetric{{Name: "node_metric", Value: rawJSON(0.9), Unit: "TFLOPS"}},
			},
		},
	}

	metrics, err := extractMetrics(test)
	if err != nil {
		t.Fatalf("extractMetrics() error = %v", err)
	}
	if len(metrics) != 2 {
		t.Fatalf("extractMetrics() count = %d, want 2 (1 test-level + 1 per-host)", len(metrics))
	}

	// Test-level comes first
	if metrics[0].Hostname != nil {
		t.Errorf("metrics[0].Hostname = %v, want nil (test-level first)", metrics[0].Hostname)
	}
	if metrics[1].Hostname == nil {
		t.Error("metrics[1].Hostname = nil, want non-nil (per-host second)")
	}
}

func TestExtractMetrics_Empty(t *testing.T) {
	test := &TestResult{TestName: "test"}

	metrics, err := extractMetrics(test)
	if err != nil {
		t.Fatalf("extractMetrics() error = %v", err)
	}
	if len(metrics) != 0 {
		t.Errorf("extractMetrics() count = %d, want 0", len(metrics))
	}
}

func TestExtractMetrics_PassedComputation(t *testing.T) {
	tests := []struct {
		name       string
		value      json.RawMessage
		criteria   *rawPassCriteria
		wantPassed *bool
	}{
		{"no criteria → nil", rawJSON(999.0), nil, nil},
		{"within range → passed", rawJSON(450.0), &rawPassCriteria{Min: f64Ptr(400), Max: f64Ptr(500)}, boolPtr(true)},
		{"below min → failed", rawJSON(350.0), &rawPassCriteria{Min: f64Ptr(400), Max: f64Ptr(500)}, boolPtr(false)},
		{"above max → failed", rawJSON(550.0), &rawPassCriteria{Min: f64Ptr(400), Max: f64Ptr(500)}, boolPtr(false)},
		{"at min boundary → passed", rawJSON(400.0), &rawPassCriteria{Min: f64Ptr(400), Max: f64Ptr(500)}, boolPtr(true)},
		{"at max boundary → passed", rawJSON(500.0), &rawPassCriteria{Min: f64Ptr(400), Max: f64Ptr(500)}, boolPtr(true)},
		{"string value with criteria → nil (cannot evaluate)", rawJSON("fast"), &rawPassCriteria{Min: f64Ptr(0), Max: f64Ptr(100)}, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			test := &TestResult{
				TestName: "t",
				Metrics:  []rawMetric{{Name: "m", Value: tt.value, Unit: "u", PassCriteria: tt.criteria}},
			}
			metrics, err := extractMetrics(test)
			if err != nil {
				t.Fatalf("extractMetrics() error = %v", err)
			}
			if len(metrics) != 1 {
				t.Fatalf("extractMetrics() count = %d, want 1", len(metrics))
			}
			got := metrics[0].Passed
			if (got == nil) != (tt.wantPassed == nil) || (got != nil && *got != *tt.wantPassed) {
				t.Errorf("Passed = %v, want %v", got, tt.wantPassed)
			}
		})
	}
}

func TestNormalizeThresholds_InvertedBoundsProduceEmptyRange(t *testing.T) {
	// min > max after intersection is a contradictory criterion — must error
	_, _, err := normalizeThresholds(&rawPassCriteria{
		Min: f64Ptr(400),
		Max: f64Ptr(200), // explicitly inverted direct bounds
	})
	if err == nil {
		t.Fatal("normalizeThresholds() expected error for empty range, got nil")
	}
	if !strings.Contains(err.Error(), "empty range") {
		t.Errorf("normalizeThresholds() error = %q, want containing 'empty range'", err.Error())
	}
}

func TestNormalizeThresholds_InvertedBoundsWithPartialTolerance(t *testing.T) {
	// Inverted direct bounds alongside a partial tolerance combination must still error.
	// Previously the toleranceCount early-return fired first and returned (500, 100, nil),
	// bypassing the empty-range check. The refactor corrected this.
	_, _, err := normalizeThresholds(&rawPassCriteria{
		Min:      f64Ptr(500),
		Max:      f64Ptr(100),
		Expected: f64Ptr(300), // partial: tolerance and tolerance_type absent
	})
	if err == nil {
		t.Fatal("normalizeThresholds() expected error for empty range with partial tolerance, got nil")
	}
	if !strings.Contains(err.Error(), "empty range") {
		t.Errorf("normalizeThresholds() error = %q, want containing 'empty range'", err.Error())
	}
}

func TestNormalizeThresholds_IntersectionProducesEmptyRange(t *testing.T) {
	// tolerance band [270,330] intersected with [400,500] → min=400 > max=330 → error
	_, _, err := normalizeThresholds(&rawPassCriteria{
		Min:           f64Ptr(400),
		Max:           f64Ptr(500),
		Expected:      f64Ptr(300),
		Tolerance:     f64Ptr(10),
		ToleranceType: strPtr("percentage"),
	})
	if err == nil {
		t.Fatal("normalizeThresholds() expected error for empty range after intersection, got nil")
	}
	if !strings.Contains(err.Error(), "empty range") {
		t.Errorf("normalizeThresholds() error = %q, want containing 'empty range'", err.Error())
	}
}

func TestNormalizeThresholds_NonFiniteBounds(t *testing.T) {
	inf := math.Inf(1)
	nan := math.NaN()

	if _, _, err := normalizeThresholds(&rawPassCriteria{Min: &inf}); err == nil {
		t.Error("normalizeThresholds() expected error for +Inf min, got nil")
	}
	if _, _, err := normalizeThresholds(&rawPassCriteria{Max: &nan}); err == nil {
		t.Error("normalizeThresholds() expected error for NaN max, got nil")
	}
}

func TestNormalizeThresholds_NegativeExpectedPercentage(t *testing.T) {
	// expected=-300 with 10% tolerance should produce [−330, −270], not an empty-range error.
	// Multiplying a negative expected by (1+t/100) and (1-t/100) inverts the ordering,
	// so we use math.Abs(expected) to compute the half-range.
	threshMin, threshMax, err := normalizeThresholds(&rawPassCriteria{
		Expected:      f64Ptr(-300),
		Tolerance:     f64Ptr(10),
		ToleranceType: strPtr("percentage"),
	})
	if err != nil {
		t.Fatalf("normalizeThresholds() unexpected error = %v", err)
	}
	if threshMin == nil || threshMax == nil {
		t.Fatal("normalizeThresholds() returned nil bounds")
	}
	if *threshMin != -330 {
		t.Errorf("threshMin = %v, want -330", *threshMin)
	}
	if *threshMax != -270 {
		t.Errorf("threshMax = %v, want -270", *threshMax)
	}
}

func TestConvertMetric_EmptyName(t *testing.T) {
	m := rawMetric{Name: "", Value: rawJSON(1.0), Unit: "u"}
	_, err := convertMetric(m, nil)
	if err == nil {
		t.Fatal("convertMetric() expected error for empty metric name, got nil")
	}
	if !strings.Contains(err.Error(), "empty name") {
		t.Errorf("convertMetric() error = %q, want containing 'empty name'", err.Error())
	}
}

func TestExtractMetrics_EmptyHostname(t *testing.T) {
	test := &TestResult{
		TestName: "test",
		PerHostResults: []PerHostResult{
			{Hostname: "", Status: "PASS", Metrics: []rawMetric{{Name: "m", Value: rawJSON(1.0), Unit: "u"}}},
		},
	}
	_, err := extractMetrics(test)
	if err == nil {
		t.Fatal("extractMetrics() expected error for empty hostname in per-host metrics, got nil")
	}
	if !strings.Contains(err.Error(), "empty hostname") {
		t.Errorf("extractMetrics() error = %q, want containing 'empty hostname'", err.Error())
	}
}

func TestExtractMetrics_AllErrorsCollected(t *testing.T) {
	// Both test-level metrics are malformed (null value is unsupported).
	// extractMetrics must surface both errors, not stop at the first.
	test := &TestResult{
		TestName: "test",
		Metrics: []rawMetric{
			{Name: "bad1", Value: json.RawMessage(`null`)},
			{Name: "bad2", Value: json.RawMessage(`null`)},
		},
	}
	_, err := extractMetrics(test)
	if err == nil {
		t.Fatal("extractMetrics() expected error, got nil")
	}
	if !strings.Contains(err.Error(), "bad1") {
		t.Errorf("extractMetrics() error = %q, want containing 'bad1'", err.Error())
	}
	if !strings.Contains(err.Error(), "bad2") {
		t.Errorf("extractMetrics() error = %q, want containing 'bad2'", err.Error())
	}
}

func TestExtractMetrics_MixedTestAndHostErrors(t *testing.T) {
	// One invalid test-level metric and one invalid per-host metric.
	// Both errors must appear in the returned error.
	test := &TestResult{
		TestName: "test",
		Metrics: []rawMetric{
			{Name: "bad-test-metric", Value: json.RawMessage(`null`)},
		},
		PerHostResults: []PerHostResult{
			{
				Hostname: "host1",
				Status:   "PASS",
				Metrics: []rawMetric{
					{Name: "bad-host-metric", Value: json.RawMessage(`null`)},
				},
			},
		},
	}
	_, err := extractMetrics(test)
	if err == nil {
		t.Fatal("extractMetrics() expected error, got nil")
	}
	if !strings.Contains(err.Error(), "bad-test-metric") {
		t.Errorf("extractMetrics() error = %q, want containing 'bad-test-metric'", err.Error())
	}
	if !strings.Contains(err.Error(), "bad-host-metric") {
		t.Errorf("extractMetrics() error = %q, want containing 'bad-host-metric'", err.Error())
	}
}

func TestConvertMetric_ExpectedValue(t *testing.T) {
	tests := []struct {
		name         string
		passCriteria *rawPassCriteria
		wantExpected *float64
	}{
		{
			"no pass_criteria → nil",
			nil,
			nil,
		},
		{
			"pass_criteria without expected → nil",
			&rawPassCriteria{Min: f64Ptr(100), Max: f64Ptr(500)},
			nil,
		},
		{
			"expected set → stored verbatim",
			&rawPassCriteria{Expected: f64Ptr(300)},
			f64Ptr(300),
		},
		{
			"expected with full tolerance triple → expected stored (not derived bound)",
			&rawPassCriteria{Expected: f64Ptr(300), Tolerance: f64Ptr(10), ToleranceType: strPtr("percentage")},
			f64Ptr(300),
		},
		{
			"expected with partial tolerance → still stored",
			&rawPassCriteria{Expected: f64Ptr(150), Tolerance: f64Ptr(5)},
			f64Ptr(150),
		},
		{
			"expected with min/max → stored verbatim",
			&rawPassCriteria{Expected: f64Ptr(200), Min: f64Ptr(180), Max: f64Ptr(220)},
			f64Ptr(200),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := rawMetric{Name: "metric", Value: rawJSON(250.0), Unit: "u", PassCriteria: tt.passCriteria}
			got, err := convertMetric(m, nil)
			if err != nil {
				t.Fatalf("convertMetric() error = %v", err)
			}
			if tt.wantExpected == nil && got.ExpectedValue != nil {
				t.Errorf("ExpectedValue = %v, want nil", *got.ExpectedValue)
			}
			if tt.wantExpected != nil {
				if got.ExpectedValue == nil {
					t.Fatalf("ExpectedValue = nil, want %v", *tt.wantExpected)
				}
				if *got.ExpectedValue != *tt.wantExpected {
					t.Errorf("ExpectedValue = %v, want %v", *got.ExpectedValue, *tt.wantExpected)
				}
			}
		})
	}
}

func TestValidateRawResult_HostResults(t *testing.T) {
	validBase := func() *RawResult {
		return &RawResult{
			Timestamp:     "2025-01-15T10:00:00Z",
			ResultSummary: ResultSummary{OverallStatus: StatusPass},
			Results:       Results{Tests: []TestResult{{TestName: "t1", Status: StatusPass}}},
		}
	}

	t.Run("empty hostname rejected", func(t *testing.T) {
		raw := validBase()
		raw.Results.HostResults = []PerHostResult{{Hostname: "", Status: StatusPass}}
		err := validateRawResult(raw)
		if err == nil {
			t.Fatal("validateRawResult() expected error for empty hostname, got nil")
		}
		if !strings.Contains(err.Error(), "empty hostname") {
			t.Errorf("error should mention empty hostname, got: %v", err)
		}
	})

	t.Run("empty status rejected", func(t *testing.T) {
		raw := validBase()
		raw.Results.HostResults = []PerHostResult{{Hostname: "node1", Status: ""}}
		err := validateRawResult(raw)
		if err == nil {
			t.Fatal("validateRawResult() expected error for empty status, got nil")
		}
		if !strings.Contains(err.Error(), "empty status") {
			t.Errorf("error should mention empty status, got: %v", err)
		}
	})

	t.Run("valid host_results passes", func(t *testing.T) {
		raw := validBase()
		raw.Results.HostResults = []PerHostResult{{Hostname: "node1", Status: StatusPass}}
		if err := validateRawResult(raw); err != nil {
			t.Errorf("validateRawResult() unexpected error: %v", err)
		}
	})
}

func TestValidateTests_PerHostResults(t *testing.T) {
	t.Run("empty hostname rejected", func(t *testing.T) {
		tests := []TestResult{{
			TestName:       "t1",
			Status:         StatusPass,
			PerHostResults: []PerHostResult{{Hostname: "", Status: StatusPass}},
		}}
		err := validateTests(tests, 0)
		if err == nil {
			t.Fatal("validateTests() expected error for empty per-host hostname, got nil")
		}
		if !strings.Contains(err.Error(), "empty hostname") {
			t.Errorf("error should mention empty hostname, got: %v", err)
		}
	})

	t.Run("empty status rejected", func(t *testing.T) {
		tests := []TestResult{{
			TestName:       "t1",
			Status:         StatusPass,
			PerHostResults: []PerHostResult{{Hostname: "node1", Status: ""}},
		}}
		err := validateTests(tests, 0)
		if err == nil {
			t.Fatal("validateTests() expected error for empty per-host status, got nil")
		}
		if !strings.Contains(err.Error(), "empty status") {
			t.Errorf("error should mention empty status, got: %v", err)
		}
	})
}

func TestConvertMetric_ExpectedValue_NonFinite(t *testing.T) {
	tests := []struct {
		name     string
		expected float64
	}{
		{"NaN expected → error", math.NaN()},
		{"+Inf expected → error", math.Inf(1)},
		{"-Inf expected → error", math.Inf(-1)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := rawMetric{
				Name:         "metric",
				Value:        rawJSON(250.0),
				Unit:         "u",
				PassCriteria: &rawPassCriteria{Expected: &tt.expected},
			}
			_, err := convertMetric(m, nil)
			if err == nil {
				t.Fatal("convertMetric() expected error for non-finite expected, got nil")
			}
		})
	}
}

func TestExtractNodes_PerHostResults_BoundedByEnvironment(t *testing.T) {
	tests := []struct {
		name          string
		perHost       []PerHostResult
		runHost       []PerHostResult
		testStatus    string
		hostnames     []string
		wantHostnames []string
		wantStatuses  []string
		wantErr       bool
	}{
		{
			name:          "an entry outside environment.hosts is skipped",
			perHost:       []PerHostResult{{Hostname: "node1", Status: StatusPass}, {Hostname: "stranger", Status: StatusFail}},
			testStatus:    StatusFail,
			hostnames:     []string{"node1"},
			wantHostnames: []string{"node1"},
			wantStatuses:  []string{parser.StatusPassed},
		},
		{
			name:       "a status this parser does not know still fails on a host of the run",
			perHost:    []PerHostResult{{Hostname: "node1", Status: "SOMETHING_NEW"}},
			testStatus: StatusFail,
			hostnames:  []string{"node1"},
			wantErr:    true,
		},
		{
			name:          "an unparseable status on a skipped entry does not fail the node list",
			perHost:       []PerHostResult{{Hostname: "node1", Status: StatusPass}, {Hostname: "node1 → node2", Status: "SOMETHING_NEW"}},
			testStatus:    StatusFail,
			hostnames:     []string{"node1"},
			wantHostnames: []string{"node1"},
			wantStatuses:  []string{parser.StatusPassed},
		},
		{
			name:          "a breakdown naming some hosts returns only those, it does not complete the list",
			perHost:       []PerHostResult{{Hostname: "node1", Status: StatusPass}, {Hostname: "node1 → node2", Status: StatusFail}},
			testStatus:    StatusFail,
			hostnames:     []string{"node1", "node2"},
			wantHostnames: []string{"node1"},
			wantStatuses:  []string{parser.StatusPassed},
		},
		{
			name:          "falling through reaches the run-level breakdown when there is one",
			perHost:       []PerHostResult{{Hostname: "node1 → node2", Status: StatusPass}},
			runHost:       []PerHostResult{{Hostname: "node2", Status: StatusPass}},
			testStatus:    StatusFail,
			hostnames:     []string{"node1", "node2"},
			wantHostnames: []string{"node1", "node2"},
			wantStatuses:  []string{parser.StatusFailed, parser.StatusPassed},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			test := &TestResult{Status: tt.testStatus, PerHostResults: tt.perHost}
			nodes, err := extractNodes(test, tt.runHost, tt.hostnames)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("extractNodes() error = nil, want an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("extractNodes() error = %v", err)
			}
			if len(nodes) != len(tt.wantHostnames) {
				t.Fatalf("extractNodes() count = %d, want %d", len(nodes), len(tt.wantHostnames))
			}
			for i, want := range tt.wantHostnames {
				if nodes[i].Hostname != want {
					t.Errorf("nodes[%d].Hostname = %q, want %q", i, nodes[i].Hostname, want)
				}
				if nodes[i].HostStatus == nil || *nodes[i].HostStatus != tt.wantStatuses[i] {
					t.Errorf("nodes[%d].HostStatus = %v, want %v", i, nodes[i].HostStatus, tt.wantStatuses[i])
				}
			}
		})
	}
}

// Node rows are bounded by environment.hosts; metrics stay keyed on the raw label.
func TestExtractMetrics_PairLabelledHostKeepsItsMetrics(t *testing.T) {
	test := &TestResult{
		TestName: "multiperf",
		Status:   StatusPass,
		PerHostResults: []PerHostResult{
			{
				Hostname: "node1 → node2",
				Status:   StatusPass,
				Metrics: []rawMetric{
					{Name: "bandwidth", Value: rawJSON(391.4), Unit: "GB/s"},
				},
			},
		},
	}

	metrics, err := extractMetrics(test)
	if err != nil {
		t.Fatalf("extractMetrics() error = %v", err)
	}
	if len(metrics) != 1 {
		t.Fatalf("extractMetrics() count = %d, want 1", len(metrics))
	}
	if metrics[0].Hostname == nil || *metrics[0].Hostname != "node1 → node2" {
		t.Errorf("metrics[0].Hostname = %v, want the pair label", metrics[0].Hostname)
	}

	nodes, err := extractNodes(test, nil, []string{"node1", "node2"})
	if err != nil {
		t.Fatalf("extractNodes() error = %v", err)
	}
	for _, n := range nodes {
		if n.Hostname == "node1 → node2" {
			t.Errorf("extractNodes() produced a node row for the pair label")
		}
	}
}
