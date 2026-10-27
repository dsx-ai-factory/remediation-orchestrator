// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

var errDCGMMisCasedFailureField = errors.New("mis-cased DCGM failure field")

type dcgmDiagnosticEnvelope struct {
	GPU             *dcgmDiagnosticDocument `json:"DCGM GPU Diagnostic"`
	Fallback        *dcgmDiagnosticDocument `json:"DCGM Diagnostic"`
	preferredExists bool
}

func (envelope *dcgmDiagnosticEnvelope) UnmarshalJSON(data []byte) error {
	type diagnosticFields dcgmDiagnosticEnvelope
	var fields diagnosticFields
	if err := unmarshalDCGMExactJSONFields(data, &fields, "DCGM diagnostic envelope", "DCGM GPU Diagnostic", "DCGM Diagnostic"); err != nil {
		return err
	}
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawFields); err != nil {
		return fmt.Errorf("decode DCGM diagnostic envelope field presence: %w", err)
	}
	*envelope = dcgmDiagnosticEnvelope(fields)
	_, envelope.preferredExists = rawFields["DCGM GPU Diagnostic"]
	return nil
}

type dcgmDiagnosticDocument struct {
	TestCategories *[]dcgmDiagnosticCategory `json:"test_categories"`
	RuntimeError   json.RawMessage           `json:"runtime_error"`
}

func (document *dcgmDiagnosticDocument) UnmarshalJSON(data []byte) error {
	type diagnosticFields dcgmDiagnosticDocument
	var fields diagnosticFields
	if err := unmarshalDCGMExactJSONFields(data, &fields, "DCGM diagnostic document", "test_categories", "runtime_error"); err != nil {
		return err
	}
	*document = dcgmDiagnosticDocument(fields)
	return nil
}

type dcgmDiagnosticCategory struct {
	Category *string               `json:"category"`
	Tests    *[]dcgmDiagnosticTest `json:"tests"`
}

func (category *dcgmDiagnosticCategory) UnmarshalJSON(data []byte) error {
	type diagnosticFields dcgmDiagnosticCategory
	var fields diagnosticFields
	if err := unmarshalDCGMExactJSONFields(data, &fields, "DCGM diagnostic category", "category", "tests"); err != nil {
		return err
	}
	*category = dcgmDiagnosticCategory(fields)
	return nil
}

type dcgmDiagnosticTest struct {
	Name        *string                      `json:"name"`
	Results     *[]*dcgmDiagnosticTestResult `json:"results"`
	TestSummary *dcgmDiagnosticTestSummary   `json:"test_summary"`
}

func (test *dcgmDiagnosticTest) UnmarshalJSON(data []byte) error {
	if err := rejectMisCasedDCGMJSONFields(data, "DCGM diagnostic test", "test_summary"); err != nil {
		return err
	}
	type diagnosticFields dcgmDiagnosticTest
	var fields diagnosticFields
	if err := unmarshalDCGMExactJSONFields(data, &fields, "DCGM diagnostic test", "name", "results", "test_summary"); err != nil {
		return err
	}
	*test = dcgmDiagnosticTest(fields)
	return nil
}

type dcgmDiagnosticTestResult struct {
	Status      *string         `json:"status"`
	EntityGroup json.RawMessage `json:"entity_group"`
	EntityID    json.RawMessage `json:"entity_id"`
	Info        json.RawMessage `json:"info"`
	Warnings    json.RawMessage `json:"warnings"`
}

func (result *dcgmDiagnosticTestResult) UnmarshalJSON(data []byte) error {
	type diagnosticFields dcgmDiagnosticTestResult
	var fields diagnosticFields
	if err := unmarshalDCGMExactJSONFields(data, &fields, "DCGM diagnostic test result", "status", "entity_group", "entity_id", "info", "warnings"); err != nil {
		return err
	}
	*result = dcgmDiagnosticTestResult(fields)
	return nil
}

type dcgmDiagnosticTestSummary struct {
	Status   *string         `json:"status"`
	Warnings json.RawMessage `json:"warnings"`
}

func (summary *dcgmDiagnosticTestSummary) UnmarshalJSON(data []byte) error {
	if err := rejectMisCasedDCGMJSONFields(data, "DCGM diagnostic test summary", "warnings"); err != nil {
		return err
	}
	type diagnosticFields dcgmDiagnosticTestSummary
	var fields diagnosticFields
	if err := unmarshalDCGMExactJSONFields(data, &fields, "DCGM diagnostic test summary", "status", "warnings"); err != nil {
		return err
	}
	*summary = dcgmDiagnosticTestSummary(fields)
	return nil
}

type dcgmDiagnosticWarning struct {
	Warning *string `json:"warning"`
}

func (warning *dcgmDiagnosticWarning) UnmarshalJSON(data []byte) error {
	type diagnosticFields dcgmDiagnosticWarning
	var fields diagnosticFields
	if err := unmarshalDCGMExactJSONFields(data, &fields, "DCGM diagnostic warning", "warning"); err != nil {
		return err
	}
	*warning = dcgmDiagnosticWarning(fields)
	return nil
}

