// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"go.temporal.io/sdk/workflow"

	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

type fieldDiagsIstArgs struct {
	config *ClusterConfig
	nodeID NodeID
}

type fieldDiagsIstResult struct {
	Results *report.Report
}

func fieldDiagsIstProdRunbook(ctx workflow.Context, m *Module, args *fieldDiagsIstArgs) (*fieldDiagsIstResult, error) {
	commonArgs := &fieldDiagsArgs{
		config: args.config,
		nodeID: args.nodeID,
	}

	// Run common field diagnostics with IST-specific flags.
	// The --ist flag is used to decide if the tarball should be extracted.
	result, err := runCommonFieldDiagnostics(ctx, m, commonArgs, "--ist", "IST")
	if err != nil {
		return nil, err
	}

	return &fieldDiagsIstResult{
		Results: result,
	}, nil
}
