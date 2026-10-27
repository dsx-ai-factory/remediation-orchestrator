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

func TestTriageDefaultProdRunbook(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}

	tests := []struct {
		name                       string
		healthCheckResult          *ResultsReport
		healthCheckError           error
		expectedSuccess            bool
		expectError                bool
		expectErrorContainsMessage string
	}{
		{
			name: "health check passes",
			healthCheckResult: &ResultsReport{
				Result: "PASS",
			},
			expectedSuccess: true,
			expectError:     false,
		},
		{
			name: "health check fails",
			healthCheckResult: &ResultsReport{
				Result: "FAIL",
			},
			expectedSuccess: false,
			expectError:     false,
		},
		{
			name:              "health check returns nil result",
			healthCheckResult: nil,
			expectedSuccess:   false,
			expectError:       false,
		},
		{
			name: "health check returns empty result",
			healthCheckResult: &ResultsReport{
				Result: "",
			},
			expectedSuccess: false,
			expectError:     false,
		},
		{
			name:                       "health check error",
			healthCheckError:           fmt.Errorf("health check failed"),
			expectError:                true,
			expectErrorContainsMessage: "health check failed with error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testSuite.NewTestWorkflowEnvironment()

			mockModule := &Module{}

			mockModule.healthCheckImpl = func(ctx workflow.Context, m *Module, args *HealthCheckArgs) (*HealthCheckResult, error) {
				if tt.healthCheckError != nil {
					return nil, tt.healthCheckError
				}
				return &HealthCheckResult{
					Results: tt.healthCheckResult,
				}, nil
			}

			args := &TriageDefaultArgs{
				config: &ClusterConfig{},
				nodeID: "test-node",
			}

			env.ExecuteWorkflow(func(ctx workflow.Context) (*TriageDefaultResult, error) {
				return triageDefaultProdRunbook(ctx, mockModule, args)
			})

			var result *TriageDefaultResult
			err := env.GetWorkflowResult(&result)

			if tt.expectError {
				if err == nil {
					t.Errorf("expected error but got nil")
				} else if tt.expectErrorContainsMessage != "" && !strings.Contains(err.Error(), tt.expectErrorContainsMessage) {
					t.Errorf("expected error to contain %q but got %q", tt.expectErrorContainsMessage, err.Error())
				}
				return
			}

			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}

			if result == nil {
				t.Errorf("expected non-nil result, got nil")
				return
			}

			if result.Success != tt.expectedSuccess {
				t.Errorf("Success mismatch: expected %t, got %t", tt.expectedSuccess, result.Success)
			}
		})
	}
}
