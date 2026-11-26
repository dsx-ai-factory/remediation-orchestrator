// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"encoding/json"
	"fmt"

	"go.temporal.io/sdk/workflow"
)

type TestSuiteGb200Args struct {
	config            *ClusterConfig
	nodeID            NodeID
	failFast          bool
	publishEUDResults bool
}

type TestSuiteGb200Result struct {
	Healthy     bool
	TestOutputs []*TestOutput
}

func testSuiteGb200Impl(ctx workflow.Context, m *Module, args *TestSuiteGb200Args) (*TestSuiteGb200Result, error) {
	return testSuiteGb200WithNvssvt(ctx, m, args, m.nvssvtValidationImpl)
}

// testSuiteGb200AfterHostValidationImpl prevents NVSSVT composition from
// repeating the outer validation's host check. The standalone suite keeps its
// checked path, while legacy branches preserve recorded replay ordering.
func testSuiteGb200AfterHostValidationImpl(ctx workflow.Context, m *Module, args *TestSuiteGb200Args) (*TestSuiteGb200Result, error) {
	if m == nil || m.nvssvtValidationAfterHostValidationImpl == nil {
		return nil, fmt.Errorf("NVSSVT post-host-validation implementation is required")
	}
	return testSuiteGb200WithNvssvt(ctx, m, args, m.nvssvtValidationAfterHostValidationImpl)
}

func testSuiteGb200WithNvssvt(
	ctx workflow.Context,
	m *Module,
	args *TestSuiteGb200Args,
	nvssvtValidationImpl func(workflow.Context, *Module, *NvssvtValidationArgs) (*NvssvtValidationResult, error),
) (*TestSuiteGb200Result, error) {
	returnResult := TestSuiteGb200Result{
		Healthy:     true,
		TestOutputs: []*TestOutput{},
	}

	// Track if we should skip remaining tests due to fail-fast
	shouldSkipRemaining := false

	if args.config.IsFeatureEnabled(FeatureFlagNvssvt) {
		nvssvtValidationResult, err := nvssvtValidationImpl(ctx, m, &NvssvtValidationArgs{
			config:   args.config,
			nodeID:   args.nodeID,
			failFast: args.failFast,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to run NVSSVT validation: %w", err)
		}

		// Convert NVSSVT results to TestOutputs
		for _, testName := range nvssvtValidationResult.TestNames {
			resultsReport := nvssvtValidationResult.Results[testName]
			jsonData, marshalErr := json.Marshal(resultsReport)
			if marshalErr != nil {
				return nil, fmt.Errorf("failed to marshal NVSSVT results for %s: %w", testName, marshalErr)
			}
			returnResult.TestOutputs = append(returnResult.TestOutputs, &TestOutput{
				ResultType: TestOutputType(testName),
				Result:     jsonData,
			})
		}

		if !nvssvtValidationResult.Healthy {
			returnResult.Healthy = false
			if args.failFast {
				shouldSkipRemaining = true
			}
		}
	}

	// Run DCGM if EUD flag is enabled
	if args.config.IsFeatureEnabled(FeatureFlagEud) && !shouldSkipRemaining {
		// Use configured run level if set, otherwise use context-aware defaults
		// For breakfix validation (failFast=true), prefer level 2
		// For screen testing (failFast=false), prefer level 4
		runLevel := args.config.GetDCGMRunLevel()
		if runLevel == 4 { // Default value, apply context-aware logic
			if args.failFast {
				runLevel = 2 // Faster for breakfix
			}
			// else keep 4 for screen tests
		}

		dcgmValidationResult, err := m.dcgmValidationImpl(ctx, m, &DcgmValidationArgs{
			config:         args.config,
			nodeID:         args.nodeID,
			screenTest:     !args.failFast,
			runLevel:       runLevel,
			publishResults: args.publishEUDResults,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to run DCGM validation: %w", err)
		}

		// Convert DCGM/EUD result to TestOutput
		jsonData, marshalErr := marshalDCGMTestOutput(dcgmValidationResult)
		if marshalErr != nil {
			return nil, fmt.Errorf("failed to marshal DCGM results: %w", marshalErr)
		}
		returnResult.TestOutputs = append(returnResult.TestOutputs, &TestOutput{
			ResultType: TestOutputType("eud"),
			Result:     jsonData,
		})

		if dcgmValidationResult.Results.Result != "PASS" {
			returnResult.Healthy = false
		}
	}

	// Workflow versioning for backward compatibility with existing workflow histories
	// DefaultVersion: Includes healthcheck, Version 1: Healthcheck runs independently
	wfVersion := workflow.GetVersion(ctx, "gb200_healthcheck_decoupling", workflow.DefaultVersion, 1)

	if wfVersion == workflow.DefaultVersion {
		healthCheckResult, err := m.healthCheckImpl(ctx, m, &HealthCheckArgs{
			config: args.config,
			nodeID: args.nodeID,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to run health check: %w", err)
		}
		if healthCheckResult.Results.Result != "PASS" {
			returnResult.Healthy = false
		}
	}

	return &returnResult, nil
}
