// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v2

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
)

// maxSubtestDepth limits walkTests recursion to prevent stack exhaustion
// from deeply nested subtest payloads. Enforced once in walkTests so every
// caller (parseAllTests, collectArtifacts) gets the same guard.
const maxSubtestDepth = 20

// testCounts accumulates passed/failed/skipped totals across the test hierarchy.
type testCounts struct {
	passed  int
	failed  int
	skipped int
}

// Parser implements the parser interface for schema versions 2.x
type Parser struct{}

// NewParser creates a new Parser for schema versions 2.x.
func NewParser() *Parser {
	return &Parser{}
}

// SchemaVersion returns the highest schema version the parser fully supports.
// The v2 parser supports up to 2.1.0.
func (p *Parser) SchemaVersion() string {
	return SchemaVersion210
}

// Parse parses a 2.x schema result file and returns a ParsedResult
func (p *Parser) Parse(ctx context.Context, data []byte, runID string) (*parser.ParsedResult, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("data cannot be nil or empty")
	}
	var raw RawResult
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("failed to unmarshal JSON: %w", err)
	}

	// Validate schema version (accept all 2.x versions)
	if !strings.HasPrefix(raw.SchemaVersion, "2.") {
		return nil, fmt.Errorf("expected schema_version 2.x, got %s", raw.SchemaVersion)
	}

	// Validate required fields
	if err := validateRawResult(&raw); err != nil {
		return nil, fmt.Errorf("validation failed: %w", err)
	}

	hostnames, err := extractHostnames(&raw)
	if err != nil {
		return nil, err
	}

	// Validate non-empty hosts
	if len(hostnames) == 0 {
		return nil, fmt.Errorf("no hosts found in environment")
	}

	testType, err := validateTestType(&raw)
	if err != nil {
		return nil, err
	}

	rootTimestamp, err := parseTimestamp(raw.Timestamp)
	if err != nil {
		return nil, fmt.Errorf("failed to parse root timestamp: %w", err)
	}

	// Build the run-level artifact list and resolve per-test references.
	// Strict: any malformed input (empty IDs, unresolved refs) fails the
	// parse, matching the store contract in buildExtToResultID.
	artifacts, err := collectArtifacts(&raw)
	if err != nil {
		return nil, err
	}

	testResults, counts, err := p.parseAllTests(&raw.Results, hostnames)
	if err != nil {
		return nil, err
	}

	// Validate non-empty tests
	if len(testResults) == 0 {
		return nil, fmt.Errorf("no tests found in results")
	}

	// Backfill occurred_at: tests with end_time already have it set;
	// fill remaining metrics with the root timestamp as fallback.
	for _, test := range testResults {
		for i := range test.Metrics {
			if test.Metrics[i].OccurredAt == nil {
				test.Metrics[i].OccurredAt = ptr(rootTimestamp)
			}
		}
	}

	summary, err := p.buildSummary(&raw, runID, testType, counts, rootTimestamp)
	if err != nil {
		return nil, err
	}

	return &parser.ParsedResult{
		Summary:   summary,
		Results:   testResults,
		Artifacts: artifacts,
	}, nil
}

// collectArtifacts builds the run-level artifact list from the top-level
// raw.Artifacts JSON plus any test-scoped inline artifacts found while
// walking the tests tree. As a side effect each test's ArtifactIDs is
// extended with the UUIDs of its inline artifacts so convertTest can
// emit them on ParsedTest without further special-casing. Dedupe is by
// UUID with first-wins (top-level entries take precedence over inline).
//
// Linkage contract: at most one owning test per artifact. The storage
// layer wires screentest_run_artifacts.result_id to the first test that
// names a UUID via artifact_ids[]; later tests sharing that UUID don't
// get their own linkage and the artifact won't surface on their report
// pages. Producers should not share artifact UUIDs across tests in the
// same run.
//
// Strict: any malformed input fails the parse. Errors for top-level or
// inline artifacts with empty IDs, per-test artifact_ids[] entries that
// don't resolve to a known artifact, JSON unmarshal failures, and
// subtest depth exceeded. Matches the store layer (buildExtToResultID)
// rejecting the same shapes.
func collectArtifacts(raw *RawResult) ([]*parser.ParsedArtifact, error) {
	c := newArtifactCollector()
	if err := c.addRunLevel(raw.Artifacts); err != nil {
		return nil, err
	}
	var refs []artifactRef
	for i := range raw.Results.Tests {
		if err := walkTests(&raw.Results.Tests[i], func(t *TestResult) error {
			if err := c.collectArtifactIdsFromTest(t); err != nil {
				return err
			}
			for _, id := range t.ArtifactIDs {
				refs = append(refs, artifactRef{testName: t.TestName, id: id})
			}
			return nil
		}, 0); err != nil {
			return nil, err
		}
	}
	var unresolvedErrs []error
	for _, r := range refs {
		if _, ok := c.seen[r.id]; !ok {
			unresolvedErrs = append(unresolvedErrs, fmt.Errorf("test %q references unknown artifact_id %q", r.testName, r.id))
		}
	}
	if len(unresolvedErrs) > 0 {
		return nil, errors.Join(unresolvedErrs...)
	}
	return c.artifacts, nil
}

