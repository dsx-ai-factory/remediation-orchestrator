// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"errors"
	"strings"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestTestSuiteHealthValidation(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name         string
		featureFlags []string
		healthResult string
		healthErr    error
		wantHealthy  bool
		wantErr      string
	}{
		{
			name:         "healthcheck succeeds",
			featureFlags: []string{FeatureFlagHealthcheck},
			healthResult: "PASS",
			wantHealthy:  true,
		},
		{
			name:         "healthcheck fails",
			featureFlags: []string{FeatureFlagHealthcheck},
			healthResult: "FAIL",
			wantHealthy:  false,
		},
		{
			name:         "healthcheck errors",
			featureFlags: []string{FeatureFlagHealthcheck},
			healthErr:    errors.New("healthcheck error"),
			wantErr:      "healthcheck error",
		},
		{
			name:         "healthcheck disabled",
			featureFlags: nil,
			wantHealthy:  true,
		},
	}

	testSuite := testsuite.WorkflowTestSuite{}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			module := &Module{}
			module.healthCheckImpl = func(ctx workflow.Context, m *Module, args *HealthCheckArgs) (*HealthCheckResult, error) {
				if testCase.healthErr != nil {
					return nil, testCase.healthErr
				}
				return &HealthCheckResult{
					Results: &ResultsReport{Result: testCase.healthResult},
				}, nil
			}

			env := testSuite.NewTestWorkflowEnvironment()
			env.ExecuteWorkflow(func(ctx workflow.Context) (*TestSuiteHealthValidationResult, error) {
				return testSuiteHealthValidationImpl(ctx, module, &TestSuiteHealthValidationArgs{
					config: &ClusterConfig{FeatureFlags: testCase.featureFlags},
					nodeID: NodeID("test-node"),
				})
			})

			if testCase.wantErr != "" {
				workflowErr := env.GetWorkflowError()
				if workflowErr == nil || !strings.Contains(workflowErr.Error(), testCase.wantErr) {
					t.Fatalf("workflow error = %v, want substring %q", workflowErr, testCase.wantErr)
				}
				return
			}

			var result *TestSuiteHealthValidationResult
			if err := env.GetWorkflowResult(&result); err != nil {
				t.Fatalf("GetWorkflowResult() error = %v", err)
			}
			if result.Healthy != testCase.wantHealthy {
				t.Errorf("Healthy = %v, want %v", result.Healthy, testCase.wantHealthy)
			}
		})
	}
}
