// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"strings"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestTriageAttemptHealthcheckProdRunbook(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}

	tests := []struct {
		name                       string
		initialHealthCheckResult   *ResultsReport
		initialHealthCheckError    error
		powerResetNodeError        error
		secondHealthCheckResult    *ResultsReport
		secondHealthCheckError     error
		expectedSuccess            bool
		expectError                bool
		expectErrorContainsMessage string
	}{
		{
			name: "initial health check passes",
			initialHealthCheckResult: &ResultsReport{
				Result: "PASS",
			},
			expectedSuccess: true,
			expectError:     false,
		},
		{
			name: "initial health check fails, power reset successful, second check passes",
			initialHealthCheckResult: &ResultsReport{
				Result: "FAIL",
			},
			secondHealthCheckResult: &ResultsReport{
				Result: "PASS",
			},
			expectedSuccess: true,
			expectError:     false,
		},
		{
			name: "initial health check fails, power reset successful, second check fails",
			initialHealthCheckResult: &ResultsReport{
				Result: "FAIL",
			},
			secondHealthCheckResult: &ResultsReport{
				Result: "FAIL",
			},
			expectedSuccess: false,
			expectError:     false,
		},
		{
			name:                       "initial health check error",
			initialHealthCheckError:    fmt.Errorf("health check failed"),
			expectError:                true,
			expectErrorContainsMessage: "initial health check failed with error",
		},
		{
			name: "power reset error",
			initialHealthCheckResult: &ResultsReport{
				Result: "FAIL",
			},
			powerResetNodeError:        fmt.Errorf("power reset failed"),
			expectError:                true,
			expectErrorContainsMessage: "failed to power reset node",
		},
		{
			name: "second health check error",
			initialHealthCheckResult: &ResultsReport{
				Result: "FAIL",
			},
			secondHealthCheckError:     fmt.Errorf("health check failed"),
			expectError:                true,
			expectErrorContainsMessage: "second health check failed with error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testSuite.NewTestWorkflowEnvironment()

			// Create mock module
			mockModule := &Module{}

			// Mock healthCheckImpl function
			mockHealthCheckCalls := 0
			mockModule.healthCheckImpl = func(ctx workflow.Context, m *Module, args *HealthCheckArgs) (*HealthCheckResult, error) {
				mockHealthCheckCalls++

				// First call returns initial health check result/error
				if mockHealthCheckCalls == 1 {
					if tt.initialHealthCheckError != nil {
						return nil, tt.initialHealthCheckError
					}
					return &HealthCheckResult{
						Results: tt.initialHealthCheckResult,
					}, nil
				}

				// Second call returns second health check result/error
				if tt.secondHealthCheckError != nil {
					return nil, tt.secondHealthCheckError
				}
				return &HealthCheckResult{
					Results: tt.secondHealthCheckResult,
				}, nil
			}

			// Mock powerResetNodeImpl function
			mockModule.powerResetNodeImpl = func(ctx workflow.Context, m *Module, args *PowerResetNodeArgs) (*PowerResetNodeResult, error) {
				if tt.powerResetNodeError != nil {
					return nil, tt.powerResetNodeError
				}
				return &PowerResetNodeResult{Success: true}, nil
			}

			// Create test arguments
			args := &TriageAttemptHealthcheckArgs{
				config: &ClusterConfig{},
				nodeID: "test-node",
			}

			// Execute the workflow
			env.ExecuteWorkflow(func(ctx workflow.Context) (*TriageAttemptHealthcheckResult, error) {
				return triageAttemptHealthcheckProdRunbook(ctx, mockModule, args)
			})

			// Get the result
			var result *TriageAttemptHealthcheckResult
			err := env.GetWorkflowResult(&result)

			// Validate error scenarios
			if tt.expectError {
				if err == nil {
					t.Errorf("expected error but got nil")
				} else if tt.expectErrorContainsMessage != "" && !strings.Contains(err.Error(), tt.expectErrorContainsMessage) {
					t.Errorf("expected error to contain %q but got %q", tt.expectErrorContainsMessage, err.Error())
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

			// Verify the success flag matches the expected value
			if result.Success != tt.expectedSuccess {
				t.Errorf("Success mismatch: expected %t, got %t", tt.expectedSuccess, result.Success)
			}
		})
	}
}
