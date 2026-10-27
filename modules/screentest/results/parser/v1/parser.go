// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
)

// Parser implements the parser interface for schema versions 1.0.x
type Parser struct{}

const (
	// maxTestSuites limits the number of test suites processed to prevent memory exhaustion
	maxTestSuites = 10000
)

// Error types for different failure categories
var (
	// ErrExceededMaxTestSuites indicates the number of test suites exceeds the maximum allowed
	ErrExceededMaxTestSuites = errors.New("exceeded maximum test suites")

	// ErrDataCorruption indicates malformed or unparseable data
	ErrDataCorruption = errors.New("data corruption detected")
)

// Package-level status pointers (reused across multiple operations)
var (
	ptrStatusPassed = ptr(parser.StatusPassed)
	ptrStatusFailed = ptr(parser.StatusFailed)
)

// ptr is a generic helper that returns a pointer to any value.
// Needed because status constants cannot be directly addressed (&parser.StatusPassed is invalid).
func ptr[T any](t T) *T { return &t }

// statusToPtr maps status strings to their pointer equivalents.
// Returns error for unrecognized status values (fail-fast).
func statusToPtr(status string) (*string, error) {
	switch status {
	case parser.StatusPassed:
		return ptrStatusPassed, nil
	case parser.StatusFailed:
		return ptrStatusFailed, nil
	default:
		return nil, fmt.Errorf("unexpected status %q", status)
	}
}

// NewParser creates a new Parser for schema versions 1.0.x.
// The parser handles SNST and MNST test result formats.
func NewParser() *Parser {
	return &Parser{}
}

// SchemaVersion returns the highest schema version this parser supports.
// The v1 parser handles all 1.0.x versions (1.0.0, 1.0.1, 1.0.2).
func (p *Parser) SchemaVersion() string {
	return SchemaVersion102
}

// inferTestType determines test type from v1.0.x data based on member count.
// Returns SNST for single host, MNST for multiple hosts.
func (p *Parser) inferTestType(raw *RawResult) (string, error) {
	hostnames, err := getHostnames(raw)
	if err != nil {
		return "", err
	}

	switch len(hostnames) {
	case 0:
		return "", fmt.Errorf("cannot infer test type: no hostnames found")
	case 1:
		return "SNST", nil
	default:
		return "MNST", nil
	}
}

// Parse parses schema 1.0.x screentest results with automatic test type inference
func (p *Parser) Parse(ctx context.Context, data []byte, runID string) (*parser.ParsedResult, error) {
	// Parse JSON into raw structure
	var raw RawResult
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("failed to unmarshal JSON: %w", err)
	}

	// Infer test type from data
	testType, err := p.inferTestType(&raw)
	if err != nil {
		return nil, fmt.Errorf("failed to infer test type: %w", err)
	}

	// Get hostnames (same for all tests in this run)
	hostnames, err := getHostnames(&raw)
	if err != nil {
		return nil, err
	}

	// Single pass: extract results and count pass/fail
	testResults, passed, failed, err := p.extractResults(&raw, hostnames)
	if err != nil {
		return nil, fmt.Errorf("failed to extract results: %w", err)
	}

	// Build summary from extracted data
	summary := p.buildSummary(&raw, runID, testType, len(testResults), passed, failed)

	return &parser.ParsedResult{
		Summary: summary,
		Results: testResults,
	}, nil
}

// extractResults performs a single pass over all result entries, extracting
// test results and counting pass/fail. Results are processed in sorted order
// by artifact path for deterministic output.
func (p *Parser) extractResults(raw *RawResult, hostnames []string) ([]*parser.ParsedTest, int, int, error) {
	// Sort artifact paths for deterministic iteration
	artifactPaths := make([]string, 0, len(raw.Results))
	for path := range raw.Results {
		artifactPaths = append(artifactPaths, path)
	}
	sort.Strings(artifactPaths)

	var testResults []*parser.ParsedTest
	var passed, failed int

	for _, artifactPath := range artifactPaths {
		entryRaw := raw.Results[artifactPath]

		var entry ResultEntry
		if err := json.Unmarshal(entryRaw, &entry); err != nil {
			return nil, 0, 0, fmt.Errorf("failed to parse result entry %s: %w", artifactPath, err)
		}

		// Extract and normalize status (schema already validated it's PASS or FAIL)
		status, err := p.extractAndNormalizeStatus(&entry)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("failed to extract status for %s: %w", artifactPath, err)
		}

		// Count pass/fail
		if status == parser.StatusPassed {
			passed++
		} else {
			failed++
		}

		testName := extractTestIdentifier(&entry)

		var failures []parser.ParsedFailure
		if status == parser.StatusFailed {
			failures = extractStructuredFailures(artifactPath, &entry, raw.ExtendedResults)
		}

		nodes, err := p.createNodeParticipation(hostnames, status, artifactPath, raw.ExtendedResults)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("failed to create nodes for test %s: %w", artifactPath, err)
		}

		testResults = append(testResults, &parser.ParsedTest{
			TestName:      testName,
			ArtifactPath:  artifactPath,
			Status:        status,
			RetryCount:    0,
			RetryEligible: false,
			Nodes:         nodes,
			Failures:      failures,
		})
	}

	return testResults, passed, failed, nil
}

