// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package parser provides interfaces and types for parsing screentest results.
//
// This package is designed to be storage-agnostic - it does not depend on any
// database packages. However, the struct types include `db` tags for convenience
// when embedding these types in database model structs. This allows the results
// package to embed ParsedSummary into ScreentestRunSummary and have pgx's
// RowToStructByName work correctly with the flattened fields.
//
// The db tags do not create a runtime dependency on pgx or any other database
// library - they are simply struct field metadata.
package parser

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// Status constants for ParsedTest.Status field (database output values)
const (
	StatusPassed    = "PASSED"
	StatusFailed    = "FAILED"
	StatusSkipped   = "SKIPPED"
	StatusErrored   = "ERRORED"
	StatusCancelled = "CANCELLED"
	StatusUnknown   = "UNKNOWN"
)

// Test type constants for ParsedSummary.TestType field (database enum values)
const (
	TestTypeSNST    = "SNST"    // Single Node Screen Test
	TestTypeMNST    = "MNST"    // Multi Node Screen Test
	TestTypeMRST    = "MRST"    // Multi Rack Screen Test
	TestTypeWLST    = "WLST"    // Workload Screen Test
	TestTypeUnknown = "UNKNOWN" // Test type could not be determined from the source
)

// TestTypes returns the list of valid test type values.
func TestTypes() []string {
	return []string{TestTypeSNST, TestTypeMNST, TestTypeMRST, TestTypeWLST, TestTypeUnknown}
}

// Parser defines the interface for parsing screentest results
type Parser interface {
	// Parse parses screentest result data and returns structured data
	Parse(ctx context.Context, data []byte, runID string) (*ParsedResult, error)
	// SchemaVersion returns the schema version this parser handles
	SchemaVersion() string
}

// ParsedResult contains the parsed data from screentest results
// This is storage-agnostic - doesn't know about databases
type ParsedResult struct {
	Summary   *ParsedSummary
	Results   []*ParsedTest
	Artifacts []*ParsedArtifact
}

// ParsedArtifact represents a run-level artifact from v2 schema results.
// v1 results use per-test artifact_path instead; this struct is only populated by v2.
type ParsedArtifact struct {
	ArtifactID string `db:"artifact_id"`
	Name       string `db:"name"`
	Location   string `db:"location"`
	Type       string `db:"type"`
}

// ParsedSummary contains summary-level data from a test run
// Includes db tags for convenience when using with pgx, but parser doesn't depend on database
type ParsedSummary struct {
	RunID         string    `db:"run_id"`
	TestTimestamp time.Time `db:"test_timestamp"`
	SchemaVersion string    `db:"schema_version"`
	TestType      string    `db:"test_type"`
	ResultPath    string    `db:"result_path"`
	OverallPassed bool      `db:"overall_passed"`
	TotalTests    int       `db:"total_tests"`
	PassedTests   int       `db:"passed_tests"`
	FailedTests   int       `db:"failed_tests"`
	SkippedTests  int       `db:"skipped_tests"`

	// Extensions is the payload's top-level `extensions` object, passed
	// through opaquely — the parser never interprets its contents. Nil when
	// the payload carries no extensions (all 1.0.x results, and 2.0.x
	// results without the field).
	Extensions json.RawMessage `db:"extensions"`
}

// ParsedTest represents a single test result with its participating nodes and failures
type ParsedTest struct {
	TestName      string     `db:"test_name"`
	ArtifactPath  string     `db:"artifact_path"`
	Status        string     `db:"status"`
	RetryCount    int        `db:"retry_count"`
	RetryEligible bool       `db:"retry_eligible"`
	StartTime     *time.Time `db:"start_time"`
	EndTime       *time.Time `db:"end_time"`

	// Related data (not in results table, stored in separate tables)
	Nodes    []ParsedNode    `db:"-"` // Stored in screentest_run_results_nodes
	Failures []ParsedFailure `db:"-"` // Stored in screentest_test_failures
	Metrics  []ParsedMetric  `db:"-"` // Stored in screentest_run_result_metrics

	// ArtifactIDs are external artifact UUIDs referenced by this test. Each
	// UUID is expected to be owned by EXACTLY ONE test: the storage layer
	// links screentest_run_artifacts.result_id to the first test that names
	// the UUID and silently drops the reference from subsequent tests, so a
	// shared UUID will appear under the first test on report pages and not
	// the others. Producers writing v2 results JSON should not emit the same
	// artifact UUID across multiple tests in the same run; if cross-test
	// sharing becomes a real use case, the schema would need a join table
	// (e.g. screentest_run_result_artifacts) to model M:N properly.
	ArtifactIDs []string `db:"-"`
}

