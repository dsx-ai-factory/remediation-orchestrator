// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
)

// ScreentestRunSummary Tests

func TestScreentestRunSummary_Validate(t *testing.T) {
	now := time.Now()

	tests := []struct {
		name    string
		summary ScreentestRunSummary
		wantErr bool
		errMsg  string
	}{
		{
			name: "valid summary",
			summary: ScreentestRunSummary{
				ParsedSummary: parser.ParsedSummary{
					RunID:         "test-run-123",
					TestTimestamp: now,
					SchemaVersion: "1.0.1",
					TestType:      TestTypeSNST,
					ResultPath:    "s3://bucket/path/results.json",
					OverallPassed: true,
					TotalTests:    10,
					PassedTests:   9,
					FailedTests:   1,
					SkippedTests:  0,
				},
				CreatedAt: now,
				UpdatedAt: now,
			},
			wantErr: false,
		},
		{
			name: "empty RunID",
			summary: ScreentestRunSummary{
				ParsedSummary: parser.ParsedSummary{
					TestTimestamp: now,
					SchemaVersion: "1.0.1",
					TestType:      TestTypeSNST,
					ResultPath:    "s3://bucket/path/results.json",
				},
			},
			wantErr: true,
			errMsg:  "RunID cannot be empty",
		},
		{
			name: "zero TestTimestamp",
			summary: ScreentestRunSummary{
				ParsedSummary: parser.ParsedSummary{
					RunID:         "test-run-123",
					SchemaVersion: "1.0.1",
					TestType:      TestTypeSNST,
					ResultPath:    "s3://bucket/path/results.json",
				},
			},
			wantErr: true,
			errMsg:  "TestTimestamp cannot be zero",
		},
		{
			name: "empty SchemaVersion",
			summary: ScreentestRunSummary{
				ParsedSummary: parser.ParsedSummary{
					RunID:         "test-run-123",
					TestTimestamp: now,
					TestType:      TestTypeSNST,
					ResultPath:    "s3://bucket/path/results.json",
				},
			},
			wantErr: true,
			errMsg:  "SchemaVersion cannot be empty",
		},
		{
			name: "invalid TestType",
			summary: ScreentestRunSummary{
				ParsedSummary: parser.ParsedSummary{
					RunID:         "test-run-123",
					TestTimestamp: now,
					SchemaVersion: "1.0.1",
					TestType:      "INVALID",
					ResultPath:    "s3://bucket/path/results.json",
				},
			},
			wantErr: true,
			errMsg:  "invalid TestType: INVALID",
		},
		{
			name: "empty ResultPath",
			summary: ScreentestRunSummary{
				ParsedSummary: parser.ParsedSummary{
					RunID:         "test-run-123",
					TestTimestamp: now,
					SchemaVersion: "1.0.1",
					TestType:      TestTypeSNST,
				},
			},
			wantErr: true,
			errMsg:  "ResultPath cannot be empty",
		},
		{
			name: "negative test counts",
			summary: ScreentestRunSummary{
				ParsedSummary: parser.ParsedSummary{
					RunID:         "test-run-123",
					TestTimestamp: now,
					SchemaVersion: "1.0.1",
					TestType:      TestTypeSNST,
					ResultPath:    "s3://bucket/path/results.json",
					TotalTests:    -1,
					PassedTests:   0,
					FailedTests:   0,
					SkippedTests:  0,
				},
			},
			wantErr: true,
			errMsg:  "test counts cannot be negative",
		},
		{
			name: "test counts don't match total",
			summary: ScreentestRunSummary{
				ParsedSummary: parser.ParsedSummary{
					RunID:         "test-run-123",
					TestTimestamp: now,
					SchemaVersion: "1.0.1",
					TestType:      TestTypeSNST,
					ResultPath:    "s3://bucket/path/results.json",
					TotalTests:    10,
					PassedTests:   5,
					FailedTests:   3,
					SkippedTests:  1, // 5+3+1=9, not 10
				},
			},
			wantErr: true,
			errMsg:  "test counts don't match",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.summary.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if tt.wantErr && err != nil && !strings.Contains(err.Error(), tt.errMsg) {
				t.Errorf("Validate() error = %v, expected to contain %q", err, tt.errMsg)
			}
		})
	}
}