// extractAndNormalizeStatus extracts the result field from the ResultEntry
// and returns the normalized database status.
// Schema validation ensures result is PASS or FAIL, so we only need to map it.
func (p *Parser) extractAndNormalizeStatus(entry *ResultEntry) (string, error) {
	if entry == nil {
		return "", fmt.Errorf("entry cannot be nil")
	}
	switch entry.Result {
	case ResultPass:
		return parser.StatusPassed, nil
	case ResultFail:
		return parser.StatusFailed, nil
	default:
		return "", fmt.Errorf("unknown result value: %q (expected: PASS or FAIL)", entry.Result)
	}
}

// buildSummary creates a ParsedSummary from raw data and computed counts
func (p *Parser) buildSummary(raw *RawResult, runID, testType string, total, passed, failed int) *parser.ParsedSummary {
	// Convert Unix timestamp to time.Time
	testTimestamp := time.Unix(raw.DateTime, 0)

	// Schema version defaults to 1.0.0 if empty (legacy files without schema_version field)
	schemaVersion := raw.SchemaVersion
	if schemaVersion == "" {
		schemaVersion = SchemaVersion100
	}

	return &parser.ParsedSummary{
		RunID:         runID,
		TestTimestamp: testTimestamp,
		SchemaVersion: schemaVersion,
		TestType:      testType,
		ResultPath:    "", // Will be set by caller/repository
		OverallPassed: raw.Passed,
		TotalTests:    total,
		PassedTests:   passed,
		FailedTests:   failed,
		SkippedTests:  0, // 1.0.x doesn't have explicit skipped status
	}
}

// createNodeParticipation creates node participation records with per-node status
// based on test type (SNST/MNST) and extended_results correlation
func (p *Parser) createNodeParticipation(hostnames []string, status string, artifactPath string, extResults map[string]json.RawMessage) ([]parser.ParsedNode, error) {
	if len(hostnames) == 1 {
		return p.createNodesForSNST(hostnames, status)
	}
	return p.createNodesForMNST(hostnames, status, artifactPath, extResults)
}

// createNodesForSNST creates nodes for single-node tests
func (p *Parser) createNodesForSNST(hostnames []string, status string) ([]parser.ParsedNode, error) {
	statusPtr, err := statusToPtr(status)
	if err != nil {
		return nil, err
	}
	return []parser.ParsedNode{{
		Hostname:   hostnames[0],
		HostStatus: statusPtr,
	}}, nil
}

// fillNodes creates a slice of ParsedNode with all nodes set to the same status
func fillNodes(hostnames []string, statusPtr *string) []parser.ParsedNode {
	nodes := make([]parser.ParsedNode, len(hostnames))
	for i, hostname := range hostnames {
		nodes[i] = parser.ParsedNode{
			Hostname:   hostname,
			HostStatus: statusPtr,
		}
	}
	return nodes
}

// createNodesForMNST creates nodes for multi-node tests using extended_results correlation
func (p *Parser) createNodesForMNST(hostnames []string, status string, artifactPath string, extResults map[string]json.RawMessage) ([]parser.ParsedNode, error) {
	if status == parser.StatusPassed {
		// If the overall test passed, all nodes must have passed
		return fillNodes(hostnames, ptrStatusPassed), nil
	}

	extResult, err := findExtendedResultsByPath(extResults, artifactPath)
	if err != nil {
		// Check error type
		if errors.Is(err, ErrDataCorruption) {
			// Data corruption: fail fast instead of degrading
			return nil, fmt.Errorf("extended results data corruption for %s: %w", artifactPath, err)
		}
		// Unknown error type: propagate
		return nil, err
	}
	if extResult == nil {
		// Extended results not found - return an error since we can't determine per-node status
		return nil, fmt.Errorf("extended results not found for %s", artifactPath)
	}

	if hasCollective, allPassed := hasCollectiveTestSuites(extResult); hasCollective {
		if allPassed {
			// If the overall test passed, we would have returned early in this function.
			// Return an error since the extended results status conflicts with the test status.
			return nil, fmt.Errorf("extended results status conflicts with test status for %s", artifactPath)
		}
		return fillNodes(hostnames, ptrStatusFailed), nil
	}

	if hasPairwiseTestSuites(extResult) {
		// Pairwise tests can have a mix of passed and failed nodes if the overall test failed.
		failedNodes, err := extractNodesFromFailedPairs(extResult.TestSuites)
		if err != nil {
			// Check error type
			if errors.Is(err, ErrExceededMaxTestSuites) {
				// Exceeded max test suites: fail fast
				return nil, fmt.Errorf("exceeded maximum test suites in pairwise test analysis: %w", err)
			}
			// Unknown error type: propagate
			return nil, err
		}
		nodes := make([]parser.ParsedNode, len(hostnames))
		for i, hostname := range hostnames {
			shortHostname := parser.ShortHostname(hostname)
			var statusPtr *string
			if _, failed := failedNodes[shortHostname]; failed {
				statusPtr = ptrStatusFailed
			} else {
				statusPtr = ptrStatusPassed
			}
			nodes[i] = parser.ParsedNode{
				Hostname:   hostname,
				HostStatus: statusPtr,
			}
		}
		return nodes, nil
	}

	// No recognizable test pattern - fail fast instead of degrading
	return nil, fmt.Errorf("unable to determine per-node status for %s: no recognizable test pattern in extended results", artifactPath)
}
