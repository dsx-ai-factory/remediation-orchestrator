// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/sliceutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// Sentinel errors for validation scenarios
var (
	ErrOverridesExist      = errors.New("cannot re-parse: manual overrides exist for this run")
	ErrInvalidStatusFilter = errors.New("invalid status filter value")
	ErrRunExists           = errors.New("a screentest run is already kept under this run_id")
)

// validTestStatuses is the set of values accepted by the screentest_test_status
// PostgreSQL enum. Used to reject invalid filter input before it reaches the DB.
var validTestStatuses = map[string]bool{
	StatusPassed:    true,
	StatusFailed:    true,
	StatusSkipped:   true,
	StatusErrored:   true,
	StatusUnknown:   true,
	StatusCancelled: true,
}

// validateStatuses returns an error if any value is not in the allowed set.
func validateStatuses(values []string, allowed map[string]bool) error {
	for _, v := range values {
		if !allowed[v] {
			return fmt.Errorf("%w: %q", ErrInvalidStatusFilter, v)
		}
	}
	return nil
}

// ValidateStatuses checks that every value is a valid screentest_test_status enum member.
func ValidateStatuses(values []string) error {
	return validateStatuses(values, validTestStatuses)
}

// Pagination constants
const (
	defaultPageSize = 25
	MaxPageSize     = 200
	MaxPage         = 10000
	// MaxBatchSize caps the number of IDs accepted by batch write operations.
	MaxBatchSize = 200
	// MaxArtifactsPerRun caps how many run-level artifacts a single run may
	// declare. This is a producer-sanity ceiling, not a technical batch limit:
	// the COPY-based insert and the 100MB result-file cap could absorb far more.
	// A run exceeding this is almost certainly a misbehaving producer (e.g.
	// per-iteration logs or leaked temp files in the artifact list), so we
	// reject it loudly rather than persist it.
	MaxArtifactsPerRun = 1000
	// MaxReadBatchSize caps the number of IDs accepted by batch read operations.
	// Set much higher than MaxBatchSize since reads are cheaper, but still bounded
	// to prevent unbounded ANY(@ids) clauses as run counts grow.
	MaxReadBatchSize = 10000
)

// Column IDs shared between the data store (sort/filter keys) and UI table
// definitions (Column.ID). Keeping these as exported constants prevents silent
// fallback to the default sort when one side drifts out of sync.
const (
	ColTestName  = "test_name"
	ColStatus    = "status"
	ColDuration  = "duration"
	ColRetries   = "retries"
	ColNotes     = "notes"
	ColPhaseName = "phase_name"

	ColTestTimestamp = "test_timestamp"
	ColHostname      = "hostname"
	ColHostStatus    = "host_status"
	ColResultStatus  = "result_status"
	ColRunID         = "run_id"
	ColStartTime     = "start_time"
	ColEndTime       = "end_time"
	ColOverridden    = "overridden"
	ColTags          = "tags"

	ColRowNumber = "_row_num"

	ColMetricName          = "metric_name"
	ColMetricValue         = "metric_value"
	ColMetricValueDelta    = "metric_value_delta"
	ColMetricPassed        = "metric_passed"
	ColMetricExpectedValue = "metric_expected_value"
	ColMetricThresholdMin  = "metric_threshold_min"
	ColMetricThresholdMax  = "metric_threshold_max"
	ColMetricUnit          = "metric_unit"
)

// historyTimeBufferDays is the number of days to extend the time filter when querying
// screentest_history. This buffer ensures child events are captured even if their
// timestamps slightly predate the filter window.
const historyTimeBufferDays = 1

// Store provides database operations for screentest results
type Store struct {
	pool    *pgxpool.Pool
	metrics *StoreMetrics
}

// NewStore creates a new Store. metrics comes from InitStoreMetrics; passing
// nil disables metric recording (the storeMetrics methods are nil-safe).
func NewStore(pool *pgxpool.Pool, metrics *StoreMetrics) *Store {
	return &Store{pool: pool, metrics: metrics}
}

// StoreResult stores a parsed result in the database, recording metrics on completion.
func (s *Store) StoreResult(ctx context.Context, result *parser.ParsedResult) (int64, error) {
	var summaryID int64
	err := s.ObserveStore(func() error {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return fmt.Errorf("failed to begin transaction: %w", err)
		}
		defer tx.Rollback(ctx)
		summaryID, err = s.writeResult(ctx, tx, result, true)
		if err != nil {
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("failed to commit transaction: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return summaryID, nil
}

// StoreNewResultInTx stores a parsed result as part of the caller's transaction, so the
// result lands only if whatever else the caller writes does. The caller commits, and
// records metrics by wrapping the write and its commit in ObserveStore. Unlike
// StoreResult it never replaces a run: when a summary is already kept under the result's
// run_id it returns ErrRunExists, so a caller that picks its own run_id cannot overwrite a
// run written by someone else.
func (s *Store) StoreNewResultInTx(ctx context.Context, tx pgx.Tx, result *parser.ParsedResult) (int64, error) {
	return s.writeResult(ctx, tx, result, false)
}

func (s *Store) DeleteResultInTx(ctx context.Context, tx pgx.Tx, runID string) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	if _, err := tx.Exec(ctx, `
		DELETE FROM screentest_run_summaries
		WHERE tenant_uuid = @tenant_uuid AND run_id = @run_id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "run_id": runID},
	); err != nil {
		return fmt.Errorf("failed to delete screentest run %q: %w", runID, err)
	}
	return nil
}

// ObserveStore runs store as one screentest store operation and records its duration and
// outcome. A caller of StoreNewResultInTx wraps both the write and its commit, so a write
// whose transaction fails to commit counts as an error.
func (s *Store) ObserveStore(store func() error) error {
	const op = "store_result"
	s.metrics.recordResult(op, "total")
	start := time.Now()

	err := store()

	status := "success"
	if err != nil {
		status = "error"
	}
	s.metrics.recordDuration(op, status, time.Since(start).Seconds())
	if err != nil {
		s.metrics.recordResult(op, "error")
	}
	return err
}

// writeResult takes the transaction from its caller so StoreResult can commit the result on
// its own while StoreNewResultInTx commits it together with the caller's writes. replace is
// true only for a workflow's own run_id, which a re-parse must be able to overwrite; any
// other run_id may already belong to someone else, so the write is refused with ErrRunExists.
func (s *Store) writeResult(ctx context.Context, tx pgx.Tx, result *parser.ParsedResult, replace bool) (int64, error) {
	if result == nil {
		return 0, fmt.Errorf("result cannot be nil")
	}
	if result.Summary == nil {
		return 0, fmt.Errorf("result.Summary cannot be nil")
	}
	// Reject a misbehaving producer before doing any DB work; see MaxArtifactsPerRun.
	if len(result.Artifacts) > MaxArtifactsPerRun {
		return 0, fmt.Errorf("run %q declares %d artifacts, exceeding the %d-per-run limit; this indicates a misbehaving producer", result.Summary.RunID, len(result.Artifacts), MaxArtifactsPerRun)
	}

	// Validate and insert/update summary
	summaryID, err := s.upsertSummary(ctx, tx, result.Summary, replace)
	if err != nil {
		return 0, fmt.Errorf("failed to upsert summary: %w", err)
	}

	// Check for existing overrides before deleting results
	// This prevents accidental loss of manual override audit trails
	hasOverrides, err := s.hasExistingOverrides(ctx, tx, summaryID)
	if err != nil {
		return 0, fmt.Errorf("failed to check for overrides: %w", err)
	}
	if hasOverrides {
		return 0, ErrOverridesExist
	}

	// Delete existing results for this summary (safe now - no overrides exist).
	err = s.deleteOldResults(ctx, tx, summaryID)
	if err != nil {
		return 0, fmt.Errorf("failed to delete old results: %w", err)
	}

	// Batch insert test results and get their IDs
	resultIDs, err := s.insertTestResults(ctx, tx, summaryID, result.Results)
	if err != nil {
		return 0, fmt.Errorf("failed to insert test results: %w", err)
	}

	// Bulk insert nodes
	err = s.insertNodesForTestResult(ctx, tx, result.Results, resultIDs)
	if err != nil {
		return 0, fmt.Errorf("failed to insert nodes for test result: %w", err)
	}

	// Bulk insert failures
	err = s.insertFailures(ctx, tx, result.Results, resultIDs)
	if err != nil {
		return 0, fmt.Errorf("failed to insert failures: %w", err)
	}

	err = s.insertMetrics(ctx, tx, summaryID, result.Results, resultIDs)
	if err != nil {
		return 0, fmt.Errorf("failed to insert metrics: %w", err)
	}

	// Build the per-artifact owning result_id (first test wins) from each
	// test's ArtifactIDs, then write artifacts with that linkage in one CopyFrom.
	extToResultID, err := buildExtToResultID(result.Results, resultIDs, result.Artifacts)
	if err != nil {
		return 0, err
	}

	err = s.deleteOldArtifacts(ctx, tx, summaryID)
	if err != nil {
		return 0, fmt.Errorf("failed to delete old artifacts: %w", err)
	}

	err = s.insertArtifacts(ctx, tx, summaryID, result.Artifacts, extToResultID)
	if err != nil {
		return 0, fmt.Errorf("failed to insert artifacts: %w", err)
	}

	return summaryID, nil
}

// buildExtToResultID picks the first test result that references each artifact
// UUID via ParsedTest.ArtifactIDs and returns the artifactID -> resultID map
// used to populate screentest_run_artifacts.result_id. Later tests that name
// the same UUID are silently dropped (first-wins) — this is the single-owner
// contract documented on ParsedTest.ArtifactIDs. A consequence: report pages
// for the dropped tests show no linkage to the shared artifact. If shared
// UUIDs across tests become common, the column needs to grow into a join
// table (see ScreentestRunArtifact.ResultID godoc). Errors if any per-test
// ArtifactID does not appear in artifacts (parser already validates, but the
// store layer guards against malformed callers).
func buildExtToResultID(results []*parser.ParsedTest, resultIDs []int64, artifacts []*parser.ParsedArtifact) (map[string]int64, error) {
	if len(results) != len(resultIDs) {
		return nil, fmt.Errorf("results/resultIDs length mismatch: %d vs %d", len(results), len(resultIDs))
	}
	known := make(map[string]struct{}, len(artifacts))
	for _, a := range artifacts {
		known[a.ArtifactID] = struct{}{}
	}
	out := make(map[string]int64)
	var unresolvedErrs []error
	for i, t := range results {
		for _, ext := range t.ArtifactIDs {
			if _, ok := known[ext]; !ok {
				unresolvedErrs = append(unresolvedErrs, fmt.Errorf("test %q references unknown artifact_id %q", t.TestName, ext))
				continue
			}
			if _, claimed := out[ext]; claimed {
				continue
			}
			out[ext] = resultIDs[i]
		}
	}
	if len(unresolvedErrs) > 0 {
		return nil, errors.Join(unresolvedErrs...)
	}
	return out, nil
}

// GetResultsBySummaryID retrieves all test results for a summary
func (s *Store) GetResultsBySummaryID(ctx context.Context, summaryID int64) ([]*ScreentestRunResult, error) {
	if summaryID <= 0 {
		return nil, fmt.Errorf("summaryID must be positive, got %d", summaryID)
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT id, summary_id, test_name, artifact_path, status, overridden,
		       retry_count, retry_eligible,
		       start_time, end_time, created_at, updated_at
		FROM screentest_run_results
		WHERE tenant_uuid = @tenant_uuid
		  AND summary_id = @summary_id
		ORDER BY test_name`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"summary_id":  summaryID,
		})
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}

	results, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[ScreentestRunResult])
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}

	return results, nil
}

// GetResultsBySummaryIDArgs contains filter options for paginated summary results.
type GetResultsBySummaryIDArgs struct {
	SummaryID    int64
	StatusFilter string // comma-separated statuses (e.g. "FAILED,ERRORED")
	TestName     string // partial match (case-insensitive)
	SortColumn   string
	SortDir      string
	Page         int
	PageSize     int
}

// GetResultsBySummaryIDResult contains the paginated query results.
type GetResultsBySummaryIDResult struct {
	Rows       []*ScreentestRunResult
	TotalCount int
}