// ScreentestRunResult Tests

func TestScreentestRunResult_Validate(t *testing.T) {
	now := time.Now()
	earlier := now.Add(-5 * time.Minute)
	later := now.Add(5 * time.Minute)

	tests := []struct {
		name    string
		result  ScreentestRunResult
		wantErr bool
		errMsg  string
	}{
		{
			name: "valid result",
			result: ScreentestRunResult{
				ParsedTest: parser.ParsedTest{
					TestName:   "TestConnectivity",
					Status:     StatusPassed,
					RetryCount: 0,
					StartTime:  &earlier,
					EndTime:    &later,
				},
				SummaryID: 1,
			},
			wantErr: false,
		},
		{
			name: "zero SummaryID",
			result: ScreentestRunResult{
				ParsedTest: parser.ParsedTest{
					TestName: "TestConnectivity",
					Status:   StatusPassed,
				},
			},
			wantErr: true,
			errMsg:  "SummaryID cannot be zero",
		},
		{
			name: "empty TestName",
			result: ScreentestRunResult{
				ParsedTest: parser.ParsedTest{
					Status: StatusPassed,
				},
				SummaryID: 1,
			},
			wantErr: true,
			errMsg:  "TestName cannot be empty",
		},
		{
			name: "invalid Status",
			result: ScreentestRunResult{
				ParsedTest: parser.ParsedTest{
					TestName: "TestConnectivity",
					Status:   "INVALID",
				},
				SummaryID: 1,
			},
			wantErr: true,
			errMsg:  "invalid Status: INVALID",
		},
		{
			name: "negative RetryCount",
			result: ScreentestRunResult{
				ParsedTest: parser.ParsedTest{
					TestName:   "TestConnectivity",
					Status:     StatusPassed,
					RetryCount: -1,
				},
				SummaryID: 1,
			},
			wantErr: true,
			errMsg:  "RetryCount cannot be negative",
		},
		{
			name: "EndTime before StartTime",
			result: ScreentestRunResult{
				ParsedTest: parser.ParsedTest{
					TestName:  "TestConnectivity",
					Status:    StatusPassed,
					StartTime: &later,
					EndTime:   &earlier,
				},
				SummaryID: 1,
			},
			wantErr: true,
			errMsg:  "EndTime cannot be before StartTime",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.result.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if tt.wantErr && err != nil && !strings.Contains(err.Error(), tt.errMsg) {
				t.Errorf("Validate() error = %v, expected to contain %q", err, tt.errMsg)
			}
		})
	}
}

// ScreentestOverride Tests

