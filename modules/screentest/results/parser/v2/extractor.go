// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v2

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/araddon/dateparse"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
)

const (
	// maxErrorPreviewLen caps the raw JSON shown in unsupported-type error messages.
	maxErrorPreviewLen = 64
)

// ptr returns a pointer to a copy of v. Use when building optional fields so the
// result does not alias the source.
func ptr[T any](v T) *T { return &v }

// normalizeStatus maps v2 schema status enum to database status values
func normalizeStatus(status string) (string, error) {
	switch status {
	case StatusPass:
		return parser.StatusPassed, nil
	case StatusSkipped:
		return parser.StatusSkipped, nil
	case StatusFail, StatusError, StatusTimeout, StatusAborted:
		return parser.StatusFailed, nil
	default:
		return "", fmt.Errorf("unknown status value: %q (expected: PASS, FAIL, ERROR, TIMEOUT, SKIPPED, ABORTED)", status)
	}
}

// parseTimestamp parses ISO 8601 timestamp to time.Time
func parseTimestamp(ts string) (time.Time, error) {
	t, err := dateparse.ParseAny(ts)
	if err != nil {
		return time.Time{}, fmt.Errorf("failed to parse timestamp %q: %w", ts, err)
	}
	return t, nil
}

// extractHostnames extracts hostname list from environment
func extractHostnames(raw *RawResult) ([]string, error) {
	if raw == nil {
		return nil, fmt.Errorf("raw cannot be nil")
	}
	hostnames := make([]string, len(raw.Environment.Hosts))
	for i, host := range raw.Environment.Hosts {
		hostnames[i] = host.Hostname
	}
	return hostnames, nil
}

// v2TestTypes lists the test types v2 accepts. parser.TestTypes also holds
// UNKNOWN, which only the v3 parser produces.
var v2TestTypes = []string{parser.TestTypeSNST, parser.TestTypeMNST, parser.TestTypeMRST, parser.TestTypeWLST}

// validateTestType validates the test_type against known database enum values
func validateTestType(raw *RawResult) (string, error) {
	if raw == nil {
		return "", fmt.Errorf("raw cannot be nil")
	}
	if !slices.Contains(v2TestTypes, raw.TestType) {
		return "", fmt.Errorf("invalid test_type %q, must be one of: %s", raw.TestType, strings.Join(v2TestTypes, ", "))
	}
	return raw.TestType, nil
}

// validateRawResult validates required fields in the raw result
func validateRawResult(raw *RawResult) error {
	// Validate timestamp
	if raw.Timestamp == "" {
		return fmt.Errorf("timestamp is required but empty")
	}

	// Validate overall status
	if raw.ResultSummary.OverallStatus == "" {
		return fmt.Errorf("result_summary.overall_status is required but empty")
	}

	for i, h := range raw.Results.HostResults {
		if h.Hostname == "" {
			return fmt.Errorf("results.host_results entry at index %d has empty hostname", i)
		}
		if h.Status == "" {
			return fmt.Errorf("results.host_results entry at index %d (hostname %q) has empty status", i, h.Hostname)
		}
	}

	// Validate tests recursively
	return validateTests(raw.Results.Tests, 0)
}

// validateTests recursively validates test entries up to maxSubtestDepth levels.
func validateTests(tests []TestResult, depth int) error {
	if depth > maxSubtestDepth {
		return fmt.Errorf("subtest nesting exceeds maximum depth %d", maxSubtestDepth)
	}
	for i, test := range tests {
		if test.TestName == "" {
			return fmt.Errorf("test at index %d has empty test_name", i)
		}
		if test.Status == "" {
			return fmt.Errorf("test %q has empty status", test.TestName)
		}

		if err := validateTests(test.Subtests, depth+1); err != nil {
			return fmt.Errorf("in subtest of %q: %w", test.TestName, err)
		}

		for j, hostResult := range test.PerHostResults {
			if hostResult.Hostname == "" {
				return fmt.Errorf("test %q per-host result at index %d has empty hostname", test.TestName, j)
			}
			if hostResult.Status == "" {
				return fmt.Errorf("test %q per-host result at index %d has empty status", test.TestName, j)
			}
		}
	}
	return nil
}