// GetResultsBySummaryIDPaginated retrieves test results for a summary with
// sorting, filtering, and pagination pushed to the database.
func (s *Store) GetResultsBySummaryIDPaginated(ctx context.Context, opts GetResultsBySummaryIDArgs) (*GetResultsBySummaryIDResult, error) {
	if opts.SummaryID <= 0 {
		return nil, fmt.Errorf("summaryID must be positive, got %d", opts.SummaryID)
	}
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.Page > MaxPage {
		opts.Page = MaxPage
	}
	if opts.PageSize <= 0 {
		opts.PageSize = defaultPageSize
	}
	if opts.PageSize > MaxPageSize {
		opts.PageSize = MaxPageSize
	}
	if opts.SortColumn == "" {
		opts.SortColumn = ColTestName
	}
	if opts.SortDir == "" {
		opts.SortDir = "asc"
	}

	validSortColumns := map[string]string{
		ColTestName: "test_name",
		ColStatus:   "status",
		ColDuration: "EXTRACT(EPOCH FROM (end_time - start_time))",
		ColRetries:  "retry_count",
	}
	sortCol, ok := validSortColumns[opts.SortColumn]
	if !ok {
		sortCol = "test_name"
	}

	sortDir := "ASC"
	if opts.SortDir == "desc" {
		sortDir = "DESC"
	}

	// Duration is computed from nullable timestamps (start_time, end_time).
	// NULLS LAST ensures tests without timing data always sort to the bottom
	// regardless of whether the sort direction is ASC or DESC.
	nullsClause := ""
	if opts.SortColumn == ColDuration {
		nullsClause = "NULLS LAST"
	}

	var statuses []string
	if opts.StatusFilter != "" {
		statuses = sliceutil.SplitAndTrim(opts.StatusFilter)
		if err := validateStatuses(statuses, validTestStatuses); err != nil {
			return nil, err
		}
	}

	statusClause := "TRUE"
	if len(statuses) > 0 {
		statusClause = "status::text = ANY(@statuses)"
	}

	testNameClause := "TRUE"
	if opts.TestName != "" {
		testNameClause = "POSITION(LOWER(@test_name) IN LOWER(test_name)) > 0"
	}

	offset := (opts.Page - 1) * opts.PageSize

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	args := pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"summary_id":  opts.SummaryID,
		"statuses":    statuses,
		"test_name":   opts.TestName,
		"limit":       opts.PageSize,
		"offset":      offset,
	}

	type resultRow struct {
		ScreentestRunResult
		TotalCount int `db:"total_count"`
	}

	query := fmt.Sprintf(`
		SELECT id, summary_id, test_name, artifact_path, status, overridden,
		       retry_count, retry_eligible,
		       start_time, end_time, created_at, updated_at,
		       COUNT(*) OVER() AS total_count
		FROM screentest_run_results
		WHERE tenant_uuid = @tenant_uuid
		  AND summary_id = @summary_id
		  AND %s
		  AND %s
		ORDER BY %s %s %s, id ASC
		LIMIT @limit OFFSET @offset
	`, statusClause, testNameClause, sortCol, sortDir, nullsClause)

	rows, err := s.pool.Query(ctx, query, args)
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}
	collected, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[resultRow])
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}

	totalCount := 0
	if len(collected) > 0 {
		totalCount = collected[0].TotalCount
	}
	results := make([]*ScreentestRunResult, len(collected))
	for i, r := range collected {
		results[i] = &r.ScreentestRunResult
	}

	return &GetResultsBySummaryIDResult{
		Rows:       results,
		TotalCount: totalCount,
	}, nil
}

// GetFailuresBySummaryID retrieves all failures for all tests in a summary
// Useful for getting an overview of all failures in a test run
func (s *Store) GetFailuresBySummaryID(ctx context.Context, summaryID int64) ([]*ScreentestTestFailure, error) {
	if summaryID <= 0 {
		return nil, fmt.Errorf("summaryID must be positive, got %d", summaryID)
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT f.id, f.result_id, f.test_name, f.test_step, f.error_message,
		       f.normalized_reason, f.failure_category, f.failure_severity, f.likely_root_cause,
		       f.created_at
		FROM screentest_test_failures f
		JOIN screentest_run_results r ON f.result_id = r.id AND r.tenant_uuid = f.tenant_uuid
		WHERE f.tenant_uuid = @tenant_uuid
		  AND r.summary_id = @summary_id
		ORDER BY f.id`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"summary_id":  summaryID,
		})
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}

	failures, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[ScreentestTestFailure])
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}

	return failures, nil
}

// GetScreentestRunSummary retrieves a parsed summary by run ID
// Returns the parsed summary on success, or an error if the query fails or no summary is found
func (s *Store) GetScreentestRunSummary(ctx context.Context, runID string) (*parser.ParsedSummary, error) {
	if runID == "" {
		return nil, fmt.Errorf("runID is required")
	}

	query := `
	SELECT run_id, test_timestamp, schema_version, test_type, result_path,
		       overall_passed, total_tests, passed_tests, failed_tests, skipped_tests,
		       extensions
		FROM screentest_run_summaries
		WHERE tenant_uuid = @tenant_uuid
		  AND run_id = @run_id`

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	args := pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"run_id":      runID,
	}
	row, err := s.pool.Query(ctx, query, args)
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}
	defer row.Close()

	// run_id is unique, so we should only have one row
	parsedSummary, err := pgx.CollectOneRow(row, pgx.RowToAddrOfStructByName[parser.ParsedSummary])
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrParsedSummaryNotFound
		}
		return nil, fmt.Errorf("failed to collect row: %w", err)
	}

	return parsedSummary, nil
}

// upsertSummary validates and inserts or updates a summary record
// Returns the summary ID on success
func (s *Store) upsertSummary(ctx context.Context, tx pgx.Tx, parsedSummary *parser.ParsedSummary, replace bool) (int64, error) {
	// Convert parser.ParsedSummary to ScreentestRunSummary for validation
	summary := &ScreentestRunSummary{
		ParsedSummary: *parsedSummary,
		// DB fields default to zero values, will be set by database
	}

	// Validate summary
	if validateErr := summary.Validate(); validateErr != nil {
		return 0, fmt.Errorf("invalid summary: %w", validateErr)
	}

	// UPSERT so a workflow re-parse replaces its own run; insert-only otherwise.
	onConflict := `DO NOTHING`
	if replace {
		onConflict = `DO UPDATE SET
			test_timestamp = EXCLUDED.test_timestamp,
			schema_version = EXCLUDED.schema_version,
			test_type = EXCLUDED.test_type,
			result_path = EXCLUDED.result_path,
			overall_passed = EXCLUDED.overall_passed,
			total_tests = EXCLUDED.total_tests,
			passed_tests = EXCLUDED.passed_tests,
			failed_tests = EXCLUDED.failed_tests,
			skipped_tests = EXCLUDED.skipped_tests,
			extensions = EXCLUDED.extensions,
			updated_at = NOW()`
	}
	var summaryID int64
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	insertErr := tx.QueryRow(ctx, `
		INSERT INTO screentest_run_summaries (
			tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path,
			overall_passed, overridden, total_tests, passed_tests, failed_tests, skipped_tests,
			extensions
		) VALUES (
			@tenant_uuid, @run_id, @test_timestamp, @schema_version, @test_type, @result_path,
			@overall_passed, @overridden, @total_tests, @passed_tests, @failed_tests, @skipped_tests,
			@extensions
		)
		ON CONFLICT (tenant_uuid, run_id) `+onConflict+`
		RETURNING id`,
		pgx.NamedArgs{
			"tenant_uuid":    tenantUUID,
			"run_id":         parsedSummary.RunID,
			"test_timestamp": parsedSummary.TestTimestamp,
			"schema_version": parsedSummary.SchemaVersion,
			"test_type":      parsedSummary.TestType,
			"result_path":    parsedSummary.ResultPath,
			"overall_passed": parsedSummary.OverallPassed,
			"overridden":     false,
			"total_tests":    parsedSummary.TotalTests,
			"passed_tests":   parsedSummary.PassedTests,
			"failed_tests":   parsedSummary.FailedTests,
			"skipped_tests":  parsedSummary.SkippedTests,
			"extensions":     parsedSummary.Extensions,
		},
	).Scan(&summaryID)
	if !replace && errors.Is(insertErr, pgx.ErrNoRows) {
		return 0, fmt.Errorf("%w: %q", ErrRunExists, parsedSummary.RunID)
	}
	if insertErr != nil {
		return 0, fmt.Errorf("failed to insert summary: %w", insertErr)
	}

	return summaryID, nil
}

// hasExistingOverrides checks if any manual overrides exist for this summary
// Returns true if overrides exist, false otherwise, and any database error
func (s *Store) hasExistingOverrides(ctx context.Context, tx pgx.Tx, summaryID int64) (bool, error) {
	var hasOverrides bool
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	// Use separate EXISTS clauses with OR for short-circuit evaluation
	err := tx.QueryRow(ctx, `
		SELECT EXISTS(
			-- Check for RESULT overrides (linked to summary)
			SELECT 1 FROM screentest_overrides WHERE tenant_uuid = @tenant_uuid AND summary_id = @summary_id
		) OR EXISTS(
			-- Check for TEST_CASE overrides (linked to results)
			SELECT 1 FROM screentest_overrides o
			JOIN screentest_run_results r ON o.result_id = r.id AND r.tenant_uuid = o.tenant_uuid
			WHERE o.tenant_uuid = @tenant_uuid AND r.summary_id = @summary_id
		)`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"summary_id":  summaryID,
		}).Scan(&hasOverrides)
	if err != nil {
		return false, fmt.Errorf("failed to check for existing overrides: %w", err)
	}
	return hasOverrides, nil
}

// deleteOldResults deletes existing test results for the given summary
// This is safe to call after checking for overrides
func (s *Store) deleteOldResults(ctx context.Context, tx pgx.Tx, summaryID int64) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err := tx.Exec(ctx, `
		DELETE FROM screentest_run_results WHERE tenant_uuid = @tenant_uuid AND summary_id = @summary_id`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"summary_id":  summaryID,
		})
	if err != nil {
		return fmt.Errorf("failed to delete old results: %w", err)
	}
	return nil
}

// insertTestResults batch inserts test results and returns their IDs
func (s *Store) insertTestResults(ctx context.Context, tx pgx.Tx, summaryID int64, results []*parser.ParsedTest) ([]int64, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	// Batch insert test results using pgx.Batch to get result IDs
	batch := &pgx.Batch{}
	for _, testResult := range results {
		batch.Queue(`
			INSERT INTO screentest_run_results (
				tenant_uuid, summary_id, test_name, artifact_path, status,
				retry_count, retry_eligible,
				start_time, end_time
			) VALUES (
				@tenant_uuid, @summary_id, @test_name, @artifact_path, @status,
				@retry_count, @retry_eligible,
				@start_time, @end_time
			) RETURNING id`,
			pgx.NamedArgs{
				"tenant_uuid":    tenantUUID,
				"summary_id":     summaryID,
				"test_name":      testResult.TestName,
				"artifact_path":  testResult.ArtifactPath,
				"status":         testResult.Status,
				"retry_count":    testResult.RetryCount,
				"retry_eligible": testResult.RetryEligible,
				"start_time":     testResult.StartTime,
				"end_time":       testResult.EndTime,
			},
		)
	}

	// Execute batch and collect result IDs
	batchResults := tx.SendBatch(ctx, batch)
	resultIDs := make([]int64, len(results))
	for i := range results {
		var resultID int64
		if scanErr := batchResults.QueryRow().Scan(&resultID); scanErr != nil {
			batchResults.Close()
			return nil, fmt.Errorf("failed to insert test result %s: %w", results[i].TestName, scanErr)
		}
		resultIDs[i] = resultID
	}
	if closeErr := batchResults.Close(); closeErr != nil {
		return nil, fmt.Errorf("failed to close batch results: %w", closeErr)
	}

	return resultIDs, nil
}

// insertNodesForTestResult bulk inserts node data for test results using CopyFrom.
//
// Hostnames are folded to their leading label here rather than in each parser:
// this is the only production writer of screentest_run_results_nodes.hostname,
// so one fold covers every schema version and every read compares exactly.
func (s *Store) insertNodesForTestResult(ctx context.Context, tx pgx.Tx, results []*parser.ParsedTest, resultIDs []int64) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	// Collect all nodes for bulk insert
	var allNodes [][]any
	for i, testResult := range results {
		for _, node := range testResult.Nodes {
			allNodes = append(allNodes, []any{tenantUUID, resultIDs[i], parser.ShortHostname(node.Hostname), node.HostStatus})
		}
	}

	// Bulk insert nodes using CopyFrom
	if len(allNodes) > 0 {
		_, err := tx.CopyFrom(
			ctx,
			pgx.Identifier{"screentest_run_results_nodes"},
			[]string{"tenant_uuid", "result_id", "hostname", "host_status"},
			pgx.CopyFromRows(allNodes),
		)
		if err != nil {
			return fmt.Errorf("failed to bulk insert nodes: %w", err)
		}
	}

	return nil
}

// upperCategory uppercases c; nil stays nil so unclassified failures remain
// NULL. A local helper because importing screentest.normalizeCategory would
// cycle (screentest imports results).
func upperCategory(c *string) *string {
	if c == nil {
		return nil
	}
	u := strings.ToUpper(*c)
	return &u
}

// insertFailures bulk inserts failure data for test results using CopyFrom
func (s *Store) insertFailures(ctx context.Context, tx pgx.Tx, results []*parser.ParsedTest, resultIDs []int64) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	// Collect all failures for bulk insert
	var allFailures [][]any
	for i, testResult := range results {
		for _, failure := range testResult.Failures {
			allFailures = append(allFailures, []any{
				tenantUUID,
				resultIDs[i],
				failure.TestName,
				failure.TestStep,
				failure.ErrorMessage,
				failure.NormalizedReason,
				upperCategory(failure.FailureCategory),
				failure.FailureSeverity,
				failure.LikelyRootCause,
			})
		}
	}

	// Bulk insert failures using CopyFrom
	if len(allFailures) > 0 {
		_, err := tx.CopyFrom(
			ctx,
			pgx.Identifier{"screentest_test_failures"},
			[]string{
				"tenant_uuid", "result_id", "test_name", "test_step", "error_message",
				"normalized_reason", "failure_category", "failure_severity", "likely_root_cause",
			},
			pgx.CopyFromRows(allFailures),
		)
		if err != nil {
			return fmt.Errorf("failed to bulk insert failures: %w", err)
		}
	}

	return nil
}

// The report associates outcomes by position, so preserve this insertion order.
func (s *Store) insertMetrics(ctx context.Context, tx pgx.Tx, summaryID int64, results []*parser.ParsedTest, resultIDs []int64) error {
	if len(results) != len(resultIDs) {
		return fmt.Errorf(
			"failed to insert screentest result metrics due to mismatch between resultIDs and results: results count (%d) does not match resultIDs count (%d)",
			len(results),
			len(resultIDs),
		)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	var allMetrics [][]any
	for i, test := range results {
		for _, m := range test.Metrics {
			allMetrics = append(allMetrics, []any{
				tenantUUID,
				summaryID,
				resultIDs[i],
				parser.ShortMetricHostKey(m.Hostname),
				m.MetricName,
				m.ValueText,
				m.ValueNumeric,
				m.ValueType,
				m.Unit,
				m.ExpectedValue,
				m.ThresholdMin,
				m.ThresholdMax,
				m.ValueDelta,
				m.Passed,
				m.OccurredAt,
			})
		}
	}

	if len(allMetrics) == 0 {
		return nil
	}

	_, err := tx.CopyFrom(
		ctx,
		pgx.Identifier{"screentest_run_result_metrics"},
		[]string{
			"tenant_uuid", "summary_id", "result_id", "hostname", "metric_name",
			"value_text", "value_numeric", "value_type", "unit",
			"expected_value", "threshold_min", "threshold_max", "value_delta", "passed",
			"occurred_at",
		},
		pgx.CopyFromRows(allMetrics),
	)
	if err != nil {
		return fmt.Errorf("failed to bulk insert metrics: %w", err)
	}

	return nil
}

// GetNodeHealthHistory retrieves node health history records with cursor-based pagination.
// Records with id > offsetID are returned, ordered by id ASC, up to limit rows.
func (s *Store) GetNodeHealthHistory(ctx context.Context, offsetID int64, limit int) ([]*NodeHealthHistory, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT id, datacenter_node_id, health, reason, occurred_at
		FROM screentest_node_health_history
		WHERE tenant_uuid = @tenant_uuid
		  AND id > @offset_id
		ORDER BY id ASC
		LIMIT @limit`,
		pgx.NamedArgs{"offset_id": offsetID, "limit": limit, "tenant_uuid": tenantUUID})
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}

	results, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[NodeHealthHistory])
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}

	return results, nil
}

