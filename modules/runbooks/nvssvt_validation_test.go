// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

func TestNvssvtValidationImpl(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name                   string
		args                   *NvssvtValidationArgs
		nvssvtTestResults      map[string]*NvssvtTestResult
		nvssvtTestErrors       map[string]error
		wantError              bool
		wantHealthy            bool
		expectedTestsRun       []string
		expectNvssvtTestCalled map[string]bool
	}{
		{
			name: "all tests pass with fail-fast false (screen test)",
			args: &NvssvtValidationArgs{
				config:   &ClusterConfig{},
				nodeID:   "test-node-01",
				failFast: false,
			},
			nvssvtTestResults: map[string]*NvssvtTestResult{
				"dgemm":       {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"fma":         {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"multichase":  {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"stream":      {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"l1l3":        {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"cublas":      {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"nccl":        {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"nvbandwidth": {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"fio":         {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
			},
			wantHealthy: true,
			expectedTestsRun: []string{
				"dgemm", "fma", "multichase", "stream", "l1l3", "cublas", "nccl", "nvbandwidth", "fio",
			},
			expectNvssvtTestCalled: map[string]bool{
				"dgemm": true, "fma": true, "multichase": true, "stream": true, "l1l3": true,
				"cublas": true, "nccl": true, "nvbandwidth": true, "fio": true,
			},
		},
		{
			name: "all tests pass with fail-fast true (no fio test)",
			args: &NvssvtValidationArgs{
				config:   &ClusterConfig{},
				nodeID:   "test-node-01",
				failFast: true,
			},
			nvssvtTestResults: map[string]*NvssvtTestResult{
				"dgemm":       {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"fma":         {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"multichase":  {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"stream":      {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"l1l3":        {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"cublas":      {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"nccl":        {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"nvbandwidth": {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
			},
			wantHealthy: true,
			expectedTestsRun: []string{
				"dgemm", "fma", "multichase", "stream", "l1l3", "cublas", "nccl", "nvbandwidth",
			},
			expectNvssvtTestCalled: map[string]bool{
				"dgemm": true, "fma": true, "multichase": true, "stream": true, "l1l3": true,
				"cublas": true, "nccl": true, "nvbandwidth": true, "fio": false,
			},
		},
		{
			name: "only run specified test from NvssvtTests config - single test (screen test, no FIO auto-add)",
			args: &NvssvtValidationArgs{
				config: &ClusterConfig{
					NvssvtTests: []string{"nvbandwidth"},
				},
				nodeID:   "test-node-01",
				failFast: false,
			},
			nvssvtTestResults: map[string]*NvssvtTestResult{
				"nvbandwidth": {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
			},
			wantHealthy: true,
			expectedTestsRun: []string{
				"nvbandwidth",
			},
			expectNvssvtTestCalled: map[string]bool{
				"dgemm": false, "fma": false, "multichase": false, "stream": false, "l1l3": false,
				"cublas": false, "nccl": false, "nvbandwidth": true, "fio": false,
			},
		},
		{
			name: "only run specified tests from NvssvtTests config - multiple tests",
			args: &NvssvtValidationArgs{
				config: &ClusterConfig{
					NvssvtTests: []string{"nccl", "nvbandwidth"},
				},
				nodeID:   "test-node-01",
				failFast: true,
			},
			nvssvtTestResults: map[string]*NvssvtTestResult{
				"nccl":        {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"nvbandwidth": {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
			},
			wantHealthy: true,
			expectedTestsRun: []string{
				"nccl", "nvbandwidth",
			},
			expectNvssvtTestCalled: map[string]bool{
				"dgemm": false, "fma": false, "multichase": false, "stream": false, "l1l3": false,
				"cublas": false, "nccl": true, "nvbandwidth": true, "fio": false,
			},
		},
		{
			name: "specified test fails with fail-fast",
			args: &NvssvtValidationArgs{
				config: &ClusterConfig{
					NvssvtTests: []string{"nvbandwidth"},
				},
				nodeID:   "test-node-01",
				failFast: true,
			},
			nvssvtTestResults: map[string]*NvssvtTestResult{
				"nvbandwidth": {ResultsReport: report.NewReport(report.Report{Result: "FAIL"})},
			},
			wantHealthy: false,
			expectedTestsRun: []string{
				"nvbandwidth",
			},
			expectNvssvtTestCalled: map[string]bool{
				"dgemm": false, "fma": false, "multichase": false, "stream": false, "l1l3": false,
				"cublas": false, "nccl": false, "nvbandwidth": true, "fio": false,
			},
		},
		{
			name: "user can explicitly include fio in their test list",
			args: &NvssvtValidationArgs{
				config: &ClusterConfig{
					NvssvtTests: []string{"nvbandwidth", "fio"},
				},
				nodeID:   "test-node-01",
				failFast: false,
			},
			nvssvtTestResults: map[string]*NvssvtTestResult{
				"nvbandwidth": {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
				"fio":         {ResultsReport: report.NewReport(report.Report{Result: "PASS"})},
			},
			wantHealthy: true,
			expectedTestsRun: []string{
				"nvbandwidth", "fio",
			},
			expectNvssvtTestCalled: map[string]bool{
				"dgemm": false, "fma": false, "multichase": false, "stream": false, "l1l3": false,
				"cublas": false, "nccl": false, "nvbandwidth": true, "fio": true,
			},
		},
	}

	testSuite := &testsuite.WorkflowTestSuite{}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := testSuite.NewTestWorkflowEnvironment()

			// Create mock module with implementation functions
			mockModule := &Module{}

			// Track which tests were called
			testsRun := []string{}
			nvssvtTestCalled := make(map[string]bool)

			// Mock nvssvtTestImpl
			mockModule.nvssvtTestImpl = func(ctx workflow.Context, m *Module, args *NvssvtTestArgs) (*NvssvtTestResult, error) {
				testsRun = append(testsRun, args.test)
				nvssvtTestCalled[args.test] = true

				if tc.nvssvtTestErrors != nil {
					if err, exists := tc.nvssvtTestErrors[args.test]; exists {
						return nil, err
					}
				}

				if tc.nvssvtTestResults != nil {
					if result, exists := tc.nvssvtTestResults[args.test]; exists {
						return result, nil
					}
				}

				// Default success result if not specified
				return &NvssvtTestResult{
					ResultsReport: report.NewReport(report.Report{Result: "PASS"}),
				}, nil
			}

			// Execute workflow with real workflow context
			env.ExecuteWorkflow(func(ctx workflow.Context) (*NvssvtValidationResult, error) {
				return nvssvtValidationImpl(ctx, mockModule, tc.args)
			})

			// Get and validate results
			var result *NvssvtValidationResult
			err := env.GetWorkflowResult(&result)

			// Validate error expectations
			if tc.wantError {
				if err == nil {
					t.Errorf("expected error but got none")
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			// Validate result
			if result == nil {
				t.Fatal("result should not be nil")
			}

			if result.Healthy != tc.wantHealthy {
				t.Errorf("expected Healthy=%v, got %v", tc.wantHealthy, result.Healthy)
			}

			// Validate tests run
			if len(testsRun) != len(tc.expectedTestsRun) {
				t.Errorf("expected %d tests to run, got %d", len(tc.expectedTestsRun), len(testsRun))
			}

			for i, expectedTest := range tc.expectedTestsRun {
				if i >= len(testsRun) || testsRun[i] != expectedTest {
					t.Errorf("expected test %d to be %q, got tests run: %v", i, expectedTest, testsRun)
					break
				}
			}

			// Validate function call expectations
			for testName, expected := range tc.expectNvssvtTestCalled {
				actual := nvssvtTestCalled[testName]
				if actual != expected {
					t.Errorf("expected nvssvtTestImpl called for test %q: %v, got %v", testName, expected, actual)
				}
			}

			// Validate results map contains expected test results
			if tc.expectedTestsRun != nil && !tc.wantError {
				for _, testName := range tc.expectedTestsRun {
					if _, exists := result.Results[testName]; !exists {
						t.Errorf("expected result for test %q but it was missing", testName)
					}
				}
			}
		})
	}
}

func TestNvssvtValidationImplErrorMessages(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name           string
		failingTest    string
		expectedErrMsg string
	}{
		{
			name:           "dgemm test error message",
			failingTest:    "dgemm",
			expectedErrMsg: "failed to run NVSSVT test dgemm",
		},
		{
			name:           "fma test error message",
			failingTest:    "fma",
			expectedErrMsg: "failed to run NVSSVT test fma",
		},
		{
			name:           "nccl test error message",
			failingTest:    "nccl",
			expectedErrMsg: "failed to run NVSSVT test nccl",
		},
	}

	testSuite := &testsuite.WorkflowTestSuite{}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := testSuite.NewTestWorkflowEnvironment()

			mockModule := &Module{}

			// Set up mock to fail on specific test
			mockModule.nvssvtTestImpl = func(ctx workflow.Context, m *Module, args *NvssvtTestArgs) (*NvssvtTestResult, error) {
				if args.test == tc.failingTest {
					return nil, errors.New("test execution failed")
				}
				// Return success for other tests
				return &NvssvtTestResult{
					ResultsReport: report.NewReport(report.Report{Result: "PASS"}),
				}, nil
			}

			args := &NvssvtValidationArgs{
				config:   &ClusterConfig{},
				nodeID:   "test-node-01",
				failFast: false,
			}

			env.ExecuteWorkflow(func(ctx workflow.Context) (*NvssvtValidationResult, error) {
				return nvssvtValidationImpl(ctx, mockModule, args)
			})

			var result *NvssvtValidationResult
			err := env.GetWorkflowResult(&result)

			if err == nil {
				t.Fatal("expected error but got none")
			}

			if !strings.Contains(err.Error(), tc.expectedErrMsg) {
				t.Errorf("expected error message to contain %q, got %q", tc.expectedErrMsg, err.Error())
			}
		})
	}
}

func TestNvssvtValidationDuplicateOrder(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	names := []string{"nccl", "dgemm", "nccl"}
	var called []string
	reports := []*report.Report{report.NewReport(report.Report{Result: "FAIL"}), report.NewReport(report.Report{Result: "PASS"}), report.NewReport(report.Report{Result: "PASS"})}
	var got *NvssvtValidationResult
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		m := &Module{nvssvtTestImpl: func(_ workflow.Context, _ *Module, a *NvssvtTestArgs) (*NvssvtTestResult, error) {
			called = append(called, a.test)
			return &NvssvtTestResult{ResultsReport: reports[len(called)-1]}, nil
		}}
		var err error
		got, err = nvssvtValidationImpl(ctx, m, &NvssvtValidationArgs{config: &ClusterConfig{NvssvtTests: names}})
		return err
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(called, names) || !reflect.DeepEqual(got.TestNames, names) || got.Healthy || got.Results["nccl"] != reports[2] || got.Results["dgemm"] != reports[1] || len(got.Results) != 2 {
		t.Fatalf("calls=%v result=%+v", called, got)
	}
}
