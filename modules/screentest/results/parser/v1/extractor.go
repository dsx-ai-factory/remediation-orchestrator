// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v1

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
)

// getHostnames extracts the list of hostnames from raw data.
// Prefers member_names over members for consistency.
func getHostnames(raw *RawResult) ([]string, error) {
	if len(raw.MemberNames) > 0 {
		return raw.MemberNames, nil
	}
	if len(raw.Members) > 0 {
		return raw.Members, nil
	}
	return nil, fmt.Errorf("no hostname data found: both member_names and members are empty")
}

// matchesResultDirectory checks if extendedKey is in the same directory tree as artifactPath
// This is more deterministic than fuzzy matching and uses actual path hierarchy
func matchesResultDirectory(artifactPath, extendedKey string) bool {
	// Get directory of the result file
	// ".../logs-nvssvt/dgemm/results.json" → ".../logs-nvssvt/dgemm"
	resultDir := filepath.Dir(artifactPath)

	// Check if extended result is in the same directory or subdirectory
	// Matches: ".../logs-nvssvt/dgemm/extended_results.json"
	// And:     ".../logs-nvssvt/dgemm/NVSSVT_Logs_.../FailureSummary.json"
	return strings.HasPrefix(extendedKey, resultDir+"/") || filepath.Dir(extendedKey) == resultDir
}

// extractTestIdentifier extracts a clean test name from result entry
// Uses the command field from wfrun which reliably contains the test name
// Examples:
//
//	"/opt/bin/wrappers/healthcheck --from-host" → "healthcheck"
//	"/opt/screen_test/screen.py snst --test single_node_nccl" → "single_node_nccl"
//	"/opt/screen_test/screen.py --debug nvssvt --test dgemm" → "nvssvt"
//	"dcgmi diag -r 4 ..." → "dcgmi"
func extractTestIdentifier(entry *ResultEntry) string {
	// Try to get command from wfrun
	command := ""
	if entry.Wfrun != nil {
		command = strings.TrimSpace(entry.Wfrun.Command)
	}

	if command == "" {
		return "unknown"
	}

	commandLower := strings.ToLower(command)

	// Strategy 1: Look for known test names in command (simple and reliable)
	// KnownTestNames is ordered with more specific names first (nccl_loopback before nccl)
	for _, testName := range KnownTestNames {
		if strings.Contains(commandLower, testName) {
			return testName
		}
	}

	// Strategy 2: Parse /opt/bin/wrappers/TESTNAME pattern
	if strings.Contains(command, "/opt/bin/wrappers/") {
		parts := strings.Split(command, "/opt/bin/wrappers/")
		if len(parts) > 1 {
			testCmd := strings.Fields(parts[1])
			if len(testCmd) > 0 {
				return testCmd[0]
			}
		}
	}

	// Strategy 3: screen.py --test TESTNAME pattern
	// Note: Don't use --debug flag as that might return the test type (nvssvt)
	// instead of the specific test name
	if strings.Contains(command, "screen.py") && strings.Contains(command, "--test") {
		parts := strings.Split(command, "--test")
		if len(parts) > 1 {
			args := strings.Fields(strings.TrimSpace(parts[1]))
			if len(args) > 0 {
				return args[0]
			}
		}
	}

	return "unknown"
}