// GetMaxNodeHealthHistoryID returns the maximum screentest_node_health_history_id
// from the screentest_node_health table. Returns 0 if the table is empty.
func (s *Store) GetMaxNodeHealthHistoryID(ctx context.Context) (int64, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	var maxID int64
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(MAX(screentest_node_health_history_id), 0)
		FROM screentest_node_health
		WHERE tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID}).Scan(&maxID)
	if err != nil {
		return 0, fmt.Errorf("failed to query: %w", err)
	}
	return maxID, nil
}

// UpsertNodeHealth persists normalized node health records into screentest_node_health.
// Records with health "reset" are deleted; all others are upserted.
// The entire batch runs in a single transaction using pgx.Batch for efficiency.
func (s *Store) UpsertNodeHealth(ctx context.Context, records []*NodeHealthHistory) error {
	if len(records) == 0 {
		return nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	batch := &pgx.Batch{}
	for _, r := range records {
		if r.Health == NodeHealthReset {
			batch.Queue(`
				DELETE FROM screentest_node_health
				WHERE datacenter_node_id = @datacenter_node_id
				  AND tenant_uuid = @tenant_uuid`,
				pgx.NamedArgs{"datacenter_node_id": r.DatacenterNodeID, "tenant_uuid": tenantUUID})
		} else {
			batch.Queue(`
				INSERT INTO screentest_node_health (
					tenant_uuid, datacenter_node_id, screentest_node_health_history_id,
					is_node_healthy, occurred_at, fetched_at, processed_at, processed_source
				) VALUES (
					@tenant_uuid,
					@datacenter_node_id, @history_id,
					@is_healthy, @occurred_at, NOW(), NULL, 'api'
				)
				ON CONFLICT (tenant_uuid, datacenter_node_id) DO UPDATE SET
					screentest_node_health_history_id = EXCLUDED.screentest_node_health_history_id,
					is_node_healthy = EXCLUDED.is_node_healthy,
					occurred_at = EXCLUDED.occurred_at,
					fetched_at = EXCLUDED.fetched_at,
					processed_at = NULL,
					processed_source = 'api'`,
				pgx.NamedArgs{
					"tenant_uuid":        tenantUUID,
					"datacenter_node_id": r.DatacenterNodeID,
					"history_id":         r.ID,
					"is_healthy":         r.Health == NodeHealthPassed,
					"occurred_at":        r.OccurredAt,
				})
		}
	}

	batchResults := tx.SendBatch(ctx, batch)
	if err := batchResults.Close(); err != nil {
		return fmt.Errorf("batch execution failed: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit: %w", err)
	}
	return nil
}

// =============================================================================
// Additional query methods for UI and reporting
// =============================================================================

// GetSummariesForExecution returns every summary of one orchestration
// execution, oldest first, or an empty slice when it has produced none.
func (s *Store) GetSummariesForExecution(ctx context.Context, workflowID, runID string) ([]*ScreentestRunSummary, error) {
	if workflowID == "" || runID == "" {
		return nil, fmt.Errorf("%w: workflowID and runID are required", ErrInvalidInput)
	}
	rows, err := s.pool.Query(ctx, executionChildRunsCTE+`
		SELECT s.id, s.run_id, s.test_timestamp, s.schema_version, s.test_type, s.result_path,
		       s.overall_passed, s.overridden, s.total_tests, s.passed_tests, s.failed_tests,
		       s.skipped_tests, s.extensions, s.created_at, s.updated_at
		FROM screentest_run_summaries s
		JOIN child_runs cr ON cr.run_id = s.run_id
		WHERE s.tenant_uuid = @tenant_uuid
		ORDER BY s.test_timestamp, s.id`,
		pgx.NamedArgs{
			"tenant_uuid":               tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
			"orchestration_workflow_id": workflowID,
			"orchestration_run_id":      runID,
		})
	if err != nil {
		return nil, fmt.Errorf("querying the summaries of execution %s: %w", runID, err)
	}
	summaries, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[ScreentestRunSummary])
	if err != nil {
		return nil, fmt.Errorf("reading the summaries of execution %s: %w", runID, err)
	}
	return summaries, nil
}

// GetSummariesForWorkflow retrieves test summaries for a parent orchestration workflow,
// identified by the orchestration workflow ID (not a script workflow ID).
// Uses screentest_history as a bridge to find child workflow run_ids via orchestration_id.
// Returns empty slice (not error) if no summaries found.
// Supports pagination via page (1-based) and pageSize parameters.
// Returns (summaries, totalCount, error).
//
// NOTE: This query filters by orchestration workflow_id (includes a Unix timestamp,
// effectively unique). Switching to run_id is preferred for robustness since run_id
// is guaranteed unique per Temporal execution.
func (s *Store) GetSummariesForWorkflow(
	ctx context.Context,
	orchestrationWorkflowID string,
	page int,
	pageSize int,
) ([]*ScreentestRunSummary, int, error) {
	if orchestrationWorkflowID == "" {
		return nil, 0, fmt.Errorf("orchestrationWorkflowID cannot be empty")
	}
	if page <= 0 {
		page = 1
	}
	if page > MaxPage {
		page = MaxPage
	}
	if pageSize <= 0 {
		pageSize = defaultPageSize
	}
	if pageSize > MaxPageSize {
		pageSize = MaxPageSize
	}
	offset := (page - 1) * pageSize
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	// Use a CTE to resolve unique child run_ids first, then join to summaries.
	// Without the CTE, the JOIN through screentest_history fans out because
	// createFinalHistoryEventsForNodeGroup creates one history row per node —
	// a group with 10 nodes produces 10 h_child rows with the same run_id,
	// causing 10 duplicate summary rows.
	query := `
		WITH child_runs AS (
			SELECT DISTINCT h_child.run_id
			FROM screentest_history h_child
			JOIN screentest_history h_parent
				ON h_child.orchestration_id = h_parent.orchestration_id
				AND h_parent.entity_type = 'orchestration'
				AND h_parent.tenant_uuid = @tenant_uuid
			JOIN screentest_runs r ON h_parent.run_id = r.run_id AND r.tenant_uuid = @tenant_uuid
			WHERE r.workflow_id = @orchestration_workflow_id
			  AND h_child.tenant_uuid = @tenant_uuid
			  AND h_child.entity_type = 'group'
			  AND h_child.event_type != 'RUNNING'
			  AND h_parent.event_type != 'RUNNING'
		)
		SELECT
			s.id, s.run_id, s.test_timestamp, s.schema_version, s.test_type, s.result_path,
			s.overall_passed, s.overridden, s.total_tests, s.passed_tests, s.failed_tests,
			s.skipped_tests, s.extensions, s.created_at, s.updated_at,
			COUNT(*) OVER() AS total_count
		FROM screentest_run_summaries s
		JOIN child_runs cr ON s.run_id = cr.run_id AND s.tenant_uuid = @tenant_uuid
		ORDER BY s.test_timestamp ASC, s.id ASC
		LIMIT @limit OFFSET @offset`

	rows, err := s.pool.Query(ctx, query, pgx.NamedArgs{
		"orchestration_workflow_id": orchestrationWorkflowID,
		"tenant_uuid":               tenantUUID,
		"limit":                     pageSize,
		"offset":                    offset,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query: %w", err)
	}
	defer rows.Close()

	type summaryWithCount struct {
		ScreentestRunSummary
		TotalCount int `db:"total_count"`
	}

	resultsWithCount, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[summaryWithCount])
	if err != nil {
		return nil, 0, fmt.Errorf("failed to collect rows: %w", err)
	}

	if len(resultsWithCount) == 0 {
		return []*ScreentestRunSummary{}, 0, nil
	}

	totalCount := resultsWithCount[0].TotalCount

	summaries := make([]*ScreentestRunSummary, len(resultsWithCount))
	for i, result := range resultsWithCount {
		summaries[i] = &result.ScreentestRunSummary
	}

	return summaries, totalCount, nil
}

// GetNodesForSummaries batch-fetches per-node participation data for multiple summaries.
// Returns a map keyed by summary ID containing all node hostnames and their per-host status.
// Used to populate node context on aggregate test type cards.
func (s *Store) GetNodesForSummaries(ctx context.Context, summaryIDs []int64) (map[int64][]*NodeWithStatus, error) {
	if len(summaryIDs) == 0 {
		return map[int64][]*NodeWithStatus{}, nil
	}

	validIDs, dedupErr := deduplicateInt64s(summaryIDs, MaxReadBatchSize)
	if dedupErr != nil {
		return nil, dedupErr
	}
	if len(validIDs) == 0 {
		return map[int64][]*NodeWithStatus{}, nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT rn.hostname, COALESCE(rn.host_status::text, '') AS host_status, r.summary_id
		FROM screentest_run_results_nodes rn
		JOIN screentest_run_results r ON rn.result_id = r.id AND r.tenant_uuid = rn.tenant_uuid
		WHERE rn.tenant_uuid = @tenant_uuid
		  AND r.summary_id = ANY(@summary_ids)
		ORDER BY rn.hostname`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"summary_ids": validIDs,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}

	allNodes, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[NodeWithStatus])
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}

	result := make(map[int64][]*NodeWithStatus)
	for _, n := range allNodes {
		result[n.SummaryID] = append(result[n.SummaryID], n)
	}
	return result, nil
}

// GetSummaryGroupContext links summaries to their orchestration group and phase
// via screentest_history. Returns a map keyed by run_id.
func (s *Store) GetSummaryGroupContext(ctx context.Context, runIDs []string) (map[string]*GroupContext, error) {
	if len(runIDs) == 0 {
		return map[string]*GroupContext{}, nil
	}

	seen := make(map[string]bool)
	validIDs := make([]string, 0, len(runIDs))
	for _, id := range runIDs {
		if id != "" && !seen[id] {
			seen[id] = true
			validIDs = append(validIDs, id)
		}
	}
	if len(validIDs) == 0 {
		return map[string]*GroupContext{}, nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (h.run_id)
			h.run_id,
			COALESCE(h.group_id, '') AS group_id,
			COALESCE(h.phase_name, '') AS phase_name,
			COALESCE(h.phase_number, 0) AS phase_number
		FROM screentest_history h
		WHERE h.tenant_uuid = @tenant_uuid
		  AND h.run_id = ANY(@run_ids)
		  AND h.entity_type = 'group'
		  AND h.event_type != 'RUNNING'
		ORDER BY h.run_id, h.created_at DESC`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "run_ids": validIDs},
	)
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}

	allContexts, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[GroupContext])
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}

	result := make(map[string]*GroupContext)
	for _, gc := range allContexts {
		result[gc.RunID] = gc
	}
	return result, nil
}

