// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"

	"go.temporal.io/sdk/workflow"
)

const triagePowerCycleHealthCheckAttempts = 4

type TriageAttemptPowerCycleArgs struct {
	config *ClusterConfig
	nodeID NodeID
}

type TriageAttemptPowerCycleResult struct {
	Success bool
}

// triageAttemptPowerCycle attempts to power reset and health check a node as part of triage.
func triageAttemptPowerCycle(ctx workflow.Context, m *Module, args *TriageAttemptPowerCycleArgs) (*TriageAttemptPowerCycleResult, error) {
	// Validate input parameters
	if args.nodeID == "" {
		return nil, fmt.Errorf("invalid node ID")
	}
	if args.config == nil {
		return nil, fmt.Errorf("invalid config")
	}

	// Power reset the node
	_, err := m.powerResetNodeImpl(ctx, m, &PowerResetNodeArgs{
		config: args.config,
		nodeID: args.nodeID,
	})
	if err != nil {
		return nil, fmt.Errorf("triage attempt power cycle failed - power reset node: %w", err)
	}

	// Replay-safe: default to 1 attempt, but allow for more attempts if the version is 1.
	attempts := 1
	if workflow.GetVersion(ctx, "triage_power_cycle_settle_retries", workflow.DefaultVersion, 1) == 1 {
		attempts = triagePowerCycleHealthCheckAttempts
	}
	// The node is coming back from a reboot, so pace re-checks with the reboot poll interval.
	interval := args.config.GetRebootPollInterval()

	// Perform health checks until the node is healthy upto the maximum number of attempts
	result := &TriageAttemptPowerCycleResult{}
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			if err := workflow.Sleep(ctx, interval); err != nil {
				return nil, fmt.Errorf("triage attempt power cycle failed - sleep: %w", err)
			}
		}

		healthcheckResult, err := m.healthCheckImpl(ctx, m, &HealthCheckArgs{
			config: args.config,
			nodeID: args.nodeID,
		})
		if err != nil {
			return nil, fmt.Errorf("triage attempt power cycle failed - health check: %w", err)
		}

		if healthcheckResult != nil && healthcheckResult.Results != nil && healthcheckResult.Results.Result == "PASS" {
			result.Success = true
			break
		}
	}

	return result, nil
}
