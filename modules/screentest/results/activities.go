// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"

	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser/factory"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// Activities holds the dependencies for screentest results activities
type Activities struct {
	store         *Store
	logger        *slog.Logger
	parserMetrics *ParserMetrics
}

// NewActivities creates a new Activities instance with the given store, logger, and parser metrics.
func NewActivities(store *Store, logger *slog.Logger, parserMetrics *ParserMetrics) *Activities {
	return &Activities{
		store:         store,
		logger:        logger,
		parserMetrics: parserMetrics,
	}
}

// collectFailedTestsAndHostnames returns sorted lists of distinct failed test names and the
// hostnames that themselves failed. A multi-node test's Nodes slice contains every
// participating host with its individual HostStatus; consumers (e.g. Starlark retry
// drivers) treat the hostname list as "nodes to retry," so passing hosts must not
// leak in just because they shared a failed test with a bad peer.
func collectFailedTestsAndHostnames(parsedResult *parser.ParsedResult) ([]string, []string) {
	failedTests := make([]string, 0)
	failedHostnames := make([]string, 0)
	seen := make(map[string]struct{})
	seenTests := make(map[string]struct{})
	for _, test := range parsedResult.Results {
		if test.Status != StatusFailed {
			continue
		}
		// Several results can share a test name (one per target), so list each name once.
		if _, dup := seenTests[test.TestName]; !dup {
			seenTests[test.TestName] = struct{}{}
			failedTests = append(failedTests, test.TestName)
		}
		for _, host := range test.Nodes {
			if host.HostStatus == nil || *host.HostStatus != StatusFailed {
				continue
			}
			if _, dup := seen[host.Hostname]; dup {
				continue
			}
			seen[host.Hostname] = struct{}{}
			failedHostnames = append(failedHostnames, host.Hostname)
		}
	}
	sort.Strings(failedTests)
	sort.Strings(failedHostnames)
	return failedTests, failedHostnames
}

// ParseAndStoreResultsArgs contains the input for the parse and store activity
// All fields are serializable for Temporal's deterministic replay
type ParseAndStoreResultsArgs struct {
	// ResultFile is the file reference from object store (e.g., from validation.aggregate_results_to_file)
	ResultFile *scriptrt.File
	// RunID is the unique identifier for this test run (for idempotency and correlation)
	RunID string
}

// ParseAndStoreResultsResult contains the output from the parse and store activity
// Designed to provide useful information for workflow orchestration decisions
type ParseAndStoreResultsResult struct {
	// SummaryID is the database ID of the stored summary
	SummaryID int64
	// IsOverallPassed indicates if the screen test passed
	IsOverallPassed bool
	// FailedHostnames contains hostnames whose per-host status was FAILED in a
	// failed test. Passing/skipped/nil-status hosts that merely participated in
	// a failed multi-node test are not included.
	FailedHostnames []string
	// FailedTests contains names of tests that failed
	FailedTests []string
	// TotalTestCount is the total number of tests in the run
	TotalTestCount int
	// PassedTestCount is the number of passed tests
	PassedTestCount int
	// FailedTestCount is the number of failed tests
	FailedTestCount int
}