// GetTestResultsWithNodes batch-fetches all test results with per-node status for multiple summaries.
// Returns a flat slice of TestResultWithNode, one row per (summary, test, node) combination.
// Used to build SNST node matrices and MNST per-test breakdowns.
func (s *Store) GetTestResultsWithNodes(ctx context.Context, summaryIDs []int64) ([]*TestResultWithNode, error) {
	if len(summaryIDs) == 0 {
		return []*TestResultWithNode{}, nil
	}

	validIDs, dedupErr := deduplicateInt64s(summaryIDs, MaxReadBatchSize)
	if dedupErr != nil {
		return nil, dedupErr
	}
	if len(validIDs) == 0 {
		return []*TestResultWithNode{}, nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT
			r.id AS result_id, r.summary_id, r.test_name, r.status,
			COALESCE(r.artifact_path, '') AS artifact_path,
			COALESCE(r.failure_reason, '') AS failure_reason,
			rn.hostname, COALESCE(rn.host_status::text, '') AS host_status
		FROM screentest_run_results r
		JOIN screentest_run_results_nodes rn ON rn.result_id = r.id AND rn.tenant_uuid = r.tenant_uuid
		WHERE r.tenant_uuid = @tenant_uuid
		  AND r.summary_id = ANY(@summary_ids)
		ORDER BY rn.hostname, r.test_name`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"summary_ids": validIDs,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}

	results, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[TestResultWithNode])
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}
	return results, nil
}

// GetScreenTestRunOutputReportsByRunID returns parsed per-test result rows for a child run.
func (s *Store) GetScreenTestRunOutputReportsByRunID(ctx context.Context, args *GetScreenTestRunOutputReportsByRunIDOptions) ([]*ScreenTestRunOutputReport, error) {
	if args == nil {
		return nil, fmt.Errorf("args cannot be nil")
	}
	if args.RunID == "" {
		return nil, fmt.Errorf("runID cannot be empty")
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
SELECT
  s.run_id,
  n.hostname,
  COALESCE(h.datacenter_node_id, '') AS datacenter_node_id,
  s.test_type,
  r.test_name,
  COALESCE(r.artifact_path, '') AS artifact_path,
  r.status,
  COALESCE(r.failure_reason, '') AS failure_reason,
  COALESCE(n.host_status::text, '') AS host_status,
  COALESCE(f.failures, '[]'::json) AS failures
FROM screentest_run_summaries s
JOIN screentest_run_results r ON r.summary_id = s.id AND r.tenant_uuid = @tenant_uuid
JOIN screentest_run_results_nodes n ON n.result_id = r.id AND n.tenant_uuid = @tenant_uuid
LEFT JOIN (
  SELECT DISTINCT ON (run_id, split_part(hostname, '.', 1))
    run_id,
    split_part(hostname, '.', 1) AS hostname,
    datacenter_node_id
  FROM screentest_history
  WHERE tenant_uuid = @tenant_uuid
    AND run_id = @run_id
    AND entity_type = 'group'
    AND datacenter_node_id IS NOT NULL
  ORDER BY run_id, split_part(hostname, '.', 1), occurred_at DESC, id DESC
) h ON h.run_id = s.run_id AND h.hostname = n.hostname
LEFT JOIN LATERAL (
  SELECT json_agg(tf ORDER BY tf.id) AS failures
  FROM screentest_test_failures tf
  WHERE tf.result_id = r.id AND tf.tenant_uuid = @tenant_uuid
) f ON true
WHERE s.run_id = @run_id
  AND s.tenant_uuid = @tenant_uuid
  AND (@hostname = '' OR n.hostname = @hostname)
ORDER BY hostname, test_name, r.id;
`, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"run_id":      args.RunID,
		// Folded because the column is: callers reach this with a hostname read
		// from screentest_history, which stores whatever the producer supplied.
		"hostname": parser.ShortHostname(args.Hostname),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query test outputs by run ID: %w", err)
	}

	reports, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[ScreenTestRunOutputReport])
	if err != nil {
		return nil, fmt.Errorf("failed to collect test outputs by run ID: %w", err)
	}
	return reports, nil
}

// deduplicateInt64s removes duplicates and non-positive values from a slice of int64s.
// If maxSize > 0, returns an error if the deduplicated result exceeds maxSize.
// Pass maxSize=0 to skip the size check (for callers whose input is already bounded).
func deduplicateInt64s(ids []int64, maxSize int) ([]int64, error) {
	seen := make(map[int64]bool)
	result := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id > 0 && !seen[id] {
			seen[id] = true
			result = append(result, id)
			if maxSize > 0 && len(result) > maxSize {
				return nil, fmt.Errorf("batch size %d exceeds maximum %d", len(result), maxSize)
			}
		}
	}
	return result, nil
}

// GetFailedTestNames returns the names of tests with status 'FAILED' for a summary.
// Useful for quick display of failed test lists in the UI.
func (s *Store) GetFailedTestNames(ctx context.Context, summaryID int64) ([]string, error) {
	if summaryID <= 0 {
		return nil, fmt.Errorf("summaryID must be positive, got %d", summaryID)
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT test_name
		FROM screentest_run_results
		WHERE tenant_uuid = @tenant_uuid AND summary_id = @summary_id AND status = 'FAILED'
		ORDER BY test_name`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"summary_id":  summaryID,
		})
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("failed to scan: %w", err)
		}
		names = append(names, name)
	}

	return names, rows.Err()
}

// GetFailedTestNamesForSummaries batch fetches failed test names for multiple summaries.
// Returns map[summary_id][]test_names. Summaries with no failures are absent from map.
// Returns empty map for empty input.
func (s *Store) GetFailedTestNamesForSummaries(ctx context.Context, summaryIDs []int64) (map[int64][]string, error) {
	if len(summaryIDs) == 0 {
		return map[int64][]string{}, nil
	}

	validIDs, err := deduplicateInt64s(summaryIDs, MaxReadBatchSize)
	if err != nil {
		return nil, err
	}
	if len(validIDs) == 0 {
		return map[int64][]string{}, nil
	}

	summaryIDs = validIDs

	query := `
		SELECT
			summary_id,
			ARRAY_AGG(test_name ORDER BY test_name) AS test_names
		FROM screentest_run_results
		WHERE tenant_uuid = @tenant_uuid
		  AND summary_id = ANY(@summary_ids)
		  AND status = 'FAILED'
		GROUP BY summary_id
		ORDER BY summary_id`

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, query, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"summary_ids": summaryIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}
	defer rows.Close()

	result := make(map[int64][]string)
	for rows.Next() {
		var summaryID int64
		var testNames []string
		if err := rows.Scan(&summaryID, &testNames); err != nil {
			return nil, fmt.Errorf("failed to scan: %w", err)
		}
		result[summaryID] = testNames
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows error: %w", err)
	}

	return result, nil
}

// GetResults batch-fetches all test results for multiple summaries.
// Results within each summary follow the production writer's insertion order.
// Summaries with no results are absent from the returned map.
func (s *Store) GetResults(ctx context.Context, summaryIDs []int64) (map[int64][]*ScreentestRunResult, error) {
	if len(summaryIDs) == 0 {
		return map[int64][]*ScreentestRunResult{}, nil
	}

	validIDs, err := deduplicateInt64s(summaryIDs, MaxReadBatchSize)
	if err != nil {
		return nil, err
	}
	if len(validIDs) == 0 {
		return map[int64][]*ScreentestRunResult{}, nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	query := `
		SELECT id, summary_id, test_name, artifact_path, status, overridden,
		       retry_count, retry_eligible,
		       start_time, end_time, created_at, updated_at
		FROM screentest_run_results
		WHERE tenant_uuid = @tenant_uuid
		  AND summary_id = ANY(@summary_ids)
		ORDER BY summary_id, id`
	rows, err := s.pool.Query(ctx, query,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"summary_ids": validIDs,
		})
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}

	all, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[ScreentestRunResult])
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}

	result := make(map[int64][]*ScreentestRunResult)
	for _, r := range all {
		result[r.SummaryID] = append(result[r.SummaryID], r)
	}
	return result, nil
}

// GetMetricOutcomes returns recorded outcomes by result ID, in insertion order.
// Duplicate names and NULL outcomes keep their positions; results without metrics are absent.
func (s *Store) GetMetricOutcomes(ctx context.Context, summaryID int64) (map[int64][]*bool, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT result_id, array_agg(passed ORDER BY id) AS outcomes
		  FROM screentest_run_result_metrics
		 WHERE tenant_uuid = @tenant_uuid AND summary_id = @summary_id
		 GROUP BY result_id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "summary_id": summaryID})
	if err != nil {
		return nil, fmt.Errorf("failed to query metric outcomes: %w", err)
	}
	type resultOutcomes struct {
		ResultID int64
		Outcomes []*bool
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByName[resultOutcomes])
	if err != nil {
		return nil, fmt.Errorf("failed to collect metric outcomes: %w", err)
	}
	outcomes := make(map[int64][]*bool, len(all))
	for _, result := range all {
		outcomes[result.ResultID] = result.Outcomes
	}
	return outcomes, nil
}

// GetFailures batch-fetches all failure details for multiple summaries.
// Returns map[summary_id][]*ScreentestTestFailure. Summaries with no failures are absent from the map.
//
// Note: this method uses manual row scanning instead of pgx.CollectRows/RowToAddrOfStructByName.
// The query selects r.summary_id from the JOIN, but ScreentestTestFailure has no summary_id field,
// so struct-by-name scanning cannot handle it. The first column is read separately to build the
// map key, and the remaining columns are scanned into the struct.
func (s *Store) GetFailures(ctx context.Context, summaryIDs []int64) (map[int64][]*ScreentestTestFailure, error) {
	if len(summaryIDs) == 0 {
		return map[int64][]*ScreentestTestFailure{}, nil
	}

	validIDs, err := deduplicateInt64s(summaryIDs, MaxReadBatchSize)
	if err != nil {
		return nil, err
	}
	if len(validIDs) == 0 {
		return map[int64][]*ScreentestTestFailure{}, nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT r.summary_id,
		       f.id, f.result_id, f.test_name, f.test_step, f.error_message,
		       f.normalized_reason, f.failure_category, f.failure_severity, f.likely_root_cause,
		       f.created_at
		FROM screentest_test_failures f
		JOIN screentest_run_results r ON f.result_id = r.id AND r.tenant_uuid = f.tenant_uuid
		WHERE f.tenant_uuid = @tenant_uuid
		  AND r.summary_id = ANY(@summary_ids)`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"summary_ids": validIDs,
		})
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}
	defer rows.Close()

	result := make(map[int64][]*ScreentestTestFailure)
	for rows.Next() {
		var summaryID int64
		f := &ScreentestTestFailure{}
		if err := rows.Scan(
			&summaryID,
			&f.ID, &f.ResultID,
			&f.TestName, &f.TestStep, &f.ErrorMessage,
			&f.NormalizedReason, &f.FailureCategory, &f.FailureSeverity, &f.LikelyRootCause,
			&f.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("failed to scan: %w", err)
		}
		result[summaryID] = append(result[summaryID], f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows error: %w", err)
	}
	return result, nil
}

// GetFailuresByResultID retrieves all failures for a specific test result.
// Unlike GetFailuresBySummaryID which returns failures across all tests in a summary,
// this returns failures for a single test result.
func (s *Store) GetFailuresByResultID(ctx context.Context, resultID int64) ([]*ScreentestTestFailure, error) {
	if resultID <= 0 {
		return nil, fmt.Errorf("resultID must be positive, got %d", resultID)
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT id, result_id, test_name, test_step, error_message,
		       normalized_reason, failure_category, failure_severity, likely_root_cause,
		       created_at
		FROM screentest_test_failures
		WHERE tenant_uuid = @tenant_uuid AND result_id = @result_id
		ORDER BY id`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"result_id":   resultID,
		})
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}

	failures, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[ScreentestTestFailure])
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}

	return failures, nil
}

// GetNodesByResultID retrieves all nodes that participated in a test result.
func (s *Store) GetNodesByResultID(ctx context.Context, resultID int64) ([]*ScreentestRunResultNode, error) {
	if resultID <= 0 {
		return nil, fmt.Errorf("resultID must be positive, got %d", resultID)
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT id, result_id, hostname, host_status, created_at
		FROM screentest_run_results_nodes
		WHERE tenant_uuid = @tenant_uuid AND result_id = @result_id
		ORDER BY hostname`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"result_id":   resultID,
		})
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}

	nodes, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[ScreentestRunResultNode])
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}

	return nodes, nil
}