// unmarshalDCGMExactJSONFields disables encoding/json's case-insensitive matching
// so the Go port honors the legacy parser's exact-key lookup contract.
func unmarshalDCGMExactJSONFields(data []byte, destination any, structure string, fieldNames ...string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return fmt.Errorf("decode %s fields: %w", structure, err)
	}
	for key := range fields {
		for _, fieldName := range fieldNames {
			if key != fieldName && strings.EqualFold(key, fieldName) {
				delete(fields, key)
				break
			}
		}
	}
	exactData, err := json.Marshal(fields)
	if err != nil {
		return fmt.Errorf("encode %s exact fields: %w", structure, err)
	}
	if err := json.Unmarshal(exactData, destination); err != nil {
		return fmt.Errorf("decode %s exact fields: %w", structure, err)
	}
	return nil
}

// rejectMisCasedDCGMJSONFields prevents case-confusable substitutes from hiding
// failure data while keeping an exact key authoritative, as it is in Python.
func rejectMisCasedDCGMJSONFields(data []byte, structure string, fieldNames ...string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return fmt.Errorf("decode %s fields for casing validation: %w", structure, err)
	}
	for key := range fields {
		for _, fieldName := range fieldNames {
			if key != fieldName && strings.EqualFold(key, fieldName) {
				if _, exactExists := fields[fieldName]; exactExists {
					continue
				}
				return fmt.Errorf("validate %s field casing: %w: got %q, expected %q", structure, errDCGMMisCasedFailureField, key, fieldName)
			}
		}
	}
	return nil
}

type dcgmDiagnosticFailure struct {
	category    string
	name        string
	status      string
	entityGroup any
	entityID    any
	info        any
	warnings    any
	summary     bool
}

// parseDCGMDiagnosticOutput keeps DCGM classification in Remediation Orchestrator so nodes do
// not need the legacy Python parser while preserving its result contract.
func parseDCGMDiagnosticOutput(output string, runLevel int) report.Report {
	return parseDCGMDiagnosticOutputImpl(output, runLevel, true)
}

// parseDCGMDiagnosticOutputImpl preserves Temporal command determinism, not API
// compatibility: old histories can contain retry timers the fixed parser omits.
// Retain the old warning handling until those histories no longer need replay.
func parseDCGMDiagnosticOutputImpl(output string, runLevel int, allowWarningArrays bool) report.Report {
	result := report.Report{
		Result:    "FAIL",
		Category:  "EUD",
		Message:   "None",
		Retryable: true,
	}
	if !utf8.ValidString(output) {
		result.Message = "DCGMI diag output unclassifiable"
		return result
	}
	var envelope dcgmDiagnosticEnvelope
	decoder := json.NewDecoder(bytes.NewBufferString(output))
	decoder.UseNumber()
	if err := decoder.Decode(&envelope); err != nil {
		if errors.Is(err, errDCGMMisCasedFailureField) {
			result.Message = "DCGMI diag output unclassifiable"
			return result
		}
		result.Message = dcgmJSONDecodeMessage(output, err)
		return result
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		result.Message = "DCGMI diag output unclassifiable"
		return result
	}
	diagnostic := envelope.GPU
	if !envelope.preferredExists {
		diagnostic = envelope.Fallback
	}
	if diagnostic == nil {
		result.Message = "DCGMI diag output unavailable"
		return result
	}
	if diagnostic.TestCategories == nil {
		if len(diagnostic.RuntimeError) > 0 {
			result.Message = "DCGMI diag already running?"
		} else {
			result.Message = "DCGMI diag: 'test_categories'"
		}
		return result
	}
	if !dcgmDiagnosticShapeValid(*diagnostic.TestCategories) {
		result.Message = "DCGMI diag output unclassifiable"
		return result
	}

	failures, err := dcgmDiagnosticFailures(*diagnostic.TestCategories, allowWarningArrays)
	if err != nil {
		result.Message = "DCGMI diag output unclassifiable"
		return result
	}
	if len(*diagnostic.TestCategories) < runLevel {
		result.Message = "Ran tests fewer than expected"
		result.Retryable = false
		return result
	}
	if len(failures) > 0 {
		parts := make([]string, 0, len(failures))
		for _, failure := range failures {
			failureRepr, err := failure.pythonRepr()
			if err != nil {
				result.Message = "DCGMI diag output unclassifiable"
				return result
			}
			parts = append(parts, failureRepr)
		}
		result.Message = "DCGMI failed tests:[" + strings.Join(parts, ", ") + "]"
		result.Retryable = false
		return result
	}
	result.Result = "PASS"
	result.Message = "Diags done"
	return result
}

