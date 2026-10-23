// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package core

import (
	"fmt"
	"strings"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

type GetPowerStateResult struct {
	// State is the current power state: "On", "Off", or "Unknown"
	State string
}

// ReadPowerState interprets a caller-supplied chassis query.
func ReadPowerState(ctx workflow.Context, executor command.CommandExecutor, invocation command.ExecuteCommandArgs) (*GetPowerStateResult, error) {
	result, err := executor.ExecuteCommand(ctx, invocation)
	if err != nil {
		return nil, fmt.Errorf("failed to execute power status command: %w", err)
	}
	if result == nil {
		return nil, fmt.Errorf("power status command returned nil result")
	}

	if result.ExitCode != 0 {
		return nil, fmt.Errorf("chassis power status failed with exit code %d: %s", result.ExitCode, result.Stderr)
	}

	// Parse the output - typically "Chassis Power is on" or "Chassis Power is off"
	state := "Unknown"
	stdout := strings.ToLower(result.Stdout)
	if strings.Contains(stdout, "is on") {
		state = "On"
	} else if strings.Contains(stdout, "is off") {
		state = "Off"
	}

	return &GetPowerStateResult{
		State: state,
	}, nil
}
