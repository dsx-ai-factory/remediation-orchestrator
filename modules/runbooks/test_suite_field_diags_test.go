// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"strings"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

func TestTestSuiteFieldDiags(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}

	successResult := report.NewReport(report.Report{
		Result:   "PASS",
		Category: "FIELD_DIAGS",
		Message:  "Test completed successfully",
		ExitCode: 0,
	})

	failureResult := report.NewReport(report.Report{
		Result:   "FAILURE",
		Category: "FIELD_DIAGS",
		Message:  "Test failed",
		ExitCode: 1,
	})

	tests := []struct {
		name                string
		failFast            bool
		gpuResult           *fieldDiagsGpuResult
		gpuError            error
		hgxResult           *fieldDiagsHgxResult
		hgxError            error
		istResult           *fieldDiagsIstResult
		istError            error
		powerCycleErrors    []error // errors for each power cycle call in sequence
		powerCycleSuccess   []bool  // success results for each power cycle call in sequence
		powerResetErrors    []error // errors for each power reset call in sequence
		expectError         bool
		expectErrorContains string
		expectHealthy       bool
	}{
		{
			name:     "all tests succeed - fail fast mode",
			failFast: true,
			gpuResult: &fieldDiagsGpuResult{
				Results: successResult,
			},
			gpuError: nil,
			hgxResult: &fieldDiagsHgxResult{
				Results: successResult,
			},
			hgxError: nil,
			istResult: &fieldDiagsIstResult{
				Results: successResult,
			},
			istError:          nil,
			powerCycleErrors:  []error{nil, nil, nil},
			powerCycleSuccess: []bool{true, true, true},
			powerResetErrors:  []error{nil, nil, nil},
			expectError:       false,
			expectHealthy:     true,
		},
		{
			name:     "all tests succeed - fail slow mode",
			failFast: false,
			gpuResult: &fieldDiagsGpuResult{
				Results: successResult,
			},
			gpuError: nil,
			hgxResult: &fieldDiagsHgxResult{
				Results: successResult,
			},
			hgxError: nil,
			istResult: &fieldDiagsIstResult{
				Results: successResult,
			},
			istError:          nil,
			powerCycleErrors:  []error{nil, nil, nil},
			powerCycleSuccess: []bool{true, true, true},
			powerResetErrors:  []error{nil, nil, nil},
			expectError:       false,
			expectHealthy:     true,
		},
		{
			name:     "first power cycle succeeds but returns false, power reset succeeds - continues normally",
			failFast: false,
			gpuResult: &fieldDiagsGpuResult{
				Results: successResult,
			},
			gpuError: nil,
			hgxResult: &fieldDiagsHgxResult{
				Results: successResult,
			},
			hgxError: nil,
			istResult: &fieldDiagsIstResult{
				Results: successResult,
			},
			istError:          nil,
			powerCycleErrors:  []error{nil, nil, nil},
			powerCycleSuccess: []bool{false, true, true},
			powerResetErrors:  []error{nil, nil, nil},
			expectError:       false,
			expectHealthy:     true,
		},
		{
			name:     "first power cycle succeeds but returns false, power reset fails - always fails fast",
			failFast: true,
			gpuResult: &fieldDiagsGpuResult{
				Results: successResult,
			},
			gpuError: nil,
			hgxResult: &fieldDiagsHgxResult{
				Results: successResult,
			},
			hgxError: nil,
			istResult: &fieldDiagsIstResult{
				Results: successResult,
			},
			istError:            nil,
			powerCycleErrors:    []error{nil, nil, nil},
			powerCycleSuccess:   []bool{false, true, true}, // First power cycle returns Success: false
			powerResetErrors:    []error{fmt.Errorf("power reset failed"), nil, nil},
			expectError:         true,
			expectErrorContains: "failed to power reset before IST field diagnostics",
		},
		{
			name:     "first power cycle succeeds but returns false, power reset fails - always fails fast even in slow mode",
			failFast: false,
			gpuResult: &fieldDiagsGpuResult{
				Results: successResult,
			},
			gpuError: nil,
			hgxResult: &fieldDiagsHgxResult{
				Results: successResult,
			},
			hgxError: nil,
			istResult: &fieldDiagsIstResult{
				Results: successResult,
			},
			istError:            nil,
			powerCycleErrors:    []error{nil, nil, nil},
			powerCycleSuccess:   []bool{false, true, true}, // First power cycle returns Success: false
			powerResetErrors:    []error{fmt.Errorf("power reset failed"), nil, nil},
			expectError:         true,
			expectErrorContains: "failed to power reset before IST field diagnostics",
		},
		{
			name:     "IST test returns error - always fails fast",
			failFast: true,
			gpuResult: &fieldDiagsGpuResult{
				Results: successResult,
			},
			gpuError: nil,
			hgxResult: &fieldDiagsHgxResult{
				Results: successResult,
			},
			hgxError:            nil,
			istResult:           nil,
			istError:            fmt.Errorf("IST diagnostics failed"),
			powerCycleErrors:    []error{nil, nil, nil},
			powerCycleSuccess:   []bool{true, true, true},
			powerResetErrors:    []error{nil, nil, nil},
			expectError:         true,
			expectErrorContains: "failed to run IST field diagnostics",
		},
		{
			name:     "IST test returns error - always fails fast even in slow mode",
			failFast: false,
			gpuResult: &fieldDiagsGpuResult{
				Results: successResult,
			},
			gpuError: nil,
			hgxResult: &fieldDiagsHgxResult{
				Results: successResult,
			},
			hgxError:            nil,
			istResult:           nil,
			istError:            fmt.Errorf("IST diagnostics failed"),
			powerCycleErrors:    []error{nil, nil, nil},
			powerCycleSuccess:   []bool{true, true, true},
			powerResetErrors:    []error{nil, nil, nil},
			expectError:         true,
			expectErrorContains: "failed to run IST field diagnostics",
		},
		{
			name:     "IST test fails result - fail fast mode returns immediately",
			failFast: true,
			gpuResult: &fieldDiagsGpuResult{
				Results: successResult,
			},
			gpuError: nil,
			hgxResult: &fieldDiagsHgxResult{
				Results: successResult,
			},
			hgxError: nil,
			istResult: &fieldDiagsIstResult{
				Results: failureResult,
			},
			istError:          nil,
			powerCycleErrors:  []error{nil, nil, nil},
			powerCycleSuccess: []bool{true, true, true},
			powerResetErrors:  []error{nil, nil, nil},
			expectError:       false,
			expectHealthy:     false,
		},
		{
			name:     "IST test fails result - fail slow mode continues to run all tests",
			failFast: false,
			gpuResult: &fieldDiagsGpuResult{
				Results: successResult,
			},
			gpuError: nil,
			hgxResult: &fieldDiagsHgxResult{
				Results: successResult,
			},
			hgxError: nil,
			istResult: &fieldDiagsIstResult{
				Results: failureResult,
			},
			istError:          nil,
			powerCycleErrors:  []error{nil, nil, nil},
			powerCycleSuccess: []bool{true, true, true},
			powerResetErrors:  []error{nil, nil, nil},
			expectError:       false,
			expectHealthy:     false,
		},
		{
			name:     "HGX test fails result - fail fast mode returns immediately",
			failFast: true,
			gpuResult: &fieldDiagsGpuResult{
				Results: successResult,
			},
			gpuError: nil,
			hgxResult: &fieldDiagsHgxResult{
				Results: failureResult,
			},
			hgxError: nil,
			istResult: &fieldDiagsIstResult{
				Results: successResult,
			},
			istError:          nil,
			powerCycleErrors:  []error{nil, nil, nil},
			powerCycleSuccess: []bool{true, true, true},
			powerResetErrors:  []error{nil, nil, nil},
			expectError:       false,
			expectHealthy:     false,
		},
		{
			name:     "GPU test fails result - fail fast mode returns immediately",
			failFast: true,
			gpuResult: &fieldDiagsGpuResult{
				Results: failureResult,
			},
			gpuError: nil,
			hgxResult: &fieldDiagsHgxResult{
				Results: successResult,
			},
			hgxError: nil,
			istResult: &fieldDiagsIstResult{
				Results: successResult,
			},
			istError:          nil,
			powerCycleErrors:  []error{nil, nil, nil},
			powerCycleSuccess: []bool{true, true, true},
			powerResetErrors:  []error{nil, nil, nil},
			expectError:       false,
			expectHealthy:     false,
		},
		{
			name:     "IST fails in fail slow mode - all tests run",
			failFast: false,
			gpuResult: &fieldDiagsGpuResult{
				Results: successResult,
			},
			gpuError: nil,
			hgxResult: &fieldDiagsHgxResult{
				Results: successResult,
			},
			hgxError: nil,
			istResult: &fieldDiagsIstResult{
				Results: failureResult,
			},
			istError:          nil,
			powerCycleErrors:  []error{nil, nil, nil},
			powerCycleSuccess: []bool{true, true, true},
			powerResetErrors:  []error{nil, nil, nil},
			expectError:       false,
			expectHealthy:     false,
		},
		{
			name:     "HGX fails in fail slow mode - all tests run",
			failFast: false,
			gpuResult: &fieldDiagsGpuResult{
				Results: successResult,
			},
			gpuError: nil,
			hgxResult: &fieldDiagsHgxResult{
				Results: failureResult,
			},
			hgxError: nil,
			istResult: &fieldDiagsIstResult{
				Results: successResult,
			},
			istError:          nil,
			powerCycleErrors:  []error{nil, nil, nil},
			powerCycleSuccess: []bool{true, true, true},
			powerResetErrors:  []error{nil, nil, nil},
			expectError:       false,
			expectHealthy:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testSuite.NewTestWorkflowEnvironment()

			// Mock the functions
			mockModule := &Module{}

			powerCycleCallCount := 0
			powerResetCallCount := 0

			mockModule.powerCycleNodeImpl = func(ctx workflow.Context, m *Module, args *PowerCycleNodeArgs) (*PowerCycleNodeResult, error) {
				defer func() { powerCycleCallCount++ }()
				if powerCycleCallCount < len(tt.powerCycleErrors) {
					if tt.powerCycleErrors[powerCycleCallCount] != nil {
						return &PowerCycleNodeResult{Success: false}, tt.powerCycleErrors[powerCycleCallCount]
					}
					if powerCycleCallCount < len(tt.powerCycleSuccess) {
						return &PowerCycleNodeResult{Success: tt.powerCycleSuccess[powerCycleCallCount]}, nil
					}
					return &PowerCycleNodeResult{Success: true}, nil
				}
				return &PowerCycleNodeResult{Success: true}, nil
			}

			mockModule.powerResetNodeImpl = func(ctx workflow.Context, m *Module, args *PowerResetNodeArgs) (*PowerResetNodeResult, error) {
				defer func() { powerResetCallCount++ }()
				if powerResetCallCount < len(tt.powerResetErrors) {
					if tt.powerResetErrors[powerResetCallCount] != nil {
						return &PowerResetNodeResult{Success: false}, tt.powerResetErrors[powerResetCallCount]
					}
					return &PowerResetNodeResult{Success: true}, nil
				}
				return &PowerResetNodeResult{Success: true}, nil
			}

			gpuCalled := false
			mockModule.fieldDiagsGpuImpl = func(ctx workflow.Context, m *Module, args *fieldDiagsGpuArgs) (*fieldDiagsGpuResult, error) {
				gpuCalled = true
				return tt.gpuResult, tt.gpuError
			}

			hgxCalled := false
			mockModule.fieldDiagsHgxImpl = func(ctx workflow.Context, m *Module, args *fieldDiagsHgxArgs) (*fieldDiagsHgxResult, error) {
				hgxCalled = true
				return tt.hgxResult, tt.hgxError
			}

			istCalled := false
			mockModule.fieldDiagsIstImpl = func(ctx workflow.Context, m *Module, args *fieldDiagsIstArgs) (*fieldDiagsIstResult, error) {
				istCalled = true
				return tt.istResult, tt.istError
			}

			// Create test arguments
			args := &TestSuiteFieldDiagsArgs{
				config:   &ClusterConfig{},
				nodeID:   "test-node",
				failFast: tt.failFast,
			}

			// Execute the workflow
			env.ExecuteWorkflow(func(ctx workflow.Context) (*TestSuiteFieldDiagsResult, error) {
				return testSuiteFieldDiags(ctx, mockModule, args)
			})

			// Get the result
			var result *TestSuiteFieldDiagsResult
			err := env.GetWorkflowResult(&result)

			// Validate error scenarios
			if tt.expectError {
				if err == nil {
					t.Errorf("expected error but got nil")
				} else if tt.expectErrorContains != "" && !strings.Contains(err.Error(), tt.expectErrorContains) {
					t.Errorf("expected error to contain %q but got %q", tt.expectErrorContains, err.Error())
				}
				return
			}

			// Validate success scenarios
			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}

			if result == nil {
				t.Errorf("expected non-nil result, got nil")
				return
			}

			if result.Healthy != tt.expectHealthy {
				t.Errorf("expected healthy=%v, got %v", tt.expectHealthy, result.Healthy)
			}

			// Verify fail fast behavior - check which functions were called
			if tt.failFast {
				// In fail fast mode, check if subsequent tests were skipped when they should be
				if tt.istResult != nil && tt.istError == nil && (tt.istResult.Results == nil || tt.istResult.Results.Result != "PASS") {
					// IST test failed, so HGX and GPU should not be called
					if hgxCalled {
						t.Errorf("HGX test should not be called in fail fast mode when IST test failed")
					}
					if gpuCalled {
						t.Errorf("GPU test should not be called in fail fast mode when IST test failed")
					}
				} else if tt.hgxResult != nil && tt.hgxError == nil && (tt.hgxResult.Results == nil || tt.hgxResult.Results.Result != "PASS") {
					// HGX test failed, so GPU should not be called
					if gpuCalled {
						t.Errorf("GPU test should not be called in fail fast mode when HGX test failed")
					}
				}
			} else {
				// In fail slow mode, all tests should run unless there's an error (not just failure)
				// Check if first reset operation would succeed (either power cycle or power reset)
				// Check if first reset operation would succeed (either power cycle or power reset)
				var firstResetSucceeds bool
				if len(tt.powerCycleSuccess) > 0 && !tt.powerCycleSuccess[0] {
					// Power cycle returned Success: false, so it falls back to power reset
					firstResetSucceeds = len(tt.powerResetErrors) > 0 && tt.powerResetErrors[0] == nil
				} else {
					// Power cycle succeeded, so check if it had an error
					firstResetSucceeds = (len(tt.powerCycleErrors) > 0 && tt.powerCycleErrors[0] == nil) ||
						(len(tt.powerCycleErrors) > 0 && tt.powerCycleErrors[0] != nil && len(tt.powerResetErrors) > 0 && tt.powerResetErrors[0] == nil)
				}

				expectedIstCalled := firstResetSucceeds
				expectedHgxCalled := expectedIstCalled && tt.istError == nil
				expectedGpuCalled := expectedHgxCalled && tt.hgxError == nil

				if expectedIstCalled != istCalled {
					t.Errorf("in fail slow mode, expected IST called=%v, got %v", expectedIstCalled, istCalled)
				}
				if expectedHgxCalled != hgxCalled {
					t.Errorf("in fail slow mode, expected HGX called=%v, got %v", expectedHgxCalled, hgxCalled)
				}
				if expectedGpuCalled != gpuCalled {
					t.Errorf("in fail slow mode, expected GPU called=%v, got %v", expectedGpuCalled, gpuCalled)
				}
			}

			// IST should always be called (unless there's a reset error before it)
			// Check if first reset operation would succeed (either power cycle or power reset)
			var firstResetSucceeds bool
			if len(tt.powerCycleSuccess) > 0 && !tt.powerCycleSuccess[0] {
				// Power cycle returned Success: false, so it falls back to power reset
				firstResetSucceeds = len(tt.powerResetErrors) > 0 && tt.powerResetErrors[0] == nil
			} else {
				// Power cycle succeeded, so check if it had an error
				firstResetSucceeds = (len(tt.powerCycleErrors) > 0 && tt.powerCycleErrors[0] == nil) ||
					(len(tt.powerCycleErrors) > 0 && tt.powerCycleErrors[0] != nil && len(tt.powerResetErrors) > 0 && tt.powerResetErrors[0] == nil)
			}

			if firstResetSucceeds {
				if !istCalled {
					t.Errorf("IST test should always be called when first reset succeeds")
				}
			}
		})
	}
}
