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

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

// CreateDirectory preserves the historical creation marker with explicit operator ownership.
func CreateDirectory(ctx workflow.Context, executor command.CommandExecutor, nodeID, directory, group string, shellMode ...ShellArgumentMode) error {
	vDirectoryCreationMethod := workflow.GetVersion(ctx, "runbooks-directory-creation-method", workflow.DefaultVersion, 1)
	switch vDirectoryCreationMethod {
	case workflow.DefaultVersion:
		// It uses sudo with mkdir -p to ensure parent directories are created as needed
		_, err := executor.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			NodeID:  nodeID,
			Command: "sudo",
			Args:    []string{"mkdir", "-p", shellArgument(directory+"/", shellMode)},
		})
		if err != nil {
			return fmt.Errorf("failed to create directory %s: %w", directory, err)
		}
		// However, even with -m, mkdir -p doesn't set the group ownership and permissions if the folder already exists.
	case 1:
		// Unlike mkdir -p, install -d can set the group ownership and permissions on the target directory.
		result, err := executor.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			NodeID:  nodeID,
			Command: "sudo",
			Args: []string{
				"install", "-d",
				"-o", "$USER",
				"-g", shellArgument(group, shellMode),
				"-m", "775",
				shellArgument(directory, shellMode),
			},
		})
		if err != nil {
			return fmt.Errorf("failed to execute command to create directory %s using install: %w", directory, err)
		}
		if result.ExitCode != 0 {
			return fmt.Errorf("command to create directory %s failed with exit code %d and stderr: %s", directory, result.ExitCode, result.Stderr)
		}
	}

	return nil
}
