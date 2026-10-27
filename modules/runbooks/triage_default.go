// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"

	"go.temporal.io/sdk/workflow"
)

type TriageDefaultArgs struct {
	config *ClusterConfig
	nodeID NodeID
}

type TriageDefaultResult struct {
	Success bool
}

func triageDefaultProdRunbook(ctx workflow.Context, runbookModule *Module, args *TriageDefaultArgs) (*TriageDefaultResult, error) {
	result := &TriageDefaultResult{
		Success: false,
	}

	// Attempt Healthcheck
	healthCheckResult, err := runbookModule.healthCheckImpl(ctx, runbookModule, &HealthCheckArgs{
		config: args.config,
		nodeID: args.nodeID,
	})
	if err != nil {
		return nil, fmt.Errorf("health check failed with error: %w", err)
	}

	if healthCheckResult != nil && healthCheckResult.Results != nil && healthCheckResult.Results.Result == "PASS" {
		result.Success = true
	}

	return result, nil
}
