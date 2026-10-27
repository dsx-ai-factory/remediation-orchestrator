// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

func TestTestSuiteGb200Impl(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name                    string
		args                    *TestSuiteGb200Args
		nvssvtResult            *NvssvtValidationResult
		nvssvtError             error
		dcgmResult              *DcgmValidationResult
		dcgmError               error
		healthCheckResult       *HealthCheckResult
		healthCheckError        error
		wantError               bool
		wantHealthy             bool
		expectNvssvtCalled      bool
		expectDcgmCalled        bool
		expectHealthCheckCalled bool
	}{
		{
			name: "all tests pass with all features enabled",
			args: &TestSuiteGb200Args{
				config:   &ClusterConfig{FeatureFlags: []string{FeatureFlagNvssvt, FeatureFlagEud}},
				nodeID:   "test-node-01",
				failFast: false,
			},
			nvssvtResult: &NvssvtValidationResult{Healthy: true},
			dcgmResult: &DcgmValidationResult{
				Results: report.NewReport(report.Report{Result: "PASS"}),
			},
			healthCheckResult: &HealthCheckResult{
				Results: &ResultsReport{Result: "PASS"},
			},
			wantHealthy:             true,
			expectNvssvtCalled:      true,
			expectDcgmCalled:        true,
			expectHealthCheckCalled: false,
		},
		{
			name: "nvssvt fails but continue with fail-fast false",
			args: &TestSuiteGb200Args{
				config:   &ClusterConfig{FeatureFlags: []string{FeatureFlagNvssvt, FeatureFlagEud}},
				nodeID:   "test-node-01",
				failFast: false,
			},
			nvssvtResult: &NvssvtValidationResult{Healthy: false},
			dcgmResult: &DcgmValidationResult{
				Results: report.NewReport(report.Report{Result: "PASS"}),
			},
			healthCheckResult: &HealthCheckResult{
				Results: &ResultsReport{Result: "PASS"},
			},
			wantHealthy:             false,
			expectNvssvtCalled:      true,
			expectDcgmCalled:        true,
			expectHealthCheckCalled: false,
		},
		{
			name: "nvssvt fails with fail-fast true - skips dcgm",
			args: &TestSuiteGb200Args{
				config:   &ClusterConfig{FeatureFlags: []string{FeatureFlagNvssvt, FeatureFlagEud}},
				nodeID:   "test-node-01",
				failFast: true,
			},
			nvssvtResult: &NvssvtValidationResult{Healthy: false},
			healthCheckResult: &HealthCheckResult{
				Results: &ResultsReport{Result: "PASS"},
			},
			wantHealthy:             false,
			expectNvssvtCalled:      true,
			expectDcgmCalled:        false,
			expectHealthCheckCalled: false,
		},
		{
			name: "dcgm fails",
			args: &TestSuiteGb200Args{
				config:   &ClusterConfig{FeatureFlags: []string{FeatureFlagNvssvt, FeatureFlagEud}},
				nodeID:   "test-node-01",
				failFast: false,
			},
			nvssvtResult: &NvssvtValidationResult{Healthy: true},
			dcgmResult: &DcgmValidationResult{
				Results: report.NewReport(report.Report{Result: "FAIL"}),
			},
			healthCheckResult: &HealthCheckResult{
				Results: &ResultsReport{Result: "PASS"},
			},
			wantHealthy:             false,
			expectNvssvtCalled:      true,
			expectDcgmCalled:        true,
			expectHealthCheckCalled: false,
		},
		{
			name: "only nvssvt feature enabled",
			args: &TestSuiteGb200Args{
				config:   &ClusterConfig{FeatureFlags: []string{FeatureFlagNvssvt}},
				nodeID:   "test-node-01",
				failFast: false,
			},
			nvssvtResult: &NvssvtValidationResult{Healthy: true},
			healthCheckResult: &HealthCheckResult{
				Results: &ResultsReport{Result: "PASS"},
			},
			wantHealthy:             true,
			expectNvssvtCalled:      true,
			expectDcgmCalled:        false,
			expectHealthCheckCalled: false,
		},
		{
			name: "only eud feature enabled",
			args: &TestSuiteGb200Args{
				config:   &ClusterConfig{FeatureFlags: []string{FeatureFlagEud}},
				nodeID:   "test-node-01",
				failFast: false,
			},
			dcgmResult: &DcgmValidationResult{
				Results: report.NewReport(report.Report{Result: "PASS"}),
			},
			healthCheckResult: &HealthCheckResult{
				Results: &ResultsReport{Result: "PASS"},
			},
			wantHealthy:             true,
			expectNvssvtCalled:      false,
			expectDcgmCalled:        true,
			expectHealthCheckCalled: false,
		},
		{
			name: "no feature flags enabled - no tests run",
			args: &TestSuiteGb200Args{
				config:   &ClusterConfig{FeatureFlags: []string{}},
				nodeID:   "test-node-01",
				failFast: false,
			},
			healthCheckResult: &HealthCheckResult{
				Results: &ResultsReport{Result: "PASS"},
			},
			wantHealthy:             true,
			expectNvssvtCalled:      false,
			expectDcgmCalled:        false,
			expectHealthCheckCalled: false,
		},
		{
			name: "nvssvt validation error",
			args: &TestSuiteGb200Args{
				config:   &ClusterConfig{FeatureFlags: []string{FeatureFlagNvssvt}},
				nodeID:   "test-node-01",
				failFast: false,
			},
			nvssvtError:        errors.New("nvssvt validation failed"),
			wantError:          true,
			expectNvssvtCalled: true,
		},
		{
			name: "dcgm validation error",
			args: &TestSuiteGb200Args{
				config:   &ClusterConfig{FeatureFlags: []string{FeatureFlagEud}},
				nodeID:   "test-node-01",
				failFast: false,
			},
			dcgmError:        errors.New("dcgm validation failed"),
			wantError:        true,
			expectDcgmCalled: true,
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

			// Track which functions were called
			nvssvtCalled := false
			dcgmCalled := false
			healthCheckCalled := false

			// Mock nvssvtValidationImpl
			mockModule.nvssvtValidationImpl = func(ctx workflow.Context, m *Module, args *NvssvtValidationArgs) (*NvssvtValidationResult, error) {
				nvssvtCalled = true
				if tc.nvssvtError != nil {
					return nil, tc.nvssvtError
				}
				return tc.nvssvtResult, nil
			}

			// Mock dcgmValidationImpl
			mockModule.dcgmValidationImpl = func(ctx workflow.Context, m *Module, args *DcgmValidationArgs) (*DcgmValidationResult, error) {
				dcgmCalled = true
				if tc.dcgmError != nil {
					return nil, tc.dcgmError
				}
				return tc.dcgmResult, nil
			}

			// Mock healthCheckImpl
			mockModule.healthCheckImpl = func(ctx workflow.Context, m *Module, args *HealthCheckArgs) (*HealthCheckResult, error) {
				healthCheckCalled = true
				if tc.healthCheckError != nil {
					return nil, tc.healthCheckError
				}
				return tc.healthCheckResult, nil
			}

			// Execute workflow with real workflow context
			env.ExecuteWorkflow(func(ctx workflow.Context) (*TestSuiteGb200Result, error) {
				return testSuiteGb200Impl(ctx, mockModule, tc.args)
			})

			// Get and validate results
			var result *TestSuiteGb200Result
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

			// Validate function call expectations
			if nvssvtCalled != tc.expectNvssvtCalled {
				t.Errorf("expected nvssvtValidationImpl called=%v, got %v", tc.expectNvssvtCalled, nvssvtCalled)
			}

			if dcgmCalled != tc.expectDcgmCalled {
				t.Errorf("expected dcgmValidationImpl called=%v, got %v", tc.expectDcgmCalled, dcgmCalled)
			}

			if healthCheckCalled != tc.expectHealthCheckCalled {
				t.Errorf("expected healthCheckImpl called=%v, got %v", tc.expectHealthCheckCalled, healthCheckCalled)
			}
		})
	}
}