// extractStructuredFailures extracts individual failures from a test result,
// preserving the relationship between test steps and their errors.
// Returns empty slice for passed tests or if no failure structure can be extracted.
func extractStructuredFailures(
	artifactPath string,
	entry *ResultEntry,
	extendedResultsJSON map[string]json.RawMessage,
) []parser.ParsedFailure {
	var failures []parser.ParsedFailure
	testName := extractTestIdentifier(entry)

	// Try to find matching extended results for this artifact
	for extKey, extRaw := range extendedResultsJSON {
		// Only process extended results that match this artifact's directory
		if !matchesResultDirectory(artifactPath, extKey) {
			continue
		}

		// Try to unmarshal as HealthcheckResult
		var healthcheckResult HealthcheckResult
		if err := json.Unmarshal(extRaw, &healthcheckResult); err == nil && len(healthcheckResult.FailedDetail) > 0 {
			for _, detail := range healthcheckResult.FailedDetail {
				stepName := strings.TrimSpace(detail.Name)
				if stepName != "" && len(detail.Error) > 0 {
					// Filter out empty strings from errors
					var nonEmptyErrors []string
					for _, errMsg := range detail.Error {
						if trimmed := strings.TrimSpace(errMsg); trimmed != "" {
							nonEmptyErrors = append(nonEmptyErrors, trimmed)
						}
					}

					if len(nonEmptyErrors) > 0 {
						failure := parser.ParsedFailure{
							TestName:     testName,
							TestStep:     &stepName,
							ErrorMessage: strings.Join(nonEmptyErrors, "\n"),
						}
						failures = append(failures, failure)
					}
				}
			}
		}

		// Try to unmarshal as NVSSVTFailureSummaryResult
		var nvssvtResult NVSSVTFailureSummaryResult
		if err := json.Unmarshal(extRaw, &nvssvtResult); err == nil && len(nvssvtResult.FailureSummary) > 0 {
			for _, summary := range nvssvtResult.FailureSummary {
				stepName := strings.TrimSpace(summary.TestName)
				failureReason := strings.TrimSpace(summary.FailureReasons)

				if stepName != "" && failureReason != "" {
					failure := parser.ParsedFailure{
						TestName:     testName,
						TestStep:     &stepName,
						ErrorMessage: failureReason,
					}
					failures = append(failures, failure)
				}
			}
		}
	}

	// If no structured failures found, create single failure from basic message
	// (for simple failures without sub-structure)
	if len(failures) == 0 {
		if msg := strings.TrimSpace(entry.Message); msg != "" {
			failure := parser.ParsedFailure{
				TestName:     testName,
				TestStep:     nil, // Simple failure - no step
				ErrorMessage: msg,
			}
			failures = append(failures, failure)
		}
	}

	return failures
}

// findExtendedResultsByPath correlates extended_results with test result by artifact path
func findExtendedResultsByPath(extResults map[string]json.RawMessage, artifactPath string) (*ExtendedResults, error) {
	if !strings.HasSuffix(artifactPath, "/results.json") {
		return nil, fmt.Errorf("%w: unexpected artifact path format: %s (expected suffix: /results.json)",
			ErrDataCorruption, artifactPath)
	}

	baseDir := strings.TrimSuffix(artifactPath, "/results.json")
	extPath := baseDir + "/extended_results.json"

	extRaw, exists := extResults[extPath]
	if !exists {
		return nil, nil
	}

	var extResult ExtendedResults
	if err := json.Unmarshal(extRaw, &extResult); err != nil {
		return nil, fmt.Errorf("%w: failed to unmarshal extended_results: %w",
			ErrDataCorruption, err)
	}

	return &extResult, nil
}

// hasCollectiveTestSuites checks if extended_results contains collective tests (nodes: ["*"]).
// Returns (exists, allPassed) where exists indicates presence of collective suites,
// and allPassed indicates whether all collective suites passed.
// Only checks top-level test_suites; nested suites are ignored.
// Production data always has collective markers at the top level when present.
func hasCollectiveTestSuites(extResult *ExtendedResults) (bool, bool) {
	hasCollective := false
	allPassed := true
	for _, suite := range extResult.TestSuites {
		if len(suite.Nodes) == 1 && suite.Nodes[0] == "*" {
			hasCollective = true
			if !suite.Passed {
				allPassed = false
			}
		}
	}
	return hasCollective, allPassed
}

// hasPairwiseTestSuites checks if extended_results contains pairwise node tests.
// Heuristic: any test_suite with exactly 2 nodes is considered pairwise.
// This assumption holds for current MNST test types but may need adjustment if
// future tests use 2-node groups for non-pairwise comparisons.
func hasPairwiseTestSuites(extResult *ExtendedResults) bool {
	for _, suite := range extResult.TestSuites {
		if len(suite.Nodes) == 2 {
			return true
		}
	}
	return false
}

// extractNodesFromFailedPairs collects nodes appearing in failed pairwise test_suites.
// Normalizes hostnames to short form for consistent matching with member_names.
func extractNodesFromFailedPairs(testSuites []TestSuite) (map[string]struct{}, error) {
	if len(testSuites) > maxTestSuites {
		return nil, fmt.Errorf("%w: test_suites count %d exceeds maximum %d",
			ErrExceededMaxTestSuites, len(testSuites), maxTestSuites)
	}

	failedNodes := make(map[string]struct{}, len(testSuites)*2)
	for _, suite := range testSuites {
		if len(suite.Nodes) == 2 && !suite.Passed {
			// Normalize both nodes to short hostname form for consistent lookup
			failedNodes[parser.ShortHostname(suite.Nodes[0])] = struct{}{}
			failedNodes[parser.ShortHostname(suite.Nodes[1])] = struct{}{}
		}
	}
	return failedNodes, nil
}
