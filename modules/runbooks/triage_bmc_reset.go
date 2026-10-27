// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"

	"go.temporal.io/sdk/workflow"
)

type TriageBmcResetArgs struct {
	config *ClusterConfig
	nodeID NodeID
}

type TriageBmcResetResult struct {
	Success bool
}

func triageBmcResetProdRunbook(ctx workflow.Context, runbookModule *Module, args *TriageBmcResetArgs) (*TriageBmcResetResult, error) {
	if args.config == nil {
		return nil, fmt.Errorf("config cannot be nil")
	}
	if args.nodeID == "" {
		return nil, fmt.Errorf("nodeID cannot be empty")
	}

	_, err := runbookModule.bmcResetImpl(ctx, runbookModule, &BmcResetArgs{
		config: args.config,
		nodeID: args.nodeID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to reset BMC: %w", err)
	}

	healthcheckResult, err := runbookModule.healthCheckImpl(ctx, runbookModule, &HealthCheckArgs{
		config: args.config,
		nodeID: args.nodeID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to run health check after BMC reset: %w; RMA required", err)
	}

	result := &TriageBmcResetResult{}
	if healthcheckResult != nil && healthcheckResult.Results != nil && healthcheckResult.Results.Result == "PASS" {
		result.Success = true
	}

	return result, nil
}