// Duration returns the test duration computed from StartTime and EndTime.
// Returns 0 if either time is nil.
func (t *ParsedTest) Duration() time.Duration {
	if t.StartTime == nil || t.EndTime == nil {
		return 0
	}
	return t.EndTime.Sub(*t.StartTime)
}

// ParsedNode represents a node's participation in a test
type ParsedNode struct {
	Hostname   string  `db:"hostname"`
	HostStatus *string `db:"host_status"`
}

// pairHostKeySeparator marks a stored host key that names a directed pair of
// hosts rather than one host.
const pairHostKeySeparator = "\u2192"

// ShortHostname returns the leading label of hostname, or hostname itself when
// it carries no domain or names a directed pair. Producers name a host either
// way, while node_history and the group history rows record only the leading
// label, so stored names are folded to that one convention. A pair is left
// whole because cutting it at the first dot would leave a single member and
// silently turn it into a per-host key.
func ShortHostname(hostname string) string {
	if strings.Contains(hostname, pairHostKeySeparator) {
		return hostname
	}
	short, _, _ := strings.Cut(hostname, ".")
	return short
}

// ShortMetricHostKey folds a metric's host key, which is nil for a test-level
// metric. nil carries meaning rather than a missing value, so it survives
// instead of folding to the empty string.
func ShortMetricHostKey(hostKey *string) *string {
	if hostKey == nil {
		return hostKey
	}
	short := ShortHostname(*hostKey)
	return &short
}

// ParsedMetric represents a single performance metric extracted from a test or per-host result.
// Hostname is nil for test-level metrics and set for per-host metrics.
// ValueNumeric is nil when ValueType is "string" (no numeric representation available).
// ExpectedValue is the pass_criteria.expected value from the schema, nil when not provided.
// ThresholdMin and ThresholdMax are nil when no pass_criteria was defined.
// Passed is nil when no pass_criteria was defined (informational metric).
// true = value satisfied criteria; false = value did not satisfy criteria.
// OccurredAt is nil for parsers that have no timestamp to derive (e.g. v1).
// The v2 parser sets it to the test's end_time, falling back to the root timestamp.
type ParsedMetric struct {
	Hostname      *string    `db:"hostname" json:"hostname"`
	MetricName    string     `db:"metric_name" json:"metric_name"`
	ValueText     string     `db:"value_text" json:"value_text"`
	ValueNumeric  *float64   `db:"value_numeric" json:"value_numeric"`
	ValueType     string     `db:"value_type" json:"value_type"`
	Unit          *string    `db:"unit" json:"unit"`
	ExpectedValue *float64   `db:"expected_value" json:"expected_value"`
	ThresholdMin  *float64   `db:"threshold_min" json:"threshold_min"`
	ThresholdMax  *float64   `db:"threshold_max" json:"threshold_max"`
	ValueDelta    *float64   `db:"value_delta" json:"value_delta"`
	Passed        *bool      `db:"passed" json:"passed"`
	OccurredAt    *time.Time `db:"occurred_at" json:"occurred_at"`
}

// ParsedFailure represents one specific failure within a test
// For healthcheck: one per failed test step
// For NVSSVT: one per failed benchmark
// For simple failures: single failure with test_step = NULL
type ParsedFailure struct {
	TestName     string  `db:"test_name" json:"test_name"`         // Main test identifier (e.g., "healthcheck", "nccl_loopback")
	TestStep     *string `db:"test_step" json:"test_step"`         // Specific step within test (e.g., "hw_drv_gpu_compute_apps", "dgemm"), NULL for simple failures
	ErrorMessage string  `db:"error_message" json:"error_message"` // Specific error for this failure

	// LLM-analyzed fields (populated by analysis activity before storage)
	NormalizedReason *string `db:"normalized_reason" json:"normalized_reason"`
	FailureCategory  *string `db:"failure_category" json:"failure_category"`
	FailureSeverity  *string `db:"failure_severity" json:"failure_severity"`
	LikelyRootCause  *string `db:"likely_root_cause" json:"likely_root_cause"`
}
