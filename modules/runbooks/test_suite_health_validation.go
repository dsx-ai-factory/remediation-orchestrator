// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"

	"go.temporal.io/sdk/workflow"
)

type TestSuiteHealthValidationArgs struct {
	config *ClusterConfig
	nodeID NodeID
}

type TestSuiteHealthValidationResult struct {
	Healthy     bool
	TestOutputs []*TestOutput
}

// Was health_validation.tf
func testSuiteHealthValidationImpl(ctx workflow.Context, m *Module, args *TestSuiteHealthValidationArgs) (*TestSuiteHealthValidationResult, error) {
	testOutputs := []*TestOutput{}

	if args.config.IsFeatureEnabled(FeatureFlagHealthcheck) {
		// Run NHC (Nvidia Health Check)
		// This runs Nvidia health check to verify that the node is working properly.
		healthCheckResult, err := m.healthCheckImpl(ctx, m, &HealthCheckArgs{
			config: args.config,
			nodeID: args.nodeID,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to run health check: %w", err)
		}

		testOutputs = append(testOutputs, healthCheckResult.Results.TestOutput)

		return &TestSuiteHealthValidationResult{
			Healthy:     healthCheckResult.Results.Result == "PASS",
			TestOutputs: testOutputs,
		}, nil
	}

	return &TestSuiteHealthValidationResult{
		Healthy:     true,
		TestOutputs: testOutputs,
	}, nil
}
