// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

type NvssvtValidationArgs struct {
	config   *ClusterConfig
	nodeID   NodeID
	failFast bool
}

type NvssvtValidationResult struct {
	Healthy   bool
	Results   map[string]*report.Report
	TestNames []string // Ordered list of test names for deterministic access
}

// was nvssvt_validation.tf
func nvssvtValidationImpl(ctx workflow.Context, m *Module, args *NvssvtValidationArgs) (*NvssvtValidationResult, error) {
	return nvssvtValidationWithTest(ctx, m, args, m.nvssvtTestImpl)
}

// nvssvtValidationAfterHostValidationImpl prevents each Enroot leaf from
// repeating the enclosing host check. A separate standalone path preserves
// leaf-owned validation without changing legacy replay activity ordering.
func nvssvtValidationAfterHostValidationImpl(ctx workflow.Context, m *Module, args *NvssvtValidationArgs) (*NvssvtValidationResult, error) {
	if m == nil || m.nvssvtTestAfterHostValidationImpl == nil {
		return nil, fmt.Errorf("NVSSVT post-host-validation test implementation is required")
	}
	return nvssvtValidationWithTest(ctx, m, args, m.nvssvtTestAfterHostValidationImpl)
}

func nvssvtValidationWithTest(
	ctx workflow.Context,
	m *Module,
	args *NvssvtValidationArgs,
	testImpl func(workflow.Context, *Module, *NvssvtTestArgs) (*NvssvtTestResult, error),
) (*NvssvtValidationResult, error) {
	ctx = withScreenTestContainerConfigScope(ctx)
	returnResult := NvssvtValidationResult{
		Healthy: true,
		Results: make(map[string]*report.Report),
	}

	// Define the default NVSSVT tests to run
	defaultNvssvtTests := []string{
		"dgemm",
		"fma",
		"multichase",
		"stream",
		"l1l3",
		"cublas",
		"nccl",
		"nvbandwidth",
	}

	// Use tests specified in cluster config, or fall back to all tests if none specified
	var nvssvtTests []string
	usingExplicitTests := len(args.config.NvssvtTests) > 0
	if usingExplicitTests {
		workflow.GetLogger(ctx).Info("NVSSVT: Using tests from config", "nvssvt_tests", args.config.NvssvtTests, "count", len(args.config.NvssvtTests))
		nvssvtTests = args.config.NvssvtTests
	} else {
		workflow.GetLogger(ctx).Info("NVSSVT: Using default tests (config.NvssvtTests was empty)", "default_tests", defaultNvssvtTests)
		nvssvtTests = defaultNvssvtTests
	}

	// Run additional FIO test if this is a screen test AND using default tests
	// If user explicitly specified tests, respect their choice and don't add FIO automatically
	if !args.failFast && !usingExplicitTests {
		// Only add FIO if it's not already in the list
		hasFio := false
		for _, test := range nvssvtTests {
			if test == "fio" {
				hasFio = true
				break
			}
		}
		if !hasFio {
			workflow.GetLogger(ctx).Info("NVSSVT: Adding FIO test for screen test (using defaults)")
			nvssvtTests = append(nvssvtTests, "fio")
		}
	}

	// Run each NVSSVT test in sequence
	for _, test := range nvssvtTests {
		nvssvtResult, err := testImpl(ctx, m, &NvssvtTestArgs{
			config: args.config,
			nodeID: args.nodeID,
			test:   test,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to run NVSSVT test %s: %w", test, err)
		}
		returnResult.Results[test] = nvssvtResult.ResultsReport
		returnResult.TestNames = append(returnResult.TestNames, test)
		if nvssvtResult.ResultsReport.Result != "PASS" {
			returnResult.Healthy = false
			if args.failFast {
				return &returnResult, nil
			}
		}
	}

	return &returnResult, nil
}
