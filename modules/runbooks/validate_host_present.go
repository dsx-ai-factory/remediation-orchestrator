// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

type validateHostPresentArgs struct {
	config *ClusterConfig
	nodeID NodeID
}

type validateHostPresentResult struct{}

func validateHostPresentImpl(ctx workflow.Context, m *Module, args *validateHostPresentArgs) (*validateHostPresentResult, error) {
	// Check that we can send a simple command to the host
	commandResult, err := m.command.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:  string(args.nodeID),
		Command: "echo test",
	})
	if err != nil {
		return nil, fmt.Errorf("failed to execute command: %w", err)
	}
	if commandResult.ExitCode != 0 {
		return nil, fmt.Errorf("test command failed with exit code %d", commandResult.ExitCode)
	}
	return &validateHostPresentResult{}, nil
}