// artifactRef pairs a test name with one of its referenced artifact UUIDs so
// references can be validated after the full seen set is built.
type artifactRef struct {
	testName string
	id       string
}

// walkTests applies fn to t and each of its subtests in preorder, returning
// the first error from fn or recursion. depth tracks nesting level to
// prevent stack exhaustion from malformed payloads; callers start at 0.
func walkTests(t *TestResult, fn func(*TestResult) error, depth int) error {
	if depth > maxSubtestDepth {
		return fmt.Errorf("subtest nesting exceeds maximum depth %d at test %q", maxSubtestDepth, t.TestName)
	}
	if err := fn(t); err != nil {
		return err
	}
	for i := range t.Subtests {
		if err := walkTests(&t.Subtests[i], fn, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// artifactCollector accumulates the run-level artifact list and the set of
// known UUIDs as it walks the test tree. First-wins on duplicate IDs.
type artifactCollector struct {
	artifacts []*parser.ParsedArtifact
	seen      map[string]struct{}
}

func newArtifactCollector() *artifactCollector {
	return &artifactCollector{seen: map[string]struct{}{}}
}

// addIfNew records an artifact the first time its ID is seen; later
// duplicates are dropped so top-level entries take precedence over inline
// ones.
func (c *artifactCollector) addIfNew(id, name, location, typ string) {
	if _, dup := c.seen[id]; dup {
		return
	}
	c.seen[id] = struct{}{}
	c.artifacts = append(c.artifacts, &parser.ParsedArtifact{
		ArtifactID: id,
		Name:       name,
		Location:   location,
		Type:       typ,
	})
}

// addRunLevel ingests the top-level artifacts JSON before any test walk so
// run-level entries win over inline duplicates discovered later. Errors on
// entries with empty IDs (matches the inline path and the store contract).
func (c *artifactCollector) addRunLevel(raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	var rawArtifacts []rawArtifact
	if err := json.Unmarshal(raw, &rawArtifacts); err != nil {
		return fmt.Errorf("failed to unmarshal artifacts: %w", err)
	}
	for _, a := range rawArtifacts {
		if a.ID == "" {
			return fmt.Errorf("top-level artifact has empty id (name=%q)", a.Name)
		}
		c.addIfNew(a.ID, a.Name, a.Location, a.Type)
	}
	return nil
}

// collectArtifactIdsFromTest merges a test's inline artifacts into the
// run-level list and folds their UUIDs into t.ArtifactIDs so convertTest
// can emit them uniformly. Errors on inline artifacts with empty IDs.
// Intended as a walkTests callback; subtest recursion is the walker's job.
func (c *artifactCollector) collectArtifactIdsFromTest(t *TestResult) error {
	for _, ta := range t.Artifacts {
		if ta.ID == "" {
			return fmt.Errorf("test %q has inline artifact with empty id", t.TestName)
		}
		t.ArtifactIDs = append(t.ArtifactIDs, ta.ID)
		c.addIfNew(ta.ID, ta.Name, ta.Location, ta.Type)
	}
	dedupePerTestArtifactIDs(t)
	return nil
}

// dedupePerTestArtifactIDs collapses repeats in t.ArtifactIDs preserving
// first occurrence. Duplicates legitimately arise when the same UUID
// appears in both artifact_ids[] and inline artifacts[], or when the JSON
// repeats one in either list. Downstream first-wins linkage would otherwise
// pick an arbitrary repeat as the owning result for the artifact.
func dedupePerTestArtifactIDs(t *TestResult) {
	if len(t.ArtifactIDs) < 2 {
		return
	}
	seen := make(map[string]struct{}, len(t.ArtifactIDs))
	out := make([]string, 0, len(t.ArtifactIDs))
	for _, id := range t.ArtifactIDs {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	t.ArtifactIDs = out
}

// parseAllTests recursively flattens the test hierarchy into a list of
// ParsedTest entries plus per-status counts. Uses the shared walkTests
// helper so the depth guard stays in lockstep with collectArtifacts.
// runHostResults is run-scoped and applies uniformly to all subtests; the
// v2 schema has no per-subtest host_results.
func (p *Parser) parseAllTests(results *Results, defaultHostnames []string) ([]*parser.ParsedTest, testCounts, error) {
	var allTests []*parser.ParsedTest
	var counts testCounts

	for i := range results.Tests {
		if err := walkTests(&results.Tests[i], func(t *TestResult) error {
			parsedTest, err := p.convertTest(t, results.HostResults, defaultHostnames)
			if err != nil {
				return err
			}
			allTests = append(allTests, parsedTest)
			switch parsedTest.Status {
			case parser.StatusPassed:
				counts.passed++
			case parser.StatusFailed:
				counts.failed++
			case parser.StatusSkipped:
				counts.skipped++
			}
			return nil
		}, 0); err != nil {
			return nil, testCounts{}, err
		}
	}

	return allTests, counts, nil
}

func (p *Parser) convertTest(test *TestResult, runHostResults []PerHostResult, defaultHostnames []string) (*parser.ParsedTest, error) {
	status, err := normalizeStatus(test.Status)
	if err != nil {
		return nil, fmt.Errorf("failed to normalize status for test %q: %w", test.TestName, err)
	}

	// Parse optional timestamps (best-effort: parse errors intentionally ignored, leaves nil)
	var startTime, endTime *time.Time
	if test.StartTime != nil {
		if t, parseErr := parseTimestamp(*test.StartTime); parseErr == nil {
			startTime = &t
		}
	}
	if test.EndTime != nil {
		if t, parseErr := parseTimestamp(*test.EndTime); parseErr == nil {
			endTime = &t
		}
	}

	// Create node participation
	nodes, err := extractNodes(test, runHostResults, defaultHostnames)
	if err != nil {
		return nil, err
	}

	// Extract failures for failed tests
	var failures []parser.ParsedFailure
	if status == parser.StatusFailed {
		failures, err = extractFailures(test)
		if err != nil {
			return nil, err
		}
	}

	metrics, err := extractMetrics(test)
	if err != nil {
		return nil, fmt.Errorf("extracting metrics for test %q: %w", test.TestName, err)
	}
	if endTime != nil {
		for i := range metrics {
			metrics[i].OccurredAt = ptr(*endTime)
		}
	}

	return &parser.ParsedTest{
		TestName:      test.TestName,
		ArtifactPath:  "", // v2 carries linkage via ParsedTest.ArtifactIDs into screentest_run_artifacts.result_id; ArtifactPath remains v1-only
		Status:        status,
		RetryCount:    0,
		RetryEligible: false,
		StartTime:     startTime,
		EndTime:       endTime,
		Nodes:         nodes,
		Failures:      failures,
		Metrics:       metrics,
		ArtifactIDs:   append([]string(nil), test.ArtifactIDs...),
	}, nil
}

// buildSummary creates ParsedSummary from raw data and counts
func (p *Parser) buildSummary(raw *RawResult, runID, testType string, counts testCounts, rootTimestamp time.Time) (*parser.ParsedSummary, error) {
	// Determine overall passed from result summary
	overallStatus, err := normalizeStatus(raw.ResultSummary.OverallStatus)
	if err != nil {
		return nil, fmt.Errorf("failed to normalize overall status: %w", err)
	}
	overallPassed := overallStatus == parser.StatusPassed

	// Normalize an explicit JSON null to nil so it lands as SQL NULL rather
	// than a jsonb 'null' value.
	extensions := raw.Extensions
	if string(extensions) == "null" {
		extensions = nil
	}

	return &parser.ParsedSummary{
		RunID:         runID,
		TestTimestamp: rootTimestamp,
		SchemaVersion: raw.SchemaVersion,
		TestType:      testType,
		ResultPath:    "",
		OverallPassed: overallPassed,
		TotalTests:    counts.passed + counts.failed + counts.skipped,
		PassedTests:   counts.passed,
		FailedTests:   counts.failed,
		SkippedTests:  counts.skipped,
		Extensions:    extensions,
	}, nil
}
