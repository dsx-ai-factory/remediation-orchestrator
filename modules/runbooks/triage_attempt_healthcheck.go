// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"errors"
	"fmt"

	"go.temporal.io/sdk/workflow"
)

type TriageAttemptHealthcheckArgs struct {
	config *ClusterConfig
	nodeID NodeID
}

type TriageAttemptHealthcheckResult struct {
	Success     bool
	TestOutputs []*TestOutput
}

func triageAttemptHealthcheckProdRunbook(ctx workflow.Context, runbookModule *Module, args *TriageAttemptHealthcheckArgs) (*TriageAttemptHealthcheckResult, error) {
	result := &TriageAttemptHealthcheckResult{
		Success:     false,
		TestOutputs: []*TestOutput{},
	}

	// Initial check to confirm drain.
	healthCheckResult, err := runbookModule.healthCheckImpl(ctx, runbookModule, &HealthCheckArgs{
		config: args.config,
		nodeID: args.nodeID,
	})
	if err != nil {
		return nil, fmt.Errorf("initial health check failed with error: %w", err)
	}

	// Collect the initial health check output
	if healthCheckResult != nil && healthCheckResult.Results != nil && healthCheckResult.Results.TestOutput != nil {
		result.TestOutputs = append(result.TestOutputs, healthCheckResult.Results.TestOutput)
	}

	if healthCheckResult != nil && healthCheckResult.Results != nil && healthCheckResult.Results.Result == "PASS" {
		// If initial health check passes, no need to continue.
		result.Success = true
		return result, nil
	}

	// If healthcheck fails, reboot and retry
	powerResetResult, err := runbookModule.powerResetNodeImpl(ctx, runbookModule, &PowerResetNodeArgs{
		config: args.config,
		nodeID: args.nodeID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to power reset node: %w", err)
	}
	if !powerResetResult.Success {
		return nil, errors.New("power reset node did not succeed")
	}

	// Retry health check after power reset
	healthCheckRetryResult, err := runbookModule.healthCheckImpl(ctx, runbookModule, &HealthCheckArgs{
		config: args.config,
		nodeID: args.nodeID,
	})
	if err != nil {
		return nil, fmt.Errorf("second health check failed with error: %w", err)
	}

	if healthCheckRetryResult != nil && healthCheckRetryResult.Results != nil && healthCheckRetryResult.Results.Result == "PASS" {
		result.Success = true
	}

	// Collect the retry health check output
	if healthCheckRetryResult != nil && healthCheckRetryResult.Results != nil && healthCheckRetryResult.Results.TestOutput != nil {
		if result.Success {
			// If this passes, don't include a failure that was already fixed.
			result.TestOutputs = []*TestOutput{healthCheckRetryResult.Results.TestOutput}
		} else {
			// Otherwise, include both results, but the second result should be the most significant.
			result.TestOutputs = append([]*TestOutput{healthCheckRetryResult.Results.TestOutput}, result.TestOutputs...)
		}
	}

	return result, nil
}