// extractNodes resolves the HostStatus for each environment host through three tiers:
//
//  1. test.PerHostResults — test-level per-host breakdown, emitted by SNST and MNST runs.
//     Each entry carries its own individually measured status, keyed on a display label that
//     names a host only some of the time, so environment.hosts is the membership authority.
//     Unlike tier 2 this bounds the list without completing it: an environment host the
//     breakdown never names produces no row.
//
//  2. runHostResults — run-level per-host breakdown (MRST/WLST runs with filtered or excluded
//     nodes). All environment hosts are included; those listed in runHostResults carry their
//     own status; unlisted hosts inherit the test-level status.
//
//  3. No per-host breakdown at any level — all environment hosts inherit the test-level status.
//     Production MRST/WLST runs confirmed: environment.hosts is the sole node list and the
//     test-level status represents all nodes collectively.
//
// Any ParsedNode produced must have a non-nil HostStatus — nil maps to UNKNOWN in the DB
// via COALESCE(n.host_status::text, 'UNKNOWN').
func extractNodes(test *TestResult, runHostResults []PerHostResult, defaultHostnames []string) ([]parser.ParsedNode, error) {
	if test == nil {
		return nil, fmt.Errorf("test cannot be nil")
	}

	if len(test.PerHostResults) > 0 {
		inEnvironment := make(map[string]bool, len(defaultHostnames))
		for _, hostname := range defaultHostnames {
			inEnvironment[hostname] = true
		}
		nodes := make([]parser.ParsedNode, 0, len(test.PerHostResults))
		for _, hostResult := range test.PerHostResults {
			// Skipped before the status is read — a label's status cannot fail this list.
			if !inEnvironment[hostResult.Hostname] {
				continue
			}
			status, err := normalizeStatus(hostResult.Status)
			if err != nil {
				return nil, fmt.Errorf("failed to normalize status for host %q: %w", hostResult.Hostname, err)
			}
			nodes = append(nodes, parser.ParsedNode{
				Hostname:   hostResult.Hostname,
				HostStatus: &status,
			})
		}
		// A breakdown naming no host is not a breakdown — the later tiers own that case.
		if len(nodes) > 0 {
			return nodes, nil
		}
	}

	// Unlisted hosts inherit the test-level status — environment.hosts is authoritative for node membership.
	if len(runHostResults) > 0 {
		testStatus, err := normalizeStatus(test.Status)
		if err != nil {
			return nil, fmt.Errorf("failed to normalize test status: %w", err)
		}
		// Last-write-wins if runHostResults has duplicate hostnames; the schema does not guarantee ordering.
		runStatusByHostname := make(map[string]string, len(runHostResults))
		for _, h := range runHostResults {
			status, err := normalizeStatus(h.Status)
			if err != nil {
				return nil, fmt.Errorf("failed to normalize run-level status for host %q: %w", h.Hostname, err)
			}
			runStatusByHostname[h.Hostname] = status
		}
		nodes := make([]parser.ParsedNode, len(defaultHostnames))
		for i, hostname := range defaultHostnames {
			s := testStatus
			if override, ok := runStatusByHostname[hostname]; ok {
				s = override
			}
			nodes[i] = parser.ParsedNode{Hostname: hostname, HostStatus: &s}
		}
		return nodes, nil
	}

	// MRST/WLST baseline: environment.hosts is the sole node list; all nodes share the test-level status.
	status, err := normalizeStatus(test.Status)
	if err != nil {
		return nil, fmt.Errorf("failed to normalize test status: %w", err)
	}
	nodes := make([]parser.ParsedNode, len(defaultHostnames))
	for i, hostname := range defaultHostnames {
		nodes[i] = parser.ParsedNode{Hostname: hostname, HostStatus: &status}
	}
	return nodes, nil
}

