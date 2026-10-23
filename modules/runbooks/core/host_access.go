// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"encoding/json"
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

// SelectControlHost preserves configured order and distinguishes absent from empty configuration.
// The route callback is evaluated after each probe, so configuration reads keep their original timing.
func SelectControlHost[T ~string](ctx workflow.Context, names []T, route func() string, lookup func(workflow.Context, string) (*noderegistry.DatacenterNode, error), executor command.CommandExecutor) (*noderegistry.DatacenterNode, error) {
	if names == nil {
		return nil, fmt.Errorf("no control hostnames in configuration")
	}
	for _, hostname := range names {
		node, err := lookup(ctx, string(hostname))
		if err != nil {
			continue
		}
		res, err := executor.ExecuteCommand(ctx, command.ExecuteCommandArgs{NodeID: node.DatacenterNodeID, Command: "ip", Args: []string{"--json", "route"}})
		if err != nil {
			continue
		}
		var routes []struct {
			Destination string `json:"dst"`
		}
		if err := json.Unmarshal([]byte(res.Stdout), &routes); err != nil {
			continue
		}
		for _, r := range routes {
			if r.Destination == route() {
				return node, nil
			}
		}
	}
	return nil, fmt.Errorf("no valid control host found")
}

// ValidateHostPresent checks command reachability while preserving command failures.
func ValidateHostPresent(ctx workflow.Context, executor command.CommandExecutor, nodeID string) error {
	commandResult, err := executor.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:  nodeID,
		Command: "echo test",
	})
	if err != nil {
		return fmt.Errorf("failed to execute command: %w", err)
	}
	if commandResult.ExitCode != 0 {
		return fmt.Errorf("test command failed with exit code %d", commandResult.ExitCode)
	}
	return nil
}
