// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"encoding/json"
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// RUNBOOK RETURN TYPES
// ------------------------------------------------------------
// Runbooks exposed to starlark should have some consistency in the return types. This documents
// the purpose of various existing types. Try to use one of these instead of adding something new.
//
//   Results - Indicates success of failure for a group of tests, along with a test ID for retrieving full logs.
//   OperationResult - Similar to Results, but for non-test operations with no test ID.
//   ResultsReport - More detailed than Results, but for a single test execution.
// ------------------------------------------------------------

type testIDContextKey struct{}

func withTestID(ctx workflow.Context, testName string) (workflow.Context, TestID) {
	runID := workflow.GetInfo(ctx).WorkflowExecution.RunID
	now := workflow.Now(ctx)
	testID := TestID(fmt.Sprintf("%s/%d-%s", runID, now.UnixMilli(), testName))

	ctx = workflow.WithValue(ctx, testIDContextKey{}, testID)
	return ctx, testID
}

func getTestID(ctx workflow.Context) (TestID, error) {
	testID, ok := ctx.Value(testIDContextKey{}).(TestID)
	if !ok {
		return "", fmt.Errorf("testID not found in context")
	}
	return testID, nil
}

// Results conveys the outcome of runbooks to Starlark callers, indicating whether tests passed or failed. This is
// distinct from a catastrophic error, which is represented by an error object.
type Results struct {
	Success     bool
	TestOutputs []*TestOutput
	TestID      TestID
}

func (r *Results) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success":      scriptrt.MakeStarValue("Whether the runbook indicates a successful outcome (i.e. tests passed).", r.Success),
		"test_outputs": scriptrt.MakeStarValue("The test outputs, sorted by priority.", r.TestOutputs),
		"test_id":      scriptrt.MakeStarValue("The ID used for stashing test results, if applicable.", r.TestID),
	}
}

// ResultsReport represents the outcome of a single test execution. When wfrun is used to execute the test,
// ResultsReport provides a simplified representation of the wfrun report.
type ResultsReport struct {
	// Direct access to the important fields from ResultsReport
	Result     string
	Category   string
	Message    string
	ExitCode   int
	Retryable  bool
	TestOutput *TestOutput
}

func (r *ResultsReport) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"result":      scriptrt.MakeStarValue("The result status of the operation.", r.Result),
		"category":    scriptrt.MakeStarValue("The category of the result.", r.Category),
		"message":     scriptrt.MakeStarValue("The message associated with the result.", r.Message),
		"exit_code":   scriptrt.MakeStarValue("The exit code of the operation.", r.ExitCode),
		"retryable":   scriptrt.MakeStarValue("Whether the operation is retryable.", r.Retryable),
		"test_output": scriptrt.MakeStarValue("The test output, sorted by priority.", r.TestOutput),
	}
}

// OperationResult conveys the outcome of non-test runbook operations to Starlark callers, indicating whether the operation succeeded or failed. This is
// distinct from a catastrophic error, which is represented by an error object.
type OperationResult struct {
	Success  bool
	Message  string
	Category string
}

func (r *OperationResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success":  scriptrt.MakeStarValue("Whether the operation completed successfully.", r.Success),
		"message":  scriptrt.MakeStarValue("Optional human-readable details about the operation outcome.", r.Message),
		"category": scriptrt.MakeStarValue("Optional machine-readable category for an unsuccessful operation.", r.Category),
	}
}

type TestOutputType string

const (
	HealthCheck TestOutputType = "health_check"
)

func (t *TestOutputType) String() string {
	return string(*t)
}

func (t *TestOutputType) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"value": scriptrt.MakeStarValue("The test output type value.", string(*t)),
	}
}

type TestOutput struct {
	ResultType TestOutputType
	Result     json.RawMessage
}

// GetResultType returns the type of the test output result.
func (r *TestOutput) GetResultType() TestOutputType {
	return r.ResultType
}

// GetResultData returns the parsed result data as an interface{}.
// If the result cannot be parsed as JSON, it returns the raw string.
func (r *TestOutput) GetResultData() interface{} {
	var resultData interface{}
	if len(r.Result) > 0 {
		if err := json.Unmarshal(r.Result, &resultData); err != nil {
			resultData = string(r.Result)
		}
	}
	return resultData
}

// GetResultDataAsMap returns the result data as a map[string]interface{}.
// Returns an error if the result cannot be parsed as JSON or is not a map.
func (r *TestOutput) GetResultDataAsMap() (map[string]interface{}, error) {
	var parsed map[string]interface{}
	if len(r.Result) > 0 {
		if err := json.Unmarshal(r.Result, &parsed); err != nil {
			return nil, fmt.Errorf("failed to parse result data as JSON: %w", err)
		}
	}
	return parsed, nil
}

func (r *TestOutput) Attrs() scriptrt.StarDict {
	attrs := scriptrt.StarDict{
		"result_type": scriptrt.MakeStarValue("The type of the result.", r.ResultType),
		"result":      scriptrt.MakeStarValue("The parsed result data.", r.GetResultData()),
	}

	// If the result is a JSON object, expose its fields as direct attributes
	if resultMap, err := r.GetResultDataAsMap(); err == nil {
		for key, value := range resultMap {
			attrs[key] = scriptrt.MakeStarValue(fmt.Sprintf("JSON field: %s", key), value)
		}
	}

	return attrs
}