// ParseAndStoreResultsActivity parses screentest results and stores them in the database
//
// Error handling strategy:
//   - Non-retryable errors: Input validation, parse failures, override conflicts, file size limits, empty files
//   - Retryable errors: Database errors, file I/O errors (Temporal will retry)
//
// Steps:
//  1. Fetches the result file from object store
//  2. Parses the JSON using the appropriate version-specific parser
//  3. Stores results in database
//  4. Returns orchestration-relevant data
func (a *Activities) ParseAndStoreResultsActivity(ctx context.Context, args ParseAndStoreResultsArgs) (*ParseAndStoreResultsResult, error) {
	// Validate inputs - these are programming errors, fail fast
	if args.ResultFile == nil {
		return nil, temporal.NewNonRetryableApplicationError(
			"result_file is required",
			"InvalidInput",
			nil,
		)
	}

	if args.RunID == "" {
		return nil, temporal.NewNonRetryableApplicationError(
			"run_id is required",
			"InvalidInput",
			nil,
		)
	}

	result := &ParseAndStoreResultsResult{}

	a.logger.Info("parse_and_store_results: starting",
		"run_id", args.RunID,
		"file_path", args.ResultFile.Name)

	// Step 1: Fetch file from object store
	// Returns retryable errors for I/O issues, non-retryable for size/empty violations
	data, err := a.fetchFile(ctx, args.ResultFile)
	if err != nil {
		// Check if it's a non-retryable error (already wrapped by fetchFile)
		var nonRetryableErr *temporal.ApplicationError
		if errors.As(err, &nonRetryableErr) {
			return nil, err
		}
		// Retryable I/O error
		a.logger.Error("parse_and_store_results: fetch failed (will retry)",
			"run_id", args.RunID,
			"error", err)
		return nil, fmt.Errorf("failed to fetch result file: %w", err)
	}

	// Step 2: Parse JSON
	// Parse failures are non-retryable (invalid data won't fix itself)
	parsedResult, err := a.parseResults(ctx, data, args.RunID, args.ResultFile.FileSourceInternalID)
	if err != nil {
		a.logger.Error("parse_and_store_results: parse failed",
			"run_id", args.RunID,
			"file_path", args.ResultFile.Name,
			"error", err)
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("failed to parse results file '%s': %v", args.ResultFile.FileSourceInternalID, err),
			"ParseError",
			err,
		)
	}

	// Step 3: Store in database
	// Returns retryable errors for DB issues, non-retryable for override conflicts
	summaryID, err := a.store.StoreResult(ctx, parsedResult)
	if err != nil {
		// Check for override conflict - programming bug (shouldn't happen in normal operation)
		if errors.Is(err, ErrOverridesExist) {
			a.logger.Error("parse_and_store_results: overrides exist (programming error)",
				"run_id", args.RunID)
			return nil, temporal.NewNonRetryableApplicationError(
				"Bug: parse_and_store_results called after manual overrides already exist for this run_id. "+
					"This indicates concurrent execution, incorrect retry logic, or manual re-parsing. "+
					"Manual investigation required.",
				"OverridesExist",
				err,
			)
		}
		// Check for non-retryable errors (validation, programming errors)
		var nonRetryableErr *temporal.ApplicationError
		if errors.As(err, &nonRetryableErr) {
			return nil, err
		}
		// Retryable database error
		a.logger.Error("parse_and_store_results: store failed (will retry)",
			"run_id", args.RunID,
			"error", err)
		return nil, fmt.Errorf("failed to store results: %w", err)
	}

	// Step 4: Build success result with orchestration-relevant data
	result.SummaryID = summaryID
	result.IsOverallPassed = parsedResult.Summary.OverallPassed
	result.TotalTestCount = parsedResult.Summary.TotalTests
	result.PassedTestCount = parsedResult.Summary.PassedTests
	result.FailedTestCount = parsedResult.Summary.FailedTests

	result.FailedTests, result.FailedHostnames = collectFailedTestsAndHostnames(parsedResult)

	a.logger.Info("parse_and_store_results: completed",
		"run_id", args.RunID,
		"summary_id", summaryID,
		"is_overall_passed", result.IsOverallPassed,
		"total_test_count", result.TotalTestCount,
		"failed_test_count", result.FailedTestCount)

	return result, nil
}

// MaxResultFileSizeBytes is the maximum allowed size for result files.
// This limit prevents memory exhaustion from malicious or buggy aggregation.
// Production files are typically 720KB-1.4MB, so 100MB provides a comfortable safety margin.
const MaxResultFileSizeBytes = 100 * 1024 * 1024

// fetchFile retrieves file contents from object store.
// Returns non-retryable errors for size violations and empty files.
// Returns retryable errors for I/O failures.
func (a *Activities) fetchFile(ctx context.Context, file *scriptrt.File) ([]byte, error) {
	// Validate input parameter
	if file == nil {
		return nil, temporal.NewNonRetryableApplicationError(
			"file parameter cannot be nil",
			"InvalidArgument",
			nil,
		)
	}

	// Open file - retryable I/O error
	reader, err := file.Open(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to open file: %w", err)
	}
	defer func() {
		if closeErr := reader.Close(); closeErr != nil {
			a.logger.Warn("failed to close file reader",
				"file", file.Name,
				"error", closeErr)
		}
	}()

	// Check file size if available - fail fast for oversized files
	if file.Size > MaxResultFileSizeBytes {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("file too large: %d bytes (max %d)", file.Size, MaxResultFileSizeBytes),
			"FileTooLarge",
			nil,
		)
	}

	// Use LimitReader as safety net (file.Size metadata may be unreliable)
	limitedReader := io.LimitReader(reader, MaxResultFileSizeBytes+1)
	data, err := io.ReadAll(limitedReader)
	if err != nil {
		// I/O error during read - retryable
		return nil, fmt.Errorf("failed to read file: %w", err)
	}

	// Double-check size after reading
	if int64(len(data)) > MaxResultFileSizeBytes {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("file exceeds maximum size of %d bytes", MaxResultFileSizeBytes),
			"FileTooLarge",
			nil,
		)
	}

	// Empty file indicates validation workflow bug - fail fast
	if len(data) == 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			"file is empty - possible validation workflow bug",
			"EmptyFile",
			nil,
		)
	}

	return data, nil
}

// parseResults parses the JSON data using the appropriate version-specific parser
func (a *Activities) parseResults(ctx context.Context, data []byte, runID, resultPath string) (*parser.ParsedResult, error) {
	result, err := factory.Parse(ctx, data, runID)
	if err != nil {
		var pe *factory.ParseError
		if errors.As(err, &pe) {
			a.parserMetrics.Record(ctx, pe.SchemaVersion, StatusFailure, pe.Stage)
		}
		// Plain errors (input validation, infrastructure failures) produce no metric — intentional.
		return nil, fmt.Errorf("parser error: %w", err)
	}
	schemaVersion := result.Summary.SchemaVersion
	if schemaVersion == "" {
		a.logger.Warn("parse succeeded but SchemaVersion is empty; recording as 'unknown'", "run_id", runID)
		schemaVersion = "unknown"
	}
	a.parserMetrics.Record(ctx, schemaVersion, StatusSuccess, "")

	// Set the result path (S3 location)
	result.Summary.ResultPath = resultPath

	return result, nil
}