// GetFailureCategorySummary returns a count of failures grouped by category.
// Useful for failure analysis dashboards and reporting.
func (s *Store) GetFailureCategorySummary(ctx context.Context, summaryID int64) (map[string]int, error) {
	if summaryID <= 0 {
		return nil, fmt.Errorf("summaryID must be positive, got %d", summaryID)
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT COALESCE(f.failure_category, 'UNKNOWN') as category, COUNT(*) as count
		FROM screentest_test_failures f
		JOIN screentest_run_results r ON f.result_id = r.id AND r.tenant_uuid = f.tenant_uuid
		WHERE f.tenant_uuid = @tenant_uuid
		  AND r.summary_id = @summary_id
		GROUP BY COALESCE(f.failure_category, 'UNKNOWN')
		ORDER BY count DESC`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"summary_id":  summaryID,
		})
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}
	defer rows.Close()

	result := make(map[string]int)
	for rows.Next() {
		var category string
		var count int
		if err := rows.Scan(&category, &count); err != nil {
			return nil, fmt.Errorf("failed to scan: %w", err)
		}
		result[category] = count
	}

	return result, rows.Err()
}

// TestRow represents a single row in the screen test results table.
// Contains denormalized data from multiple tables for efficient display.
// Note: After migration 075, WorkflowID may be nil for runs where the summary's
// run_id (child workflow ID) doesn't exist in screentest_runs.
type TestRow struct {
	// TestTimestamp is the execution timestamp of the test run, from screentest_run_summaries.
	// Mirrors the DB column test_timestamp and ParsedSummary.TestTimestamp in the parser.
	TestTimestamp time.Time `db:"test_timestamp"`
	Hostname      string    `db:"hostname"`
	TestType      string    `db:"test_type"`
	TestName      string    `db:"test_name"`
	PhaseName     string    `db:"phase_name"`
	TestStep      *string   `db:"test_step"`
	HostStatus    string    `db:"host_status"`
	ResultStatus  string    `db:"result_status"` // screentest_run_results.status (per-result), distinct from per-node host_status
	RunID         string    `db:"run_id"`
	WorkflowID    *string   `db:"workflow_id"` // Nullable: may be nil for child workflow runs
	Tags          []string  `db:"tags"`
	ResultID      int64     `db:"result_id"`  // id half of the compound PK (tenant_uuid, id) on screentest_run_results; used for override targeting
	Overridden    bool      `db:"overridden"` // True if this result has been manually overridden
}

// GetTestsOptions contains filter options for the screen test results query, paginated.
//
// Time range semantics:
//   - Both zero: no time filter — all rows returned.
//   - Both non-zero: rows where test_timestamp BETWEEN FromTime AND ToTime.
//   - FromTime non-zero, ToTime zero: ToTime is set to time.Now() automatically.
//   - ToTime non-zero, FromTime zero: the BETWEEN clause uses the zero time as the
//     lower bound (effectively no lower bound). The CTE time filter is omitted because
//     subtracting from the zero time produces a semantically meaningless near-epoch bound.
type GetTestsOptions struct {
	// StatusFilter is a comma-separated list of statuses to filter by (e.g., "FAILED,ERRORED")
	StatusFilter string
	// HostnameFilter is a partial hostname match (case-insensitive)
	HostnameFilter string
	// TestNameFilter is a partial test name match (case-insensitive)
	TestNameFilter string
	// RunIDFilter is a partial run ID match (case-insensitive)
	RunIDFilter string
	// TagsFilter is a list of tags to filter by (array overlap)
	TagsFilter []string
	// FromTime is the start of the time range
	FromTime time.Time
	// ToTime is the end of the time range
	ToTime time.Time
	// SortColumn is the column to sort by
	SortColumn string
	// SortDir is the sort direction ("asc" or "desc")
	SortDir string
	// Page is the 1-based page number
	Page int
	// PageSize is the number of rows per page
	PageSize int
}

// GetTestsResult contains the query results with pagination info.
type GetTestsResult struct {
	Rows       []*TestRow
	TotalCount int
}

// GetTests retrieves screen test results with filtering, sorting, and pagination.
// This powers the /screen-test/test-results UI page.
func (s *Store) GetTests(ctx context.Context, opts GetTestsOptions) (*GetTestsResult, error) {
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.Page > MaxPage {
		opts.Page = MaxPage
	}
	if opts.PageSize <= 0 {
		opts.PageSize = defaultPageSize
	}
	if opts.PageSize > MaxPageSize {
		opts.PageSize = MaxPageSize
	}
	if opts.SortColumn == "" {
		opts.SortColumn = ColTestTimestamp
	}
	if opts.SortDir == "" {
		opts.SortDir = "desc"
	}
	hasTimeFilter := !opts.FromTime.IsZero() || !opts.ToTime.IsZero()
	if hasTimeFilter && opts.ToTime.IsZero() {
		opts.ToTime = time.Now()
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	// Empty StatusFilter = no filtering (show all); the handler sets the default.
	var statuses []string
	if opts.StatusFilter != "" {
		statuses = sliceutil.SplitAndTrim(opts.StatusFilter)
		if err := validateStatuses(statuses, validTestStatuses); err != nil {
			return nil, err
		}
	}

	validSortColumns := map[string]string{
		ColTestTimestamp: "s.test_timestamp",
		ColHostname:      "n.hostname",
		ColTestName:      "r.test_name",
		ColHostStatus:    "COALESCE(n.host_status::text, 'UNKNOWN')",
		ColRunID:         "s.run_id",
	}
	sortCol, ok := validSortColumns[opts.SortColumn]
	if !ok {
		sortCol = "s.test_timestamp"
	}

	sortDir := "DESC"
	if opts.SortDir == "asc" {
		sortDir = "ASC"
	}

	offset := (opts.Page - 1) * opts.PageSize

	// After migration 075, screentest_run_summaries.run_id is a child workflow ID
	// that may NOT exist in screentest_runs. Use parent_workflow_lookup to bridge
	// via history table.
	tagFilterClause := ""
	if len(opts.TagsFilter) > 0 {
		tagFilterClause = `
		  AND EXISTS (
			SELECT 1 FROM screentest_run_tag srt
			JOIN screentest_tags st ON srt.tag_id = st.id AND st.tenant_uuid = @tenant_uuid
			WHERE srt.run_id = COALESCE(pwl.parent_run_id, s.run_id) AND srt.tenant_uuid = @tenant_uuid AND st.value = ANY(@tags)
		  )`
	}

	statusFilterClause := "TRUE"
	if len(statuses) > 0 {
		statusFilterClause = "COALESCE(n.host_status::text, 'UNKNOWN') = ANY(@statuses)"
	}

	// parent_workflow_lookup CTE bridges child workflow run_ids to parent workflow_id
	// via screentest_history. NOT MATERIALIZED lets PostgreSQL inline the CTE so the
	// planner can push outer join predicates (run_id equality) down into the CTE scan
	// rather than fully materializing all group→orchestration pairs first.
	// idx_screentest_history_orchestration_id covers the self-join on orchestration_id.
	//
	// The CTE time filter uses only FromTime (not ToTime alone) because the subtraction
	// @from_time - 1 day is only meaningful when FromTime is explicitly set; a zero
	// FromTime (0001-01-01) produces a near-epoch lower bound that is semantically wrong.
	cteTimeFilter := ""
	if !opts.FromTime.IsZero() {
		cteTimeFilter = fmt.Sprintf(
			"AND h_child.occurred_at >= (@from_time::timestamptz - INTERVAL '%d days')",
			historyTimeBufferDays,
		)
	}
	parentWorkflowLookupCTE := fmt.Sprintf(`parent_workflow_lookup AS NOT MATERIALIZED (
		SELECT DISTINCT ON (h_child.run_id)
			h_child.run_id AS child_run_id,
			r_parent.workflow_id AS parent_workflow_id,
			r_parent.run_id AS parent_run_id,
			h_child.phase_name AS phase_name
		FROM screentest_history h_child
		JOIN screentest_history h_parent ON h_child.orchestration_id = h_parent.orchestration_id
			AND h_parent.entity_type = 'orchestration'
			AND h_parent.tenant_uuid = @tenant_uuid
		JOIN screentest_runs r_parent ON h_parent.run_id = r_parent.run_id AND r_parent.tenant_uuid = @tenant_uuid
		WHERE h_child.entity_type = 'group'
		  AND h_child.tenant_uuid = @tenant_uuid
		  %s
		ORDER BY h_child.run_id, h_parent.occurred_at DESC
	)`, cteTimeFilter)

	timeFilterClause := ""
	if hasTimeFilter {
		timeFilterClause = "AND s.test_timestamp BETWEEN @from_time AND @to_time"
	}

	// Added only when set: the generic plan of a cached prepared statement cannot
	// fold `@x = '' OR ...`, so it plans the whole tenant as a handful of rows.
	textFilterClause := ""
	if opts.HostnameFilter != "" {
		textFilterClause += "AND n.hostname ~* @hostname\n\t\t  "
	}
	if opts.TestNameFilter != "" {
		textFilterClause += "AND r.test_name ~* @test_name\n\t\t  "
	}
	if opts.RunIDFilter != "" {
		textFilterClause += "AND s.run_id ~* @run_id\n\t\t  "
	}

	countQuery := fmt.Sprintf(`
		WITH %s
		SELECT COUNT(*)
		FROM screentest_run_results_nodes n
		JOIN screentest_run_results r ON r.id = n.result_id AND r.tenant_uuid = @tenant_uuid
		JOIN screentest_run_summaries s ON s.id = r.summary_id AND s.tenant_uuid = @tenant_uuid
		LEFT JOIN parent_workflow_lookup pwl ON pwl.child_run_id = s.run_id
		LEFT JOIN screentest_test_failures f ON f.result_id = r.id AND f.tenant_uuid = @tenant_uuid
		WHERE n.tenant_uuid = @tenant_uuid
		  AND %s
		  %s
		  %s
		  %s
	`, parentWorkflowLookupCTE, statusFilterClause, textFilterClause, timeFilterClause, tagFilterClause)

	args := pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"statuses":    statuses,
		"hostname":    opts.HostnameFilter,
		"test_name":   opts.TestNameFilter,
		"run_id":      opts.RunIDFilter,
		"tags":        sliceutil.NilIfEmpty(opts.TagsFilter),
		"from_time":   opts.FromTime,
		"to_time":     opts.ToTime,
		"limit":       opts.PageSize,
		"offset":      offset,
	}

	var totalCount int
	err := s.pool.QueryRow(ctx, countQuery, args).Scan(&totalCount)
	if err != nil {
		return nil, fmt.Errorf("failed to count: %w", err)
	}

	dataQuery := fmt.Sprintf(`
		WITH run_tags AS (
			SELECT srt.run_id, ARRAY_AGG(st.value ORDER BY st.value) AS tags
			FROM screentest_run_tag srt
			JOIN screentest_tags st ON srt.tag_id = st.id AND st.tenant_uuid = @tenant_uuid
			WHERE srt.tenant_uuid = @tenant_uuid
			GROUP BY srt.run_id
		),
		%s
		SELECT
			s.test_timestamp,
			n.hostname,
			s.test_type,
			r.test_name,
			f.test_step,
			COALESCE(pwl.phase_name, '') AS phase_name,
			COALESCE(n.host_status::text, 'UNKNOWN') as host_status,
			r.status::text as result_status,
			s.run_id as run_id,
			pwl.parent_workflow_id as workflow_id,
			COALESCE(rt.tags, ARRAY[]::TEXT[]) as tags,
			r.id as result_id,
			r.overridden
		FROM screentest_run_results_nodes n
		JOIN screentest_run_results r ON r.id = n.result_id AND r.tenant_uuid = @tenant_uuid
		JOIN screentest_run_summaries s ON s.id = r.summary_id AND s.tenant_uuid = @tenant_uuid
		LEFT JOIN parent_workflow_lookup pwl ON pwl.child_run_id = s.run_id
		LEFT JOIN run_tags rt ON rt.run_id = COALESCE(pwl.parent_run_id, s.run_id)
		LEFT JOIN screentest_test_failures f ON f.result_id = r.id AND f.tenant_uuid = @tenant_uuid
		WHERE n.tenant_uuid = @tenant_uuid
		  AND %s
		  %s
		  %s
		  %s
		-- Tiebreaker: the failures LEFT JOIN fans out to |nodes|x|failures| rows per result;
		-- (r.id, n.id, f.id) is unique per output row because each is a bigserial PK.
		ORDER BY %s %s, r.id ASC, n.id ASC, f.id ASC
		LIMIT @limit OFFSET @offset
	`, parentWorkflowLookupCTE, statusFilterClause, textFilterClause, timeFilterClause, tagFilterClause, sortCol, sortDir)

	rows, err := s.pool.Query(ctx, dataQuery, args)
	if err != nil {
		return nil, fmt.Errorf("GetTests: failed to query: %w", err)
	}

	results, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[TestRow])
	if err != nil {
		return nil, fmt.Errorf("GetTests: failed to scan result rows: %w", err)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("GetTests: rows error: %w", err)
	}

	return &GetTestsResult{
		Rows:       results,
		TotalCount: totalCount,
	}, nil
}

// InsertNodeHealthHistory inserts records into the screentest_node_health_history table.
// Matches migration 080: id bigserial, datacenter_node_id, health, reason, occurred_at.
// Returns the created ids in the same order as records.
func (s *Store) InsertNodeHealthHistory(ctx context.Context, records []*NodeHealthHistory) ([]int64, error) {
	if len(records) == 0 {
		return nil, nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	query := `
		INSERT INTO screentest_node_health_history (
			tenant_uuid, datacenter_node_id, health, reason, occurred_at
		) VALUES (
			@tenant_uuid, @datacenter_node_id, @health, @reason, @occurred_at
		)
		RETURNING id`

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	batch := &pgx.Batch{}
	for _, record := range records {
		batch.Queue(query, pgx.NamedArgs{
			"tenant_uuid":        tenantUUID,
			"datacenter_node_id": record.DatacenterNodeID,
			"health":             record.Health,
			"reason":             record.Reason,
			"occurred_at":        record.OccurredAt,
		})
	}

	batchResults := tx.SendBatch(ctx, batch)
	ids := make([]int64, len(records))
	for i := range records {
		var id int64
		if err := batchResults.QueryRow().Scan(&id); err != nil {
			batchResults.Close()
			return nil, fmt.Errorf("failed to insert node health history (record %d): %w", i, err)
		}
		ids[i] = id
	}
	if err := batchResults.Close(); err != nil {
		return nil, fmt.Errorf("failed to close batch results: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}
	return ids, nil
}

// ErrResultNotFailed indicates the target result does not have FAILED status and cannot be classified.
var ErrResultNotFailed = errors.New("result is not in FAILED status")

var ErrResultNotFound = errors.New("result not found")

var ErrSummaryNotFound = errors.New("summary not found")

var ErrArtifactNotFound = errors.New("artifact not found")

// classifyResultRow is a result row locked for classification within a transaction.
type classifyResultRow struct {
	ID        int64  `db:"id"`
	SummaryID int64  `db:"summary_id"`
	Status    string `db:"status"`
}

// lockAndValidateResults locks the requested result rows and validates they all exist and are FAILED.
func lockAndValidateResults(ctx context.Context, tx pgx.Tx, tenantUUID uuid.UUID, resultIDs []int64) ([]classifyResultRow, error) {
	rows, err := tx.Query(ctx, `
		SELECT id, summary_id, status
		FROM screentest_run_results
		WHERE tenant_uuid = @tenant_uuid AND id = ANY(@ids)
		FOR UPDATE`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "ids": resultIDs})
	if err != nil {
		return nil, fmt.Errorf("failed to lock results: %w", err)
	}

	locked, err := pgx.CollectRows(rows, pgx.RowToStructByName[classifyResultRow])
	if err != nil {
		return nil, fmt.Errorf("failed to collect locked results: %w", err)
	}

	if len(locked) != len(resultIDs) {
		return nil, fmt.Errorf("%w: expected %d results but found %d (some result IDs do not exist)", ErrInvalidInput, len(resultIDs), len(locked))
	}

	for _, r := range locked {
		if r.Status != StatusFailed {
			return nil, fmt.Errorf("%w: result_id %d has status %s", ErrResultNotFailed, r.ID, r.Status)
		}
	}

	return locked, nil
}

// insertOverrideRecords batch-inserts override audit records for each locked result.
func insertOverrideRecords(ctx context.Context, tx pgx.Tx, tenantUUID uuid.UUID, locked []classifyResultRow, category, reason, performedBy, newStatus string) ([]*ScreentestOverride, error) {
	batch := &pgx.Batch{}
	for _, r := range locked {
		batch.Queue(`
			INSERT INTO screentest_overrides
				(tenant_uuid, result_id, override_type, override_category, performed_by, override_reason, original_status, new_status)
			VALUES
				(@tenant_uuid, @result_id, @override_type, @override_category, @performed_by, @override_reason, @original_status, @new_status)
			RETURNING id, created_at`,
			pgx.NamedArgs{
				"tenant_uuid":       tenantUUID,
				"result_id":         r.ID,
				"override_type":     OverrideTypeTestCase,
				"override_category": category,
				"performed_by":      performedBy,
				"override_reason":   reason,
				"original_status":   r.Status,
				"new_status":        newStatus,
			})
	}

	var overrides []*ScreentestOverride
	br := tx.SendBatch(ctx, batch)
	for _, r := range locked {
		var overrideID int64
		var createdAt time.Time
		if scanErr := br.QueryRow().Scan(&overrideID, &createdAt); scanErr != nil {
			br.Close() //nolint:errcheck
			return nil, fmt.Errorf("failed to insert override for result %d: %w", r.ID, scanErr)
		}
		rid := r.ID
		overrides = append(overrides, &ScreentestOverride{
			ID:               overrideID,
			ResultID:         &rid,
			OverrideType:     OverrideTypeTestCase,
			OverrideCategory: category,
			PerformedBy:      performedBy,
			OverrideReason:   reason,
			OriginalStatus:   r.Status,
			NewStatus:        newStatus,
			CreatedAt:        createdAt,
		})
	}
	if closeErr := br.Close(); closeErr != nil {
		return nil, fmt.Errorf("batch close error: %w", closeErr)
	}
	return overrides, nil
}

// cascadeFalsePositive updates result status, node host_status, and summary counts
// when results are classified as false positives.
func cascadeFalsePositive(ctx context.Context, tx pgx.Tx, tenantUUID uuid.UUID, resultIDs []int64, locked []classifyResultRow) error {
	_, err := tx.Exec(ctx, `
		UPDATE screentest_run_results SET status = 'PASSED', updated_at = NOW()
		WHERE tenant_uuid = @tenant_uuid AND id = ANY(@ids)`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "ids": resultIDs})
	if err != nil {
		return fmt.Errorf("failed to update result status: %w", err)
	}

	// Use IS DISTINCT FROM to also catch NULL host_status (v1 data).
	_, err = tx.Exec(ctx, `
		UPDATE screentest_run_results_nodes SET host_status = 'PASSED'
		WHERE tenant_uuid = @tenant_uuid AND result_id = ANY(@ids) AND host_status IS DISTINCT FROM 'PASSED'`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "ids": resultIDs})
	if err != nil {
		return fmt.Errorf("failed to update node status: %w", err)
	}

	summaryIDs := make([]int64, 0, len(locked))
	seen := make(map[int64]bool)
	for _, r := range locked {
		if !seen[r.SummaryID] {
			seen[r.SummaryID] = true
			summaryIDs = append(summaryIDs, r.SummaryID)
		}
	}
	_, err = tx.Exec(ctx, `
		UPDATE screentest_run_summaries s SET
			total_tests    = counts.total,
			passed_tests   = counts.passed,
			failed_tests   = counts.failed,
			skipped_tests  = counts.skipped,
			overall_passed = (counts.failed + counts.errored = 0),
			overridden     = true,
			updated_at     = NOW()
		FROM (
			SELECT
				summary_id,
				COUNT(*)                                    AS total,
				COUNT(*) FILTER (WHERE status = 'PASSED')   AS passed,
				COUNT(*) FILTER (WHERE status = 'FAILED')   AS failed,
				COUNT(*) FILTER (WHERE status = 'SKIPPED')  AS skipped,
				COUNT(*) FILTER (WHERE status = 'ERRORED')  AS errored
			FROM screentest_run_results
			WHERE tenant_uuid = @tenant_uuid AND summary_id = ANY(@sids)
			GROUP BY summary_id
		) counts
		WHERE s.tenant_uuid = @tenant_uuid AND s.id = counts.summary_id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "sids": summaryIDs})
	if err != nil {
		return fmt.Errorf("failed to update summary counts: %w", err)
	}
	return nil
}