// extractFailures returns the ParsedFailure entries for a FAILED test. It always
// yields at least one failure with a non-empty error_message so a failure is
// never invisible to the classifier; when the producer gives no message the
// reported status stands in, preserving the subtype (e.g. TIMEOUT) that
// normalizeStatus collapses to FAILED.
func extractFailures(test *TestResult) ([]parser.ParsedFailure, error) {
	if test == nil {
		return nil, fmt.Errorf("test cannot be nil")
	}
	var failures []parser.ParsedFailure

	if test.Error != nil {
		msg := test.Error.Message
		if test.Error.Details != nil {
			if strings.TrimSpace(msg) == "" {
				msg = *test.Error.Details
			} else {
				msg = fmt.Sprintf("%s: %s", msg, *test.Error.Details)
			}
		}
		failures = append(failures, parser.ParsedFailure{
			TestName:     test.TestName,
			TestStep:     nil,
			ErrorMessage: errorMessageOrStatus(msg, test.Status, test.Error.Category),
		})
	}

	for _, hostResult := range test.PerHostResults {
		if hostResult.Hostname == "" {
			continue
		}

		status, err := normalizeStatus(hostResult.Status)
		if err != nil {
			return nil, fmt.Errorf("failed to normalize status for host %q: %w", hostResult.Hostname, err)
		}

		if status == parser.StatusFailed {
			msg := "Host failed"
			if hostResult.Message != nil {
				msg = *hostResult.Message
			}
			stepName := "host_" + hostResult.Hostname
			failures = append(failures, parser.ParsedFailure{
				TestName:     test.TestName,
				TestStep:     &stepName,
				ErrorMessage: errorMessageOrStatus(msg, hostResult.Status, ""),
			})
		}
	}

	if len(failures) == 0 {
		msg := ""
		if test.Message != nil {
			msg = *test.Message
		}
		failures = append(failures, parser.ParsedFailure{
			TestName:     test.TestName,
			TestStep:     nil,
			ErrorMessage: errorMessageOrStatus(msg, test.Status, ""),
		})
	}

	return failures, nil
}

// errorMessageOrStatus returns msg when it carries a real error string, or the
// reported status (e.g. TIMEOUT), plus category when present, when msg is blank.
// status must be the status of the specific failure (the host status for a
// per-host failure, the test status otherwise), so the right subtype survives;
// screentest_test_failures has no status column, so this is the only place it
// can. Returning an error or an empty message instead would drop the failure or
// lose that the test failed at all, which is the gap this closes.
func errorMessageOrStatus(msg, status, category string) string {
	if strings.TrimSpace(msg) != "" {
		return msg
	}
	reason := fmt.Sprintf("status %s, no error detail reported", status)
	if strings.TrimSpace(category) != "" {
		reason = fmt.Sprintf("%s (category %s)", reason, category)
	}
	return reason
}

// metricValue holds the typed representation of a parsed JSON metric value.
type metricValue struct {
	text      string
	numeric   *float64
	valueType string
}

// parseMetricValue converts a raw JSON metric value to its typed representation.
// Booleans are checked before numbers — Go's JSON decoder is strict and will not
// decode a JSON boolean into float64, but we must be explicit about the order.
// JSON null is explicitly rejected: Unmarshal(null, &bool) succeeds silently in Go
// (leaves the zero value), which would incorrectly classify null as boolean false.
func parseMetricValue(raw json.RawMessage) (metricValue, error) {
	if len(raw) == 0 {
		return metricValue{}, fmt.Errorf("metric value is missing")
	}
	if string(raw) == "null" {
		return metricValue{}, fmt.Errorf("unsupported metric value type null (expected: number, boolean, or string)")
	}

	var boolVal bool
	if jsonErr := json.Unmarshal(raw, &boolVal); jsonErr == nil {
		text := "false"
		numVal := 0.0
		if boolVal {
			text = "true"
			numVal = 1.0
		}
		return metricValue{text: text, numeric: &numVal, valueType: "boolean"}, nil
	}

	var numVal float64
	if jsonErr := json.Unmarshal(raw, &numVal); jsonErr == nil {
		if math.IsNaN(numVal) || math.IsInf(numVal, 0) {
			return metricValue{}, fmt.Errorf("metric value is non-finite (%v), which cannot be stored", numVal)
		}
		return metricValue{text: strconv.FormatFloat(numVal, 'f', -1, 64), numeric: &numVal, valueType: "number"}, nil
	}

	var strVal string
	if jsonErr := json.Unmarshal(raw, &strVal); jsonErr == nil {
		return metricValue{text: strVal, valueType: "string"}, nil
	}

	preview := string(raw)
	if len(preview) > maxErrorPreviewLen {
		preview = preview[:maxErrorPreviewLen] + "...[truncated]"
	}
	return metricValue{}, fmt.Errorf("unsupported metric value type %s (expected: number, boolean, or string)", preview)
}

