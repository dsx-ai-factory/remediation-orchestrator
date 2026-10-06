// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package enroot

import (
	_ "embed"
	"fmt"
	"path"
	"strconv"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

const (
	cleanupGrace     = time.Minute
	cleanupTimeout   = 10 * time.Second
	cleanupKillAfter = 10 * time.Second
)

// The fixed program validates the helper-owned run basename before removing
// anything, and it never follows a top-level symlink or crosses a mountpoint.
//
//go:embed cleanup.sh
var cleanupScript string

// Cleanup is deliberately best-effort so a node-side deletion failure cannot
// replace the container's primary result.
func (m *Module) bestEffortCleanup(ctx workflow.Context, nodeID string, paths runPaths, attemptCount uint, runAsRoot bool) {
	result, executeErr := m.command.ExecuteCommand(ctx, cleanupCommandArgs(nodeID, paths, attemptCount, runAsRoot))
	if err := classifyCleanupResult(result, executeErr); err != nil {
		workflow.GetLogger(ctx).Warn("Container run files were not removed", "error", err)
	}
}

// Keep the destructive target opaque to the fixed script and bound its remote
// command independently from the completed container attempt.
func cleanupCommandArgs(nodeID string, paths runPaths, attemptCount uint, runAsRoot bool) command.ExecuteCommandArgs {
	return command.ExecuteCommandArgs{
		NodeID:  nodeID,
		Command: cleanupScript,
		Environment: map[string]string{
			"MAESTRO_CONTAINER_ATTEMPT_COUNT": strconv.FormatUint(uint64(attemptCount), 10),
			"MAESTRO_CONTAINER_NAME_PREFIX":   paths.containerName,
			"MAESTRO_CONTAINER_RUN_AS_ROOT":   strconv.FormatBool(runAsRoot),
			"MAESTRO_CONTAINER_RUN_DIRECTORY": path.Dir(paths.logDirectory),
		},
		Timeout: cleanupGrace,
	}
}

// Avoid exposing remote command output because cleanup logs may contain
// sensitive container data.
func classifyCleanupResult(result *command.ExecuteCommandResult, executeErr error) error {
	return classifyMaintenanceResult("container run cleanup", result, executeErr)
}

// Collapse maintenance failures without copying remote output that may contain
// container diagnostics or other caller-controlled data into workflow history.
func classifyMaintenanceResult(operation string, result *command.ExecuteCommandResult, executeErr error) error {
	if executeErr != nil {
		return fmt.Errorf("executing %s: command request failed", operation)
	}
	if result == nil {
		return fmt.Errorf("executing %s: command returned no result", operation)
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("executing %s: command exited with status %d", operation, result.ExitCode)
	}
	return nil
}
