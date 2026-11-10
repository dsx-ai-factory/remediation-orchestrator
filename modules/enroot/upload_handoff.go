// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package enroot

import (
	_ "embed"
	"path"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

// The caller must stop the container and prevent concurrent path or mount
// changes. Validation is not atomic with the later ownership changes.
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
		Command: withMountGuard(uploadHandoffScript),
		Environment: map[string]string{
			"MAESTRO_CONTAINER_LOG_DIRECTORY": path.Clean(paths.logDirectory),
			"MAESTRO_CONTAINER_RUN_DIRECTORY": path.Dir(paths.logDirectory),
		},
		Timeout: cleanupGrace,
	}
}