func TestScreentestOverride_Validate(t *testing.T) {
	summaryID := int64(1)
	resultID := int64(2)

	tests := []struct {
		name     string
		override ScreentestOverride
		wantErr  bool
		errMsg   string
	}{
		{
			name: "valid summary override",
			override: ScreentestOverride{
				OverrideType:     OverrideTypeResult,
				OverrideCategory: OverrideCategoryInfrastructureError,
				PerformedBy:      "user@example.com",
				OverrideReason:   "False positive",
				SummaryID:        &summaryID,
				OriginalStatus:   StatusFailed,
				NewStatus:        StatusPassed,
			},
			wantErr: false,
		},
		{
			name: "valid test result override",
			override: ScreentestOverride{
				OverrideType:     OverrideTypeTestCase,
				OverrideCategory: OverrideCategoryTransientFailure,
				PerformedBy:      "user@example.com",
				OverrideReason:   "Known issue",
				ResultID:         &resultID,
				OriginalStatus:   StatusFailed,
				NewStatus:        StatusPassed,
			},
			wantErr: false,
		},
		{
			name: "invalid override category",
			override: ScreentestOverride{
				OverrideType:     OverrideTypeTestCase,
				OverrideCategory: "INVALID_CATEGORY",
				PerformedBy:      "user@example.com",
				OverrideReason:   "Reason",
				ResultID:         &resultID,
				OriginalStatus:   StatusFailed,
				NewStatus:        StatusPassed,
			},
			wantErr: true,
			errMsg:  "invalid OverrideCategory: INVALID_CATEGORY",
		},
		{
			name: "invalid override type",
			override: ScreentestOverride{
				OverrideType:   "INVALID",
				PerformedBy:    "user@example.com",
				OverrideReason: "Reason",
			},
			wantErr: true,
			errMsg:  "invalid OverrideType: INVALID",
		},
		{
			name: "empty PerformedBy",
			override: ScreentestOverride{
				OverrideType:     OverrideTypeResult,
				OverrideCategory: OverrideCategoryOther,
				OverrideReason:   "Reason",
			},
			wantErr: true,
			errMsg:  "PerformedBy cannot be empty",
		},
		{
			name: "empty OverrideReason",
			override: ScreentestOverride{
				OverrideType:     OverrideTypeResult,
				OverrideCategory: OverrideCategoryOther,
				PerformedBy:      "user@example.com",
			},
			wantErr: true,
			errMsg:  "OverrideReason cannot be empty",
		},
		{
			name: "summary override missing SummaryID",
			override: ScreentestOverride{
				OverrideType:     OverrideTypeResult,
				OverrideCategory: OverrideCategoryOther,
				PerformedBy:      "user@example.com",
				OverrideReason:   "Reason",
				OriginalStatus:   StatusFailed,
				NewStatus:        StatusPassed,
			},
			wantErr: true,
			errMsg:  "SummaryID required for RESULT override type",
		},
		{
			name: "summary override missing status fields",
			override: ScreentestOverride{
				OverrideType:     OverrideTypeResult,
				OverrideCategory: OverrideCategoryOther,
				PerformedBy:      "user@example.com",
				OverrideReason:   "Reason",
				SummaryID:        &summaryID,
			},
			wantErr: true,
			errMsg:  "invalid OriginalStatus",
		},
		{
			name: "summary override with ResultID set",
			override: ScreentestOverride{
				OverrideType:     OverrideTypeResult,
				OverrideCategory: OverrideCategoryOther,
				PerformedBy:      "user@example.com",
				OverrideReason:   "Reason",
				SummaryID:        &summaryID,
				ResultID:         &resultID,
				OriginalStatus:   StatusFailed,
				NewStatus:        StatusPassed,
			},
			wantErr: true,
			errMsg:  "ResultID should not be set for RESULT override",
		},
		{
			name: "summary override with non-PASSED/FAILED status",
			override: ScreentestOverride{
				OverrideType:     OverrideTypeResult,
				OverrideCategory: OverrideCategoryOther,
				PerformedBy:      "user@example.com",
				OverrideReason:   "Reason",
				SummaryID:        &summaryID,
				OriginalStatus:   StatusSkipped,
				NewStatus:        StatusPassed,
			},
			wantErr: true,
			errMsg:  "RESULT override OriginalStatus must be PASSED or FAILED",
		},
		{
			name: "test result override missing ResultID",
			override: ScreentestOverride{
				OverrideType:     OverrideTypeTestCase,
				OverrideCategory: OverrideCategoryOther,
				PerformedBy:      "user@example.com",
				OverrideReason:   "Reason",
				OriginalStatus:   StatusFailed,
				NewStatus:        StatusPassed,
			},
			wantErr: true,
			errMsg:  "ResultID required for TEST_CASE override type",
		},
		{
			name: "test result override missing status fields",
			override: ScreentestOverride{
				OverrideType:     OverrideTypeTestCase,
				OverrideCategory: OverrideCategoryOther,
				PerformedBy:      "user@example.com",
				OverrideReason:   "Reason",
				ResultID:         &resultID,
			},
			wantErr: true,
			errMsg:  "invalid OriginalStatus",
		},
		{
			name: "test result override with invalid OriginalStatus",
			override: ScreentestOverride{
				OverrideType:     OverrideTypeTestCase,
				OverrideCategory: OverrideCategoryOther,
				PerformedBy:      "user@example.com",
				OverrideReason:   "Reason",
				ResultID:         &resultID,
				OriginalStatus:   "INVALID",
				NewStatus:        StatusPassed,
			},
			wantErr: true,
			errMsg:  "invalid OriginalStatus: INVALID",
		},
		{
			name: "test result override with invalid NewStatus",
			override: ScreentestOverride{
				OverrideType:     OverrideTypeTestCase,
				OverrideCategory: OverrideCategoryOther,
				PerformedBy:      "user@example.com",
				OverrideReason:   "Reason",
				ResultID:         &resultID,
				OriginalStatus:   StatusFailed,
				NewStatus:        "INVALID",
			},
			wantErr: true,
			errMsg:  "invalid NewStatus: INVALID",
		},
		{
			name: "test result override with SummaryID set",
			override: ScreentestOverride{
				OverrideType:     OverrideTypeTestCase,
				OverrideCategory: OverrideCategoryOther,
				PerformedBy:      "user@example.com",
				OverrideReason:   "Reason",
				ResultID:         &resultID,
				SummaryID:        &summaryID,
				OriginalStatus:   StatusFailed,
				NewStatus:        StatusPassed,
			},
			wantErr: true,
			errMsg:  "SummaryID should not be set for TEST_CASE override",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.override.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if tt.wantErr && err != nil && !strings.Contains(err.Error(), tt.errMsg) {
				t.Errorf("Validate() error = %v, expected to contain %q", err, tt.errMsg)
			}
		})
	}
}