func TestTestSuiteGb200ImplErrorMessages(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name             string
		featureFlags     []string
		nvssvtShouldFail bool
		dcgmShouldFail   bool
		healthShouldFail bool
		expectedErrMsg   string
	}{
		{
			name:             "nvssvt validation error message",
			featureFlags:     []string{FeatureFlagNvssvt},
			nvssvtShouldFail: true,
			expectedErrMsg:   "failed to run NVSSVT validation",
		},
		{
			name:           "dcgm validation error message",
			featureFlags:   []string{FeatureFlagEud},
			dcgmShouldFail: true,
			expectedErrMsg: "failed to run DCGM validation",
		},
	}

	testSuite := &testsuite.WorkflowTestSuite{}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := testSuite.NewTestWorkflowEnvironment()

			mockModule := &Module{}

			// Set up mocks based on test case parameters
			if tc.nvssvtShouldFail {
				mockModule.nvssvtValidationImpl = func(ctx workflow.Context, m *Module, args *NvssvtValidationArgs) (*NvssvtValidationResult, error) {
					return nil, errors.New("nvssvt test failed")
				}
			}

			if tc.dcgmShouldFail {
				mockModule.dcgmValidationImpl = func(ctx workflow.Context, m *Module, args *DcgmValidationArgs) (*DcgmValidationResult, error) {
					return nil, errors.New("dcgm test failed")
				}
			}

			args := &TestSuiteGb200Args{
				config:   &ClusterConfig{FeatureFlags: tc.featureFlags},
				nodeID:   "test-node-01",
				failFast: false,
			}

			env.ExecuteWorkflow(func(ctx workflow.Context) (*TestSuiteGb200Result, error) {
				return testSuiteGb200Impl(ctx, mockModule, args)
			})

			var result *TestSuiteGb200Result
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

