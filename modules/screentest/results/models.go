// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
)

// ErrInvalidInput indicates the input failed validation.
// This is a permanent error and should not be retried.
var ErrInvalidInput = errors.New("invalid input")

// ErrParsedSummaryNotFound indicates no parsed summary exists for the given run ID.
// This is a permanent error and should not be retried.
var ErrParsedSummaryNotFound = errors.New("parsed summary not found")

// ParsedSummary re-exports the parser's ParsedSummary for use by callers that depend only on results.
type ParsedSummary = parser.ParsedSummary

// ScreentestRunSummary represents the summary record for a test execution
// Embeds parser.ParsedSummary and adds database-specific fields
type ScreentestRunSummary struct {
	parser.ParsedSummary // Embedded - reuses all parsed fields with db tags

	// Database-only fields (not from parser)
	ID         int64     `db:"id"`
	Overridden bool      `db:"overridden"` // True if result has been manually overridden
	CreatedAt  time.Time `db:"created_at"`
	UpdatedAt  time.Time `db:"updated_at"`
}

// Validate checks if the ScreentestRunSummary has valid field values.
func (r *ScreentestRunSummary) Validate() error {
	if r.RunID == "" {
		return fmt.Errorf("%w: RunID cannot be empty", ErrInvalidInput)
	}
	if r.TestTimestamp.IsZero() {
		return fmt.Errorf("%w: TestTimestamp cannot be zero", ErrInvalidInput)
	}
	if r.SchemaVersion == "" {
		return fmt.Errorf("%w: SchemaVersion cannot be empty", ErrInvalidInput)
	}
	if !IsValidTestType(r.TestType) {
		return fmt.Errorf("%w: invalid TestType: %s", ErrInvalidInput, r.TestType)
	}
	if r.ResultPath == "" {
		return fmt.Errorf("%w: ResultPath cannot be empty", ErrInvalidInput)
	}
	if r.TotalTests < 0 || r.PassedTests < 0 || r.FailedTests < 0 || r.SkippedTests < 0 {
		return fmt.Errorf("%w: test counts cannot be negative", ErrInvalidInput)
	}
	if r.PassedTests+r.FailedTests+r.SkippedTests != r.TotalTests {
		return fmt.Errorf("%w: test counts don't match: %d passed + %d failed + %d skipped != %d total",
			ErrInvalidInput, r.PassedTests, r.FailedTests, r.SkippedTests, r.TotalTests)
	}
	if len(r.Extensions) > 0 && !json.Valid(r.Extensions) {
		return fmt.Errorf("%w: Extensions must be valid JSON", ErrInvalidInput)
	}
	return nil
}

// ScreentestRunResult represents an individual test result (may involve multiple hosts)
// Combines parsed test data with database-specific fields
type ScreentestRunResult struct {
	parser.ParsedTest // Embedded - reuses all parsed fields with db tags

	// Database-only fields
	ID         int64     `db:"id"`
	SummaryID  int64     `db:"summary_id"` // FK to screentest_run_summaries.id
	Overridden bool      `db:"overridden"` // True if status has been manually overridden
	CreatedAt  time.Time `db:"created_at"`
	UpdatedAt  time.Time `db:"updated_at"`
}

// Validate checks if the ScreentestRunResult has valid field values.
func (r *ScreentestRunResult) Validate() error {
	if r.SummaryID <= 0 {
		return fmt.Errorf("%w: SummaryID cannot be zero or less", ErrInvalidInput)
	}
	if r.TestName == "" {
		return fmt.Errorf("%w: TestName cannot be empty", ErrInvalidInput)
	}
	if !IsValidStatus(r.Status) {
		return fmt.Errorf("%w: invalid Status: %s", ErrInvalidInput, r.Status)
	}
	if r.RetryCount < 0 {
		return fmt.Errorf("%w: RetryCount cannot be negative", ErrInvalidInput)
	}
	if r.StartTime != nil && r.EndTime != nil && r.EndTime.Before(*r.StartTime) {
		return fmt.Errorf("%w: EndTime cannot be before StartTime", ErrInvalidInput)
	}
	return nil
}

// ScreentestRunResultNode represents a node's participation in a test result
// Combines parsed node data with database-specific fields
type ScreentestRunResultNode struct {
	parser.ParsedNode // Embedded - reuses all parsed fields with db tags

	// Database-only fields
	ID        int64     `db:"id"`
	ResultID  int64     `db:"result_id"`
	CreatedAt time.Time `db:"created_at"`
}