// Helper function validation tests

func TestIsValidTestType(t *testing.T) {
	tests := []struct {
		testType string
		expected bool
	}{
		{TestTypeSNST, true},
		{TestTypeMNST, true},
		{TestTypeMRST, true},
		{TestTypeWLST, true},
		{"UNKNOWN", true},
		{"unknown", false},
		{"conformance", false},
		{"INVALID", false},
		{"", false},
		{"snst", false}, // case sensitive
	}

	for _, tt := range tests {
		t.Run(tt.testType, func(t *testing.T) {
			if got := IsValidTestType(tt.testType); got != tt.expected {
				t.Errorf("IsValidTestType(%q) = %v, want %v", tt.testType, got, tt.expected)
			}
		})
	}
}

func TestIsValidStatus(t *testing.T) {
	tests := []struct {
		status   string
		expected bool
	}{
		{StatusPassed, true},
		{StatusFailed, true},
		{StatusSkipped, true},
		{StatusErrored, true},
		{StatusUnknown, true},
		{StatusCancelled, true},
		{"INVALID", false},
		{"", false},
		{"passed", false}, // case sensitive
	}

	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			if got := IsValidStatus(tt.status); got != tt.expected {
				t.Errorf("IsValidStatus(%q) = %v, want %v", tt.status, got, tt.expected)
			}
		})
	}
}

func TestIsValidOverrideType(t *testing.T) {
	tests := []struct {
		overrideType string
		expected     bool
	}{
		{OverrideTypeResult, true},
		{OverrideTypeTestCase, true},
		{"INVALID", false},
		{"", false},
		{"result", false}, // case sensitive
	}

	for _, tt := range tests {
		t.Run(tt.overrideType, func(t *testing.T) {
			if got := IsValidOverrideType(tt.overrideType); got != tt.expected {
				t.Errorf("IsValidOverrideType(%q) = %v, want %v", tt.overrideType, got, tt.expected)
			}
		})
	}
}

func TestIsValidOverrideCategory(t *testing.T) {
	tests := []struct {
		category string
		expected bool
	}{
		{OverrideCategoryTransientFailure, true},
		{OverrideCategoryInfrastructureError, true},
		{OverrideCategoryTestConfigError, true},
		{OverrideCategoryEnvironmentError, true},
		{OverrideCategoryThresholdError, true},
		{OverrideCategoryOther, true},
		{"INVALID", false},
		{"", false},
		{"Transient_Failure", false}, // case sensitive
	}

	for _, tt := range tests {
		t.Run(tt.category, func(t *testing.T) {
			if got := IsValidOverrideCategory(tt.category); got != tt.expected {
				t.Errorf("IsValidOverrideCategory(%q) = %v, want %v", tt.category, got, tt.expected)
			}
		})
	}
}

// ScreentestTestFailure Tests

