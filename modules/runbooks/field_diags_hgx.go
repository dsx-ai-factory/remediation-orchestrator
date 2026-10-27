// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"go.temporal.io/sdk/workflow"

	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

type fieldDiagsHgxArgs struct {
	config *ClusterConfig
	nodeID NodeID
}

type fieldDiagsHgxResult struct {
	Results *report.Report
}

func fieldDiagsHgxProdRunbook(ctx workflow.Context, m *Module, args *fieldDiagsHgxArgs) (*fieldDiagsHgxResult, error) {
	commonArgs := &fieldDiagsArgs{
		config: args.config,
		nodeID: args.nodeID,
	}

	// Run common field diagnostics with HGX-specific flags
	result, err := runCommonFieldDiagnostics(ctx, m, commonArgs, "--level1 --no_bmc", "HGX")
	if err != nil {
		return nil, err
	}

	return &fieldDiagsHgxResult{
		Results: result,
	}, nil
}