// Validate checks if the ScreentestRunResultNode has valid field values.
func (n *ScreentestRunResultNode) Validate() error {
	if n.ResultID <= 0 {
		return fmt.Errorf("%w: ResultID cannot be zero or less", ErrInvalidInput)
	}
	if n.Hostname == "" {
		return fmt.Errorf("%w: Hostname cannot be empty", ErrInvalidInput)
	}
	return nil
}

// ScreentestMetric represents a metric recorded for a test or per-host result.
// Maps directly to screentest_run_result_metrics table.
type ScreentestMetric struct {
	parser.ParsedMetric

	ID        int64     `db:"id" json:"id"`
	SummaryID int64     `db:"summary_id" json:"summary_id"`
	ResultID  int64     `db:"result_id" json:"result_id"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
}

// ScreentestTestFailure represents an individual failure within a test result.
// Maps directly to screentest_test_failures table. Classification ownership
// metadata (state / source / confidence / shadow_agent / updated_at) lives in
// the 1:1 screentest_failure_classifications table and is fetched through
// FailureClassification when needed.
type ScreentestTestFailure struct {
	parser.ParsedFailure // Embedded - reuses all parsed fields with db tags

	// Database-only fields
	ID        int64     `db:"id" json:"id"`
	ResultID  int64     `db:"result_id" json:"result_id"` // FK to screentest_run_results.id
	CreatedAt time.Time `db:"created_at" json:"created_at"`
}

// Validate checks if the ScreentestTestFailure has valid field values.
func (f *ScreentestTestFailure) Validate() error {
	if f.ResultID <= 0 {
		return fmt.Errorf("%w: ResultID cannot be zero or less", ErrInvalidInput)
	}
	if f.TestName == "" {
		return fmt.Errorf("%w: TestName cannot be empty", ErrInvalidInput)
	}
	return nil
}

// FailureClassification is the per-failure classification ownership row.
// 1:1 (per tenant) with screentest_test_failures: the compound PK
// (tenant_uuid, failure_id) here references the compound PK
// (tenant_uuid, id) on screentest_test_failures. Absence of a row =
// pending (the failure has not been processed by any classifier yet).
type FailureClassification struct {
	FailureID             int64     `db:"failure_id" json:"failure_id"`
	State                 string    `db:"state" json:"state"`
	Source                *string   `db:"source" json:"source,omitempty"`
	Confidence            *float64  `db:"confidence" json:"confidence,omitempty"`
	Description           *string   `db:"description" json:"description,omitempty"` // LLM evidence-sentence; nullable because only the agent path writes it
	ShadowAgentCategory   *string   `db:"shadow_agent_category" json:"shadow_agent_category,omitempty"`
	ShadowAgentConfidence *float64  `db:"shadow_agent_confidence" json:"shadow_agent_confidence,omitempty"`
	ShadowAgentReasoning  *string   `db:"shadow_agent_reasoning" json:"shadow_agent_reasoning,omitempty"`
	CreatedAt             time.Time `db:"created_at" json:"created_at"`
	UpdatedAt             time.Time `db:"updated_at" json:"updated_at"`
}

// Validate rejects non-finite confidence values. Postgres DOUBLE PRECISION
// accepts NaN/Inf silently but they break downstream aggregates and
// comparison queries.
func (c *FailureClassification) Validate() error {
	if c.FailureID <= 0 {
		return fmt.Errorf("%w: FailureID cannot be zero or less", ErrInvalidInput)
	}
	if c.Confidence != nil && (math.IsNaN(*c.Confidence) || math.IsInf(*c.Confidence, 0)) {
		return fmt.Errorf("%w: Confidence is non-finite: %v", ErrInvalidInput, *c.Confidence)
	}
	if c.ShadowAgentConfidence != nil && (math.IsNaN(*c.ShadowAgentConfidence) || math.IsInf(*c.ShadowAgentConfidence, 0)) {
		return fmt.Errorf("%w: ShadowAgentConfidence is non-finite: %v", ErrInvalidInput, *c.ShadowAgentConfidence)
	}
	return nil
}

// ClassificationCorrection is an operator's classification judgment for a single failure.
type ClassificationCorrection struct {
	OperatorCategory *string `db:"operator_category" json:"operator_category,omitempty"`
	// OriginalCategory snapshots the parent failure's failure_category, so a later
	// classifier overwriting the parent column cannot rewrite what the operator
	// disagreed with. Nil until a correction lands while the parent carries a
	// category.
	//
	// When present, OriginalCategory uses the canonical uppercase taxonomy so it
	// compares directly with OperatorCategory.
	OriginalCategory *string `db:"original_category" json:"original_category,omitempty"`
	// MappedFromOverrideCategory is the override disposition, which
	// screentest_overrides also records per result.
	MappedFromOverrideCategory *string `db:"mapped_from_override_category" json:"mapped_from_override_category,omitempty"`
	// CorrectedBy and CorrectedAt name whoever chose OperatorCategory, and when.
	// CorrectedBy is empty when the author is unknown (stored NULL).
	CorrectedBy string    `db:"corrected_by" json:"corrected_by"`
	CorrectedAt time.Time `db:"corrected_at" json:"corrected_at"`
}

// FailureWithClassification pairs a failure with its (optional) classification
// row. Classification is nil when the failure is pending (no classification row
// exists yet).
type FailureWithClassification struct {
	Failure        *ScreentestTestFailure
	Classification *FailureClassification
	Correction     *ClassificationCorrection
	// Hostnames are the result's non-passing nodes (deduped, sorted, empty
	// non-nil; NULL statuses from v1 ingestion kept). Even single-node tests
	// can list several hosts — branch on the count, not the test type.
	Hostnames []string
}

// ReviewState summarizes which classification stages have completed for a failure.
type ReviewState string

const (
	ReviewPending    ReviewState = "pending"
	ReviewClassified ReviewState = "classified"
	// ReviewCorrectedOnly is reachable because the corrections FK references
	// screentest_test_failures, not the classifications table.
	ReviewCorrectedOnly       ReviewState = "corrected_only"
	ReviewClassifiedCorrected ReviewState = "classified_and_corrected"
)

func (f *FailureWithClassification) ReviewState() ReviewState {
	switch {
	case f.Classification == nil && f.Correction == nil:
		return ReviewPending
	case f.Correction == nil:
		return ReviewClassified
	case f.Classification == nil:
		return ReviewCorrectedOnly
	default:
		return ReviewClassifiedCorrected
	}
}

// NodeWithStatus is a lightweight per-node record used for aggregate views.
// Returned by GetNodesForSummaries to populate test-type aggregate cards.
type NodeWithStatus struct {
	Hostname   string `db:"hostname"`
	HostStatus string `db:"host_status"`
	SummaryID  int64  `db:"summary_id"`
}

// GroupContext links a summary to its orchestration group and phase.
// Returned by GetSummaryGroupContext to enrich report blocks.
type GroupContext struct {
	RunID       string `db:"run_id"`
	GroupID     string `db:"group_id"`
	PhaseName   string `db:"phase_name"`
	PhaseNumber int    `db:"phase_number"`
}

// TestResultWithNode joins a test result with its per-node status.
// Used to build cross-node views (SNST node matrix, MNST per-test breakdown).
type TestResultWithNode struct {
	ResultID      int64  `db:"result_id"`
	SummaryID     int64  `db:"summary_id"`
	TestName      string `db:"test_name"`
	Status        string `db:"status"`
	ArtifactPath  string `db:"artifact_path"`
	FailureReason string `db:"failure_reason"`
	Hostname      string `db:"hostname"`
	HostStatus    string `db:"host_status"`
}

// ScreentestRunArtifact represents a v2 run-level artifact linked to a summary.
// ResultID holds the screentest_run_results.id of the first test that
// referenced this artifact via the per-test artifact_ids field. NULL when the
// artifact is run-level only (no test referenced it). The single-owner shape
// is a deliberate simplification: shared artifact UUIDs across tests are
// rare in v2 inputs today, so the schema avoids the cost of a junction
// table. If cross-test sharing becomes common, switching ResultID to a
// screentest_run_result_artifacts join table would unblock M:N without
// changing the parser/producer contract.
type ScreentestRunArtifact struct {
	parser.ParsedArtifact

	ID        int64     `db:"id"`
	SummaryID int64     `db:"summary_id"`
	CreatedAt time.Time `db:"created_at"`
	ResultID  *int64    `db:"result_id"`
}

// ScreentestOverride tracks manual override history (audit trail for transient failure / false positive marking)
type ScreentestOverride struct {
	ID               int64     `db:"id"                json:"id"`
	SummaryID        *int64    `db:"summary_id"        json:"summary_id,omitempty"` // FK to screentest_run_summaries.id (for summary overrides)
	ResultID         *int64    `db:"result_id"         json:"result_id,omitempty"`  // FK to screentest_run_results.id (for test result overrides)
	OverrideType     string    `db:"override_type"     json:"override_type"`        // RESULT or TEST_CASE
	OverrideCategory string    `db:"override_category" json:"override_category"`    // Structured category for KPI tracking
	PerformedBy      string    `db:"performed_by"      json:"performed_by"`         // Username/ID of person who performed override
	OverrideReason   string    `db:"override_reason"   json:"override_reason"`      // Explanation for why override was necessary
	OriginalStatus   string    `db:"original_status"   json:"original_status"`      // Original status before override
	NewStatus        string    `db:"new_status"        json:"new_status"`           // New status after override
	CreatedAt        time.Time `db:"created_at"        json:"created_at"`
}

// Validate checks if the ScreentestOverride has valid field values.
// The validation enforces type-specific constraints to maintain data integrity:
//
//   - RESULT overrides require SummaryID and status must be PASSED or FAILED
//   - TEST_CASE overrides require ResultID and status can be any valid test status
//   - The two types are mutually exclusive - you cannot set both SummaryID and ResultID
func (oa *ScreentestOverride) Validate() error {
	if !IsValidOverrideType(oa.OverrideType) {
		return fmt.Errorf("%w: invalid OverrideType: %s", ErrInvalidInput, oa.OverrideType)
	}
	if !IsValidOverrideCategory(oa.OverrideCategory) {
		return fmt.Errorf("%w: invalid OverrideCategory: %s", ErrInvalidInput, oa.OverrideCategory)
	}
	if oa.PerformedBy == "" {
		return fmt.Errorf("%w: PerformedBy cannot be empty", ErrInvalidInput)
	}
	if oa.OverrideReason == "" {
		return fmt.Errorf("%w: OverrideReason cannot be empty", ErrInvalidInput)
	}

	if !IsValidStatus(oa.OriginalStatus) {
		return fmt.Errorf("%w: invalid OriginalStatus: %s", ErrInvalidInput, oa.OriginalStatus)
	}
	if !IsValidStatus(oa.NewStatus) {
		return fmt.Errorf("%w: invalid NewStatus: %s", ErrInvalidInput, oa.NewStatus)
	}

	if oa.OverrideType == OverrideTypeResult {
		if oa.SummaryID == nil {
			return fmt.Errorf("%w: SummaryID required for RESULT override type", ErrInvalidInput)
		}
		if oa.ResultID != nil {
			return fmt.Errorf("%w: ResultID should not be set for RESULT override", ErrInvalidInput)
		}
		// RESULT overrides must use PASSED or FAILED only
		if oa.OriginalStatus != StatusPassed && oa.OriginalStatus != StatusFailed {
			return fmt.Errorf("%w: RESULT override OriginalStatus must be PASSED or FAILED, got: %s", ErrInvalidInput, oa.OriginalStatus)
		}
		if oa.NewStatus != StatusPassed && oa.NewStatus != StatusFailed {
			return fmt.Errorf("%w: RESULT override NewStatus must be PASSED or FAILED, got: %s", ErrInvalidInput, oa.NewStatus)
		}
	}

	if oa.OverrideType == OverrideTypeTestCase {
		if oa.ResultID == nil {
			return fmt.Errorf("%w: ResultID required for TEST_CASE override type", ErrInvalidInput)
		}
		if oa.SummaryID != nil {
			return fmt.Errorf("%w: SummaryID should not be set for TEST_CASE override", ErrInvalidInput)
		}
	}

	return nil
}

// NodeHealth represents the health status of a node in screentest
type NodeHealth string

const (
	NodeHealthPassed NodeHealth = "passed"
	NodeHealthFailed NodeHealth = "failed"
	NodeHealthReset  NodeHealth = "reset"
)

func (h NodeHealth) IsValid() bool {
	switch h {
	case NodeHealthPassed, NodeHealthFailed, NodeHealthReset:
		return true
	default:
		return false
	}
}

// NodeHealthHistory represents a record in the screentest_node_health_history table
type NodeHealthHistory struct {
	ID               int64      `db:"id" json:"id"`
	DatacenterNodeID string     `db:"datacenter_node_id" json:"datacenter_node_id"`
	Health           NodeHealth `db:"health" json:"health"`
	Reason           *string    `db:"reason" json:"reason,omitempty"`
	OccurredAt       time.Time  `db:"occurred_at" json:"occurred_at"`
}

// NodeHealthHistoryResponse is the JSON envelope for the node-health-history endpoint.
type NodeHealthHistoryResponse struct {
	Data         []*NodeHealthHistory `json:"data"`
	NextOffsetID int64                `json:"next_offset_id"`
	HasMore      bool                 `json:"has_more"`
}

// TestResultWithHosts is a query-specific struct for JOIN queries
// that combine test results with aggregated host information
type TestResultWithHosts struct {
	ScreentestRunResult        // Embedded result fields
	Hostnames           string `db:"hostnames"` // Comma-separated list from array_to_string
	HostCount           int    `db:"host_count"`
}

// Constants for enum values (matching PostgreSQL enums)
const (
	TestTypeSNST = "SNST"
	TestTypeMNST = "MNST"
	TestTypeMRST = "MRST"
	TestTypeWLST = "WLST"
	// TestTypeUnknown marks results whose source carries no recognized test type label.
	TestTypeUnknown = "UNKNOWN"

	StatusPassed    = "PASSED"
	StatusFailed    = "FAILED"
	StatusSkipped   = "SKIPPED"
	StatusErrored   = "ERRORED"
	StatusUnknown   = "UNKNOWN"
	StatusCancelled = "CANCELLED"

	OverrideTypeResult   = "RESULT"
	OverrideTypeTestCase = "TEST_CASE"

	OverrideCategoryTransientFailure    = "transient_failure"
	OverrideCategoryInfrastructureError = "infrastructure_error"
	OverrideCategoryTestConfigError     = "test_config_error"
	OverrideCategoryEnvironmentError    = "environment_error"
	OverrideCategoryThresholdError      = "threshold_error"
	OverrideCategoryOther               = "other"

	// Classification lifecycle states and sources (match the CHECK constraints in
	// migration 126 on screentest_failure_classifications). Pending is implicit —
	// a failure with no row in the classifications table is pending — so it is
	// not a state value the table accepts. The regex classifier writes
	// RegexMatched / RegexUnmatched / ClassifierSourceRegex; the agent
	// classification path writes the Agent* states, Unclassifiable, and
	// ClassifierSourceAgent.
	ClassificationStateRegexMatched    = "regex_matched"
	ClassificationStateRegexUnmatched  = "regex_unmatched"
	ClassificationStateAgentRunning    = "agent_running"
	ClassificationStateAgentClassified = "agent_classified"
	ClassificationStateAgentErrored    = "agent_errored"
	ClassificationStateAgentCapped     = "agent_capped"
	ClassificationStateUnclassifiable  = "unclassifiable"
	// ClassificationStateBudgetExhausted: the fan-out skipped this failure when the
	// per-run token budget ran out (no classifier ran, source NULL). Distinct from
	// unclassifiable so the skipped set stays queryable for later analysis.
	ClassificationStateBudgetExhausted = "budget_exhausted"

	ClassifierSourceRegex = "regex"
	ClassifierSourceAgent = "agent"
)

// validClassificationStates mirrors the CHECK constraint on
// screentest_failure_classifications.state in migration 126. Keep in sync
// with the constants above and with the migration if new states are added.
var validClassificationStates = map[string]struct{}{
	ClassificationStateRegexMatched:    {},
	ClassificationStateRegexUnmatched:  {},
	ClassificationStateAgentRunning:    {},
	ClassificationStateAgentClassified: {},
	ClassificationStateAgentErrored:    {},
	ClassificationStateAgentCapped:     {},
	ClassificationStateUnclassifiable:  {},
	ClassificationStateBudgetExhausted: {},
}

// IsValidClassificationState reports whether s is one of the lifecycle states
// allowed by the migration 126 CHECK constraint. Callers that accept a state
// string from a non-constant source should guard with this before querying,
// so a typo surfaces as an InvalidArgument error rather than a silent empty
// result.
func IsValidClassificationState(s string) bool {
	_, ok := validClassificationStates[s]
	return ok
}

// ClassificationStatePending is reported when a failure has no classification
// row. Kept out of the states above and out of validClassificationStates: the
// table has no such value, so writing it fails the CHECK constraint.
const ClassificationStatePending = "pending"

type categoryDef struct {
	IsFalsePositive bool
	Label           string
}

var overrideCategories = map[string]categoryDef{
	OverrideCategoryTransientFailure:    {false, "Transient Failure"},
	OverrideCategoryInfrastructureError: {true, "Infrastructure Error"},
	OverrideCategoryTestConfigError:     {true, "Test Config Error"},
	OverrideCategoryEnvironmentError:    {true, "Environment Error"},
	OverrideCategoryThresholdError:      {true, "Threshold Error"},
	OverrideCategoryOther:               {false, "Other"},
}

func IsFalsePositiveCategory(c string) bool {
	return overrideCategories[c].IsFalsePositive
}

// ResolveStatus returns the appropriate new status for a given override category.
// False positive categories resolve to PASSED; transient/other stay FAILED.
func ResolveStatus(category string) string {
	if IsFalsePositiveCategory(category) {
		return StatusPassed
	}
	return StatusFailed
}

// Process status values returned by GetScreenTestProcessStatuses.
const (
	ProcessStatusPassed   = "passed"
	ProcessStatusFailed   = "failed"
	ProcessStatusNotFound = "not_found"
)

// ScreenTestProcessStatus represents the health status from the screentest_node_health snapshot table
// Used when querying DB with pgx.RowToAddrOfStructByName[ScreenTestProcessStatus]. Needs separate structure since
// health bool is translated into Status string (definitions above) in the query.
type ScreenTestProcessStatus struct {
	DatacenterNodeID string     `db:"datacenter_node_id"`
	Status           string     `db:"health"`
	OccurredAt       *time.Time `db:"occurred_at"`
	ProcessedAt      *time.Time `db:"processed_at"`
}

// Helper functions for validation

// IsValidTestType checks if the test type is a valid enum value
func IsValidTestType(testType string) bool {
	switch testType {
	case TestTypeSNST, TestTypeMNST, TestTypeMRST, TestTypeWLST, TestTypeUnknown:
		return true
	default:
		return false
	}
}

// IsValidStatus checks if the status is a valid enum value
func IsValidStatus(status string) bool {
	switch status {
	case StatusPassed, StatusFailed, StatusSkipped, StatusErrored, StatusUnknown, StatusCancelled:
		return true
	default:
		return false
	}
}

// IsValidOverrideType checks if the override type is a valid enum value
func IsValidOverrideType(overrideType string) bool {
	switch overrideType {
	case OverrideTypeResult, OverrideTypeTestCase:
		return true
	default:
		return false
	}
}

func IsValidOverrideCategory(c string) bool {
	_, ok := overrideCategories[c]
	return ok
}

// ScreenTestResultReport represents the details of a single node test
// Used to display the details of a single node test on the Single Node Test Details page
type ScreenTestResultReport struct {
	ID            int64                    `db:"id" json:"id"`
	CreatedAt     time.Time                `db:"created_at" json:"created_at"`
	UpdatedAt     time.Time                `db:"updated_at" json:"updated_at"`
	SummaryID     int64                    `db:"summary_id" json:"summary_id"`
	Hostname      string                   `db:"hostname" json:"hostname"`
	TestName      string                   `db:"test_name" json:"test_name"`
	StartTime     *time.Time               `db:"start_time" json:"start_time"`
	EndTime       *time.Time               `db:"end_time" json:"end_time"`
	ArtifactPath  string                   `db:"artifact_path" json:"artifact_path"`
	Status        string                   `db:"status" json:"status"`
	Overridden    bool                     `db:"overridden" json:"overridden"`
	FailureReason string                   `db:"failure_reason" json:"failure_reason"`
	RetryCount    int                      `db:"retry_count" json:"retry_count"`
	RetryEligible bool                     `db:"retry_eligible" json:"retry_eligible"`
	HostStatus    string                   `db:"host_status" json:"host_status"`
	Metrics       []*ScreentestMetric      `db:"metrics" json:"metrics"`
	Failures      []*ScreentestTestFailure `db:"failures" json:"failures"`
}

// ScreenTestRunOutputReport is the parsed result shape used to build
// breakfix-facing failure messages for a parsed child run.
type ScreenTestRunOutputReport struct {
	RunID            string                   `db:"run_id"`
	Hostname         string                   `db:"hostname"`
	DatacenterNodeID string                   `db:"datacenter_node_id"`
	TestType         string                   `db:"test_type"`
	TestName         string                   `db:"test_name"`
	ArtifactPath     string                   `db:"artifact_path"`
	Status           string                   `db:"status"`
	FailureReason    string                   `db:"failure_reason"`
	HostStatus       string                   `db:"host_status"`
	Failures         []*ScreentestTestFailure `db:"failures"`
}

type GetScreenTestRunOutputReportsByRunIDOptions struct {
	RunID    string
	Hostname string
}