func TestScreentestTestFailure_Validate(t *testing.T) {
	tests := []struct {
		name    string
		failure ScreentestTestFailure
		wantErr bool
		errMsg  string
	}{
		{
			name: "valid failure",
			failure: ScreentestTestFailure{
				ParsedFailure: parser.ParsedFailure{TestName: "healthcheck", ErrorMessage: "CUDA busy"},
				ResultID:      1,
			},
			wantErr: false,
		},
		{
			name: "zero ResultID",
			failure: ScreentestTestFailure{
				ParsedFailure: parser.ParsedFailure{TestName: "healthcheck"},
			},
			wantErr: true,
			errMsg:  "ResultID cannot be zero or less",
		},
		{
			name: "empty TestName",
			failure: ScreentestTestFailure{
				ParsedFailure: parser.ParsedFailure{},
				ResultID:      1,
			},
			wantErr: true,
			errMsg:  "TestName cannot be empty",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.failure.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if tt.wantErr && err != nil && !strings.Contains(err.Error(), tt.errMsg) {
				t.Errorf("Validate() error = %v, expected to contain %q", err, tt.errMsg)
			}
		})
	}
}

func TestFailureClassification_Validate(t *testing.T) {
	finite := 0.85
	nan := math.NaN()
	posInf := math.Inf(1)
	negInf := math.Inf(-1)

	tests := []struct {
		name           string
		classification FailureClassification
		wantErr        bool
		errMsg         string
	}{
		{
			name: "valid classification with nil confidences",
			classification: FailureClassification{
				FailureID: 1,
				State:     "regex_matched",
			},
			wantErr: false,
		},
		{
			name: "valid classification with finite confidences",
			classification: FailureClassification{
				FailureID:             1,
				State:                 "agent_classified",
				Confidence:            &finite,
				ShadowAgentConfidence: &finite,
			},
			wantErr: false,
		},
		{
			name: "zero FailureID",
			classification: FailureClassification{
				State: "regex_matched",
			},
			wantErr: true,
			errMsg:  "FailureID cannot be zero or less",
		},
		{
			name: "NaN Confidence",
			classification: FailureClassification{
				FailureID:  1,
				State:      "regex_matched",
				Confidence: &nan,
			},
			wantErr: true,
			errMsg:  "Confidence is non-finite",
		},
		{
			name: "+Inf Confidence",
			classification: FailureClassification{
				FailureID:  1,
				State:      "regex_matched",
				Confidence: &posInf,
			},
			wantErr: true,
			errMsg:  "Confidence is non-finite",
		},
		{
			name: "-Inf ShadowAgentConfidence",
			classification: FailureClassification{
				FailureID:             1,
				State:                 "regex_matched",
				ShadowAgentConfidence: &negInf,
			},
			wantErr: true,
			errMsg:  "ShadowAgentConfidence is non-finite",
		},
		{
			name: "NaN ShadowAgentConfidence",
			classification: FailureClassification{
				FailureID:             1,
				State:                 "regex_matched",
				ShadowAgentConfidence: &nan,
			},
			wantErr: true,
			errMsg:  "ShadowAgentConfidence is non-finite",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.classification.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if tt.wantErr && err != nil && !strings.Contains(err.Error(), tt.errMsg) {
				t.Errorf("Validate() error = %v, expected to contain %q", err, tt.errMsg)
			}
		})
	}
}

func TestFailureWithClassificationReviewState(t *testing.T) {
	classification := &FailureClassification{FailureID: 1, State: ClassificationStateRegexMatched}
	correction := &ClassificationCorrection{CorrectedBy: "op-test", CorrectedAt: time.Now()}

	tests := []struct {
		name           string
		classification *FailureClassification
		correction     *ClassificationCorrection
		want           ReviewState
	}{
		{"no classifier has acted", nil, nil, ReviewPending},
		{"classified, no operator input", classification, nil, ReviewClassified},
		// Reachable: corrections FK references screentest_test_failures, not the
		// classifications table, so an operator can act before any classifier runs.
		{"operator acted before any classifier", nil, correction, ReviewCorrectedOnly},
		{"classified then corrected", classification, correction, ReviewClassifiedCorrected},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &FailureWithClassification{
				Failure:        &ScreentestTestFailure{ID: 1},
				Classification: tt.classification,
				Correction:     tt.correction,
			}
			if got := f.ReviewState(); got != tt.want {
				t.Errorf("ReviewState() = %q, want %q", got, tt.want)
			}
		})
	}
}