func TestTestSuiteGb200_NVSSVTAndEUDTestOutputs(t *testing.T) {
	t.Parallel()

	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()

	mockModule := &Module{}

	// Mock nvssvtValidationImpl to return results with TestNames
	mockModule.nvssvtValidationImpl = func(ctx workflow.Context, m *Module, args *NvssvtValidationArgs) (*NvssvtValidationResult, error) {
		return &NvssvtValidationResult{
			Healthy: true,
			Results: map[string]*report.Report{
				"dgemm": {
					Result:   "PASS",
					Message:  "DGEMM test passed",
					Category: "performance",
				},
				"nccl": {
					Result:   "PASS",
					Message:  "NCCL test passed",
					Category: "connectivity",
				},
			},
			TestNames: []string{"dgemm", "nccl"},
		}, nil
	}

	// Mock dcgmValidationImpl to return EUD results
	mockModule.dcgmValidationImpl = func(ctx workflow.Context, m *Module, args *DcgmValidationArgs) (*DcgmValidationResult, error) {
		return &DcgmValidationResult{
			Results: report.NewReport(report.Report{
				Result:   "PASS",
				Message:  "EUD test completed successfully. Throughput: 735.8 TFLOP/s/GPU",
				Category: "diagnostic",
			}),
		}, nil
	}

	// Mock healthCheckImpl (for DefaultVersion workflow versioning)
	mockModule.healthCheckImpl = func(ctx workflow.Context, m *Module, args *HealthCheckArgs) (*HealthCheckResult, error) {
		return &HealthCheckResult{
			Results: &ResultsReport{Result: "PASS"},
		}, nil
	}

	// Execute workflow
	env.ExecuteWorkflow(func(ctx workflow.Context) (*TestSuiteGb200Result, error) {
		return testSuiteGb200Impl(ctx, mockModule, &TestSuiteGb200Args{
			config: &ClusterConfig{
				FeatureFlags: []string{FeatureFlagNvssvt, FeatureFlagEud},
			},
			nodeID:   "test-node-01",
			failFast: false,
		})
	})

	var result *TestSuiteGb200Result
	err := env.GetWorkflowResult(&result)
	if err != nil {
		t.Fatalf("workflow execution failed: %v", err)
	}

	// Verify TestOutputs are populated
	if result.TestOutputs == nil {
		t.Fatal("TestOutputs should not be nil")
	}

	// Should have 2 NVSSVT tests + 1 EUD test = 3 total
	if len(result.TestOutputs) != 3 {
		t.Fatalf("expected 3 TestOutputs (2 NVSSVT + 1 EUD), got %d", len(result.TestOutputs))
	}

	// Verify NVSSVT tests (first 2)
	expectedNvssvtTests := []string{"dgemm", "nccl"}
	for i, expectedTest := range expectedNvssvtTests {
		if string(result.TestOutputs[i].ResultType) != expectedTest {
			t.Errorf("TestOutput[%d] ResultType = %s, want %s", i, result.TestOutputs[i].ResultType, expectedTest)
		}

		// Verify Result field contains valid JSON
		var resultsReport report.Report
		if err := json.Unmarshal(result.TestOutputs[i].Result, &resultsReport); err != nil {
			t.Errorf("TestOutput[%d] Result is not valid JSON: %v", i, err)
		}

		if resultsReport.Result != "PASS" {
			t.Errorf("TestOutput[%d] Result = %s, want PASS", i, resultsReport.Result)
		}
	}

	// Verify EUD test (last one)
	if string(result.TestOutputs[2].ResultType) != "eud" {
		t.Errorf("TestOutput[2] ResultType = %s, want eud", result.TestOutputs[2].ResultType)
	}

	var eudResult report.Report
	if err := json.Unmarshal(result.TestOutputs[2].Result, &eudResult); err != nil {
		t.Fatalf("failed to unmarshal EUD result: %v", err)
	}

	if eudResult.Result != "PASS" {
		t.Errorf("EUD result = %s, want PASS", eudResult.Result)
	}

	if !strings.Contains(eudResult.Message, "EUD test completed successfully") {
		t.Errorf("EUD message = %s, want to contain 'EUD test completed successfully'", eudResult.Message)
	}

	if !strings.Contains(eudResult.Message, "Throughput:") {
		t.Errorf("EUD message = %s, want to contain 'Throughput:'", eudResult.Message)
	}
}