// ClassifyTestResults classifies one or more test results as transient failures or false positives.
// Runs in a single transaction with SELECT FOR UPDATE to prevent races.
//
// For false positive categories: changes result status to PASSED, cascades to nodes and summary counts.
// For transient failure / other: leaves status as FAILED, only annotates via the override audit trail.
func (s *Store) ClassifyTestResults(ctx context.Context, resultIDs []int64, category, reason, performedBy string) ([]*ScreentestOverride, error) {
	if len(resultIDs) == 0 {
		return nil, fmt.Errorf("%w: result_ids cannot be empty", ErrInvalidInput)
	}
	if !IsValidOverrideCategory(category) {
		return nil, fmt.Errorf("%w: invalid category: %s", ErrInvalidInput, category)
	}
	if reason == "" {
		return nil, fmt.Errorf("%w: reason cannot be empty", ErrInvalidInput)
	}
	if performedBy == "" {
		return nil, fmt.Errorf("%w: performed_by cannot be empty", ErrInvalidInput)
	}

	resultIDs, err := deduplicateInt64s(resultIDs, MaxBatchSize)
	if err != nil {
		return nil, fmt.Errorf("ClassifyTestResults: %w", err)
	}
	if len(resultIDs) == 0 {
		return nil, fmt.Errorf("%w: no valid result IDs after deduplication", ErrInvalidInput)
	}

	newStatus := ResolveStatus(category)
	isFalsePositive := IsFalsePositiveCategory(category)
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("ClassifyTestResults: failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	locked, err := lockAndValidateResults(ctx, tx, tenantUUID, resultIDs)
	if err != nil {
		return nil, fmt.Errorf("ClassifyTestResults: %w", err)
	}

	overrides, err := insertOverrideRecords(ctx, tx, tenantUUID, locked, category, reason, performedBy, newStatus)
	if err != nil {
		return nil, fmt.Errorf("ClassifyTestResults: %w", err)
	}

	_, err = tx.Exec(ctx, `
		UPDATE screentest_run_results SET overridden = true, updated_at = NOW()
		WHERE tenant_uuid = @tenant_uuid AND id = ANY(@ids)`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "ids": resultIDs})
	if err != nil {
		return nil, fmt.Errorf("ClassifyTestResults: failed to set overridden flags: %w", err)
	}

	if isFalsePositive {
		if err := cascadeFalsePositive(ctx, tx, tenantUUID, resultIDs, locked); err != nil {
			return nil, fmt.Errorf("ClassifyTestResults: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("ClassifyTestResults: failed to commit: %w", err)
	}

	return overrides, nil
}

// GetOverrides returns override history grouped by result_id.
func (s *Store) GetOverrides(ctx context.Context, resultIDs []int64) (map[int64][]*ScreentestOverride, error) {
	if len(resultIDs) == 0 {
		return nil, nil
	}

	ids, err := deduplicateInt64s(resultIDs, MaxReadBatchSize)
	if err != nil {
		return nil, fmt.Errorf("GetOverrides: %w", err)
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT id, summary_id, result_id, override_type, override_category,
		       performed_by, override_reason, original_status, new_status, created_at
		FROM screentest_overrides
		WHERE tenant_uuid = @tenant_uuid AND result_id = ANY(@result_ids)
		ORDER BY created_at DESC`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"result_ids":  ids,
		})
	if err != nil {
		return nil, fmt.Errorf("GetOverrides: query failed: %w", err)
	}

	overrides, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[ScreentestOverride])
	if err != nil {
		return nil, fmt.Errorf("GetOverrides: collect failed: %w", err)
	}

	result := make(map[int64][]*ScreentestOverride)
	for _, o := range overrides {
		if o.ResultID != nil {
			result[*o.ResultID] = append(result[*o.ResultID], o)
		}
	}
	return result, nil
}

// GetResult retrieves a single test result by its bigserial id, scoped to the
// caller's tenant. The lookup is served by the compound PK (tenant_uuid, id).
// Used by the override handler to look up the current status before creating an
// override.
func (s *Store) GetResult(ctx context.Context, resultID int64) (*ScreentestRunResult, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT id, summary_id, test_name, artifact_path, status,
		       retry_count, retry_eligible, start_time, end_time, overridden, created_at, updated_at
		FROM screentest_run_results
		WHERE tenant_uuid = @tenant_uuid AND id = @id`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"id":          resultID,
		})
	if err != nil {
		return nil, fmt.Errorf("GetResult: query failed: %w", err)
	}
	defer rows.Close()

	result, err := pgx.CollectOneRow(rows, pgx.RowToAddrOfStructByName[ScreentestRunResult])
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrResultNotFound
		}
		return nil, fmt.Errorf("GetResult: collect failed: %w", err)
	}
	return result, nil
}

