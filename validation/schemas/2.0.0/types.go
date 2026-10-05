// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package v2 provides Go types for the 2.x screen test results schema (this directory: 2.0.0).
// The package name is version-agnostic so 2.1.0 could use the same name; the import path carries the version.
package v2

import "encoding/json"

// Schema version and status constants for the 2.x family.
const (
	SchemaVersion200 = "2.0.0"
	SchemaVersion210 = "2.1.0"
	StatusPass       = "PASS"
	StatusFail       = "FAIL"
	StatusError      = "ERROR"
	StatusTimeout    = "TIMEOUT"
	StatusSkipped    = "SKIPPED"
	StatusAborted    = "ABORTED"
)

// RawResult is the root structure of a 2.0.0 schema result file.
// Optional root fields (orchestration, test_definition, artifacts, extensions) round-trip as-is.
type RawResult struct {
	SchemaVersion    string           `json:"schema_version"`
	TestID           string           `json:"test_id"`
	ClusterID        string           `json:"cluster_id"`
	TestType         string           `json:"test_type"`
	Timestamp        string           `json:"timestamp"`
	ResultSummary    ResultSummary    `json:"result_summary"`
	ExecutionSummary ExecutionSummary `json:"execution_summary"`
	Environment      Environment      `json:"environment"`
	Results          Results          `json:"results"`
	DurationSeconds  *float64         `json:"duration_seconds,omitempty"`
	EndTime          *string          `json:"end_time,omitempty"`
	Producer         *Producer        `json:"producer,omitempty"`
	Orchestration    json.RawMessage  `json:"orchestration,omitempty"`
	TestDefinition   json.RawMessage  `json:"test_definition,omitempty"`
	Artifacts        json.RawMessage  `json:"artifacts,omitempty"`
	Extensions       json.RawMessage  `json:"extensions,omitempty"`
}

// Producer identifies the tool that generated a results document (2.1.0+).
type Producer struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ResultSummary matches schema result_summary.
type ResultSummary struct {
	OverallStatus string   `json:"overall_status"`
	ShouldRetry   bool     `json:"should_retry"`
	HostsPassed   int      `json:"hosts_passed"`
	HostsFailed   int      `json:"hosts_failed"`
	HostsExcluded int      `json:"hosts_excluded"`
	BadNodes      []string `json:"bad_nodes,omitempty"`
}

// ExecutionSummary matches schema execution_summary.
type ExecutionSummary struct {
	HostsTargeted       int             `json:"hosts_targeted"`
	HostsTested         int             `json:"hosts_tested"`
	IterationsCompleted *int            `json:"iterations_completed,omitempty"`
	IterationsPlanned   *int            `json:"iterations_planned,omitempty"`
	IterationSummary    json.RawMessage `json:"iteration_summary,omitempty"`
	IterationResults    json.RawMessage `json:"iteration_results,omitempty"`
	TotalAttempts       *int            `json:"total_attempts,omitempty"`
	Attempts            json.RawMessage `json:"attempts,omitempty"`
}

// Environment matches schema environment.
type Environment struct {
	Hosts      []Host                 `json:"hosts"`
	Cluster    json.RawMessage        `json:"cluster,omitempty"`
	Extensions map[string]interface{} `json:"extensions,omitempty"`
}

// Host matches schema environment.hosts[].
type Host struct {
	Hostname            string          `json:"hostname"`
	ResourceID          *string         `json:"resource_id,omitempty"`
	HardwareIdentifiers json.RawMessage `json:"hardware_identifiers,omitempty"`
}

// Results matches schema results.
type Results struct {
	StatusMessage *string         `json:"status_message,omitempty"`
	Tests         []TestResult    `json:"tests"`
	HostResults   []PerHostResult `json:"host_results,omitempty"`
}

// TestResult matches schema results.tests[].
type TestResult struct {
	TestName       string          `json:"test_name"`
	Status         string          `json:"status"`
	StartTime      *string         `json:"start_time,omitempty"`
	EndTime        *string         `json:"end_time,omitempty"`
	Message        *string         `json:"message,omitempty"`
	Error          *TestError      `json:"error,omitempty"`
	Subtests       []TestResult    `json:"subtests,omitempty"`
	PerHostResults []PerHostResult `json:"per_host_results,omitempty"`
	Metrics        []RawMetric     `json:"metrics,omitempty"`
	ArtifactIDs    []string        `json:"artifact_ids,omitempty"`
	Artifacts      []TestArtifact  `json:"artifacts,omitempty"`
}

// TestArtifact matches schema results.tests[].artifacts[].
// Schema requires id, name, type per entry; location is optional. The
// schema also defines an optional inline_content field that no current
// consumer reads — add it back when a real caller needs it.
type TestArtifact struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Location string `json:"location,omitempty"`
}

// TestError matches schema error.json for round-trip.
type TestError struct {
	Category    string          `json:"category"`
	Message     string          `json:"message"`
	Subcategory *string         `json:"subcategory,omitempty"`
	Severity    *string         `json:"severity,omitempty"`
	Details     *string         `json:"details,omitempty"`
	Code        *string         `json:"code,omitempty"`
	ExitCode    *int            `json:"exit_code,omitempty"`
	Retryable   *bool           `json:"retryable,omitempty"`
	Remediation *string         `json:"remediation,omitempty"`
	Timestamp   *string         `json:"timestamp,omitempty"`
	Context     json.RawMessage `json:"context,omitempty"`
}

// PerHostResult matches schema host_results[] and test_result.per_host_results[].
type PerHostResult struct {
	Hostname            string          `json:"hostname"`
	Status              string          `json:"status"`
	Message             *string         `json:"message,omitempty"`
	TestDurationSeconds *float64        `json:"test_duration_seconds,omitempty"`
	FailureCategory     *string         `json:"failure_category,omitempty"`
	FailedAt            json.RawMessage `json:"failed_at,omitempty"`
	DurationSeconds     *float64        `json:"duration_seconds,omitempty"`
	Metrics             []RawMetric     `json:"metrics,omitempty"`
}

// RawMetric represents a single metric; Value is RawMessage for schema flexibility (number, boolean, or string).
type RawMetric struct {
	Name         string           `json:"name"`
	Value        json.RawMessage  `json:"value"`
	Unit         string           `json:"unit"`
	PassCriteria *RawPassCriteria `json:"pass_criteria,omitempty"`
	ValueDelta   *float64         `json:"actual_vs_expected,omitempty"`
}

// RawPassCriteria represents pass/fail thresholds for a metric.
type RawPassCriteria struct {
	Expected      *float64 `json:"expected,omitempty"`
	Tolerance     *float64 `json:"tolerance,omitempty"`
	ToleranceType *string  `json:"tolerance_type,omitempty"`
	Min           *float64 `json:"min,omitempty"`
	Max           *float64 `json:"max,omitempty"`
}