func TestTestSuiteGb200PreservesReportOrderDuplicatesAndMissingResults(t *testing.T) {
	first := report.NewReport(report.Report{Result: "PASS", Message: "first"})
	last := report.NewReport(report.Report{Result: "FAIL", Message: "last"})
	m := &Module{nvssvtValidationImpl: func(workflow.Context, *Module, *NvssvtValidationArgs) (*NvssvtValidationResult, error) {
		return &NvssvtValidationResult{Healthy: false, TestNames: []string{"b", "a", "b", "missing"}, Results: map[string]*report.Report{"a": first, "b": last}}, nil
	}}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.OnGetVersion("gb200_healthcheck_decoupling", workflow.DefaultVersion, workflow.Version(1)).Return(workflow.Version(1))
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		result, err := testSuiteGb200Impl(ctx, m, &TestSuiteGb200Args{config: &ClusterConfig{FeatureFlags: []string{FeatureFlagNvssvt}}})
		if err != nil {
			return err
		}
		if result.Healthy || len(result.TestOutputs) != 4 {
			t.Fatalf("result=%+v", result)
		}
		wantNames := []TestOutputType{"b", "a", "b", "missing"}
		for i, value := range []*report.Report{last, first, last, nil} {
			want, marshalErr := json.Marshal(value)
			if marshalErr != nil {
				return marshalErr
			}
			if result.TestOutputs[i].ResultType != wantNames[i] || string(result.TestOutputs[i].Result) != string(want) {
				t.Errorf("output[%d]=%+v want=%s:%s", i, result.TestOutputs[i], wantNames[i], want)
			}
		}
		return nil
	})
	if env.GetWorkflowError() != nil {
		t.Fatal(env.GetWorkflowError())
	}
}