// normalizeThresholds converts pass_criteria to threshold_min / threshold_max bounds.
// Two patterns are supported: direct min/max fields and expected+tolerance.
// When both patterns are present, the intersection (most restrictive per bound) is used.
// Partial tolerance combinations (1 or 2 of expected/tolerance/tolerance_type)
// cannot produce derived bounds and are ignored; direct min/max still apply.
func normalizeThresholds(pc *rawPassCriteria) (thresholdMin, thresholdMax *float64, err error) {
	if pc == nil {
		return nil, nil, nil
	}

	if pc.Min != nil {
		v := *pc.Min
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, nil, fmt.Errorf("pass_criteria min is non-finite: %v", v)
		}
		thresholdMin = &v
	}
	if pc.Max != nil {
		v := *pc.Max
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, nil, fmt.Errorf("pass_criteria max is non-finite: %v", v)
		}
		thresholdMax = &v
	}

	// Derive bounds from expected+tolerance only when all three fields are present.
	// The 2.0.0 schema makes all pass_criteria fields independently optional, so a
	// partial or absent combination produces no derived bounds (direct min/max still apply).
	hasExpected := pc.Expected != nil
	hasTolerance := pc.Tolerance != nil
	hasToleranceType := pc.ToleranceType != nil
	if hasExpected && hasTolerance && hasToleranceType {
		expected := *pc.Expected
		tolerance := *pc.Tolerance

		var derivedMin, derivedMax float64
		switch *pc.ToleranceType {
		case "percentage":
			// Use math.Abs(expected) so the half-range is always positive,
			// which preserves correct min < max ordering for negative expected values.
			halfRange := math.Abs(expected) * tolerance / 100
			derivedMin = expected - halfRange
			derivedMax = expected + halfRange
		case "absolute":
			derivedMin = expected - tolerance
			derivedMax = expected + tolerance
		default:
			return nil, nil, fmt.Errorf("unknown tolerance_type %q (expected: percentage, absolute)", *pc.ToleranceType)
		}

		if math.IsNaN(derivedMin) || math.IsInf(derivedMin, 0) ||
			math.IsNaN(derivedMax) || math.IsInf(derivedMax, 0) {
			return nil, nil, fmt.Errorf("tolerance computation produced non-finite threshold (expected=%v, tolerance=%v, type=%s)", expected, tolerance, *pc.ToleranceType)
		}

		if thresholdMin == nil || derivedMin > *thresholdMin {
			thresholdMin = &derivedMin
		}
		if thresholdMax == nil || derivedMax < *thresholdMax {
			thresholdMax = &derivedMax
		}
	}

	if thresholdMin != nil && thresholdMax != nil && *thresholdMin > *thresholdMax {
		return nil, nil, fmt.Errorf("pass_criteria produces empty range: min %v > max %v", *thresholdMin, *thresholdMax)
	}

	return thresholdMin, thresholdMax, nil
}

// computePassed determines whether a metric value satisfies its thresholds.
// Returns nil when no criteria are defined (informational metric) or when the value
// cannot be evaluated (string metrics). Returns a non-nil bool only when thresholds
// are present and a numeric value is available to compare against them.
func computePassed(valueNumeric, thresholdMin, thresholdMax *float64) *bool {
	if thresholdMin == nil && thresholdMax == nil {
		return nil // no criteria defined
	}
	if valueNumeric == nil {
		return nil // string value — cannot evaluate against numeric thresholds
	}
	v := *valueNumeric
	result := (thresholdMin == nil || v >= *thresholdMin) && (thresholdMax == nil || v <= *thresholdMax)
	return &result
}