// dcgmDiagnosticShapeValid rejects missing required fields before Go zero
// values can turn malformed diagnostic output into a false PASS.
func dcgmDiagnosticShapeValid(categories []dcgmDiagnosticCategory) bool {
	for _, category := range categories {
		if category.Category == nil || category.Tests == nil {
			return false
		}
		for _, test := range *category.Tests {
			if test.Name == nil || test.Results == nil {
				return false
			}
			for _, result := range *test.Results {
				if result == nil || result.Status == nil {
					return false
				}
			}
			if test.TestSummary != nil {
				if test.TestSummary.Status == nil {
					return false
				}
				if _, ok := dcgmDiagnosticSummaryWarnings(test.TestSummary); !ok {
					return false
				}
			}
		}
	}
	return true
}

// dcgmDiagnosticSummaryWarnings distinguishes omitted warnings, which the
// legacy parser accepts, from malformed present warnings that must fail closed.
func dcgmDiagnosticSummaryWarnings(summary *dcgmDiagnosticTestSummary) ([]*dcgmDiagnosticWarning, bool) {
	if len(summary.Warnings) == 0 {
		return nil, true
	}
	var warnings []*dcgmDiagnosticWarning
	if err := json.Unmarshal(summary.Warnings, &warnings); err != nil || warnings == nil {
		return nil, false
	}
	for _, warning := range warnings {
		if warning == nil || warning.Warning == nil {
			return nil, false
		}
	}
	return warnings, true
}

// dcgmDiagnosticFailures preserves Python's category-scoped warning state and
// source ordering because both affect the externally visible failure message.
func dcgmDiagnosticFailures(categories []dcgmDiagnosticCategory, allowWarningArrays bool) ([]dcgmDiagnosticFailure, error) {
	var failures []dcgmDiagnosticFailure
	for _, category := range categories {
		var warnings any
		warningsAssigned := false
		for _, test := range *category.Tests {
			for _, testResult := range *test.Results {
				var err error
				warnings, err = dcgmRawPythonValue(testResult.Warnings)
				if err != nil {
					return nil, fmt.Errorf("format DCGM test warnings: %w", err)
				}
				warningsAssigned = true
				if *testResult.Status != "Fail" {
					continue
				}
				entityGroup, err := dcgmRawPythonValue(testResult.EntityGroup)
				if err != nil {
					return nil, fmt.Errorf("format DCGM test entity group: %w", err)
				}
				entityID, err := dcgmRawPythonValue(testResult.EntityID)
				if err != nil {
					return nil, fmt.Errorf("format DCGM test entity ID: %w", err)
				}
				info, err := dcgmRawPythonValue(testResult.Info)
				if err != nil {
					return nil, fmt.Errorf("format DCGM test info: %w", err)
				}
				failures = append(failures, dcgmDiagnosticFailure{
					category:    *category.Category,
					name:        *test.Name,
					status:      *testResult.Status,
					entityGroup: entityGroup,
					entityID:    entityID,
					info:        info,
					warnings:    warnings,
				})
			}
			if test.TestSummary == nil {
				continue
			}
			summaryWarnings, ok := dcgmDiagnosticSummaryWarnings(test.TestSummary)
			if !ok {
				return nil, fmt.Errorf("parse DCGM test summary warnings")
			}
			if len(summaryWarnings) == 0 {
				continue
			}
			if !warningsAssigned {
				return nil, fmt.Errorf("extend unavailable DCGM test warnings")
			}
			warningText, ok := warnings.(string)
			if literal, isLiteral := warnings.(dcgmPythonLiteral); allowWarningArrays && isLiteral && strings.HasPrefix(string(literal), "[") {
				// Retain array details without Python's list-plus-string expansion
				// turning each summary character into a separate warning element.
				warningText = string(literal)
				ok = true
			}
			if !ok {
				return nil, fmt.Errorf("extend non-string DCGM test warnings")
			}
			for warningIndex, warning := range summaryWarnings {
				warningText += fmt.Sprintf("Warning %d: %s\n", warningIndex+1, *warning.Warning)
				warnings = warningText
				if *test.TestSummary.Status == "Fail" {
					failures = append(failures, dcgmDiagnosticFailure{
						category: *category.Category,
						name:     *test.Name,
						status:   *test.TestSummary.Status,
						warnings: warningText,
						summary:  true,
					})
				}
			}
		}
	}
	return failures, nil
}

// dcgmJSONDecodeMessage keeps malformed-output diagnostics compatible with the
// legacy parser without exposing the raw diagnostic payload in the result.
func dcgmJSONDecodeMessage(output string, err error) string {
	character := len(output)
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) && syntaxErr.Offset > 0 && int(syntaxErr.Offset) <= len(output) {
		character = int(syntaxErr.Offset) - 1
	}
	line, column := 1, 1
	for _, char := range output[:character] {
		if char == '\n' {
			line++
			column = 1
		} else {
			column++
		}
	}
	return fmt.Sprintf("JSON Decode error: Expecting value: line %d column %d (char %d)", line, column, character)
}