// from the screentest_node_health snapshot table.
func (s *Store) GetScreenTestProcessStatuses(ctx context.Context, datacenterNodeIDs []string) ([]*ScreenTestProcessStatus, error) {
	if len(datacenterNodeIDs) == 0 {
		return nil, fmt.Errorf("datacenterNodeIDs cannot be empty")
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT
			unnested.datacenter_node_id,
			CASE WHEN snh.datacenter_node_id IS NULL THEN 'not_found'
			     WHEN snh.is_node_healthy THEN 'passed'
			     ELSE 'failed'
			END AS health,
			snh.occurred_at,
			snh.processed_at
		FROM unnest(@ids::text[]) AS unnested(datacenter_node_id)
		LEFT JOIN screentest_node_health snh
			ON snh.datacenter_node_id = unnested.datacenter_node_id
			AND snh.tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"ids": datacenterNodeIDs, "tenant_uuid": tenantUUID})
	if err != nil {
		return nil, fmt.Errorf("failed to query: %w", err)
	}

	statuses, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[ScreenTestProcessStatus])
	if err != nil {
		return nil, fmt.Errorf("failed to collect rows: %w", err)
	}

	return statuses, nil
}

// GetSummaryByID returns the summary in the context's tenant and wraps
// ErrSummaryNotFound when that tenant has no matching ID.
func (s *Store) GetSummaryByID(ctx context.Context, summaryID int64) (*ScreentestRunSummary, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT id, run_id, test_timestamp, schema_version, test_type, result_path,
		       overall_passed, overridden, total_tests, passed_tests, failed_tests,
		       skipped_tests, extensions, created_at, updated_at
		FROM screentest_run_summaries
		WHERE id = @summaryID AND tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"summaryID": summaryID, "tenant_uuid": tenantUUID},
	)
	if err != nil {
		return nil, fmt.Errorf("querying summary %d: %w", summaryID, err)
	}
	summary, err := pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByName[ScreentestRunSummary])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: summary_id %d", ErrSummaryNotFound, summaryID)
	}
	if err != nil {
		return nil, fmt.Errorf("reading summary %d: %w", summaryID, err)
	}
	return summary, nil
}

func (s *Store) GetArtifactPathByResultID(ctx context.Context, resultID int64) (string, error) {
	// Scope to the tenant so a user can't pull another tenant's artifact by guessing result IDs.
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	var artifactPath string
	err := s.pool.QueryRow(ctx,
		`SELECT COALESCE(artifact_path, '')
		FROM screentest_run_results
		WHERE id = @resultID AND tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"resultID": resultID, "tenant_uuid": tenantUUID},
	).Scan(&artifactPath)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("%w: result_id %d", ErrResultNotFound, resultID)
	}
	if err != nil {
		return "", fmt.Errorf("querying artifact_path for result %d: %w", resultID, err)
	}
	return artifactPath, nil
}

func (s *Store) GetArtifactByID(ctx context.Context, id int64) (*ScreentestRunArtifact, error) {
	// Scope to the tenant so a user can't pull another tenant's artifact by guessing IDs.
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT id, summary_id, artifact_id, name, location, type, created_at, result_id
		FROM screentest_run_artifacts
		WHERE id = @id AND tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"id": id, "tenant_uuid": tenantUUID})
	if err != nil {
		return nil, fmt.Errorf("querying artifact %d: %w", id, err)
	}
	defer rows.Close()

	artifact, err := pgx.CollectOneRow(rows, pgx.RowToAddrOfStructByName[ScreentestRunArtifact])
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("artifact_id %d: %w", id, ErrArtifactNotFound)
		}
		return nil, fmt.Errorf("collecting artifact %d: %w", id, err)
	}
	return artifact, nil
}

func (s *Store) deleteOldArtifacts(ctx context.Context, tx pgx.Tx, summaryID int64) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err := tx.Exec(ctx,
		`DELETE FROM screentest_run_artifacts WHERE tenant_uuid = @tenant_uuid AND summary_id = @summaryID`,
		pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"summaryID":   summaryID,
		},
	)
	if err != nil {
		return fmt.Errorf("deleting old artifacts for summary %d: %w", summaryID, err)
	}
	return nil
}

// insertArtifacts bulk-inserts run-level artifacts, populating each row's
// nullable result_id from extToResultID. Artifacts without an entry (e.g.
// run-level only) are written with NULL.
func (s *Store) insertArtifacts(ctx context.Context, tx pgx.Tx, summaryID int64, artifacts []*parser.ParsedArtifact, extToResultID map[string]int64) error {
	if len(artifacts) == 0 {
		return nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	entries := make([][]any, len(artifacts))
	for i, a := range artifacts {
		var resID any
		if rid, ok := extToResultID[a.ArtifactID]; ok {
			resID = rid
		}
		entries[i] = []any{tenantUUID, summaryID, a.ArtifactID, a.Name, a.Location, a.Type, resID}
	}

	if _, err := tx.CopyFrom(ctx,
		pgx.Identifier{"screentest_run_artifacts"},
		[]string{"tenant_uuid", "summary_id", "artifact_id", "name", "location", "type", "result_id"},
		pgx.CopyFromRows(entries),
	); err != nil {
		return fmt.Errorf("inserting artifacts for summary %d: %w", summaryID, err)
	}
	return nil
}

// GetArtifactsForResults returns v2 artifacts linked to each given result row
// via screentest_run_artifacts.result_id. Each artifact has at most one owning
// result (first test that referenced it during store), so the returned slices
// are disjoint across map keys. Returns an empty (non-nil) map if resultIDs
// is empty.
func (s *Store) GetArtifactsForResults(ctx context.Context, resultIDs []int64) (map[int64][]*ScreentestRunArtifact, error) {
	out := make(map[int64][]*ScreentestRunArtifact)
	if len(resultIDs) == 0 {
		return out, nil
	}

	validIDs, dedupErr := deduplicateInt64s(resultIDs, MaxReadBatchSize)
	if dedupErr != nil {
		return nil, dedupErr
	}
	if len(validIDs) == 0 {
		return out, nil
	}

	// Scope to the tenant so a user can't list another tenant's artifacts by guessing result IDs.
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT id, summary_id, artifact_id, name, location, type, created_at, result_id
		FROM screentest_run_artifacts
		WHERE result_id = ANY(@result_ids) AND tenant_uuid = @tenant_uuid
		ORDER BY name`,
		pgx.NamedArgs{"result_ids": validIDs, "tenant_uuid": tenantUUID},
	)
	if err != nil {
		return nil, fmt.Errorf("querying artifacts for results: %w", err)
	}

	artifacts, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[ScreentestRunArtifact])
	if err != nil {
		return nil, fmt.Errorf("collecting artifact rows: %w", err)
	}
	for _, a := range artifacts {
		if a.ResultID != nil {
			out[*a.ResultID] = append(out[*a.ResultID], a)
		}
	}
	return out, nil
}

// GetArtifactsForSummaries batch-fetches v2 run-level artifacts for multiple summaries.
func (s *Store) GetArtifactsForSummaries(ctx context.Context, summaryIDs []int64) (map[int64][]*ScreentestRunArtifact, error) {
	if len(summaryIDs) == 0 {
		return map[int64][]*ScreentestRunArtifact{}, nil
	}

	validIDs, dedupErr := deduplicateInt64s(summaryIDs, MaxReadBatchSize)
	if dedupErr != nil {
		return nil, dedupErr
	}
	if len(validIDs) == 0 {
		return map[int64][]*ScreentestRunArtifact{}, nil
	}

	// Scope to the tenant so the archive can't bundle another tenant's artifacts by guessing summary IDs.
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, `
		SELECT id, summary_id, artifact_id, name, location, type, created_at, result_id
		FROM screentest_run_artifacts
		WHERE summary_id = ANY(@summary_ids) AND tenant_uuid = @tenant_uuid
		ORDER BY name`,
		pgx.NamedArgs{"summary_ids": validIDs, "tenant_uuid": tenantUUID},
	)
	if err != nil {
		return nil, fmt.Errorf("querying artifacts for summaries: %w", err)
	}

	artifacts, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[ScreentestRunArtifact])
	if err != nil {
		return nil, fmt.Errorf("collecting artifact rows: %w", err)
	}

	result := make(map[int64][]*ScreentestRunArtifact)
	for _, a := range artifacts {
		result[a.SummaryID] = append(result[a.SummaryID], a)
	}
	return result, nil
}

const (
	// nullTimestampSentinel is the cursor string value for NULL start_time/end_time (encodes as min sentinel).
	nullTimestampSentinel = "0000-00-00T00:00:00Z"
	// maxTimestampLiteral is the PostgreSQL literal for COALESCE(column, ...) in ORDER BY / WHERE when using native timestamptz.
	maxTimestampLiteral = "9999-12-31 23:59:59+00"
)

// maxTimestampSentinel is used when decoding cursor for NULL (parseCursorTimestamp).
var maxTimestampSentinel = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)

// getFilterValue returns the filter value for column colID, with fallback to colID+"_text".
func getFilterValue(filters map[string]string, colID string) string {
	if filters == nil {
		return ""
	}
	if v := filters[colID]; v != "" {
		return v
	}
	return filters[colID+"_text"]
}

// parseCursorTimestamp parses the cursor value for a timestamp sort column (RFC3339Nano for microsecond precision).
func parseCursorTimestamp(val string) (time.Time, error) {
	if val == "" {
		return time.Time{}, fmt.Errorf("cursor timestamp: empty")
	}
	if val == nullTimestampSentinel {
		return maxTimestampSentinel, nil
	}
	t, err := time.Parse(time.RFC3339Nano, val)
	if err != nil {
		return time.Time{}, fmt.Errorf("cursor timestamp: %w", err)
	}
	return t.UTC(), nil
}

// TestReportSortColumn is a validated sort column identifier for single-node test report cursors.
type TestReportSortColumn string

// TestReportCursor is the opaque pagination token for GetScreenTestReports.
// It pins sort + keyset and embeds query scope (workflow, hostname, test types, filters)
// so the next page stays consistent if the client omits or changes those parameters.
type TestReportCursor struct {
	SortColumn TestReportSortColumn `json:"sort_column"`
	SortDir    string               `json:"sort_dir"`
	SortValue  string               `json:"sort_value"`
	ID         int64                `json:"id"`

	WorkflowID string            `json:"workflow_id,omitempty"`
	Hostname   string            `json:"hostname,omitempty"`
	TestTypes  []string          `json:"test_types,omitempty"`
	Filters    map[string]string `json:"filters,omitempty"`
}

var validSingleNodeSortColumns = map[TestReportSortColumn]bool{
	ColStatus: true, ColTestName: true, ColStartTime: true, ColEndTime: true,
}

func encodeTestReportCursor(c TestReportCursor) (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("encode cursor: %w", err)
	}
	return base64.URLEncoding.EncodeToString(b), nil
}

func decodeTestReportCursor(cursor string) (TestReportCursor, error) {
	b, err := base64.URLEncoding.DecodeString(cursor)
	if err != nil {
		return TestReportCursor{}, fmt.Errorf("decode cursor: %w", err)
	}
	var c TestReportCursor
	if err := json.Unmarshal(b, &c); err != nil {
		return TestReportCursor{}, fmt.Errorf("decode cursor: %w", err)
	}
	if !validSingleNodeSortColumns[c.SortColumn] {
		return TestReportCursor{}, fmt.Errorf("invalid cursor: unknown sort column %q", c.SortColumn)
	}
	return c, nil
}

func isTimestampSortColumn(sortColumn TestReportSortColumn) bool {
	return sortColumn == ColStartTime || sortColumn == ColEndTime
}

func getTestReportSortValue(report *ScreenTestResultReport, sortColumn TestReportSortColumn) string {
	switch sortColumn {
	case ColTestName:
		return report.TestName
	case ColStartTime:
		if report.StartTime != nil {
			return report.StartTime.UTC().Format(time.RFC3339Nano)
		}
		return nullTimestampSentinel
	case ColEndTime:
		if report.EndTime != nil {
			return report.EndTime.UTC().Format(time.RFC3339Nano)
		}
		return nullTimestampSentinel
	case ColStatus:
		fallthrough
	default:
		return report.Status
	}
}

type (
	GetScreenTestReportsOptions struct {
		Hostname   string   // if empty, returns results for all hostnames; if set, scopes to that host
		WorkflowID string   // scope to this workflow (orchestration + all its SNST phases)
		Cursor     string   // opaque cursor; empty for first page
		Page       int      // only used if client tracks page number, not passed in as a query parameter
		TestType   []string // if empty, returns results for all test types; if set, scopes to that test type

		// Filters from table UI: map column ID (and optionally ID+"_text") to value.
		// Supported keys: ColStatus (comma-separated), ColTestName/ColTestName+"_text" (ILIKE)
		Filters map[string]string

		SortColumn TestReportSortColumn
		SortDir    string
		PageSize   int
	}

	GetScreenTestReportsResult struct {
		Reports     []*ScreenTestResultReport
		PageCount   int
		HasMore     bool
		NextCursor  string // opaque cursor for next page; empty when no more
		CurrentPage int    // 1-based page number; set from request when client tracks it, else 1 for first page
	}
)

