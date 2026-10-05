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
	"path"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

// The container has stopped before this program runs, so it can validate the
// complete immutable log tree before changing any file ownership.
//
//go:embed upload_handoff.sh
var uploadHandoffScript string

// Treat ownership preparation as best-effort so it cannot replace the primary
// container result; the caller retains node-local files when it fails.
func (m *Module) prepareRootOutputForUpload(ctx workflow.Context, nodeID string, paths runPaths) error {
	result, executeErr := m.command.ExecuteCommand(ctx, uploadHandoffCommandArgs(nodeID, paths))
	return classifyMaintenanceResult("container log preparation", result, executeErr)
}

// Keep privileged paths opaque to a fixed program so workflow inputs cannot
// add shell operations to the ownership handoff.
func uploadHandoffCommandArgs(nodeID string, paths runPaths) command.ExecuteCommandArgs {
	return command.ExecuteCommandArgs{
		NodeID:  nodeID,
		Command: uploadHandoffScript,
		Environment: map[string]string{
			"MAESTRO_CONTAINER_LOG_DIRECTORY": path.Clean(paths.logDirectory),
			"MAESTRO_CONTAINER_RUN_DIRECTORY": path.Dir(paths.logDirectory),
		},
		Timeout: cleanupGrace,
	}
}