// extractMetrics extracts all metrics for a test, combining test-level metrics
// (hostname=nil) and per-host metrics (hostname=&h.Hostname) into a single slice.
// All metric conversion errors are collected and returned together so the caller
// sees every malformed metric in one pass rather than stopping at the first.
func extractMetrics(test *TestResult) ([]parser.ParsedMetric, error) {
	if test == nil {
		return nil, fmt.Errorf("test cannot be nil")
	}

	var metrics []parser.ParsedMetric
	var errs []error

	for _, m := range test.Metrics {
		pm, err := convertMetric(m, nil)
		if err != nil {
			errs = append(errs, fmt.Errorf("extracting metric %q: %w", m.Name, err))
			continue
		}
		metrics = append(metrics, pm)
	}

	for i, h := range test.PerHostResults {
		if len(h.Metrics) == 0 {
			continue
		}
		if h.Hostname == "" {
			errs = append(errs, fmt.Errorf("per-host result at index %d has empty hostname", i))
			continue
		}
		for _, m := range h.Metrics {
			hostname := h.Hostname
			pm, err := convertMetric(m, &hostname)
			if err != nil {
				errs = append(errs, fmt.Errorf("extracting metric %q for host %q: %w", m.Name, h.Hostname, err))
				continue
			}
			metrics = append(metrics, pm)
		}
	}

	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return metrics, nil
}

// convertMetric converts a rawMetric to a ParsedMetric, deriving ValueType, ValueText,
// ValueNumeric, ThresholdMin, ThresholdMax, and Passed from the raw JSON fields.
// hostname is nil for test-level metrics and non-nil for per-host metrics.
// Returns an error if the metric name is empty, the value type is unsupported,
// or the pass_criteria is malformed.
func convertMetric(m rawMetric, hostname *string) (parser.ParsedMetric, error) {
	if m.Name == "" {
		return parser.ParsedMetric{}, fmt.Errorf("metric has empty name")
	}

	mv, err := parseMetricValue(m.Value)
	if err != nil {
		return parser.ParsedMetric{}, fmt.Errorf("parsing value: %w", err)
	}

	thresholdMin, thresholdMax, err := normalizeThresholds(m.PassCriteria)
	if err != nil {
		return parser.ParsedMetric{}, fmt.Errorf("normalizing thresholds: %w", err)
	}

	if m.ValueDelta != nil && (math.IsNaN(*m.ValueDelta) || math.IsInf(*m.ValueDelta, 0)) {
		return parser.ParsedMetric{}, fmt.Errorf("actual_vs_expected is non-finite: %v", *m.ValueDelta)
	}

	var unit *string
	if m.Unit != "" {
		unit = ptr(m.Unit)
	}

	var expectedValue *float64
	if m.PassCriteria != nil && m.PassCriteria.Expected != nil {
		if math.IsNaN(*m.PassCriteria.Expected) || math.IsInf(*m.PassCriteria.Expected, 0) {
			return parser.ParsedMetric{}, fmt.Errorf("pass_criteria expected is non-finite: %v", *m.PassCriteria.Expected)
		}
		expectedValue = ptr(*m.PassCriteria.Expected)
	}

	var valueDelta *float64
	if m.ValueDelta != nil {
		valueDelta = ptr(*m.ValueDelta)
	}

	return parser.ParsedMetric{
		Hostname:      hostname,
		MetricName:    m.Name,
		ValueText:     mv.text,
		ValueNumeric:  mv.numeric,
		ValueType:     mv.valueType,
		Unit:          unit,
		ExpectedValue: expectedValue,
		ThresholdMin:  thresholdMin,
		ThresholdMax:  thresholdMax,
		ValueDelta:    valueDelta,
		Passed:        computePassed(mv.numeric, thresholdMin, thresholdMax),
	}, nil
}