// applyTestReportCursorToArgs decodes args.Cursor when set and overwrites sort, hostname, test types, and filters
// so pagination stays consistent. Returns a zero TestReportCursor when args.Cursor is empty.
func applyTestReportCursorToArgs(args *GetScreenTestReportsOptions) (TestReportCursor, error) {
	if args.Cursor == "" {
		return TestReportCursor{}, nil
	}
	decoded, err := decodeTestReportCursor(args.Cursor)
	if err != nil {
		return TestReportCursor{}, fmt.Errorf("invalid cursor: %w", err)
	}
	if decoded.WorkflowID == "" {
		return TestReportCursor{}, fmt.Errorf("invalid cursor: missing workflowID")
	}
	if decoded.WorkflowID != args.WorkflowID {
		return TestReportCursor{}, fmt.Errorf("invalid cursor: workflowID mismatch")
	}
	args.SortColumn = decoded.SortColumn
	args.SortDir = decoded.SortDir
	args.Hostname = decoded.Hostname
	args.TestType = decoded.TestTypes
	args.Filters = decoded.Filters
	return decoded, nil
}

type screenTestReportsQuery struct {
	query     string
	namedArgs pgx.NamedArgs
}

// buildScreenTestReportsQuery builds the keyset-paginated query and bound arguments for GetScreenTestReports.
func buildScreenTestReportsQuery(args *GetScreenTestReportsOptions, decodedCursor TestReportCursor, tenantUUID uuid.UUID) (screenTestReportsQuery, error) {
	hasTestType := len(args.TestType) > 0
	if hasTestType {
		for _, testType := range args.TestType {
			if !IsValidTestType(testType) {
				return screenTestReportsQuery{}, fmt.Errorf("invalid test type: %s", testType)
			}
		}
	}
	testTypeClause := ""
	if hasTestType {
		testTypeClause = " WHERE s.test_type = ANY(@test_types::text[])"
	}
	hostnameClause := ""
	metricsHostnameClause := ""
	if args.Hostname != "" {
		hostnameClause = "AND n.hostname = @hostname\n  "
		metricsHostnameClause = "AND (m.hostname IS NULL OR m.hostname = @hostname)"
	}

	if args.SortColumn == "" {
		args.SortColumn = ColStartTime
	}
	if args.SortDir == "" {
		args.SortDir = "desc"
	}
	sortDirLower := strings.ToLower(args.SortDir)

	querySortColumns := map[TestReportSortColumn]string{
		ColStatus:    "r.status::text",
		ColTestName:  "r.test_name",
		ColStartTime: "COALESCE(r.start_time, '" + maxTimestampLiteral + "'::timestamptz)",
		ColEndTime:   "COALESCE(r.end_time, '" + maxTimestampLiteral + "'::timestamptz)",
	}
	sortCol, ok := querySortColumns[args.SortColumn]
	if !ok {
		return screenTestReportsQuery{}, fmt.Errorf("invalid sort column: %s", args.SortColumn)
	}
	// Outer query uses alias "fr" (FROM filtered_results fr); derive from inner by replacing table prefixes.
	sortColOuter := strings.NewReplacer("r.", "fr.", "n.", "fr.", "ws.", "fr.").Replace(sortCol)
	sortDir := "DESC"
	if sortDirLower == "asc" {
		sortDir = "ASC"
	}
	cursorOp := ">"
	if sortDir == "DESC" {
		cursorOp = "<"
	}

	var cursorTimestamp *time.Time
	cursorClause := ""
	if args.Cursor != "" {
		if isTimestampSortColumn(args.SortColumn) {
			ts, err := parseCursorTimestamp(decodedCursor.SortValue)
			if err != nil {
				return screenTestReportsQuery{}, err
			}
			cursorTimestamp = &ts
			cursorClause = fmt.Sprintf("AND (%s, r.id) %s (@cursor_ts, @cursor_id)", sortCol, cursorOp)
		} else {
			cursorClause = fmt.Sprintf("AND (%s, r.id) %s (@cursor_sort_value, @cursor_id)", sortCol, cursorOp)
		}
	}

	// new_child_runs: primary path via 092 structured tables, materialized once.
	// child_runs: uses new_child_runs if non-empty; otherwise falls back to the history bridge
	// for pre-092 runs. NOT EXISTS reads from the already-materialized in-memory result,
	// so the planner prunes the dead UNION ALL branch without re-scanning any table.
	childRunsCTE := `
new_child_runs AS MATERIALIZED (
  SELECT DISTINCT pr.screentest_run_id AS run_id
  FROM screentest_node_group_runs ngr
  JOIN screentest_phase_runs pr ON pr.id = ngr.phase_run_id AND pr.tenant_uuid = @tenant_uuid
  WHERE ngr.workflow_id = @workflow_id
    AND ngr.tenant_uuid = @tenant_uuid
    AND ngr.status IN ('COMPLETED', 'FAILED', 'CANCELED', 'TERMINATED', 'TIMED_OUT')
),
child_runs AS NOT MATERIALIZED (
  SELECT run_id FROM new_child_runs
  UNION ALL
  SELECT DISTINCT h_child.run_id
  FROM screentest_history h_child
  JOIN screentest_history h_parent
    ON h_child.orchestration_id = h_parent.orchestration_id
    AND h_parent.entity_type = 'orchestration'
    AND h_parent.tenant_uuid = @tenant_uuid
  JOIN screentest_runs sr ON sr.run_id = h_parent.run_id AND sr.tenant_uuid = @tenant_uuid
  WHERE NOT EXISTS (SELECT 1 FROM new_child_runs)
    AND sr.workflow_id = @workflow_id
    AND h_child.tenant_uuid = @tenant_uuid
    AND h_child.entity_type = 'group'
    AND h_child.event_type != 'RUNNING'
    AND h_parent.event_type != 'RUNNING'
)`

	var filterClause string
	var statuses []string
	if v := getFilterValue(args.Filters, ColStatus); v != "" {
		statuses = sliceutil.SplitAndTrim(v)
		if len(statuses) > 0 {
			if err := validateStatuses(statuses, validTestStatuses); err != nil {
				return screenTestReportsQuery{}, err
			}
			filterClause += " AND r.status = ANY(@statuses)"
		}
	}
	if v := getFilterValue(args.Filters, ColTestName); v != "" {
		filterClause += " AND r.test_name ~* @test_name_filter"
	}

	queryStr := fmt.Sprintf(`
WITH `+childRunsCTE+`,
filtered_results AS MATERIALIZED (
  SELECT
    r.id,
    r.summary_id,
    r.test_name,
    r.artifact_path,
    r.status,
    r.overridden,
    r.failure_reason,
    r.retry_count,
    r.retry_eligible,
    r.start_time,
    r.end_time,
    r.created_at,
    r.updated_at,
    n.hostname,
    n.host_status
  FROM screentest_run_results_nodes n
  JOIN screentest_run_results r ON r.id = n.result_id AND r.tenant_uuid = @tenant_uuid
  WHERE n.tenant_uuid = @tenant_uuid
    AND r.summary_id IN (
      SELECT s.id FROM screentest_run_summaries s
      JOIN child_runs cr ON s.run_id = cr.run_id AND s.tenant_uuid = @tenant_uuid
`+testTypeClause+`
    )
    %s%s%s
  ORDER BY %s %s, r.id %s
  LIMIT @limit + 1
),
metrics_agg AS (
  SELECT m.result_id, m.summary_id, json_agg(m.*) AS metrics
  FROM screentest_run_result_metrics m
  WHERE (m.result_id, m.summary_id) IN (SELECT id, summary_id FROM filtered_results)
    AND m.tenant_uuid = @tenant_uuid
    %s
  GROUP BY m.result_id, m.summary_id
),
failures_agg AS (
  SELECT f.result_id, json_agg(f ORDER BY f.id) AS failures
  FROM screentest_test_failures f
  WHERE f.result_id IN (SELECT id FROM filtered_results)
    AND f.tenant_uuid = @tenant_uuid
  GROUP BY f.result_id
)
SELECT
  fr.id,
  fr.summary_id,
  fr.test_name,
  fr.artifact_path,
  fr.status,
  fr.overridden,
  COALESCE(fr.failure_reason, '') AS failure_reason,
  fr.retry_count,
  fr.retry_eligible,
  fr.start_time,
  fr.end_time,
  fr.created_at,
  fr.updated_at,
  fr.hostname,
  fr.host_status,
  COALESCE(ma.metrics, '[]'::json) AS metrics,
  COALESCE(fa.failures, '[]'::json) AS failures
FROM filtered_results fr
LEFT JOIN metrics_agg ma ON ma.result_id = fr.id AND ma.summary_id = fr.summary_id
LEFT JOIN failures_agg fa ON fa.result_id = fr.id
ORDER BY %s %s, fr.id %s;
		`, hostnameClause, cursorClause, filterClause, sortCol, sortDir, sortDir, metricsHostnameClause, sortColOuter, sortDir, sortDir)

	namedArgs := pgx.NamedArgs{
		"tenant_uuid":       tenantUUID,
		"workflow_id":       args.WorkflowID,
		"limit":             args.PageSize,
		"cursor_id":         decodedCursor.ID,
		"cursor_sort_value": decodedCursor.SortValue,
	}
	if cursorTimestamp != nil {
		namedArgs["cursor_ts"] = *cursorTimestamp
	}
	if args.Hostname != "" {
		// Folded because both columns are: this filter arrives from a URL path
		// segment or a paging cursor, either of which can carry the qualified
		// name a producer emitted.
		namedArgs["hostname"] = parser.ShortHostname(args.Hostname)
	}
	if hasTestType {
		namedArgs["test_types"] = args.TestType
	}
	if len(statuses) > 0 {
		namedArgs["statuses"] = statuses
	}
	if v := getFilterValue(args.Filters, ColTestName); v != "" {
		namedArgs["test_name_filter"] = v
	}

	return screenTestReportsQuery{query: queryStr, namedArgs: namedArgs}, nil
}

// encodeTestReportNextCursor builds the opaque cursor for the page after the given last row.
func encodeTestReportNextCursor(args *GetScreenTestReportsOptions, last *ScreenTestResultReport) (string, error) {
	sortVal := getTestReportSortValue(last, args.SortColumn)
	return encodeTestReportCursor(TestReportCursor{
		WorkflowID: args.WorkflowID,
		Hostname:   args.Hostname,
		TestTypes:  args.TestType,
		Filters:    args.Filters,
		SortColumn: args.SortColumn,
		SortDir:    args.SortDir,
		SortValue:  sortVal,
		ID:         last.ID,
	})
}

// GetScreenTestReports returns paginated rows (NextCursor, HasMore) for a workflow’s child runs.
// Each row joins screentest_run_results to screentest_run_results_nodes: result fields (name,
// status, times) come from the former; hostname and host_status from the latter—e.g. SNST is
// usually one node row per test so the UI can show “this test on this host” and filter by Hostname.
// MNST can add many node rows per result, so PageSize bounds that expanded stream, not distinct tests.
// Metrics and Failures are the full set per logical result (same JSON on every node row for that
// result). With Hostname set, listing and Metrics narrow to that host; Failures stay all rows for the result.
func (s *Store) GetScreenTestReports(ctx context.Context, args *GetScreenTestReportsOptions) (*GetScreenTestReportsResult, error) {
	if args == nil {
		return nil, fmt.Errorf("args cannot be nil")
	}
	if args.WorkflowID == "" {
		return nil, fmt.Errorf("workflow_id cannot be empty")
	}

	if args.PageSize <= 0 {
		args.PageSize = defaultPageSize
	}
	if args.PageSize > MaxPageSize {
		args.PageSize = MaxPageSize
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	decodedCursor, err := applyTestReportCursorToArgs(args)
	if err != nil {
		return nil, err
	}

	q, err := buildScreenTestReportsQuery(args, decodedCursor, tenantUUID)
	if err != nil {
		return nil, err
	}

	rows, err := s.pool.Query(ctx, q.query, q.namedArgs)
	if err != nil {
		return nil, fmt.Errorf("failed to query test metrics: %w", err)
	}
	defer rows.Close()

	testResultDetails, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[ScreenTestResultReport])
	if err != nil {
		return nil, fmt.Errorf("failed to collect test details: %w", err)
	}

	reports := testResultDetails
	hasMore := len(testResultDetails) > args.PageSize
	var nextCursor string
	if hasMore {
		reports = testResultDetails[:args.PageSize]
		last := reports[args.PageSize-1]
		nextCursor, err = encodeTestReportNextCursor(args, last)
		if err != nil {
			return nil, err
		}
	}

	currentPage := args.Page
	if currentPage < 1 {
		currentPage = 1
	}

	return &GetScreenTestReportsResult{
		Reports:     reports,
		PageCount:   len(reports),
		HasMore:     hasMore,
		NextCursor:  nextCursor,
		CurrentPage: currentPage,
	}, nil
}
