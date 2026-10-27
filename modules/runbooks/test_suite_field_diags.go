// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"

	"go.temporal.io/sdk/workflow"
)

type TestSuiteFieldDiagsArgs struct {
	config   *ClusterConfig
	nodeID   NodeID
	failFast bool // if true, stop on first error; if false, continue running all tests
}

type TestSuiteFieldDiagsResult struct {
	Healthy bool
}

func resetNode(ctx workflow.Context, m *Module, args *TestSuiteFieldDiagsArgs) (*OperationResult, error) {
	wfVersion := workflow.GetVersion(ctx, "diag_reset_node", workflow.DefaultVersion, 1)
	if wfVersion == 1 {
		powerCycleResult, err := m.powerCycleNodeImpl(ctx, m, &PowerCycleNodeArgs{
			config: args.config,
			nodeID: args.nodeID,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to power cycle node: %w", err)
		}
		if powerCycleResult.Success {
			return &OperationResult{Success: true}, nil
		}
		// If power cycle fails, sometimes reset immediately after succeeds.
	}
	powerResetResult, err := m.powerResetNodeImpl(ctx, m, &PowerResetNodeArgs{
		config: args.config,
		nodeID: args.nodeID,
	})
	return &OperationResult{Success: powerResetResult.Success}, err
}

func testSuiteFieldDiags(ctx workflow.Context, m *Module, args *TestSuiteFieldDiagsArgs) (*TestSuiteFieldDiagsResult, error) {
	resetResult, err := resetNode(ctx, m, args)
	if err != nil {
		return nil, fmt.Errorf("failed to power reset before IST field diagnostics: %w", err)
	}
	if !resetResult.Success {
		return nil, fmt.Errorf("failed to power reset before IST field diagnostics: reset operation was not successful")
	}

	istResult, err := m.fieldDiagsIstImpl(ctx, m, &fieldDiagsIstArgs{
		config: args.config,
		nodeID: args.nodeID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to run IST field diagnostics: %w", err)
	}

	// Check IST result in fail fast mode
	if args.failFast && (istResult.Results == nil || istResult.Results.Result != "PASS") {
		return &TestSuiteFieldDiagsResult{Healthy: false}, nil
	}

	resetResult, err = resetNode(ctx, m, args)
	if err != nil {
		return nil, fmt.Errorf("failed to power reset before HGX field diagnostics: %w", err)
	}
	if !resetResult.Success {
		return nil, fmt.Errorf("failed to power reset before HGX field diagnostics: reset operation was not successful")
	}

	hgxResult, err := m.fieldDiagsHgxImpl(ctx, m, &fieldDiagsHgxArgs{
		config: args.config,
		nodeID: args.nodeID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to run HGX field diagnostics: %w", err)
	}

	// Check HGX result in fail fast mode
	if args.failFast && (hgxResult.Results == nil || hgxResult.Results.Result != "PASS") {
		return &TestSuiteFieldDiagsResult{Healthy: false}, nil
	}

	resetResult, err = resetNode(ctx, m, args)
	if err != nil {
		return nil, fmt.Errorf("failed to power reset before GPU field diagnostics: %w", err)
	}
	if !resetResult.Success {
		return nil, fmt.Errorf("failed to power reset before GPU field diagnostics: reset operation was not successful")
	}

	gpuResult, err := m.fieldDiagsGpuImpl(ctx, m, &fieldDiagsGpuArgs{
		config: args.config,
		nodeID: args.nodeID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to run GPU field diagnostics: %w", err)
	}

	// Determine overall health based on all results
	healthy := istResult.Results != nil && istResult.Results.Result == "PASS" &&
		hgxResult.Results != nil && hgxResult.Results.Result == "PASS" &&
		gpuResult.Results != nil && gpuResult.Results.Result == "PASS"

	// Final reset after all field diagnostics complete (versioned for replay compatibility)
	wfVersion := workflow.GetVersion(ctx, "field_diags_final_reset", workflow.DefaultVersion, 1)
	if wfVersion == 1 {
		resetResult, err = resetNode(ctx, m, args)
		if err != nil {
			return nil, fmt.Errorf("failed to power reset after field diagnostics: %w", err)
		}
		if !resetResult.Success {
			return nil, fmt.Errorf("failed to power reset after field diagnostics: reset operation was not successful")
		}
	}

	return &TestSuiteFieldDiagsResult{
		Healthy: healthy,
	}, nil
}
